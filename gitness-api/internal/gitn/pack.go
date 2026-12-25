package gitn

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"context"
	"crypto/sha1" // #nosec G505 -- the ids of git
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"runtime"
	"sync"

	fast "github.com/klauspost/compress/zlib"
)

// MaxObject is the biggest object which is taken.
const MaxObject = 1 << 30

const (
	offsetDelta = 6
	refDelta    = 7
	packHead    = 12
)

var kindCodes = map[string]byte{Commit: 1, Tree: 2, Blob: 3, Tag: 4}

// Raw is an object as a pack has it: compressed, and maybe only what changes from another one.
type Raw struct {
	SHA, Kind string
	Base      string // the object it's a delta of
	Size      int64  // of the whole object
	Zip       []byte
}

var writers = sync.Pool{New: func() any { z, _ := zlib.NewWriterLevel(nil, zlib.BestSpeed); return z }}

// Zip compresses as the packs do.
func Zip(data []byte) []byte {
	var b bytes.Buffer
	z := writers.Get().(*zlib.Writer)
	defer writers.Put(z)
	z.Reset(&b)
	_, _ = z.Write(data)
	_ = z.Close()
	return b.Bytes()
}

// readers are the ones of a library which opens the files about twice as fast as the standard one.
var readers sync.Pool

// Unzip reads what Zip has written. size is only a help.
func Unzip(data []byte, size int64) ([]byte, error) {
	var err error
	in := bytes.NewReader(data)
	z, ok := readers.Get().(io.ReadCloser)
	if ok {
		err = z.(fast.Resetter).Reset(in, nil)
	} else {
		z, err = fast.NewReader(in)
	}
	if err != nil {
		return nil, err
	}
	out := bytes.NewBuffer(make([]byte, 0, min(max(size, 0), 1<<26)+bytes.MinRead))
	if _, err = out.ReadFrom(io.LimitReader(z, MaxObject+1)); err == nil && out.Len() > MaxObject {
		err = errors.New("an object is too big")
	}
	if err == nil {
		readers.Put(z)
	}
	return out.Bytes(), err
}

// PackWriter writes a pack whose number of objects is known.
type PackWriter struct {
	w   io.Writer
	sum hash.Hash
	// N is the number of bytes written.
	N int64
}

// NewPackWriter begins a pack.
func NewPackWriter(w io.Writer, count int) (*PackWriter, error) {
	p := &PackWriter{w: w, sum: sha1.New()}                                                         // #nosec G401 -- the checksum of the packs
	return p, p.write(binary.BigEndian.AppendUint32([]byte("PACK\x00\x00\x00\x02"), uint32(count))) // #nosec G115 -- never that many
}

func (p *PackWriter) write(b []byte) error {
	_, _ = p.sum.Write(b)
	n, err := p.w.Write(b)
	p.N += int64(n)
	return err
}

// Add writes an object. size is the one of what is compressed: of the delta when there's a base. It gives the
// place of the compressed bytes.
func (p *PackWriter) Add(kind, base string, size int64, zip []byte) (at int64, err error) {
	code := kindCodes[kind]
	if base != "" {
		code = refDelta
	}
	head := []byte{code<<4 | byte(size&15)}
	for size >>= 4; size > 0; size >>= 7 {
		head[len(head)-1] |= 0x80
		head = append(head, byte(size&0x7f))
	}
	if base != "" {
		id, err := hex.DecodeString(base)
		if err != nil {
			return 0, err
		}
		head = append(head, id...)
	}
	if err := p.write(head); err != nil {
		return 0, err
	}
	at = p.N
	return at, p.write(zip)
}

// Close writes the checksum.
func (p *PackWriter) Close() error {
	_, err := p.w.Write(p.sum.Sum(nil))
	p.N += sha1.Size
	return err
}

// Packed is where an object is in a pack.
type Packed struct {
	SHA, Kind, Base string
	Size            int64
	At, Length      int64  // the compressed bytes
	Data            []byte // of the commits only
}

