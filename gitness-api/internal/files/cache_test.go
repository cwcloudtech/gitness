package files

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// slow is a bucket which counts what it's asked for.
type slow struct {
	Store
	files map[string][]byte
	asked atomic.Int64
	wait  time.Duration
	err   error
}

func (s *slow) Range(ctx context.Context, key string, at, length int64) ([]byte, error) {
	s.asked.Add(1)
	time.Sleep(s.wait)
	if s.err != nil {
		return nil, s.err
	}
	f, ok := s.files[key]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return bytes.Clone(f[at : at+length]), ctx.Err()
}

func content(size int) []byte {
	r := rand.New(rand.NewPCG(1, uint64(size)))
	b := make([]byte, size)
	for i := range b {
		b[i] = byte(r.Uint32())
	}
	return b
}

func onDisk(t *testing.T, root string) (n int, size int64) {
	t.Helper()
	if err := filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			info, e := d.Info()
			if e != nil {
				return e
			}
			n, size = n+1, size+info.Size()
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return n, size
}

// settled waits for the blocks to be written: who asked for them doesn't.
func (c *Cache) settled() {
	for {
		c.mu.Lock()
		n := len(c.coming)
		c.mu.Unlock()
		if n == 0 {
			return
		}
		time.Sleep(time.Millisecond)
	}
}

func TestCache(t *testing.T) {
	const size = 5*cacheBlock + 1234
	want := content(size)
	s := &slow{files: map[string][]byte{"a.pack": want}}
	c := NewCache(t.TempDir(), 100*cacheBlock)
	check := func(at, length int64) {
		t.Helper()
		got, err := c.Range(t.Context(), s, "a.pack", size, at, length)
		if err != nil || !bytes.Equal(got, want[at:at+length]) {
			t.Fatalf("%d+%d: %d bytes, %v", at, length, len(got), err)
		}
		c.settled()
	}
	check(0, size)
	if n := s.asked.Load(); n != 1 {
		t.Errorf("%d requests for blocks which follow each other", n)
	}
	r := rand.New(rand.NewPCG(1, 2))
	for range 200 {
		at := r.Int64N(size)
		check(at, 1+r.Int64N(size-at))
	}
	check(size-1, 1)
	if n := s.asked.Load(); n != 1 {
		t.Errorf("%d requests for what is on the disk", n)
	}

	// The next process finds it, but what was damaged is read again.
	c = NewCache(c.root, c.limit)
	check(0, size)
	if n := s.asked.Load(); n != 1 {
		t.Errorf("%d requests after a restart", n)
	}
	var names []string
	for name := range c.blocks {
		names = append(names, name)
	}
	for i, damage := range []func(b []byte) []byte{func(b []byte) []byte { b[7]++; return b }, func(b []byte) []byte { return b[:len(b)/2] }, func([]byte) []byte { return nil }} {
		b, err := os.ReadFile(c.path(names[i]))
		if err == nil {
			err = os.WriteFile(c.path(names[i]), damage(b), 0o600)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(c.path(names[3])); err != nil {
		t.Fatal(err)
	}
	check(0, size)
	before := s.asked.Load()
	check(0, size)
	if n := s.asked.Load(); before == 1 || n != before {
		t.Errorf("%d then %d requests after a damage", before, n)
	}
}

func TestCacheLimit(t *testing.T) {
	want := content(cacheBlock)
	s := &slow{files: map[string][]byte{}}
	c := NewCache(t.TempDir(), 3*cacheBlock+100)
	read := func(key string) {
		t.Helper()
		s.files[key] = want
		if got, err := c.Range(t.Context(), s, key, cacheBlock, 0, cacheBlock); err != nil || !bytes.Equal(got, want) {
			t.Fatal(key, err)
		}
		c.settled()
	}
	for _, key := range []string{"a", "b", "c", "a", "d"} {
		read(key)
	}
	if n, size := onDisk(t, c.root); n != 3 || size > c.limit || size != c.size {
		t.Errorf("%d blocks, %d bytes and not %d", n, size, c.size)
	}
	before := s.asked.Load()
	read("a")
	if s.asked.Load() != before {
		t.Error("what was just read has left")
	}
	if read("b"); s.asked.Load() != before+1 {
		t.Error("what was read the longest ago is still there")
	}

	none := NewCache(t.TempDir(), 0)
	if _, err := none.Range(t.Context(), s, "a", cacheBlock, 3, 5); err != nil {
		t.Error(err)
	}
	if n, _ := onDisk(t, none.root); n != 0 {
		t.Error("a cache without room has kept something")
	}
}

// In a synctest, the bucket answers when everyone waits, however slow the machine is.
func TestCacheTogether(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const size = 8 * cacheBlock
		want := content(size)
		s := &slow{files: map[string][]byte{"a": want}, wait: 30 * time.Millisecond}
		c := NewCache(t.TempDir(), 5*cacheBlock) // smaller than the file
		left, leave := context.WithCancel(t.Context())
		var g sync.WaitGroup
		g.Go(func() { _, _ = c.Range(left, s, "a", size, 0, size) })
		time.Sleep(5 * time.Millisecond)
		leave() // the others still get what it asked for
		for i := range 20 {
			g.Go(func() {
				at := int64(i) * 1000
				if got, err := c.Range(t.Context(), s, "a", size, at, size-at); err != nil || !bytes.Equal(got, want[at:]) {
					t.Error(i, err)
				}
			})
		}
		g.Wait()
		if n := s.asked.Load(); n != 1 {
			t.Errorf("%d requests for the same blocks at once", n)
		}
		c.settled()
		if _, size := onDisk(t, c.root); size > c.limit {
			t.Errorf("%d bytes are kept", size)
		}
	})
}

