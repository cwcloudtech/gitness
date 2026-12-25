package scionserver

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/klauspost/compress/zstd"
	"google.golang.org/grpc"

	"gitness-api/internal/scion"
	pb "gitness-api/internal/scion/scionpb"
)

func framesOf(t *testing.T, texts ...string) ([]scion.ID, map[scion.ID]frame) {
	t.Helper()
	var ids []scion.ID
	out := map[scion.ID]frame{}
	for _, s := range texts {
		f, err := newFrame([]byte(s))
		if err != nil {
			t.Fatal(err)
		}
		id := scion.HashID(scion.Blob, []byte(s))
		ids, out[id] = append(ids, id), f
	}
	return ids, out
}

// opened is the content of a frame, as a client gets it.
func (f frame) opened(t *testing.T) string {
	t.Helper()
	if !f.zstd {
		return string(f.data)
	}
	z, err := zstd.NewReader(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer z.Close()
	b, err := z.DecodeAll(f.data, nil)
	if err != nil {
		t.Error(err)
	}
	return string(b)
}

func segmentsOf(t *testing.T, dir string) []string {
	t.Helper()
	l, err := filepath.Glob(filepath.Join(dir, "frames-*.zst"))
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestFrames(t *testing.T) {
	dir := t.TempDir()
	left, other := filepath.Join(dir, "frames-12.zst"), filepath.Join(dir, "notes.zst")
	for _, name := range []string{left, other} {
		if err := os.WriteFile(name, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	c := NewFrames(dir, 4<<20)
	texts := []string{"", "a", strings.Repeat("a line of code\n", 20_000), noise(100_000), noise(300_000)}
	ids, l := framesOf(t, texts...)
	if got := c.Get(ids); len(got) != 0 {
		t.Fatalf("%d files in an empty cache", len(got))
	}
	c.Put(l)
	c.Put(l) // known already
	got := c.Get(append(ids, ids[2], scion.HashID(scion.Blob, []byte("unknown"))))
	for i, id := range ids {
		if f, ok := got[id]; !ok || f.opened(t) != texts[i] || f.size != uint64(len(texts[i])) {
			t.Errorf("the file %d isn't the same: %d bytes", i, f.size)
		}
	}
	if len(got) != len(ids) || !got[ids[2]].zstd || got[ids[3]].zstd {
		t.Errorf("%d files, or not the right ones are compressed", len(got))
	}
	if _, err := os.Stat(left); !os.IsNotExist(err) {
		t.Error("the segment of the process before is still there")
	}
	if _, err := os.Stat(other); err != nil {
		t.Error("a file which isn't the one of the cache was deleted")
	}

	// A damaged file isn't given, the other ones are.
	p := c.index[ids[3]]
	if _, err := p.in.f.WriteAt([]byte("damaged"), p.at+1000); err != nil {
		t.Fatal(err)
	}
	if got = c.Get(ids); len(got) != len(ids)-1 || got[ids[3]].data != nil {
		t.Errorf("%d files, with a damaged one", len(got))
	}
	c.Put(l)
	if got = c.Get(ids); len(got) != len(ids) || got[ids[3]].opened(t) != texts[3] {
		t.Error("the damaged file wasn't written again")
	}
}

// The oldest files leave, the size stays under the limit, and nobody gets a wrong content meanwhile.
func TestFramesLimit(t *testing.T) {
	dir := t.TempDir()
	c := NewFrames(dir, 2<<20)
	var g sync.WaitGroup
	for w := range 6 {
		g.Go(func() {
			for i := range 40 {
				text := noise(60_000 + (w*17+i)%90)
				ids, l := framesOf(t, text)
				c.Put(l)
				if f, ok := c.Get(ids)[ids[0]]; ok && f.opened(t) != text {
					t.Error("another content")
				}
			}
		})
	}
	g.Wait()
	var size int64
	for _, name := range segmentsOf(t, dir) {
		info, err := os.Stat(name)
		if err != nil {
			t.Fatal(err)
		}
		size += info.Size()
	}
	if size > 2<<20 || size < 1<<20 || size != c.size {
		t.Errorf("%d bytes on the disk, %d counted", size, c.size)
	}
	for id, p := range c.index {
		if len(c.Get([]scion.ID{id})) != 1 {
			t.Fatalf("%s is lost, at %d", id, p.at)
		}
	}
	ids, l := framesOf(t, noise(900_000)) // more than a segment
	c.Put(l)
	if len(c.Get(ids)) != 0 {
		t.Error("a file which is too big is there")
	}
}

// Many calls ask for the same files: each one is compressed once, and what is too much is left.
func TestFramesLater(t *testing.T) {
	c := NewFrames(t.TempDir(), 256<<20)
	texts := map[scion.ID][]byte{}
	for i := range 50 {
		b := []byte(strings.Repeat(noise(1000+i), 100))
		texts[scion.HashID(scion.Blob, b)] = b
	}
	huge := make([]byte, frameWait+1)
	var g sync.WaitGroup
	for range 8 {
		g.Go(func() {
			l := maps.Clone(texts)
			l[scion.HashID(scion.Blob, []byte("huge"))] = huge
			c.Later(l)
		})
	}
	g.Wait()
	c.work.Wait()
	got := c.Get(slices.Collect(maps.Keys(texts)))
	for id, b := range texts {
		if got[id].opened(t) != string(b) {
			t.Fatal("a file isn't there, or isn't the same")
		}
	}
	if len(c.index) != len(texts) || c.waiting != 0 || len(c.coming) != 0 {
		t.Errorf("%d files, %d bytes and %d files still wait", len(c.index), c.waiting, len(c.coming))
	}
	var size int64
	for _, p := range c.index {
		size += p.n
	}
	if size != c.size {
		t.Errorf("%d bytes for %d: some files were written twice", c.size, size)
	}
}

// Without a disk everything still works.
func TestFramesFailures(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	ids, l := framesOf(t, "a", "b")
	for _, c := range []*Frames{NewFrames(file, 1<<20), NewFrames(filepath.Join(file, "x"), 1<<20), NewFrames(t.TempDir(), 0)} {
		c.Put(l)
		if len(c.Get(ids)) != 0 {
			t.Error("something was kept")
		}
	}
	c := NewFrames(filepath.Join(t.TempDir(), "gone"), 1<<20)
	c.Put(l)
	if err := os.RemoveAll(c.root); err != nil {
		t.Fatal(err)
	}
	if len(c.Get(ids)) != 2 {
		t.Error("the open file should still be read")
	}
}

type answers struct {
	grpc.ServerStream
	ctx context.Context
	l   []*pb.ObjectChunk
}

func (a *answers) Context() context.Context { return a.ctx }

func (a *answers) Send(c *pb.ObjectChunk) error {
	a.l = append(a.l, c)
	return nil
}

// What a client gets is the same, and is checked, without the cache, when it's empty and when it's full. Another
// project doesn't get a file because the cache has it.
func TestGetObjects(t *testing.T) {
	ctx := context.Background()
	s, p := store(t)
	r := s.Open(p, ByUser(nil))
	ref, err := r.Ref(ctx, "main")
	if err != nil {
		t.Fatal(err)
	}
	texts := map[string]string{"empty.txt": "\n", "a.txt": strings.Repeat("hello\n", 5000), "big.bin": noise(3<<20 + 7), "big.txt": strings.Repeat(noise(1 << 20)[:700_000], 4)}
	var files []string
	for _, name := range slices.Sorted(maps.Keys(texts)) {
		files = append(files, name, texts[name])
	}
	set := r.testCommit(t, ref.Target, newChange(), "files", files...)
	var ids [][]byte
	want := map[scion.ID]string{}
	for _, text := range texts {
		id := scion.HashID(scion.Blob, []byte(text))
		ids, want[id] = append(ids, id[:]), text
	}
	unknown := scion.HashID(scion.Blob, []byte("unknown"))
	ids = append(ids, unknown[:], set.ID[:], set.Root[:])

	ask := func(s *Store, session *Session, in *pb.GetObjectsRequest) (map[scion.ID]string, map[scion.ID]pb.Encoding, int) {
		t.Helper()
		out := &answers{ctx: context.WithValue(ctx, sessionKey{}, session)}
		if err := (&rpc{s: s}).GetObjects(in, out); err != nil {
			t.Fatal(err)
		}
		got, how, missing := map[scion.ID]string{}, map[scion.ID]pb.Encoding{}, 0
		data := map[scion.ID][]byte{}
		for _, c := range out.l {
			id, err := scion.ParseID(c.Id)
			if err != nil {
				t.Fatal(err)
			}
			if c.Status != pb.ItemStatus_OK {
				missing++
				continue
			}
			if in.Offset == nil && c.Offset != uint64(len(data[id])) {
				t.Errorf("%s: a part is missing", id.Short())
			}
			if c.AccessClass != pb.AccessClass_RESTRICTED {
				t.Errorf("%s: a cache could give it to who can't read the project", id.Short())
			}
			data[id], how[id] = append(data[id], c.Data...), c.Encoding
			if c.Final {
				got[id] = frame{data: data[id], zstd: c.Encoding == pb.Encoding_ZSTD}.opened(t)
				if in.Length == nil && in.Offset == nil && (uint64(len(got[id])) != c.TotalSize || scion.HashID(id.Kind(), []byte(got[id])) != id) {
					t.Errorf("%s: not the content", id.Short())
				}
			}
		}
		return got, how, missing
	}
	session := &Session{Project: p, By: ByUser(nil)}
	plain := &Store{App: s.App, Blocks: s.Blocks}
	for i, x := range []*Store{plain, s, s, s} {
		got, how, missing := ask(x, session, &pb.GetObjectsRequest{Ids: ids})
		s.Frames.work.Wait()
		if missing != 1 || len(got) != len(ids)-1 {
			t.Fatalf("%d: %d files and %d missing", i, len(got), missing)
		}
		for id, text := range want {
			if got[id] != text {
				t.Errorf("%d: another content", i)
			}
			if zip := how[id] == pb.Encoding_ZSTD; zip != (i > 1 && (text == texts["a.txt"] || text == texts["big.txt"])) {
				t.Errorf("%d: %d bytes are sent as %s", i, len(text), how[id])
			}
		}
	}
	if n, w := len(s.Frames.index), s.Frames.waiting; n != len(want) || w != 0 || len(s.Frames.coming) != 0 {
		t.Errorf("%d files in the cache, and %d bytes still wait", n, w)
	}

	// A part of a file is never compressed.
	from, length := uint64(6), uint64(5)
	got, how, _ := ask(s, session, &pb.GetObjectsRequest{Ids: ids[:len(texts)], Offset: &from, Length: &length})
	id := scion.HashID(scion.Blob, []byte(texts["a.txt"]))
	if got[id] != "hello" || how[id] != pb.Encoding_RAW {
		t.Errorf("a part: %q as %s", got[id], how[id])
	}

	// The same instance, another project.
	other := *p
	other.ID, other.ScionStore = 99, new(int64)
	if got, _, missing := ask(s, &Session{Project: &other, By: ByUser(nil)}, &pb.GetObjectsRequest{Ids: ids[:len(texts)]}); len(got) != 0 || missing != len(texts) {
		t.Errorf("another project gets %d files", len(got))
	}
}