type entry struct {
	Packed
	code  byte
	inner int64 // the size of what is compressed
	from  int64 // the place of the base
	ref   string
}

type counted struct {
	*bufio.Reader
	n int64
}

func (c *counted) Read(b []byte) (int, error) {
	n, err := c.Reader.Read(b)
	c.n += int64(n)
	return n, err
}
func (c *counted) ReadByte() (byte, error) {
	b, err := c.Reader.ReadByte()
	if err == nil {
		c.n++
	}
	return b, err
}

var errPack = errors.New("damaged pack")

func hasher(kind string, size int64) hash.Hash {
	h := sha1.New() // #nosec G401 -- the ids of git
	_, _ = fmt.Fprintf(h, "%s %d\x00", kind, size)
	return h
}

// ReadPack lists the objects of a pack and checks them. outside reads the bases which a thin pack doesn't have.
func ReadPack(ctx context.Context, file io.ReaderAt, size int64, outside func(sha string) (Object, error)) ([]Packed, error) {
	if size < packHead+sha1.Size {
		return nil, errPack
	}
	sum := sha1.New() // #nosec G401 -- the checksum of the packs
	in := &counted{Reader: bufio.NewReaderSize(io.TeeReader(io.NewSectionReader(file, 0, size-sha1.Size), sum), 1<<18)}
	head := make([]byte, packHead)
	if _, err := io.ReadFull(in, head); err != nil || !bytes.HasPrefix(head, []byte("PACK\x00\x00\x00\x02")) && !bytes.HasPrefix(head, []byte("PACK\x00\x00\x00\x03")) {
		return nil, errPack
	}
	count := int64(binary.BigEndian.Uint32(head[8:]))
	if count > size/4 {
		return nil, errPack
	}
	list := make([]entry, 0, count)
	places := make(map[int64]int, count) // by the place of the header
	var z io.ReadCloser
	for i := range int(count) {
		if i%10000 == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		start := in.n
		b, err := in.ReadByte()
		if err != nil {
			return nil, errPack
		}
		e := entry{code: b >> 4 & 7, inner: int64(b & 15)}
		for shift := 4; b&0x80 != 0; shift += 7 {
			if b, err = in.ReadByte(); err != nil || shift > 40 {
				return nil, errPack
			}
			e.inner |= int64(b&0x7f) << shift
		}
		if e.inner > MaxObject {
			return nil, errors.New("an object is too big")
		}
		switch e.code {
		case 1, 2, 3, 4:
			e.Kind = []string{"", Commit, Tree, Blob, Tag}[e.code]
		case offsetDelta:
			if b, err = in.ReadByte(); err != nil {
				return nil, errPack
			}
			back := int64(b & 0x7f)
			for b&0x80 != 0 {
				if b, err = in.ReadByte(); err != nil || back > size {
					return nil, errPack
				}
				back = (back+1)<<7 | int64(b&0x7f)
			}
			e.from = start - back
			if _, ok := places[e.from]; !ok {
				return nil, errPack
			}
		case refDelta:
			id := make([]byte, 20)
			if _, err := io.ReadFull(in, id); err != nil {
				return nil, errPack
			}
			e.ref = hex.EncodeToString(id)
		default:
			return nil, errPack
		}
		e.At = in.n
		if z == nil {
			z, err = zlib.NewReader(in)
		} else {
			err = z.(zlib.Resetter).Reset(in, nil)
		}
		if err != nil {
			return nil, errPack
		}
		var out io.Writer = io.Discard
		var h hash.Hash
		var keep *bytes.Buffer
		if e.Kind != "" {
			h = hasher(e.Kind, e.inner)
			if out = h; e.Kind == Commit {
				keep = &bytes.Buffer{}
				out = io.MultiWriter(h, keep)
			}
		}
		if n, err := io.Copy(out, io.LimitReader(z, e.inner+1)); err != nil || n != e.inner {
			return nil, errPack
		}
		if h != nil {
			e.SHA, e.Size = hex.EncodeToString(h.Sum(nil)), e.inner
		}
		if keep != nil {
			e.Data = keep.Bytes()
		}
		e.Length = in.n - e.At
		places[start] = i
		list = append(list, e)
	}
	if n, err := io.Copy(io.Discard, in); err != nil || n > 0 {
		return nil, errPack
	}
	want := make([]byte, sha1.Size)
	if _, err := file.ReadAt(want, size-sha1.Size); err != nil && !errors.Is(err, io.EOF) || !bytes.Equal(want, sum.Sum(nil)) {
		return nil, fmt.Errorf("%w: wrong checksum", errPack)
	}
	if err := resolve(ctx, file, list, places, outside); err != nil {
		return nil, err
	}
	out := make([]Packed, len(list))
	for i := range list {
		out[i] = list[i].Packed
	}
	return out, nil
}