// Without the disk or without the bucket: nothing wrong is ever given.
func TestCacheFailures(t *testing.T) {
	want := content(1000)
	s := &slow{files: map[string][]byte{"a": want}, err: errors.New("down")}
	c := NewCache(t.TempDir(), 5*cacheBlock)
	if _, err := c.Range(t.Context(), s, "a", 1000, 0, 1000); !errors.Is(err, s.err) {
		t.Errorf("without the bucket: %v", err)
	}
	c.settled()
	s.err = nil
	if got, err := c.Range(t.Context(), s, "a", 1000, 10, 20); err != nil || !bytes.Equal(got, want[10:30]) {
		t.Errorf("an error was kept: %v", err)
	}
	if _, err := c.Range(t.Context(), s, "gone", 1000, 0, 1000); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a file which isn't there: %v", err)
	}
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	c = NewCache(filepath.Join(file, "cache"), 5*cacheBlock)
	for range 2 {
		if got, err := c.Range(t.Context(), s, "a", 1000, 0, 1000); err != nil || !bytes.Equal(got, want) {
			t.Errorf("without a directory: %v", err)
		}
		c.settled()
	}
}

// The directory may have other files: they aren't counted, and never deleted.
func TestCacheOthers(t *testing.T) {
	dir := t.TempDir()
	block := "ab/" + strings.Repeat("0", 62) + "/"
	others := []string{"notes.txt", "ab/notes.txt", "ab/cd/7", ".new-1", block + "readme", block + "1/2"}
	mine := []string{block + "0", block + ".new-12"}
	for i, name := range append(slices.Clone(others), mine...) {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, make([]byte, 3<<20), 0o600); err != nil {
			t.Fatal(err)
		}
		if at := time.Now().Add(-time.Duration(i+2) * time.Hour); os.Chtimes(path, at, at) != nil {
			t.Fatal("no time")
		}
	}
	NewCache(dir, 2<<20).open() // too small for any of them
	for _, name := range others {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Errorf("%s isn't a file of the cache: %v", name, err)
		}
	}
	for _, name := range mine {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Errorf("%s should have left: %v", name, err)
		}
	}
}
