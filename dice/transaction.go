package dice

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"sync/atomic"
	"weak"
)

// ErrClosed reports a request made after Close.
var ErrClosed = errors.New("dice transaction closed")

// Engine owns the latest graph. Readers of one snapshot can share its workers.
// Older versions are reachable only through their live transactions.
type Engine[I any] struct {
	idleMu  sync.Mutex // protects closing independently of paging and commits
	closing map[*Transaction[I]]chan struct{}
	cleared *atomic.Bool // shared by every snapshot between clears
	mu      sync.Mutex
	graph   *Graph[dependency[I], any]
	active  *snapshot[I]
	paging  *pagingMetrics
	version Version
	// Readers of the same effective inputs may share temporary results
	// across forks. The publication sequence orders requests separately.
	epoch   uint64
	readers int
}

// Called under e.mu. Closed versions can be advanced in place.
func (e *Engine[I]) advance(history *publication[dependency[I], any]) *Graph[dependency[I], any] {
	if e.active != nil {
		e.graph = e.graph.fork(history)
		e.active = nil
	}
	return e.graph
}

func NewEngine[I any]() *Engine[I] {
	return &Engine[I]{graph: newGraph(func(k dependency[I], a, b any) bool { return k.equal(a, b) })}
}

// ErrDuplicateChange rejects a second update to a key in one transaction.
var ErrDuplicateChange = errors.New("dice: duplicate change")

// ErrInvalidChange reports an attempt to supply a transient value.
var ErrInvalidChange = errors.New("dice: invalid change")

// ErrInjectedKeyInvalidated requires the caller to supply a replacement.
var ErrInjectedKeyInvalidated = errors.New("dice: cannot invalidate an injected key")

// TransactionUpdater stages one snapshot. Prepare it on one goroutine and
// commit snapshots in source order. Each key may be updated once.
type TransactionUpdater[I any] struct {
	engine  *Engine[I]
	input   I
	err     error
	changed []dependency[I]
	pending map[dependency[I]]*result[dependency[I], any]
}

func (e *Engine[I]) Updater(input I) *TransactionUpdater[I] {
	return &TransactionUpdater[I]{engine: e, input: input}
}

// Record both forms of update in one index. A nil result marks a forced
// computation. Commit removes these markers before publishing values.
func (u *TransactionUpdater[I]) stage(key dependency[I], value *result[dependency[I], any]) error {
	if u.err != nil {
		return u.err
	}
	if u.pending == nil {
		u.pending = make(map[dependency[I]]*result[dependency[I], any])
	}
	if _, ok := u.pending[key]; ok {
		u.err = fmt.Errorf("%w for %v", ErrDuplicateChange, key)
		return u.err
	}
	u.pending[key] = value
	if value == nil {
		u.changed = append(u.changed, key)
	}
	return nil
}

// Changed marks an external input to be computed when next demanded.
func Changed[I, T any, K Key[I, T]](u *TransactionUpdater[I], k K) error {
	if _, ok := any(k).(injected); ok {
		if u.err == nil {
			u.err = fmt.Errorf("%w: %v", ErrInjectedKeyInvalidated, k)
		}
		return u.err
	}
	return u.stage(query[I, T, K]{k}, nil)
}

// ChangedTo supplies an immutable observation directly, replacing any
// earlier computation and its dependencies until changed or explicitly evicted.
func ChangedTo[I, T any, K Key[I, T]](u *TransactionUpdater[I], k K, value T) error {
	if u.err != nil {
		return u.err
	}
	if !validValue(k, value) {
		u.err = fmt.Errorf("%w for %v", ErrInvalidChange, k)
		return u.err
	}
	return u.stage(query[I, T, K]{k}, &result[dependency[I], any]{value: box[T]{value}})
}

