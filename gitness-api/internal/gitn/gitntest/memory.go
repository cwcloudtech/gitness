// Package gitntest has a repository in memory, for the tests.
package gitntest

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"

	"gitness-api/internal/gitn"
)

// Memory is a repository in memory.
type Memory struct {
	mu      sync.Mutex
	Objects map[string]gitn.Object
	Names   map[string]string
	graph   *gitn.Graph
	// Reads is how many times it was asked for something.
	Reads int
}

// New is an empty repository.
func New() *Memory {
	return &Memory{Objects: map[string]gitn.Object{gitn.EmptyTree: gitn.New(gitn.Tree, nil)}, Names: map[string]string{"HEAD": "ref: refs/heads/main"}, graph: gitn.NewGraph()}
}

// Read implements gitn.Database.
func (m *Memory) Read(_ context.Context, shas []string) (map[string]gitn.Object, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Reads++
	out := map[string]gitn.Object{}
	for _, s := range shas {
		if o, ok := m.Objects[s]; ok {
			out[s] = o
		}
	}
	return out, nil
}

// Sizes implements gitn.Database.
func (m *Memory) Sizes(ctx context.Context, shas []string) (map[string]gitn.Size, error) {
	l, err := m.Read(ctx, shas)
	out := map[string]gitn.Size{}
	for s, o := range l {
		out[s] = gitn.Size{Kind: o.Kind, Size: int64(len(o.Data))}
	}
	return out, err
}

// Write implements gitn.Database.
func (m *Memory) Write(_ context.Context, list []gitn.Object) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, o := range list {
		m.Objects[o.SHA] = o
	}
	return nil
}

// Below implements gitn.Database.
func (m *Memory) Below(_ context.Context, shas []string, known func(string) bool) ([]gitn.Object, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.Reads++
	var out []gitn.Object
	seen := map[string]bool{}
	for stack := shas; len(stack) > 0; {
		s := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		o, ok := m.Objects[s]
		if seen[s] || known(s) || !ok || o.Kind != gitn.Commit {
			continue
		}
		seen[s] = true
		out = append(out, o)
		c, err := gitn.ParseCommit(o)
		if err != nil {
			return nil, err
		}
		stack = append(stack, c.Parents...)
	}
	return out, nil
}

// Prefix implements gitn.Database.
func (m *Memory) Prefix(_ context.Context, digits string) (out []string, _ error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for s := range m.Objects {
		if strings.HasPrefix(s, digits) {
			out = append(out, s)
		}
	}
	return out, nil
}

// Refs implements gitn.Database.
func (m *Memory) Refs(_ context.Context, prefix string) (map[string]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	l := maps.Clone(m.Names)
	maps.DeleteFunc(l, func(name, _ string) bool { return !strings.HasPrefix(name, prefix) })
	return l, nil
}

// Find implements gitn.Database.
func (m *Memory) Find(_ context.Context, names ...string) (map[string]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]string{}
	for _, n := range names {
		if sha, ok := m.Names[n]; ok {
			out[n] = sha
		}
	}
	return out, nil
}

// All implements gitn.Database.
func (m *Memory) All(_ context.Context, each func(sha string, s gitn.Size) error) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for sha, o := range m.Objects {
		if err := each(sha, gitn.Size{Kind: o.Kind, Size: int64(len(o.Data))}); err != nil {
			return err
		}
	}
	return nil
}

// Stream implements gitn.Database.
func (m *Memory) Stream(ctx context.Context, shas []string, each func(gitn.Raw) error) error {
	l, err := m.Read(ctx, shas)
	for s, o := range l {
		err = errors.Join(err, each(gitn.Raw{SHA: s, Kind: o.Kind, Size: int64(len(o.Data)), Zip: gitn.Zip(o.Data)}))
	}
	return err
}

// Ingest implements gitn.Database.
func (m *Memory) Ingest(ctx context.Context, file string) (int, error) {
	raw, err := os.ReadFile(file) // #nosec G304 -- a test
	if err != nil {
		return 0, err
	}
	got := map[string]gitn.Object{}
	list, err := gitn.ReadPack(ctx, bytes.NewReader(raw), int64(len(raw)), func(sha string) (gitn.Object, error) {
		l, err := m.Read(ctx, []string{sha})
		if o, ok := l[sha]; ok {
			return o, err
		}
		return gitn.Object{}, gitn.ErrNotFound
	})
	if err != nil {
		return 0, err
	}
	places := map[string]gitn.Packed{}
	for _, p := range list {
		places[p.SHA] = p
	}
	var open func(sha string) (gitn.Object, error)
	open = func(sha string) (gitn.Object, error) {
		if o, ok := got[sha]; ok {
			return o, nil
		}
		p, ok := places[sha]
		if !ok {
			return m.Objects[sha], nil
		}
		data, err := gitn.Unzip(raw[p.At:p.At+p.Length], p.Size)
		if err == nil && p.Base != "" {
			var base gitn.Object
			if base, err = open(p.Base); err == nil {
				data, err = gitn.Patch(base.Data, data)
			}
		}
		got[sha] = gitn.Object{SHA: sha, Kind: p.Kind, Data: data}
		return got[sha], err
	}
	for sha := range places {
		if _, err := open(sha); err != nil {
			return 0, err
		}
	}
	return len(list), m.Write(ctx, slices.Collect(maps.Values(got)))
}

// Move implements gitn.Database.
func (m *Memory) Move(_ context.Context, list []gitn.Update) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, u := range list {
		if u.Check && m.Names[u.Ref] != u.Old {
			return gitn.ErrConflict
		}
	}
	for _, u := range list {
		if u.New == "" {
			delete(m.Names, u.Ref)
		} else {
			m.Names[u.Ref] = u.New
		}
	}
	return nil
}

// Graph implements gitn.Database.
func (m *Memory) Graph() *gitn.Graph { return m.graph }
