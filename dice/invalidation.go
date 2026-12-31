package dice

import "maps"

// InvalidationSourcePriority applies when a key is supplied or explicitly
// invalidated. Keys may implement InvalidationSourcePriority() to override
// the normal default. High sources compete for both paths.
type InvalidationSourcePriority uint8

const (
	InvalidationNormal InvalidationSourcePriority = iota
	InvalidationHigh
	InvalidationIgnored
)

// InvalidationState distinguishes a known clean path from unavailable tracking.
type InvalidationState uint8

const (
	InvalidationUnknown InvalidationState = iota
	InvalidationClean
	Invalidated
)

// InvalidationPathEntry identifies a concrete key and the commit version
// of the source change that reached it.
type InvalidationPathEntry struct {
	Key     any
	Version uint64
}

// InvalidationPath lists entries from the source to the immediate dependency.
type InvalidationPath struct {
	State   InvalidationState
	Entries []InvalidationPathEntry
}

// InvalidationPaths reports the newest source of either priority in Normal
// and the newest high-priority source in High.
type InvalidationPaths struct {
	Normal, High InvalidationPath
}

// NewTrackedEngine enables invalidation diagnostics. The initial version is
// one. Each effective input commit advances it once, including changes to
// keys that have never been computed. Reads do not advance the version.
func NewTrackedEngine[I any]() *Engine[I] {
	e := NewEngine[I]()
	e.graph.invalidations = &invalidations[dependency[I]]{version: 1}
	return e
}

// Under the engine lock, only a graph with no readers mutates this map.
// A fork shares the immutable table until it receives an edit or a prune.
type invalidations[K comparable] struct {
	version uint64
	sources map[K]uint64
	shared  bool
}

func (s *invalidations[K]) fork() *invalidations[K] {
	if s == nil {
		return nil
	}
	s.shared = true
	next := *s
	return &next
}

func (s *invalidations[K]) own() {
	if s.shared {
		s.sources = maps.Clone(s.sources)
		s.shared = false
	}
}

func (g *Graph[K, V]) pruneInvalidations() {
	if s := g.invalidations; s != nil {
		s.own()
		maps.DeleteFunc(s.sources, func(k K, _ uint64) bool { return g.node(k) == nil })
	}
}

func (s *invalidations[K]) commit(keys []K) {
	if s == nil || len(keys) == 0 {
		return
	}
	s.own()
	if s.sources == nil {
		s.sources = make(map[K]uint64, len(keys))
	}
	s.version++
	for _, k := range keys {
		s.sources[k] = s.version
	}
}

func (q query[I, T, K]) invalidationKey() any { return q.k }

// InvalidationPaths describes dependencies already read by this computation.
// Equal versions prefer the first read. The caller owns both slices. Engines
// created with NewEngine and isolated out-of-order requests return
// InvalidationUnknown for both paths. Treat these as diagnostics only.
// Reuse depends on key values, so equal values can skip a computation.
func (c *Computations[I]) InvalidationPaths() InvalidationPaths {
	c.finishChild()
	w := c.reads.worker
	tracker := w.graph.invalidations
	if tracker == nil {
		return InvalidationPaths{}
	}
	// Traverse each key once, then materialize only the two winning paths.
	// The first route to a common dependency wins ties in read order.
	parents := make(map[dependency[I]]dependency[I])
	var normal, high dependency[I]
	var visit func(dependency[I], []edge[dependency[I], any])
	visit = func(parent dependency[I], deps []edge[dependency[I], any]) {
		for _, dep := range deps {
			k := dep.key
			if _, ok := parents[k]; ok {
				continue
			}
			parents[k] = parent
			visit(k, w.invalidationReads(k))
			if v := tracker.sources[k]; v != 0 {
				priority := priorityOf(k)
				if priority != InvalidationIgnored && v > tracker.sources[normal] {
					normal = k
				}
				if priority == InvalidationHigh && v > tracker.sources[high] {
					high = k
				}
			}
		}
	}
	visit(nil, c.reads.result.deps)
	path := func(k dependency[I]) InvalidationPath {
		if k == nil {
			return InvalidationPath{State: InvalidationClean}
		}
		p := InvalidationPath{State: Invalidated}
		v := tracker.sources[k]
		for ; k != nil; k = parents[k] {
			p.Entries = append(p.Entries, InvalidationPathEntry{Key: keyOf(k), Version: v})
		}
		return p
	}
	return InvalidationPaths{Normal: path(normal), High: path(high)}
}

func keyOf(k any) any {
	return k.(interface{ invalidationKey() any }).invalidationKey()
}

func priorityOf[I any](k dependency[I]) InvalidationSourcePriority {
	if source, ok := keyOf(k).(interface {
		InvalidationSourcePriority() InvalidationSourcePriority
	}); ok {
		return source.InvalidationSourcePriority()
	}
	return InvalidationNormal
}

// Completed dependency lists are immutable. Atomic batches may still have
// pending answers. Independent requests publish before returning a read.
func (w *worker[K, V]) invalidationReads(k K) []edge[K, V] {
	if w.lookup != nil {
		w.graph.publish.Lock()
		defer w.graph.publish.Unlock()
		return w.graph.node(k).deps
	}
	if w.pool != nil {
		w.pool.mu.Lock()
		defer w.pool.mu.Unlock()
	}
	if r := w.pending[k]; r != nil {
		return r.deps
	}
	return w.graph.lookupNode(k).deps
}
