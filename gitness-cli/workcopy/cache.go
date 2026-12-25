package workcopy

import (
	"bufio"
	"cmp"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/klauspost/compress/zstd"
	"golang.org/x/sync/errgroup"

	"gitness-cli/scion"
)

// Cache keeps on this machine the objects which came from the servers, for all the working copies of the
// user. An object never changes and its id is the hash of its content: it's checked when it's read, and
// what is lost or damaged is asked to the server again. The branches are never kept.
//
// Each download is a segment: a file which has the objects one after the other, then their index. It's
// written beside, then renamed: several clients can work at the same time, and see only whole segments.
type Cache struct {
	dir string
	max int64

	mu    sync.Mutex
	files map[string]*segment
	where map[scion.ID]place
	out   *writer
}

type place struct {
	in   *segment
	at   int64
	size uint32
	zstd bool
}

type segment struct {
	*os.File
	path string
}

const (
	segmentEnd  = ".seg"
	unfinished  = ".part"
	segmentMark = "gitnseg1"
	entrySize   = len(scion.ID{}) + 8 + 4 + 1
	// maxSegments bounds how many files a client opens.
	maxSegments = 256
	// together is the number of objects from which the clients which want the same ones wait for the first.
	together = 64
	// patienceTogether is how long they wait before they ask for themselves.
	patienceTogether = 10 * time.Minute
)

// OpenCache opens the cache of a directory, which only its user can read. max is its size in bytes: 0 keeps nothing.
func OpenCache(dir string, max int64) *Cache {
	if max <= 0 || dir == "" || os.MkdirAll(dir, 0o700) != nil {
		return nil
	}
	c := &Cache{dir: dir, max: max, files: map[string]*segment{}, where: map[scion.ID]place{}}
	c.look()
	return c
}

// look reads the index of the segments which are new.
func (c *Cache) look() {
	l, _ := os.ReadDir(c.dir)
	for _, e := range l {
		if strings.HasSuffix(e.Name(), segmentEnd) && c.files[e.Name()] == nil {
			c.add(e.Name())
		}
	}
}

func (c *Cache) add(name string) {
	path := filepath.Join(c.dir, name)
	f, err := os.Open(path)
	if err != nil {
		return
	}
	index, err := readIndex(f)
	if err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return
	}
	s := &segment{f, path}
	c.files[name] = s
	for ; len(index) > 0; index = index[entrySize:] {
		var id scion.ID
		rest := index[copy(id[:], index):]
		c.where[id] = place{s, int64(binary.LittleEndian.Uint64(rest) & math.MaxInt64), binary.LittleEndian.Uint32(rest[8:]), rest[12] == 1}
	}
}

var errSegment = errors.New("a segment of the cache is damaged")

func readIndex(f *os.File) ([]byte, error) {
	i, err := f.Stat()
	if err != nil {
		return nil, err
	}
	end := make([]byte, 8+len(segmentMark))
	if _, err := f.ReadAt(end, i.Size()-int64(len(end))); err != nil {
		return nil, err
	}
	n, room := binary.LittleEndian.Uint64(end), i.Size()-int64(len(end))
	if string(end[8:]) != segmentMark || n > uint64(max(room, 0))/uint64(entrySize) {
		return nil, errSegment
	}
	index := make([]byte, int(n&math.MaxInt32)*entrySize)
	_, err = f.ReadAt(index, room-int64(len(index)))
	return index, err
}

// read gives the objects which are here, and returns the others.
func (c *Cache) read(ctx context.Context, ids []scion.ID, unzip *zstd.Decoder, each func(scion.ID, []byte) error) ([]scion.ID, error) {
	type wanted struct {
		scion.ID
		place
	}
	var here []wanted
	var missing []scion.ID
	c.mu.Lock()
	for _, id := range ids {
		if p, ok := c.where[id]; ok {
			here = append(here, wanted{id, p})
		} else {
			missing = append(missing, id)
		}
	}
	c.mu.Unlock()
	// In the order of the disk.
	slices.SortFunc(here, func(a, b wanted) int { return cmp.Or(cmp.Compare(a.in.path, b.in.path), cmp.Compare(a.at, b.at)) })
	used := map[*segment]bool{}
	for _, w := range here {
		if !used[w.in] {
			used[w.in] = true
			now := time.Now()
			_ = os.Chtimes(w.in.path, now, now) // the ones used the longest ago leave first
		}
	}
	var mu sync.Mutex
	g, ctx := errgroup.WithContext(ctx)
	g.SetLimit(streams)
	for part := range slices.Chunk(here, 256) {
		g.Go(func() error {
			for _, w := range part {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				data, err := w.content(w.ID, unzip)
				mu.Lock()
				if err != nil {
					missing = append(missing, w.ID)
					c.forget(w.ID)
				} else {
					err = each(w.ID, data)
				}
				mu.Unlock()
				if err != nil && data != nil {
					return err
				}
			}
			return nil
		})
	}
	return missing, g.Wait()
}

