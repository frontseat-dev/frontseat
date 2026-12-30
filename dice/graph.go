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
	"weak"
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
	invalidations *invalidations[K]
	publish       sync.Mutex
	late          *publication[K, V]
	owner         *ownership
	gate          chan struct{}
	equal         func(K, V, V) bool
	nodes         map[K]*node[K, V]
	transient     map[K]struct{} // directly temporary keys only
	shared        bool           // another snapshot may still read this index
	revision      uint64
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

func (g *Graph[K, V]) fork(late *publication[K, V]) *Graph[K, V] {
	g.publish.Lock()
	defer g.publish.Unlock()
	if late != nil {
		late.forkRevision = g.revision
		g.late = late
	}
	next := newGraph(g.equal)
	next.nodes = g.nodes
	next.invalidations = g.invalidations.fork()
	next.transient = maps.Clone(g.transient)
	g.shared, next.shared = true, true
	next.revision = g.revision
	g.owner = &ownership{}
	next.owner = &ownership{}
	return next
}

// A fork shares the index until a writer publishes, invalidates or
// prunes. Publication and forks use the same lock. An updater owns
// its graph exclusively until it hands out the transaction.
func (g *Graph[K, V]) ownIndex() {
	if g.shared {
		g.nodes = maps.Clone(g.nodes)
		g.shared = false
	}
}

// writable copies only node metadata on the first mutation
// after a fork. Published values and dependency slices are immutable.
func (g *Graph[K, V]) writable(k K) *node[K, V] {
	n := g.nodes[k]
	if n.owner != g.owner {
		g.ownIndex()
		copy := *n
		copy.owner = g.owner
		copy.sharedUsers = n.users != nil
		n = &copy
		g.nodes[k] = n
	}
	return n
}

type node[K comparable, V any] struct {
	// Unlike changed, this advances even when validation preserves the value.
	verified uint64
	owner    *ownership
	result[K, V]
	// users maps each consumer to its first read of this node.
	users map[K]int
	// Half-open range of reads that could have changed since validation.
	first, last                      int
	dirty, force, sharedUsers, paged bool
}

// Value changes and invalidation only read reverse edges. Copy them
// when a consumer actually changes its dependencies or is retired.
func (g *Graph[K, V]) writableUsers(k K) map[K]int {
	n := g.writable(k)
	if n.sharedUsers {
		n.users = maps.Clone(n.users)
		n.sharedUsers = false
	} else if n.users == nil {
		n.users = make(map[K]int)
	}
	return n.users
}

type result[K comparable, V any] struct {
	value     V
	changed   uint64
	deps      []edge[K, V]
	asserted  *V
	transient bool
	// A late value was checked against this exact predecessor. The
	// witness must not keep that graph or its earlier history alive.
	from weak.Pointer[Graph[K, V]]
}

type edge[K comparable, V any] struct {
	key     K
	changed uint64
	// Only supplied inputs have a resident observation. A consumer
	// pins its exact observation until its read list changes or retires.
	asserted *V
}

