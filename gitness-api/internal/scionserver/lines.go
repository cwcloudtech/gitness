package scionserver

import (
	"context"
	"sync"
)

// lines make the calls of this instance which move a same branch wait here, one behind the other,
// rather than with a connection of the database each.
type lines struct {
	lock sync.Mutex
	open map[string]*line
}

type line struct {
	turn chan struct{}
	n    int
}

// enter waits for its turn. To call when it's over: leave.
func (l *lines) enter(ctx context.Context, name string) (leave func(), err error) {
	l.lock.Lock()
	if l.open == nil {
		l.open = map[string]*line{}
	}
	x := l.open[name]
	if x == nil {
		x = &line{turn: make(chan struct{}, 1)}
		l.open[name] = x
	}
	x.n++
	l.lock.Unlock()
	out := func() {
		l.lock.Lock()
		if x.n--; x.n == 0 {
			delete(l.open, name)
		}
		l.lock.Unlock()
	}
	select {
	case x.turn <- struct{}{}:
		return func() { <-x.turn; out() }, nil
	case <-ctx.Done():
		out()
		return nil, ctx.Err()
	}
}
