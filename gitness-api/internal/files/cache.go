package files

import (
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"hash/crc32"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// cacheBlock is what the cache asks for and forgets at once.
	cacheBlock = 1 << 20
	// fetchTime is the longest a request of the cache lasts: it goes on when who asked first has left.
	fetchTime = 2 * time.Minute
)

var castagnoli = crc32.MakeTable(crc32.Castagnoli)

// Cache keeps on the disk what was read in the buckets. It's only for files which never change under their name.
// Each block is a file with its checksum, and the ones which nobody has read for the longest time leave first.
// Nothing depends on it: when the disk is full or damaged, the bucket is asked.
type Cache struct {
	root  string
	limit int64

	start  sync.Once
	mu     sync.Mutex
	order  *list.List // of *block, the last read first
	blocks map[string]*list.Element
	size   int64
	coming map[string]*fetch
	told   atomic.Bool
}

type block struct {
	name string
	size int64
}

// fetch is a block which was asked for, and which others wait for too.
type fetch struct {
	done chan struct{}
	data []byte
	err  error
}

// NewCache is a cache of limit bytes at most. Without any, everything is read in the buckets.
func NewCache(root string, limit int64) *Cache {
	return &Cache{root: root, limit: limit, order: list.New(), blocks: map[string]*list.Element{}, coming: map[string]*fetch{}}
}

// cacheName is the name of a block, or of one which was being written.
var cacheName = regexp.MustCompile(`^[0-9a-f]{2}/[0-9a-f]{62}/(\.new-)?[0-9]+$`)

// open finds what the process before has left. The other files of the directory aren't the ones of the cache: it
// leaves them.
func (c *Cache) open() {
	type old struct {
		block
		at time.Time
	}
	var l []old
	root, err := os.OpenRoot(c.root)
	if err == nil {
		defer root.Close()
		err = fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
			if err != nil {
				if name == "." {
					return err
				}
				return nil // nothing to find there
			}
			part := cacheName.FindStringSubmatch(name)
			if part == nil || !d.Type().IsRegular() {
				return nil
			}
			info, err := d.Info()
			switch {
			case err != nil: // another process has just deleted it
			case part[1] == "":
				l = append(l, old{block{name, info.Size()}, info.ModTime()})
			case time.Since(info.ModTime()) > time.Hour:
				_ = root.Remove(name)
			}
			return nil
		})
	}
	if err != nil && !os.IsNotExist(err) {
		c.tell(err)
	}
	slices.SortFunc(l, func(a, b old) int { return a.at.Compare(b.at) })
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, x := range l {
		c.add(x.name, x.size)
	}
}

func (c *Cache) tell(err error) {
	if !c.told.Swap(true) {
		slog.Warn("the cache of the object storage can't be used, everything is read in the bucket", "directory", c.root, "error", err)
	}
}

// add makes a block known, then forgets the oldest ones. The lock is held.
func (c *Cache) add(name string, size int64) {
	if e := c.blocks[name]; e != nil {
		c.size -= e.Value.(*block).size
		c.order.Remove(e)
	}
	c.blocks[name] = c.order.PushFront(&block{name, size})
	c.size += size
	for c.size > c.limit {
		c.drop(c.order.Back())
	}
}

func (c *Cache) drop(e *list.Element) {
	b := e.Value.(*block)
	c.order.Remove(e)
	delete(c.blocks, b.name)
	c.size -= b.size
	_ = os.Remove(c.path(b.name))
}

func (c *Cache) path(name string) string { return filepath.Join(c.root, filepath.FromSlash(name)) }

