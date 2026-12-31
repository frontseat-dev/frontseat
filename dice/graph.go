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
	options *Options
	// Publication and snapshot creation exclude each other. Key execution
	// holds only the per-snapshot gate, so a new version can start meanwhile.
	core          *coreState[K]
	invalidations *invalidations[K]
	publish       sync.Mutex
	late          *publication[K, V]
	owner         *ownership
	gate          chan struct{}
	equal         func(K, V, V) bool
	nodes         *nodeIndex[K, V]
	pages         *pageIndex[K]
	transient     map[K]struct{} // directly temporary keys only
	shared        bool           // another snapshot may still read this index
	revision      uint64
}

// New constructs a graph. Equal values must be interchangeable for all consumers.
func New[K comparable, V any](equal func(V, V) bool) *Graph[K, V] {
	return newGraph(func(_ K, a, b V) bool { return equal(a, b) })
}

func newGraph[K comparable, V any](equal func(K, V, V) bool) *Graph[K, V] {
	return &Graph[K, V]{core: newResidentCore[K](), equal: equal, gate: make(chan struct{}, 1), nodes: newNodeIndex[K, V]()}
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
	next := &Graph[K, V]{options: g.options, equal: g.equal, gate: make(chan struct{}, 1)}
	if late != nil {
		next.late = next.register(late.index, late.position+1)
	}
	next.nodes = g.nodes
	if g.pages != nil {
		pages := *g.pages
		next.pages = &pages
	}
	next.core = g.core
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
		index := *g.nodes
		g.nodes = &index
		g.core = g.core.forkResident()
		g.shared = false
	}
}

