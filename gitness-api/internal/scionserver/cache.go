package scionserver

import (
	"cmp"
	"container/list"
	"sync"

	"gitness-api/internal/scion"
)

const (
	cacheSize = 64 << 20
	// A bigger file is read again each time.
	cacheBlob = 256 << 10
	// About what an entry takes besides its content.
	cacheEntry = 400
)

// cacheKey has the time when the project became a scion one: after a conversion to git and back,
// nothing which was read before counts.
type cacheKey struct {
	project, since int64
	id             scion.ID
}

type cached struct {
	key   any
	value any
	size  int
}

// cache keeps the objects and the changesets which were read, for all the calls: they never change.
// It only has what is committed in the database. The least recently used go first.
type cache struct {
	lock    sync.Mutex
	size    int
	order   list.List
	entries map[any]*list.Element
	room    int // cacheSize when it is 0
}

func (c *cache) get(k any) any {
	c.lock.Lock()
	defer c.lock.Unlock()
	e := c.entries[k]
	if e == nil {
		return nil
	}
	c.order.MoveToFront(e)
	return e.Value.(*cached).value
}

func (c *cache) put(k any, value any, size int) {
	size += cacheEntry
	c.lock.Lock()
	defer c.lock.Unlock()
	if c.entries == nil {
		c.entries = map[any]*list.Element{}
	}
	if e := c.entries[k]; e != nil {
		old := e.Value.(*cached)
		c.size += size - old.size
		e.Value = &cached{k, value, size}
		c.order.MoveToFront(e)
	} else {
		c.entries[k] = c.order.PushFront(&cached{k, value, size})
		c.size += size
	}
	for c.size > cmp.Or(c.room, cacheSize) {
		last := c.order.Back()
		old := last.Value.(*cached)
		c.order.Remove(last)
		delete(c.entries, old.key)
		c.size -= old.size
	}
}

func (r *Repo) key(id scion.ID) (cacheKey, bool) {
	if r.p.ScionSince == nil {
		return cacheKey{}, false
	}
	return cacheKey{r.p.ID, r.p.ScionSince.UnixMicro(), id}, true
}

func (r *Repo) recall(id scion.ID) any {
	if k, ok := r.key(id); ok {
		return r.s.cache.get(k)
	}
	return nil
}

// share gives what this call read or wrote to the next ones. During a transaction, it waits for its end.
func (r *Repo) share(ids ...scion.ID) {
	if r.dry {
		return
	}
	if r.tx {
		r.fresh = append(r.fresh, ids...)
		return
	}
	for _, id := range ids {
		k, ok := r.key(id)
		if !ok {
			return
		}
		if s := r.sets[id]; s != nil {
			r.s.cache.put(k, s, 2*len(s.Encoded))
		} else if o, ok := r.objects[id]; ok && (o.sha != "" || id.Kind() == scion.MetaKind) {
			r.s.cache.put(k, o, 3*len(o.data))
		}
	}
}

// known is a changeset which was already read, else nil.
func (r *Repo) known(id scion.ID) *Set {
	if s := r.sets[id]; s != nil {
		return s
	}
	s, _ := r.recall(id).(*Set)
	if s != nil {
		r.sets[id] = s
	}
	return s
}