// Range is the one of a storage, for a file whose size is known.
func (c *Cache) Range(ctx context.Context, from Store, key string, size, at, length int64) ([]byte, error) {
	if c == nil || c.limit < cacheBlock || length <= 0 || at < 0 || at+length > size {
		return from.Range(ctx, key, at, length)
	}
	c.start.Do(c.open)
	sum := sha256.Sum256([]byte(key))
	dir := hex.EncodeToString(sum[:])
	dir = dir[:2] + "/" + dir[2:] + "/"

	out := make([]byte, length)
	// put gives the call its part of a block.
	put := func(n int64, data []byte) {
		if start := n * cacheBlock; start < at {
			copy(out, data[at-start:])
		} else {
			copy(out[start-at:], data)
		}
	}
	var missing []int64
	for n := at / cacheBlock; n*cacheBlock < at+length; n++ {
		if data := c.read(dir+strconv.FormatInt(n, 10), min(cacheBlock, size-n*cacheBlock)); data != nil {
			put(n, data)
		} else {
			missing = append(missing, n)
		}
	}
	if len(missing) == 0 {
		return out, nil
	}

	// What nobody has asked for yet is asked for here, with one request for the blocks which follow each other.
	wait := make([]*fetch, len(missing))
	var mine []int
	c.mu.Lock()
	for i, n := range missing {
		name := dir + strconv.FormatInt(n, 10)
		if wait[i] = c.coming[name]; wait[i] == nil {
			wait[i] = &fetch{done: make(chan struct{})}
			c.coming[name] = wait[i]
			mine = append(mine, i)
		}
	}
	c.mu.Unlock()
	for len(mine) > 0 {
		n := 1
		for n < len(mine) && missing[mine[n]] == missing[mine[n-1]]+1 {
			n++
		}
		blocks, asked := make([]int64, n), make([]*fetch, n)
		for k, i := range mine[:n] {
			blocks[k], asked[k] = missing[i], wait[i]
		}
		mine = mine[n:]
		go c.fetch(context.WithoutCancel(ctx), from, key, dir, size, blocks, asked)
	}
	for i, f := range wait {
		select {
		case <-f.done:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		if f.err != nil {
			return nil, f.err
		}
		put(missing[i], f.data)
	}
	return out, nil
}

// fetch reads blocks which follow each other, gives them to who waits, then writes them.
func (c *Cache) fetch(ctx context.Context, from Store, key, dir string, size int64, blocks []int64, asked []*fetch) {
	ctx, cancel := context.WithTimeout(ctx, fetchTime)
	defer cancel()
	start := blocks[0] * cacheBlock
	data, err := from.Range(ctx, key, start, min(int64(len(blocks))*cacheBlock, size-start))
	for i, f := range asked {
		if f.err = err; err == nil {
			f.data = data[i*cacheBlock : min((i+1)*cacheBlock, len(data))]
		}
		close(f.done)
	}
	for i, n := range blocks {
		name := dir + strconv.FormatInt(n, 10)
		if err == nil {
			if e := c.write(name, asked[i].data); e != nil {
				c.tell(e)
			}
		}
		c.mu.Lock()
		delete(c.coming, name)
		c.mu.Unlock()
	}
}

// read is a block of the disk, nil when it isn't there or isn't what was written.
func (c *Cache) read(name string, size int64) []byte {
	c.mu.Lock()
	e := c.blocks[name]
	if e != nil {
		c.order.MoveToFront(e)
	}
	c.mu.Unlock()
	if e == nil {
		return nil
	}
	data, err := os.ReadFile(c.path(name))
	if n := len(data) - crc32.Size; err == nil && int64(n) == size && binary.LittleEndian.Uint32(data[n:]) == crc32.Checksum(data[:n], castagnoli) {
		return data[:n]
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.blocks[name] == e { // nobody has written it again meanwhile
		c.drop(e)
	}
	return nil
}

// write puts a block on the disk. Without fsync: the checksum tells what a power cut has damaged.
func (c *Cache) write(name string, data []byte) error {
	to := c.path(name)
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(to), ".new-*") // only its owner can read it
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		_, err = f.Write(binary.LittleEndian.AppendUint32(nil, crc32.Checksum(data, castagnoli)))
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err == nil {
		c.mu.Lock()
		defer c.mu.Unlock()
		if err = os.Rename(f.Name(), to); err == nil {
			c.add(name, int64(len(data)+crc32.Size))
			return nil
		}
	}
	_ = os.Remove(f.Name())
	return fmt.Errorf("a block of the cache: %w", err)
}
