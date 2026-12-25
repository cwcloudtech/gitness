package scionserver

import (
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/klauspost/compress/zstd"

	"gitness-api/internal/scion"
)

const (
	// frameSegment is the most a file of the cache has. The files leave one by one, the oldest first.
	frameSegment = 64 << 20
	// frameGap is what is read for nothing, rather than reading twice.
	frameGap = 32 << 10
	// frameRead is the most which is read at once.
	frameRead = 8 << 20
	// frameWait is the most which waits to be compressed. What comes meanwhile is left for the next read.
	frameWait = 128 << 20
	frameHead = 4
)

var (
	frameSum  = crc32.MakeTable(crc32.Castagnoli)
	frameName = regexp.MustCompile(`^frames-[0-9]+\.zst$`)
	// The clients check the content with its id, no other checksum is needed.
	zip = sync.OnceValues(func() (*zstd.Encoder, error) {
		return zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedFastest), zstd.WithEncoderCRC(false), zstd.WithWindowSize(1<<20))
	})
)

// frame is the content of a file as it's sent.
type frame struct {
	data []byte
	zstd bool   // otherwise it's the content itself, which doesn't get smaller
	size uint64 // of the content
}

func newFrame(data []byte) (frame, error) {
	z, err := zip()
	if err != nil {
		return frame{}, err
	}
	if b := z.EncodeAll(data, make([]byte, 0, len(data)/3+64)); len(b) < len(data) {
		return frame{b, true, uint64(len(data))}, nil
	}
	return frame{data, false, uint64(len(data))}, nil
}

// Frames keeps on the disk the files which were sent, compressed as the clients take them. The packs are the ones of
// git, compressed in another way and often as a difference: without this copy each read opens them again.
//
// The files follow each other in segments, whose index is in memory: it starts empty. It knows nothing of the rights.
// Who asks must have checked in the database that the project has the file.
type Frames struct {
	root  string
	limit int64

	start sync.Once
	ready bool
	told  atomic.Bool

	write    sync.Mutex // one writer at a time
	mu       sync.Mutex // for what follows
	index    map[scion.ID]place
	segments []*segment // the oldest first
	size     int64
	waiting  int64
	coming   map[scion.ID]bool

	turns chan struct{} // who compresses
	work  sync.WaitGroup
}

type segment struct {
	f    *os.File
	size int64
	ids  []scion.ID
}

type place struct {
	in   *segment
	at   int64
	n    int64 // with its checksum
	zstd bool
	size uint64
}

// NewFrames is a cache of limit bytes at most, which has its files in root. With 0 there is none.
func NewFrames(root string, limit int64) *Frames {
	if limit <= 0 {
		return nil
	}
	return &Frames{root: root, limit: limit, index: map[scion.ID]place{}, coming: map[scion.ID]bool{}, turns: make(chan struct{}, max(runtime.GOMAXPROCS(0)/4, 1))}
}

// usable tells whether files can be kept. Otherwise they are better sent as they are than compressed each time.
func (c *Frames) usable() bool {
	if c == nil {
		return false
	}
	c.start.Do(c.open)
	return c.ready
}

// open deletes the segments of the process before, whose index is lost.
func (c *Frames) open() {
	if err := os.MkdirAll(c.root, 0o700); err != nil {
		c.tell(err)
		return
	}
	l, err := os.ReadDir(c.root)
	if err != nil {
		c.tell(err)
		return
	}
	for _, x := range l {
		if frameName.MatchString(x.Name()) && x.Type().IsRegular() {
			_ = os.Remove(filepath.Join(c.root, x.Name()))
		}
	}
	c.ready = true
}

func (c *Frames) tell(err error) {
	if !c.told.Swap(true) {
		slog.Warn("the cache of the compressed files can't be used", "directory", c.root, "error", err)
	}
}

// Get finds the files which are there.
func (c *Frames) Get(ids []scion.ID) map[scion.ID]frame {
	out := map[scion.ID]frame{}
	if c == nil {
		return out
	}
	type wanted struct {
		id scion.ID
		place
	}
	l := make([]wanted, 0, len(ids))
	c.mu.Lock()
	order := make(map[*segment]int, len(c.segments))
	for i, s := range c.segments {
		order[s] = i
	}
	for _, id := range ids {
		if p, ok := c.index[id]; ok {
			l = append(l, wanted{id, p})
		}
	}
	c.mu.Unlock()
	slices.SortFunc(l, func(a, b wanted) int {
		return cmp.Or(cmp.Compare(order[a.in], order[b.in]), cmp.Compare(a.at, b.at))
	})
	for i := 0; i < len(l); {
		from, end, to := l[i], l[i].at+l[i].n, i+1
		for to < len(l) && l[to].in == from.in && l[to].at-end <= frameGap && l[to].at+l[to].n-from.at <= frameRead {
			end = max(end, l[to].at+l[to].n)
			to++
		}
		group := l[i:to]
		i = to
		b := make([]byte, end-from.at)
		if _, err := from.in.f.ReadAt(b, from.at); err != nil {
			if !errors.Is(err, os.ErrClosed) { // it has just left
				c.tell(err)
			}
			continue
		}
		for _, x := range group {
			at := x.at - from.at
			data := b[at+frameHead : at+x.n : at+x.n]
			if binary.LittleEndian.Uint32(b[at:]) == crc32.Checksum(data, frameSum) {
				out[x.id] = frame{data, x.zstd, x.size}
				continue
			}
			c.mu.Lock()
			if c.index[x.id] == x.place {
				delete(c.index, x.id)
			}
			c.mu.Unlock()
		}
	}
	return out
}

