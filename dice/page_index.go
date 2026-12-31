package dice

import (
	"context"
	"maps"
)

// A page index starts on the first PageOut. It records only eligibility,
// never validity. The core still decides whether a candidate is current.
// Forks share both sets until a publication changes membership.
type pageIndex[K comparable] struct {
	candidates, paged pageSet[K]
}

// Adding a candidate after a fork need not copy any existing pages.
type pageSet[K comparable] struct {
	owner *ownership
	keys  map[K]struct{}
}

func (g *Graph[K, V]) enablePaging(ctx context.Context) error {
	if g.pages != nil {
		return ctx.Err()
	}
	index := new(pageIndex[K])
	for k, n := range g.allNodes() {
		if err := ctx.Err(); err != nil {
			return err
		}
		indexNode(index, g.owner, k, n)
	}
	g.pages = index
	return nil
}

func (g *Graph[K, V]) indexPage(k K, n *node[K, V]) {
	if g.pages != nil {
		indexNode(g.pages, g.owner, k, n)
	}
}

func indexNode[K comparable, V any](p *pageIndex[K], owner *ownership, k K, n *node[K, V]) {
	p.paged.set(owner, k, n != nil && n.paged)
	var eligible bool
	if n != nil && !n.transient && !n.keepResident {
		_, injectedKey := keyOf(k).(injected)
		_, codec := any(k).(pageable).pageType()
		eligible = codec && !injectedKey
	}
	p.candidates.set(owner, k, eligible)
}

func (s *pageSet[K]) set(owner *ownership, k K, present bool) {
	if _, ok := s.keys[k]; ok == present {
		return
	}
	if s.keys == nil {
		s.keys = make(map[K]struct{})
	} else if s.owner != owner {
		s.keys = maps.Clone(s.keys)
	}
	s.owner = owner
	if present {
		s.keys[k] = struct{}{}
	} else {
		delete(s.keys, k)
	}
}