// Commit rejects the entire batch if staging any change failed.
// Supplied values use the same revision and reverse-edge bookkeeping as
// computed results.
// Use one Versions sequence for all commits and retention on an ordered
// engine. A late commit starts with an empty graph, so every required input
// must be supplied or computable from the transaction's own snapshot.
func (u *TransactionUpdater[I]) Commit(ctx context.Context) (*Transaction[I], error) {
	if u.err != nil {
		return nil, u.err
	}
	e := u.engine
	if e == nil {
		return nil, errors.New("dice updater already committed")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	for _, key := range u.changed {
		delete(u.pending, key)
	}
	v := versionOf(ctx)
	var g *Graph[dependency[I], any]
	var epoch uint64
	var history *publication[dependency[I], any]
	var previous *inputVersion[dependency[I], any]
	if v.sequence < e.version.sequence {
		// This phase started after a newer request. Its old input delta
		// cannot be applied to newer cached nodes. Compute in isolation.
		g = newGraph(e.graph.equal)
		g.options = e.graph.options
	} else {
		e.version = v
		if a := e.active; a != nil && a.matches(ctx, u.input) {
			if len(u.changed) == 0 && u.reasserts(a.graph) {
				e.readers++
				return u.open(a, e.epoch), nil
			}
			history = a.graph.track()
		}
		if a := e.active; a != nil {
			if a.observations == nil {
				a.observations = new(inputHistory[dependency[I], any]).open()
			}
			previous = a.observations
		}
		g = e.advance(history)
	}
	for k, v := range u.pending {
		v.changed = g.revision + 1
		// The updater owns this observation unless restore finds one
		// held by a consumer or a live snapshot.
		v.asserted = &v.value
		prior := g.node(k)
		// Supplying a computed key always changes the graph, even for an
		// equal value. Retire temporary instances before choosing a canonical
		// value. An unchanged assertion alone keeps the current version live.
		if len(g.transient) != 0 && prior != nil && prior.asserted == nil {
			g.expire()
			prior = g.node(k)
		}
		if prior != nil && !prior.paged && k.equal(prior.value, v.value) {
			// Replacing a computed value must still sever its old reads.
			if prior.asserted != nil {
				if g.current(k, prior) {
					delete(u.pending, k)
					continue
				}
				v.asserted = prior.asserted
			}
			v.value = prior.value
			v.changed = prior.changed
		} else if prior != nil {
			g.restore(k, prior, v, previous)
		}
		u.changed = append(u.changed, k)
	}
	if g == e.graph {
		if len(u.changed) > 0 || e.readers == 0 {
			g.expire()
			e.epoch++
			e.readers = 0
		}
		e.readers++
		epoch = e.epoch
	}
	if previous != nil {
		for _, k := range u.changed {
			if n := g.node(k); n != nil && n.asserted != nil && g.current(k, n) {
				previous.rememberInput(n.edge(k), u.pending[k] != nil)
			} else if u.pending[k] != nil {
				previous.rememberInput(edge[dependency[I], any]{key: k}, true)
			}
		}
	}
	g.invalidations.commit(u.changed)
	g.invalidate(u.changed, u.pending)
	r := revision[dependency[I], any]{graph: g, pending: u.pending}
	r.commit()
	if e.cleared == nil {
		e.cleared = new(atomic.Bool)
	}
	active := &snapshot[I]{base: ctx, input: u.input, graph: g, cleared: e.cleared}
	if previous != nil {
		active.observations = previous.index.open()
	}
	if g == e.graph {
		e.active = active
	}
	return u.open(active, epoch), nil
}

// An asserted input is immutable under the engine lock. A live worker
// can publish other nodes, so read the index under the publication lock
// and run key equality outside it. Discard matches even if a later
// assertion needs a fork. A computed value must keep its replacement.
func (u *TransactionUpdater[I]) reasserts(g *Graph[dependency[I], any]) bool {
	for k, v := range u.pending {
		g.publish.Lock()
		n := g.node(k)
		var prior *any
		if g.current(k, n) && !n.paged {
			prior = n.asserted
		}
		g.publish.Unlock()
		if prior == nil || !k.equal(*prior, v.value) {
			return false
		}
		delete(u.pending, k)
	}
	return true
}

// A key can use both the input and the commit context. Only join when
// both identities are known. Distinct zero-sized objects can alias.
func (s *snapshot[I]) matches(ctx context.Context, input I) bool {
	v := reflect.ValueOf(input)
	return v.Kind() == reflect.Pointer && !v.IsNil() && v.Type().Elem().Size() != 0 &&
		v == reflect.ValueOf(s.input) && reflect.ValueOf(ctx) == reflect.ValueOf(s.base)
}

func (u *TransactionUpdater[I]) open(s *snapshot[I], epoch uint64) *Transaction[I] {
	s.views++
	s.latest++
	work, cancel := context.WithCancel(s.base)
	tx := &Transaction[I]{ctx: work, cancel: cancel, engine: u.engine, snapshot: s, epoch: epoch, id: s.latest}
	*u = TransactionUpdater[I]{}
	return tx
}

// Transaction binds an input snapshot until Close. Keep all inputs read
// by keys stable for its lifetime, including maps and captured callbacks.
type Transaction[I any] struct {
	life   sync.RWMutex
	drain  requestDrain
	ctx    context.Context
	cancel context.CancelFunc
	engine *Engine[I]
	epoch  uint64
	id     uint64
	*snapshot[I]
}

// Workers belong to a snapshot and can outlive the view that started them.
// The engine lock protects views and latest. Each view cancels independently.
type snapshot[I any] struct {
	observations *inputVersion[dependency[I], any]
	cleared      *atomic.Bool
	base         context.Context
	views        int
	latest       uint64
	input        I
	graph        *Graph[dependency[I], any]

	mu        sync.Mutex
	admitting chan struct{}
	requests  map[dependency[I]]*request[I]
}

// Close cancels and drains this transaction's work. Call it from the owner,
// never inside a key. Repeated calls are safe.
func (tx *Transaction[I]) Close() { tx.close(nil) }

// CloseRetaining closes the transaction and retains only the requested
// dependency closure if the transaction still owns the latest graph.
// A superseded transaction cannot prune a newer revision.
func CloseRetaining[I, T any, K Key[I, T]](tx *Transaction[I], roots ...K) {
	tx.close(rootKeys[I, T](roots))
}

func (tx *Transaction[I]) close(keep []dependency[I]) {
	tx.lockForClose()
	defer tx.life.Unlock()
	if tx.snapshot == nil {
		return
	}
	tx.drain.workers.Wait()
	e := tx.engine
	if tx.drain.registered {
		tx.unregisterClose()
	}
	e.mu.Lock()
	tx.views--
	if tx.views == 0 && tx.observations != nil {
		tx.observations.releaseInputs()
	}
	if tx.views == 0 && tx.graph.late != nil {
		p := tx.graph.late
		if !tx.cleared.Load() {
			p.placeToward(p.index.live.Front(), p.live.Prev())
			p.placeToward(p.index.live.Back(), p.live.Next())
		}
		tx.graph.publish.Lock()
		p.forget()
		tx.graph.late = nil
		tx.graph.publish.Unlock()
	}
	if e.active == tx.snapshot {
		if tx.views == 0 {
			e.active = nil
		}
		// A non-nil empty slice explicitly retires all keys.
		if keep != nil && tx.id == tx.latest {
			_ = e.advance(nil).retain(context.WithoutCancel(tx.ctx), keep)
		}
	}
	if tx.epoch != 0 && tx.epoch == e.epoch {
		e.readers--
		if e.readers == 0 {
			e.graph.expire()
			e.graph.dropUnobserved()
		}
	}
	e.mu.Unlock()
	tx.snapshot = nil
	tx.engine = nil
}

func (tx *Transaction[I]) readKey(k dependency[I]) (any, error) {
	values, err := tx.evaluate(tx.ctx, []dependency[I]{k}, 1)
	if err != nil {
		return nil, err
	}
	return values[0], nil
}

// ComputeMany evaluates one ordered batch atomically. A limit above one
// requires keys and revision inputs that support concurrent readers.
func ComputeMany[I, T any, K Key[I, T]](tx *Transaction[I], keys []K, limit int) ([]T, error) {
	values, err := tx.evaluate(tx.ctx, rootKeys[I, T](keys), limit)
	if err != nil {
		return nil, err
	}
	out := make([]T, len(values))
	for i, v := range values {
		out[i] = v.(box[T]).value
	}
	return out, nil
}

func (tx *Transaction[I]) evaluate(ctx context.Context, roots []dependency[I], limit int) ([]any, error) {
	tx.life.RLock()
	defer tx.life.RUnlock()
	if err := tx.status(); err != nil {
		return nil, err
	}
	g := tx.graph
	if err := g.enter(ctx); err != nil {
		return nil, err
	}
	defer g.leave()
	values, err := g.evaluate(ctx, nil, roots, limit, tx.compute)
	if stale := tx.status(); stale != nil {
		return nil, stale
	}
	return values, err
}

func (s *snapshot[I]) compute(ctx context.Context, key dependency[I], reads *reads[dependency[I], any]) (any, error) {
	if s.cleared.Load() {
		return nil, ErrCleared
	}
	for _, c := range s.graph.candidates(key) {
		if c.source == nil {
			continue
		}
		if v, ok := c.read(key); ok {
			edges, match, err := c.validate(s.graph, reads.result.deps, v.deps, reads)
			if err != nil {
				return nil, err
			}
			if match {
				reads.result.deps = edges
				reads.result.joins = v.joins
				reads.result.from = weak.Make(c.source)
				return v.value, nil
			}
		}
	}
	if a := reads.activity; a != nil {
		a.begin()
		defer a.emit(ComputeFinished)
	}
	c := &Computations[I]{Context: ctx, Input: s.input, reads: reads}
	defer c.endComputation()
	return key.compute(c)
}

// Retain limits future transactions to the dependency closure of
// the given roots. A caller must resupply evicted inputs before using them.
func Retain[I, T any, K Key[I, T]](ctx context.Context, e *Engine[I], roots ...K) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	v := versionOf(ctx)
	if v.sequence < e.version.sequence {
		return nil
	}
	e.version = v
	return e.advance(nil).retain(ctx, rootKeys[I, T](roots))
}

func rootKeys[I, T any, K Key[I, T]](roots []K) []dependency[I] {
	keys := make([]dependency[I], len(roots))
	for i, k := range roots {
		keys[i] = query[I, T, K]{k}
	}
	return keys
}
