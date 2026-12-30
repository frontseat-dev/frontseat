package dice

import (
	"container/list"
	"sync"
	"weak"
)

// Only results published after the fork need an index. Everything already
// visible at the fork is checked by the ordinary graph. A branch shares
// this index only with successors across compatible supplied edits.
type history[K comparable, V any] struct {
	mu    sync.RWMutex
	byKey map[K]*list.List
}

// One publication source per fork. The successor uses its position as
// an upper bound, so a late reader never consults a newer graph.
type publication[K comparable, V any] struct {
	index                  *history[K, V]
	position, forkRevision uint64
	graph                  weak.Pointer[Graph[K, V]]
	keys                   []publishedKey[K]
}

func (g *Graph[K, V]) track(parent *publication[K, V]) *publication[K, V] {
	p := &publication[K, V]{graph: weak.Make(g)}
	if parent == nil {
		p.index = new(history[K, V])
	} else {
		p.index = parent.index
		p.position = parent.position + 1
	}
	return p
}

// Keep a removal handle for each publication so closing a version never
// scans the other versions of a popular key.
type publishedKey[K comparable] struct {
	key   K
	entry *list.Element
}

// Called under the source's publication lock. A detached graph cannot
// be invalidated again, so each key can be published at most once.
func (p *publication[K, V]) record(k K) {
	h := p.index
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.byKey == nil {
		h.byKey = make(map[K]*list.List)
	}
	sources := h.byKey[k]
	if sources == nil {
		sources = list.New()
		h.byKey[k] = sources
	}
	// Keep newest first, even when an earlier computation finishes later.
	var entry *list.Element
	if last := sources.Back(); last == nil || last.Value.(*publication[K, V]).position > p.position {
		entry = sources.PushBack(p)
	} else {
		entry = sources.InsertBefore(p, p.nearest(sources))
	}
	p.keys = append(p.keys, publishedKey[K]{k, entry})
}

func (p *publication[K, V]) nearest(sources *list.List) *list.Element {
	for e := sources.Front(); e != nil; e = e.Next() {
		if e.Value.(*publication[K, V]).position <= p.position {
			return e
		}
	}
	return nil
}

// Never hold the index lock while acquiring a graph lock.
func (p *publication[K, V]) find(k K) (*publication[K, V], *Graph[K, V]) {
	if p == nil {
		return nil, nil
	}
	h := p.index
	h.mu.RLock()
	defer h.mu.RUnlock()
	if sources := h.byKey[k]; sources != nil {
		for entry := p.nearest(sources); entry != nil; entry = entry.Next() {
			source := entry.Value.(*publication[K, V])
			if g := source.graph.Value(); g != nil {
				return source, g
			}
		}
	}
	return nil, nil
}

// The last view has drained all workers of this graph.
func (p *publication[K, V]) forget() {
	h := p.index
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, k := range p.keys {
		sources := h.byKey[k.key]
		sources.Remove(k.entry)
		if sources.Len() == 0 {
			delete(h.byKey, k.key)
		}
	}
	p.keys = nil
}
