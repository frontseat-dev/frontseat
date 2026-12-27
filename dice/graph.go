// Package dice retains computations and the values they depended on.
// Keys identify computations. Each separately consumed output needs its own
// key so equality can stop a change at that output.
package dice

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
)

var ErrCycle = errors.New("incremental dependency cycle")

// Read evaluates a dependency and records its current version. Use it
// synchronously, only during the computation that received it. A failed
// dependency fails the revision even if the caller ignores the error.
type Read[K comparable, V any] func(K) (V, error)

// Graph owns the last successful values. Values and keys must be immutable.
// Requests run one revision at a time. A caller waiting for admission can
// cancel without interrupting the active revision.
type Graph[K comparable, V any] struct {
	// Publication and snapshot creation exclude each other. Key execution
	// holds only the per-snapshot gate, so a new version can start meanwhile.
	publish  sync.Mutex
	owner    *ownership
	gate     chan struct{}
	equal    func(K, V, V) bool
	nodes    map[K]*node[K, V]
	revision uint64
}

// New constructs a graph. Equal values must be interchangeable for all consumers.
func New[K comparable, V any](equal func(V, V) bool) *Graph[K, V] {
	return newGraph(func(_ K, a, b V) bool { return equal(a, b) })
}

func newGraph[K comparable, V any](equal func(K, V, V) bool) *Graph[K, V] {
	return &Graph[K, V]{equal: equal, gate: make(chan struct{}, 1), nodes: make(map[K]*node[K, V])}
}

// A distinct nonzero-sized token identifies a writable set of nodes.
// Forking changes both tokens, leaving all existing nodes immutable.
type ownership struct{ marker byte }

func (g *Graph[K, V]) fork() *Graph[K, V] {
	g.publish.Lock()
	defer g.publish.Unlock()
	next := newGraph(g.equal)
	next.nodes = maps.Clone(g.nodes)
	next.revision = g.revision
	g.owner = &ownership{}
	next.owner = &ownership{}
	return next
}

// writable copies only metadata and reverse edges on the first mutation
// after a fork. Published values and dependency slices are immutable.
func (g *Graph[K, V]) writable(k K) *node[K, V] {
	n := g.nodes[k]
	if n.owner != g.owner {
		copy := *n
		copy.owner = g.owner
		copy.users = maps.Clone(n.users)
		n = &copy
		g.nodes[k] = n
	}
	return n
}

type node[K comparable, V any] struct {
	owner *ownership
	result[K, V]
	// users maps each consumer to its first read of this node.
	users map[K]int
	// Half-open range of reads that could have changed since validation.
	first, last  int
	dirty, force bool
}

type result[K comparable, V any] struct {
	value   V
	changed uint64
	deps    []edge[K]
}

type edge[K comparable] struct {
	key     K
	changed uint64
}

// Evaluate invalidates changed keys and requests roots in order. Report all
// changes since the last successful request, including changes to commands
// and other state read outside Read. A nil roots slice only invalidates.
// Failed attempts leave invalidations pending and publish no new values.
func (g *Graph[K, V]) Evaluate(ctx context.Context, changed, roots []K, compute func(context.Context, K, Read[K, V]) (V, error)) ([]V, error) {
	return g.EvaluateParallel(ctx, changed, roots, 1, compute)
}

// EvaluateParallel evaluates independent roots concurrently in one revision.
// Results retain root order. Compute must support concurrent calls, each
// with its own synchronous Read. A failure cancels the entire revision.
func (g *Graph[K, V]) EvaluateParallel(ctx context.Context, changed, roots []K, limit int, compute func(context.Context, K, Read[K, V]) (V, error)) ([]V, error) {
	if err := g.enter(ctx); err != nil {
		return nil, err
	}
	defer g.leave()
	return g.evaluate(ctx, changed, roots, min(limit, len(roots)), func(ctx context.Context, k K, reads *reads[K, V]) (V, error) {
		return compute(ctx, k, reads.read)
	})
}

