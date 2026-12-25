// Package gitntest has a repository in memory, for the tests.
package gitntest

import (
	"context"
	"maps"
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
	return &Memory{Objects: map[string]gitn.Object{}, Names: map[string]string{"HEAD": "ref: refs/heads/main"}, graph: gitn.NewGraph()}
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
func (m *Memory) Refs(context.Context) (map[string]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return maps.Clone(m.Names), nil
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
