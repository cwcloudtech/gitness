package workcopy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"

	"gitness-cli/scion"
	pb "gitness-cli/scion/scionpb"
)

// store is a server which counts what it gives.
type store struct {
	pb.ObjectServiceClient
	objects map[scion.ID][]byte
	given   atomic.Int64
	// fails stops each answer after this many objects.
	fails int
}

type answer struct {
	grpc.ServerStreamingClient[pb.ObjectChunk]
	s    *store
	ids  [][]byte
	sent int
}

func (s *store) GetObjects(_ context.Context, in *pb.GetObjectsRequest, _ ...grpc.CallOption) (grpc.ServerStreamingClient[pb.ObjectChunk], error) {
	return &answer{s: s, ids: in.Ids}, nil
}

func (a *answer) Recv() (*pb.ObjectChunk, error) {
	if a.s.fails > 0 && a.sent == a.s.fails {
		return nil, errors.New("cut")
	}
	if a.sent == len(a.ids) {
		return nil, io.EOF
	}
	id, _ := scion.ParseID(a.ids[a.sent])
	a.sent++
	a.s.given.Add(1)
	time.Sleep(10 * time.Microsecond)
	return &pb.ObjectChunk{Id: id[:], Status: pb.ItemStatus_OK, Data: a.s.objects[id], Final: true}, nil
}

func newStore(n int) (*store, []scion.ID) {
	s := &store{objects: map[scion.ID][]byte{}}
	var ids []scion.ID
	for i := range n {
		data := bytes.Repeat([]byte(fmt.Sprintf("line %d\n", i)), i%200) // the first one is empty
		id := scion.HashID(scion.Blob, data)
		if _, ok := s.objects[id]; !ok {
			ids = append(ids, id)
		}
		s.objects[id] = data
	}
	return s, ids
}

func get(t *testing.T, s *store, dir string, max int64, ids []scion.ID) error {
	t.Helper()
	conn, err := grpc.NewClient("localhost:1", grpc.WithTransportCredentials(plain()))
	if err != nil {
		t.Fatal(err)
	}
	r := &Remote{conn: conn, objects: s, Cache: OpenCache(dir, max)}
	defer r.Close()
	got := map[scion.ID]bool{}
	err = r.Objects(t.Context(), ids, func(id scion.ID, data []byte) error {
		if got[id] || !bytes.Equal(data, s.objects[id]) {
			t.Errorf("%s: wrong content, or given twice", id.Short())
		}
		got[id] = true
		return nil
	})
	if err == nil && len(got) != len(ids) {
		t.Errorf("%d objects of %d", len(got), len(ids))
	}
	return err
}

// Clients which want the same files at the same time ask for them once, the next ones never.
func TestCacheTogether(t *testing.T) {
	s, ids := newStore(3000)
	dir := t.TempDir()
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if err := get(t, s, dir, 1<<30, ids); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if err := get(t, s, dir, 1<<30, ids[:10]); err != nil {
		t.Error(err)
	}
	if n := s.given.Load(); n != int64(len(ids)) {
		t.Errorf("the server gave %d objects, want %d", n, len(ids))
	}
}

// What came before a cut isn't asked again.
func TestCacheCut(t *testing.T) {
	s, ids := newStore(100)
	dir := t.TempDir()
	s.fails = 60
	if get(t, s, dir, 1<<30, ids) == nil {
		t.Error("the cut isn't told")
	}
	s.fails = 0
	if err := get(t, s, dir, 1<<30, ids); err != nil {
		t.Error(err)
	}
	if n := s.given.Load(); n != int64(len(ids)) {
		t.Errorf("the server gave %d objects, want %d", n, len(ids))
	}
}

// A damaged cache costs a new download, never a wrong file.
func TestCacheDamaged(t *testing.T) {
	for name, damage := range map[string]func(b []byte) []byte{
		"content": func(b []byte) []byte { b[0] ^= 1; return b },
		"index":   func(b []byte) []byte { b[len(b)-30] ^= 0xff; return b },
		"cut":     func(b []byte) []byte { return b[:len(b)/2] },
		"count":   func(b []byte) []byte { b[len(b)-9] = 0xff; return b },
		"empty":   func([]byte) []byte { return nil },
		"zeros":   func(b []byte) []byte { return make([]byte, len(b)) },
	} {
		t.Run(name, func(t *testing.T) {
			s, ids := newStore(300)
			dir := t.TempDir()
			for range 2 {
				if err := get(t, s, dir, 1<<30, ids); err != nil {
					t.Fatal(err)
				}
				l, _ := filepath.Glob(filepath.Join(dir, "*"+segmentEnd))
				for _, f := range l {
					b, _ := os.ReadFile(f)
					if err := os.WriteFile(f, damage(b), 0o600); err != nil {
						t.Fatal(err)
					}
				}
			}
			if err := get(t, s, dir, 1<<30, ids); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestCacheSize(t *testing.T) {
	dir := t.TempDir()
	const most = 40 << 10
	size := func() (total int64) {
		l, _ := os.ReadDir(dir)
		for _, e := range l {
			if i, err := e.Info(); err == nil {
				total += i.Size()
			}
		}
		return total
	}
	s, ids := newStore(2000)
	for i := range 10 {
		if err := get(t, s, dir, most, ids[i*20:i*20+100]); err != nil {
			t.Fatal(err)
		}
		if n := size(); n > most+100*int64(entrySize)+100 {
			t.Fatalf("the cache has %d bytes, more than %d", n, most)
		}
	}
	before := s.given.Load()
	if err := get(t, s, dir, most, ids[180:280]); err != nil || s.given.Load() != before {
		t.Errorf("the last files left first: %v", err)
	}
	if OpenCache(dir, 0) != nil {
		t.Error("0 keeps something")
	}
}

func plain() credentials.TransportCredentials { return insecure.NewCredentials() }