// evaluate runs with the graph gate held, including transaction admission.
func (g *Graph[K, V]) evaluate(ctx context.Context, changed, roots []K, limit int, compute func(context.Context, K, *reads[K, V]) (V, error)) ([]V, error) {
	g.invalidate(changed)
	r := revision[K, V]{graph: g, ctx: ctx, compute: compute}
	out := make([]V, len(roots))
	if limit > 1 && len(roots) > 0 {
		if err := r.parallel(roots, out, limit); err != nil {
			return nil, err
		}
	} else {
		w := worker[K, V]{revision: &r}
		for i, key := range roots {
			value, err := w.get(key)
			if err != nil {
				return nil, err
			}
			out[i] = value.value
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(r.pending) > 0 {
		g.publish.Lock()
		r.commit()
		g.publish.Unlock()
	}
	return out, nil
}

// Only direct invalidations force computation. Consumers check the version
// of each dependency first. Stop at a dirty node since its users already
// know they need validation.
func (g *Graph[K, V]) invalidate(keys []K) {
	var todo []*node[K, V]
	for _, k := range keys {
		if n := g.nodes[k]; n != nil {
			n = g.writable(k)
			n.force = true
			if !n.dirty {
				n.dirty = true
				todo = append(todo, n)
			}
		}
	}
	for len(todo) > 0 {
		last := len(todo) - 1
		n := todo[last]
		todo = todo[:last]
		for k, index := range n.users {
			user := g.writable(k)
			if !user.dirty {
				user.first, user.last = index, index+1
				user.dirty = true
				todo = append(todo, user)
			} else if !user.force {
				user.first = min(user.first, index)
				user.last = max(user.last, index+1)
			}
		}
	}
}

func (n *node[K, V]) affected() []edge[K] {
	return n.deps[n.first:n.last]
}

type revision[K comparable, V any] struct {
	graph   *Graph[K, V]
	ctx     context.Context
	compute func(context.Context, K, *reads[K, V]) (V, error)
	// A nil entry is on the active path. The first error aborts the revision.
	pending map[K]*result[K, V]
}

func (r *worker[K, V]) get(k K) (*result[K, V], error) {
	if err := r.ctx.Err(); err != nil {
		return nil, err
	}
	n := r.graph.nodes[k]
	if n != nil && !n.dirty {
		return &n.result, nil
	}
	if r.pool != nil {
		return r.shared(k, n)
	}
	if v, ok := r.pending[k]; ok {
		if v == nil {
			return nil, fmt.Errorf("%w at %v", ErrCycle, k)
		}
		return v, nil
	}
	if r.pending == nil {
		r.pending = make(map[K]*result[K, V])
	}
	r.pending[k] = nil
	v, err := r.resolve(k, n)
	r.pending[k] = v
	return v, err
}

func (r *worker[K, V]) resolve(k K, n *node[K, V]) (*result[K, V], error) {
	if n != nil && !n.force {
		// Validate in read order. Once a dependency changes, a subsequent
		// dependency may no longer be read, so recompute before looking at it.
		same := true
		for _, dep := range n.affected() {
			v, err := r.get(dep.key)
			if err != nil {
				return nil, err
			}
			if dep.changed != v.changed {
				same = false
				break
			}
		}
		if same {
			return &n.result, nil
		}
	}
	next := &result[K, V]{changed: r.graph.revision + 1}
	if n != nil {
		next.deps = make([]edge[K], 0, len(n.deps))
	}
	reads := &reads[K, V]{worker: r, result: next}
	value, err := r.compute(r.ctx, k, reads)
	if err != nil {
		return nil, err
	}
	if reads.failed != nil {
		return nil, reads.failed
	}
	next.value = value
	if n != nil && r.graph.equal(k, n.value, value) {
		next.changed = n.changed
	}
	return next, nil
}

func (r *revision[K, V]) commit() {
	if len(r.pending) == 0 {
		return
	}
	g := r.graph
	g.revision++
	for k := range r.pending {
		if g.nodes[k] == nil {
			g.nodes[k] = &node[K, V]{owner: g.owner}
		}
	}
	for k, v := range r.pending {
		validated := v == &g.nodes[k].result
		n := g.writable(k)
		n.force, n.dirty = false, false
		if validated {
			continue
		}
		old := n.deps
		n.result = *v
		// Most edits change values without changing the order of reads.
		// In that case all reverse edges are already in the right place.
		if slices.EqualFunc(old, v.deps, func(a, b edge[K]) bool { return a.key == b.key }) {
			continue
		}
		for _, dep := range old {
			delete(g.writable(dep.key).users, k)
		}
		for i, dep := range v.deps {
			d := g.writable(dep.key)
			if d.users == nil {
				d.users = make(map[K]int)
			}
			if _, seen := d.users[k]; !seen {
				d.users[k] = i
			}
		}
	}
}

func (g *Graph[K, V]) enter(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case g.gate <- struct{}{}:
		if err := ctx.Err(); err != nil {
			g.leave()
			return err
		}
		return nil
	}
}

func (g *Graph[K, V]) leave() { <-g.gate }

// Retain drops nodes outside the dependency closure of roots. Call it
// when the set of targets worth keeping changes. No roots clears the graph.
func (g *Graph[K, V]) Retain(ctx context.Context, roots []K) error {
	if err := g.enter(ctx); err != nil {
		return err
	}
	defer g.leave()
	return g.retain(ctx, roots)
}

func (g *Graph[K, V]) retain(ctx context.Context, roots []K) error {
	live := make(map[K]*node[K, V])
	todo := append([]K(nil), roots...)
	for len(todo) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		last := len(todo) - 1
		k := todo[last]
		todo = todo[:last]
		n := g.nodes[k]
		if n == nil || live[k] != nil {
			continue
		}
		live[k] = n
		for _, dep := range n.deps {
			todo = append(todo, dep.key)
		}
	}
	g.nodes = live
	for key, n := range live {
		for k := range n.users {
			if live[k] == nil {
				delete(g.writable(key).users, k)
			}
		}
	}
	return nil
}

type reads[K comparable, V any] struct {
	worker *worker[K, V]
	result *result[K, V]
	failed error
}

func (r *reads[K, V]) read(key K) (V, error) {
	var zero V
	if r.failed != nil {
		return zero, r.failed
	}
	v, err := r.worker.get(key)
	if err != nil {
		r.failed = err
		return zero, err
	}
	r.result.deps = append(r.result.deps, edge[K]{key, v.changed})
	return v.value, nil
}