func (p place) content(id scion.ID, unzip *zstd.Decoder) ([]byte, error) {
	data := make([]byte, p.size)
	if _, err := p.in.ReadAt(data, p.at); err != nil {
		return nil, err
	}
	if p.zstd {
		var err error
		if data, err = unzip.DecodeAll(data, nil); err != nil {
			return nil, err
		}
	}
	if scion.HashID(id.Kind(), data) != id {
		return nil, errSegment
	}
	if data == nil {
		data = []byte{}
	}
	return data, nil
}

// forget removes the segment of a damaged object.
func (c *Cache) forget(id scion.ID) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if p, ok := c.where[id]; ok {
		_ = os.Remove(p.in.path)
		delete(c.where, id)
	}
}

type writer struct {
	file  *os.File
	to    *bufio.Writer
	at    int64
	index []byte
	err   error
}

var press = sync.OnceValue(func() *zstd.Encoder {
	e, _ := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedFastest))
	return e
})

// keep adds an object which came from the server and was checked. sent is how it came.
func (c *Cache) keep(id scion.ID, data, sent []byte, zipped bool) {
	if !zipped && len(data) > 256 {
		if small := press().EncodeAll(data, nil); len(small) < len(data) {
			sent, zipped = small, true
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.out == nil {
		f, err := os.CreateTemp(c.dir, "*"+unfinished) // only its user can read it
		if err != nil {
			return
		}
		c.out = &writer{file: f, to: bufio.NewWriterSize(f, 1<<20)}
	}
	w := c.out
	if w.err != nil || w.at+int64(len(sent)) > c.max {
		return
	}
	_, w.err = w.to.Write(sent)
	w.index = append(w.index, id[:]...)
	w.index = binary.LittleEndian.AppendUint64(w.index, uint64(w.at))
	w.index = binary.LittleEndian.AppendUint32(w.index, uint32(len(sent)&math.MaxUint32)) // at most scion.MaxBlob
	w.index = append(w.index, map[bool]byte{true: 1}[zipped])
	w.at += int64(len(sent))
}

// publish gives what was kept to the other clients.
func (c *Cache) publish() {
	c.mu.Lock()
	defer c.mu.Unlock()
	w := c.out
	if w == nil {
		return
	}
	c.out = nil
	end := binary.LittleEndian.AppendUint64(w.index, uint64(len(w.index)/entrySize))
	_, err := w.to.Write(append(end, segmentMark...))
	err = errors.Join(w.err, err, w.to.Flush(), w.file.Close())
	part := w.file.Name()
	name := strings.TrimSuffix(filepath.Base(part), unfinished) + segmentEnd
	if err != nil || os.Rename(part, filepath.Join(c.dir, name)) != nil {
		_ = os.Remove(part)
		return
	}
	c.add(name)
	c.trim(name)
}

// trim removes the segments used the longest ago, and what the clients which were stopped left.
func (c *Cache) trim(last string) {
	l, _ := os.ReadDir(c.dir)
	var kept []fs.FileInfo
	for _, e := range l {
		i, err := e.Info()
		if err != nil {
			continue
		}
		switch filepath.Ext(e.Name()) {
		case segmentEnd:
			if e.Name() != last {
				kept = append(kept, i)
			}
		case unfinished, lockEnd:
			if time.Since(i.ModTime()) > 24*time.Hour {
				_ = os.Remove(filepath.Join(c.dir, e.Name()))
			}
		}
	}
	slices.SortFunc(kept, func(a, b fs.FileInfo) int { return b.ModTime().Compare(a.ModTime()) })
	var total int64
	if i, err := os.Stat(filepath.Join(c.dir, last)); err == nil {
		total = i.Size()
	}
	for n, i := range kept {
		if total += i.Size(); total > c.max || n >= maxSegments-1 {
			total -= i.Size()
			_ = os.Remove(filepath.Join(c.dir, i.Name()))
		}
	}
}

const lockEnd = ".lock"

// first waits for the client which is asking for the same objects. Then the caller is the one which does.
func (c *Cache) first(ctx context.Context, ids []scion.ID) (done func()) {
	id := slices.MinFunc(ids, func(a, b scion.ID) int { return slices.Compare(a[:], b[:]) })
	f, err := os.OpenFile(filepath.Join(c.dir, hex.EncodeToString(id[:])+lockEnd), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return func() {}
	}
	for limit := time.Now().Add(patienceTogether); !lock(f) && time.Now().Before(limit); {
		select {
		case <-ctx.Done():
			return func() { _ = f.Close() }
		case <-time.After(50 * time.Millisecond):
		}
	}
	c.mu.Lock()
	c.look()
	c.mu.Unlock()
	return func() {
		_ = os.Remove(f.Name()) // the ones which wait still have it, and look at the cache first
		_ = f.Close()           // it ends the lock
	}
}

func (c *Cache) close() {
	c.publish()
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, s := range c.files {
		_ = s.Close()
	}
	clear(c.files)
	clear(c.where)
}
