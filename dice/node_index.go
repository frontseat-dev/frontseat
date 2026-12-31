package dice

import (
	"hash/maphash"
	"iter"
	"maps"
)

// Buck2's slots share unchanged values across versions. Here a fork
// shares buckets, copying a bucket only on its first edit. No parent
// pointer keeps an overwritten value alive after its last reader closes.
type nodeIndex[K comparable, V any] struct {
	seed    maphash.Seed
	count   int
	buckets [64]*nodeBucket[K, V]
}

type nodeBucket[K comparable, V any] struct {
	owner *ownership
	items map[K]*node[K, V]
}

func newNodeIndex[K comparable, V any]() *nodeIndex[K, V] {
	return &nodeIndex[K, V]{seed: maphash.MakeSeed()}
}

func (index *nodeIndex[K, V]) slot(k K) **nodeBucket[K, V] {
	// A one-element array preserves K's equality without boxing. Hashing
	// a generic interface key directly can panic in Go's EscapeNonString
	// intrinsic. Converting every key to any allocates for scalar keys.
	return &index.buckets[maphash.Comparable(index.seed, [1]K{k})%uint64(len(index.buckets))]
}

func (g *Graph[K, V]) node(k K) *node[K, V] {
	if bucket := *g.nodes.slot(k); bucket != nil {
		return bucket.items[k]
	}
	return nil
}

func (g *Graph[K, V]) nodeCount() int { return g.nodes.count }

func (g *Graph[K, V]) allNodes() iter.Seq2[K, *node[K, V]] {
	return func(yield func(K, *node[K, V]) bool) {
		for _, bucket := range g.nodes.buckets {
			if bucket == nil {
				continue
			}
			for k, n := range bucket.items {
				if !yield(k, n) {
					return
				}
			}
		}
	}
}

// The caller owns the index. A nil replacement retires an existing node.
func (g *Graph[K, V]) putNode(k K, n *node[K, V]) {
	slot := g.nodes.slot(k)
	bucket := *slot
	if bucket == nil {
		bucket = &nodeBucket[K, V]{owner: g.owner, items: make(map[K]*node[K, V])}
		*slot = bucket
	} else if bucket.owner != g.owner {
		bucket = &nodeBucket[K, V]{owner: g.owner, items: maps.Clone(bucket.items)}
		*slot = bucket
	}
	if n == nil {
		delete(bucket.items, k)
		g.nodes.count--
		return
	}
	if bucket.items[k] == nil {
		g.nodes.count++
	}
	bucket.items[k] = n
}