// writable copies only node metadata on the first mutation
// after a fork. Published values and dependency slices are immutable.
func (g *Graph[K, V]) writable(k K) *node[K, V] {
	n := g.node(k)
	if n.owner != g.owner {
		g.ownIndex()
		copy := *n
		copy.owner = g.owner
		copy.sharedUsers = n.users != nil
		n = &copy
		g.putNode(k, n)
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
	first, last        int
	sharedUsers, paged bool
	keepResident       bool // no new paging attempts after eviction or codec refusal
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

// A join spans independent reads in an otherwise ordered dependency list.
// Boundaries stay immutable across forks and late publication.
type joinSpan struct{ first, end int }

type result[K comparable, V any] struct {
	value     V
	changed   uint64
	deps      []edge[K, V]
	joins     []joinSpan
	asserted  *V
	transient bool
	// A late value was checked against this exact publication. The
	// witness must not keep that graph or its earlier history alive.
	from weak.Pointer[publication[K, V]]
	// Forks may publish a placed result only within its original history.
	placement weak.Pointer[history[K, V]]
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
	g.invalidate(changed, nil)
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

// published returns an immutable observation without holding the
// publication lock during recursive validation.
func (g *Graph[K, V]) published(k K) (result[K, V], bool) {
	g.publish.Lock()
	defer g.publish.Unlock()
	return g.resident(k)
}

// Caller holds the publication lock.
func (g *Graph[K, V]) resident(k K) (result[K, V], bool) {
	if n := g.node(k); g.current(k, n) && !n.paged && !n.transient {
		return n.result, true
	}
	return result[K, V]{}, false
}

// A shared value revision can survive a switch to a temporary provider.
// Only a verification that predates the fork proves the reads are shared.
func (g *Graph[K, V]) inherited(key K, fork uint64, source *publication[K, V]) bool {
	g.publish.Lock()
	defer g.publish.Unlock()
	if source != nil && g.late != source {
		return false
	}
	n := g.node(key)
	return g.current(key, n) && !n.transient && n.verified <= fork
}

// restore checks revisions held by consumers or open snapshots. Readers
// of one injected revision share its value, so compare it just once.
func (g *Graph[K, V]) restore(k K, prior *node[K, V], next *result[K, V], previous *inputVersion[K, V]) {
	matches := func(value *V, changed uint64) bool {
		if _, paged := any(*value).(page); paged || changed == prior.changed || !g.equal(k, *value, next.value) {
			return false
		}
		next.value, next.changed, next.asserted = *value, changed, value
		return true
	}
	var live map[*V]heldInput
	if previous != nil {
		live = previous.index.inputs[k]
		for value, held := range live {
			if matches(value, held.changed) {
				return
			}
		}
	}
	seen := make(map[uint64]struct{})
	for user, index := range prior.users {
		read := g.node(user).deps[index]
		if read.asserted == nil || read.changed == prior.changed {
			continue
		}
		if _, ok := live[read.asserted]; ok {
			continue
		}
		if _, ok := seen[read.changed]; ok {
			continue
		}
		if matches(read.asserted, read.changed) {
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
	cancel  context.CancelCauseFunc // scoped to the batch or spawned child
	lookup  func(context.Context, K) (*result[K, V], error)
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
		return r.lookup(r.ctx, k)
	}
	n := r.graph.lookupNode(k)
	if r.graph.current(k, n) && !n.paged {
		r.graph.requestPlaced(k, n)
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
	if r.cancel != nil {
		// Only a spawned child can exit a serial read while its parent
		// continues using the same pending map. Remove this frame's
		// cycle marker on unwind, preserving all ancestor markers.
		defer func() {
			if r.pending[k] == nil {
				delete(r.pending, k)
			}
		}()
	}
	v, err := r.resolve(k, n)
	if err == nil {
		err = r.ctx.Err()
	}
	if err != nil {
		delete(r.pending, k)
		return nil, err
	}
	r.pending[k] = v
	return v, err
}

// Only reads within a recorded join may be checked together. An earlier
// changed read can make the entire following group irrelevant.
func (r *worker[K, V]) checkDependencies(n *node[K, V], a *activity) (bool, <-chan error, error) {
	joins := n.joins
	for i := n.first; i < n.last; {
		for len(joins) > 0 && joins[0].end <= i {
			joins = joins[1:]
		}
		if r.limit > 1 && len(joins) > 0 && joins[0].first <= i {
			end := min(n.last, joins[0].end)
			if end-i > 1 {
				same, remaining, err := r.checkJoin(n.deps[i:end], a)
				if !same || err != nil {
					return false, remaining, err
				}
				i = end
				continue
			}
		}
		dep := n.deps[i]
		if a != nil {
			a.edge(dep.key)
		}
		v, err := r.get(dep.key)
		if err != nil || dep.changed != v.changed {
			return false, nil, err
		}
		i++
	}
	return true, nil, nil
}

func (r *worker[K, V]) resolve(k K, n *node[K, V]) (*result[K, V], error) {
	if r.graph.options != nil {
		return r.resolveTracked(k, n)
	}
	return r.resolveWith(k, n, nil)
}

func (r *worker[K, V]) resolveWith(k K, n *node[K, V], a *activity) (*result[K, V], error) {
	if n != nil && n.paged && r.currentPage(k, n) {
		if v, ok := n.hydrate(r.ctx, pageMatch); ok {
			return v, nil
		}
		if err := r.ctx.Err(); err != nil {
			return nil, err
		}
		if n.asserted != nil {
			return nil, fmt.Errorf("dice: cannot restore supplied value for %v", k)
		}
	}
	comparePage := false
	if n != nil && r.canValidate(k) {
		if a != nil {
			a.emit(CheckDepsStarted)
		}
		same, remaining, err := r.checkDependencies(n, a)
		if remaining != nil {
			err = r.finishJoin(a, remaining)
		} else if a != nil {
			a.emit(CheckDepsFinished)
		}
		if err != nil {
			return nil, err
		}
		comparePage = n.paged && !same
		if same {
			if !n.paged {
				return &n.result, nil
			}
			phase := pageMatch
			if len(n.deps) > 0 {
				phase = pageValidated
			}
			if v, ok := n.hydrate(r.ctx, phase); ok {
				return v, nil
			}
			if err := r.ctx.Err(); err != nil {
				return nil, err
			}
		}
	}
	reads := &reads[K, V]{worker: r, activity: a}
	next := &reads.result
	next.changed = r.number
	if n != nil {
		next.deps = make([]edge[K, V], 0, len(n.deps))
	}
	value, err := r.compute(r.ctx, k, reads)
	// The pending result outlives its computation, not its worker.
	reads.worker, reads.activity = nil, nil
	if err != nil {
		return nil, err
	}
	if reads.failed != nil {
		return nil, reads.failed
	}
	next.value = value
	if n != nil && r.adoptCertificate(k, n, next) {
		return next, nil
	}
	if comparePage {
		if err := n.comparePage(r.ctx, k, next, r.graph.equal); err != nil {
			return nil, err
		}
	} else if n != nil && !n.paged && !next.transient && r.graph.equal(k, n.value, value) {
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
	// A batch is atomic. Install premises before their consumers regardless
	// of completion order so the core can justify each certificate.
	for k := range r.pending {
		r.publish(k)
	}
}

func (r *revision[K, V]) publish(k K) {
	v := r.pending[k]
	if v == nil {
		return
	}
	delete(r.pending, k)
	deps := v.deps
	if n := r.graph.node(k); v == &n.result {
		deps = n.affected()
	}
	for _, d := range deps {
		r.publish(d.key)
	}
	r.graph.install(k, v, nil)
}

func (g *Graph[K, V]) ensureNode(k K) {
	if g.node(k) == nil {
		g.putNode(k, &node[K, V]{owner: g.owner})
	}
}

// install publishes one result once every dependency has a graph slot.
// Atomic batches reserve all slots up front. Concurrent requests resolve
// their dependencies before publishing the key that reads them.
func (g *Graph[K, V]) install(k K, v *result[K, V], from *publishedKey[K]) {
	validated := v == &g.node(k).result
	n := g.writable(k)
	if g.late != nil && !v.transient && v.asserted == nil {
		if from == nil && v.placement.Value() == g.late.index {
			g.late.requestPlacement(g, k, v)
		} else {
			g.late.record(k, from)
		}
	}
	n.verified = g.revision
	n.first, n.last, n.paged = 0, 0, validated && n.paged
	g.certify(k, v, validated)
	if validated {
		return
	}
	old := n.deps
	n.result = *v
	if g.pages != nil {
		g.indexPage(k, n)
	}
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
		n := g.node(k)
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
	g.retainResident(maps.All(live))
	g.nodes = newNodeIndex[K, V]()
	g.pages = nil
	for key, n := range live {
		g.putNode(key, n)
	}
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
		n := g.node(k)
		if n == nil {
			continue
		}
		g.putNode(k, nil)
		if g.pages != nil {
			g.indexPage(k, nil)
		}
		g.core.expireResident(k, g.late != nil)
		for user := range n.users {
			pending = append(pending, user)
		}
		for _, dep := range n.deps {
			if g.node(dep.key) != nil {
				delete(g.writableUsers(dep.key), k)
			}
		}
	}
}

type reads[K comparable, V any] struct {
	activity *activity
	worker   *worker[K, V]
	result   result[K, V]
	failed   error
}

func (r *reads[K, V]) read(key K) (V, error) {
	var zero V
	if r.failed != nil {
		return zero, r.failed
	}
	if r.activity != nil {
		r.activity.edge(key)
	}
	v, err := r.worker.get(key)
	if err != nil {
		r.failed = err
		return zero, err
	}
	r.result.deps = append(r.result.deps, v.edge(key))
	return v.value, nil
}