// Later compresses files and keeps them, once the call has its answer. A fourth of the processors do it at most.
func (c *Frames) Later(l map[scion.ID][]byte) {
	if len(l) == 0 || !c.usable() {
		return
	}
	var size int64
	c.mu.Lock()
	for id, data := range l {
		n := int64(len(data))
		if _, ok := c.index[id]; ok || c.coming[id] || c.waiting+n > frameWait {
			delete(l, id)
			continue
		}
		c.coming[id] = true
		c.waiting += n
		size += n
	}
	c.mu.Unlock()
	if len(l) == 0 {
		return
	}
	c.work.Go(func() {
		c.turns <- struct{}{}
		defer func() { <-c.turns }()
		out := make(map[scion.ID]frame, len(l))
		for id, data := range l {
			f, err := newFrame(data)
			if err != nil {
				c.tell(err)
				break
			}
			out[id] = f
		}
		c.Put(out)
		c.mu.Lock()
		defer c.mu.Unlock()
		c.waiting -= size
		for id := range l {
			delete(c.coming, id)
		}
	})
}

// Put keeps files. When it can't, they are only compressed again the next time.
func (c *Frames) Put(l map[scion.ID]frame) {
	if len(l) == 0 || !c.usable() {
		return
	}
	c.write.Lock()
	defer c.write.Unlock()
	most := min(frameSegment, c.limit/4)
	var b []byte
	var ids []scion.ID
	var places []place
	flush := func() error {
		if len(ids) == 0 {
			return nil
		}
		err := c.append(b, ids, places, most)
		b, ids, places = b[:0], ids[:0], places[:0]
		return err
	}
	for id, f := range l {
		n := int64(len(f.data) + frameHead)
		c.mu.Lock()
		_, known := c.index[id]
		c.mu.Unlock()
		if known || n > most {
			continue
		}
		if int64(len(b))+n > min(most, frameRead) {
			if err := flush(); err != nil {
				c.tell(err)
				return
			}
		}
		ids, places = append(ids, id), append(places, place{at: int64(len(b)), n: n, zstd: f.zstd, size: f.size})
		b = append(binary.LittleEndian.AppendUint32(b, crc32.Checksum(f.data, frameSum)), f.data...)
	}
	if err := flush(); err != nil {
		c.tell(err)
	}
}

// append writes at the end of the last segment, or of a new one, then forgets the oldest ones.
func (c *Frames) append(b []byte, ids []scion.ID, places []place, most int64) error {
	c.mu.Lock()
	var last *segment
	if n := len(c.segments); n > 0 {
		last = c.segments[n-1]
	}
	c.mu.Unlock()
	fresh := last == nil || last.size+int64(len(b)) > most
	if fresh {
		f, err := os.CreateTemp(c.root, "frames-*.zst") // only its owner can read it
		if err != nil {
			return fmt.Errorf("a segment of the cache: %w", err)
		}
		last = &segment{f: f}
	}
	// Who reads doesn't know this place yet. If it fails, the next write takes it.
	if _, err := last.f.WriteAt(b, last.size); err != nil {
		if fresh {
			last.remove()
		}
		return fmt.Errorf("a segment of the cache: %w", err)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if fresh {
		c.segments = append(c.segments, last)
	}
	for i, id := range ids {
		p := places[i]
		p.in, p.at = last, p.at+last.size
		c.index[id] = p
		last.ids = append(last.ids, id)
	}
	last.size += int64(len(b))
	c.size += int64(len(b))
	for c.size > c.limit && len(c.segments) > 1 {
		old := c.segments[0]
		c.segments = slices.Delete(c.segments, 0, 1)
		c.size -= old.size
		for _, id := range old.ids {
			if c.index[id].in == old {
				delete(c.index, id)
			}
		}
		old.remove()
	}
	return nil
}

func (s *segment) remove() {
	_ = s.f.Close()
	_ = os.Remove(s.f.Name())
}