func (r *result[K, V]) edge(key K) edge[K, V] {
	return edge[K, V]{key: key, changed: r.changed, asserted: r.asserted}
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
	r := revision[K, V]{graph: g, ctx: ctx, compute: compute, number: g.revision + 1}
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

// published returns an immutable observation without holding the
// publication lock during recursive validation.
func (g *Graph[K, V]) published(k K) (result[K, V], bool) {
	g.publish.Lock()
	defer g.publish.Unlock()
	if n := g.nodes[k]; n != nil && !n.dirty && !n.transient {
		return n.result, true
	}
	return result[K, V]{}, false
}

// A shared value revision can survive a switch to a temporary provider.
// Only a verification that predates the fork proves the reads are shared.
func (g *Graph[K, V]) inherited(key K, fork uint64) bool {
	g.publish.Lock()
	defer g.publish.Unlock()
	n := g.nodes[key]
	return n != nil && !n.dirty && !n.transient && n.verified <= fork
}

// restore searches only revisions still referenced by a consumer. Readers
// of one injected revision share its value, so compare it just once.
func (g *Graph[K, V]) restore(k K, prior *node[K, V], next *result[K, V]) {
	seen := make(map[uint64]struct{})
	for user, index := range prior.users {
		read := g.nodes[user].deps[index]
		if read.asserted == nil || read.changed == prior.changed {
			continue
		}
		if _, ok := seen[read.changed]; ok {
			continue
		}
		if g.equal(k, *read.asserted, next.value) {
			next.value, next.changed = *read.asserted, read.changed
			return
		}
		seen[read.changed] = struct{}{}
	}
}

func (n *node[K, V]) affected() []edge[K, V] {
	return n.deps[n.first:n.last]
}

type revision[K comparable, V any] struct {
	number  uint64
	lookup  func(K) (*result[K, V], error)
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
	if r.lookup != nil {
		return r.lookup(k)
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
			if !n.paged {
				return &n.result, nil
			}
			if v, ok := n.hydrate(r.ctx); ok {
				return v, nil
			}
			if err := r.ctx.Err(); err != nil {
				return nil, err
			}
		}
	}
	next := &result[K, V]{changed: r.number}
	if n != nil {
		next.deps = make([]edge[K, V], 0, len(n.deps))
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
	if n != nil && !n.paged && !next.transient && r.graph.equal(k, n.value, value) {
		// Keep the resident instance and revision, but publish the
		// dependencies read by this computation.
		next.value = n.value
		next.changed = n.changed
	}
	return next, nil
}

func (r *revision[K, V]) commit() {
	if len(r.pending) == 0 {
		return
	}
	g := r.graph
	g.ownIndex()
	g.revision++
	for k := range r.pending {
		g.ensureNode(k)
	}
	for k, v := range r.pending {
		g.install(k, v)
	}
}

func (g *Graph[K, V]) ensureNode(k K) {
	if g.nodes[k] == nil {
		g.nodes[k] = &node[K, V]{owner: g.owner}
	}
}

// install publishes one result once every dependency has a graph slot.
// Atomic batches reserve all slots up front. Concurrent requests resolve
// their dependencies before publishing the key that reads them.
func (g *Graph[K, V]) install(k K, v *result[K, V]) {
	validated := v == &g.nodes[k].result
	n := g.writable(k)
	if g.late != nil && !v.transient && len(v.deps) > 0 {
		g.late.record(k)
	}
	n.verified = g.revision
	n.force, n.dirty, n.paged = false, false, false
	if validated {
		return
	}
	old := n.deps
	n.result = *v
	if v.transient {
		if g.transient == nil {
			g.transient = make(map[K]struct{})
		}
		g.transient[k] = struct{}{}
	}
	// Most edits change values without changing the order of reads.
	// In that case all reverse edges are already in the right place.
	if slices.EqualFunc(old, v.deps, func(a, b edge[K, V]) bool { return a.key == b.key }) {
		return
	}
	for _, dep := range old {
		delete(g.writableUsers(dep.key), k)
	}
	for i, dep := range v.deps {
		users := g.writableUsers(dep.key)
		if _, seen := users[k]; !seen {
			users[k] = i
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
	for k := range g.transient {
		if live[k] == nil {
			delete(g.transient, k)
		}
	}
	g.nodes = live
	g.pruneInvalidations()
	g.shared = false
	for key, n := range live {
		for k := range n.users {
			if live[k] == nil {
				delete(g.writableUsers(key), k)
			}
		}
	}
	return nil
}

// expire runs under exclusive graph ownership. Walk reverse edges only
// from temporary results, removing each consumer once. Other branches
// can still read the original nodes and their reverse edges.
func (g *Graph[K, V]) expire() {
	if len(g.transient) == 0 {
		return
	}
	g.ownIndex()
	pending := slices.Collect(maps.Keys(g.transient))
	g.transient = nil
	for len(pending) > 0 {
		last := len(pending) - 1
		k := pending[last]
		pending = pending[:last]
		n := g.nodes[k]
		if n == nil {
			continue
		}
		delete(g.nodes, k)
		for user := range n.users {
			pending = append(pending, user)
		}
		for _, dep := range n.deps {
			if g.nodes[dep.key] != nil {
				delete(g.writableUsers(dep.key), k)
			}
		}
	}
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
	r.result.deps = append(r.result.deps, v.edge(key))
	return v.value, nil
}