// resolve finds the ids of the deltas, from their bases.
func resolve(ctx context.Context, file io.ReaderAt, list []entry, places map[int64]int, outside func(sha string) (Object, error)) error {
	below := map[int][]int{} // the deltas of an object, by its number
	waiting := map[string][]int{}
	left := 0
	for i := range list {
		switch list[i].code {
		case offsetDelta:
			below[places[list[i].from]] = append(below[places[list[i].from]], i)
			left++
		case refDelta:
			waiting[list[i].ref] = append(waiting[list[i].ref], i)
			left++
		}
	}
	if left == 0 {
		return nil
	}
	read := func(e *entry) ([]byte, error) {
		b := make([]byte, e.Length)
		if _, err := file.ReadAt(b, e.At); err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		return Unzip(b, e.inner)
	}
	var mu sync.Mutex
	var failure error
	claim := func(i int, sha string) []int { // the deltas of an object whose id is known
		mu.Lock()
		defer mu.Unlock()
		out := below[i]
		delete(below, i)
		out = append(out, waiting[sha]...)
		delete(waiting, sha)
		if ctx.Err() != nil && failure == nil {
			failure = ctx.Err()
		}
		if failure != nil {
			return nil
		}
		return out
	}
	fail := func(err error) {
		mu.Lock()
		failure = errors.Join(failure, err)
		mu.Unlock()
	}
	var grow func(kind, base string, data []byte, l []int)
	grow = func(kind, base string, data []byte, l []int) {
		for _, i := range l {
			e := &list[i]
			delta, err := read(e)
			var now []byte
			if err == nil {
				now, err = Patch(data, delta)
			}
			if err != nil {
				fail(err)
				return
			}
			e.Kind, e.Base, e.Size, e.SHA = kind, base, int64(len(now)), ID(kind, now)
			if kind == Commit {
				e.Data = now
			}
			grow(kind, e.SHA, now, claim(i, e.SHA))
		}
	}
	work := make(chan int)
	var group sync.WaitGroup
	for range max(runtime.GOMAXPROCS(0), 1) {
		group.Go(func() {
			for i := range work {
				e := &list[i]
				l := claim(i, e.SHA)
				if len(l) == 0 {
					continue
				}
				data, err := read(e)
				if err != nil {
					fail(err)
					continue
				}
				grow(e.Kind, e.SHA, data, l)
			}
		})
	}
	for i := range list {
		if c := list[i].code; c != offsetDelta && c != refDelta {
			work <- i
		}
	}
	close(work)
	group.Wait()
	for failure == nil && len(waiting) > 0 { // a thin pack
		any := false
		for sha := range waiting {
			o, err := outside(sha)
			if errors.Is(err, ErrNotFound) {
				continue
			}
			if err != nil {
				return err
			}
			any = true
			grow(o.Kind, sha, o.Data, claim(-1, sha))
			break
		}
		if !any {
			return fmt.Errorf("%w: the base of a delta is missing", errPack)
		}
	}
	if failure == nil && len(below) > 0 {
		return errPack
	}
	return failure
}
