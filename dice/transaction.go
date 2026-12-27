package dice

import (
	"context"
	"errors"
	"slices"
	"sync"
)

// ErrClosed reports a request made after Close.
var ErrClosed = errors.New("dice transaction closed")

// Engine owns the latest graph. At most one transaction owns each version.
// Older versions are reachable only through their live transactions.
type Engine[I any] struct {
	mu     sync.Mutex
	graph  *Graph[dependency[I], any]
	leased bool
}

// Called under e.mu. Closed versions can be advanced in place.
func (e *Engine[I]) advance() *Graph[dependency[I], any] {
	if e.leased {
		e.graph = e.graph.fork()
		e.leased = false
	}
	return e.graph
}

func NewEngine[I any]() *Engine[I] {
	return &Engine[I]{graph: newGraph(func(k dependency[I], a, b any) bool { return k.equal(a, b) })}
}

// TransactionUpdater stages one snapshot. Prepare it on one goroutine and
// commit snapshots in source order. The last update to each key wins.
type TransactionUpdater[I any] struct {
	engine   *Engine[I]
	input    I
	changed  []dependency[I]
	supplied map[dependency[I]]*result[dependency[I], any]
}

func (e *Engine[I]) Updater(input I) *TransactionUpdater[I] {
	return &TransactionUpdater[I]{engine: e, input: input}
}

// Changed marks external inputs to be computed when next demanded.
func Changed[I, T any, K Key[I, T]](u *TransactionUpdater[I], k K) {
	var key dependency[I] = query[I, T, K]{k}
	delete(u.supplied, key)
	u.changed = append(u.changed, key)
}

// ChangedTo supplies an immutable observation directly, replacing any
// earlier computation and its dependencies until changed or explicitly evicted.
func ChangedTo[I, T any, K Key[I, T]](u *TransactionUpdater[I], k K, value T) {
	if u.supplied == nil {
		u.supplied = make(map[dependency[I]]*result[dependency[I], any])
	}
	var key dependency[I] = query[I, T, K]{k}
	u.supplied[key] = &result[dependency[I], any]{value: box[T]{value}}
}

// Commit publishes input changes together. Supplied values use the same
// revision and reverse-edge bookkeeping as computed results.
func (u *TransactionUpdater[I]) Commit(ctx context.Context) (*Transaction[I], error) {
	e := u.engine
	if e == nil {
		return nil, errors.New("dice updater already committed")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	g := e.advance()
	// A later supplied value supersedes any earlier invalidation.
	if len(u.supplied) != 0 {
		u.changed = slices.DeleteFunc(u.changed, func(k dependency[I]) bool { return u.supplied[k] != nil })
	}
	for k, v := range u.supplied {
		v.changed = g.revision + 1
		if prior := g.nodes[k]; prior != nil && k.equal(prior.value, v.value) {
			// Replacing a computed value must still sever its old reads.
			if !prior.dirty && len(prior.deps) == 0 {
				delete(u.supplied, k)
				continue
			}
			v.changed = prior.changed
		}
		u.changed = append(u.changed, k)
	}
	g.invalidate(u.changed)
	r := revision[dependency[I], any]{graph: g, pending: u.supplied}
	r.commit()
	e.leased = true
	work, cancel := context.WithCancel(ctx)
	tx := &Transaction[I]{ctx: work, cancel: cancel, engine: e, input: u.input, graph: g}
	*u = TransactionUpdater[I]{}
	return tx, nil
}

// Transaction binds an input snapshot until Close. Keep all inputs read
// by keys stable for its lifetime, including maps and captured callbacks.
type Transaction[I any] struct {
	life   sync.RWMutex
	ctx    context.Context
	cancel context.CancelFunc
	engine *Engine[I]
	input  I
	graph  *Graph[dependency[I], any]

	mu       sync.Mutex
	requests map[dependency[I]]*request
}

// Close cancels and drains this transaction's work. Call it from the owner,
// never inside a key. Repeated calls are safe.
func (tx *Transaction[I]) Close() {
	tx.cancel()
	tx.life.Lock()
	defer tx.life.Unlock()
	if tx.graph == nil {
		return
	}
	e := tx.engine
	e.mu.Lock()
	if e.graph == tx.graph {
		e.leased = false
	}
	e.mu.Unlock()
	var zero I
	tx.input = zero
	tx.graph = nil
	tx.engine = nil
	tx.requests = nil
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
	roots := make([]dependency[I], len(keys))
	for i, k := range keys {
		roots[i] = query[I, T, K]{k}
	}
	values, err := tx.evaluate(tx.ctx, roots, limit)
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
	g := tx.graph
	if g == nil {
		return nil, ErrClosed
	}
	if err := g.enter(ctx); err != nil {
		return nil, err
	}
	defer g.leave()
	return tx.evaluateLocked(ctx, roots, limit)
}

func (tx *Transaction[I]) evaluateLocked(ctx context.Context, roots []dependency[I], limit int) ([]any, error) {
	return tx.graph.evaluate(ctx, nil, roots, limit, func(ctx context.Context, key dependency[I], reads *reads[dependency[I], any]) (any, error) {
		return key.compute(&Computations[I]{Context: ctx, Input: tx.input, reads: reads})
	})
}

// Retain limits future transactions to the dependency closure of
// the given roots. A caller must resupply evicted inputs before using them.
func Retain[I, T any, K Key[I, T]](ctx context.Context, e *Engine[I], roots ...K) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	keys := make([]dependency[I], len(roots))
	for i, k := range roots {
		keys[i] = query[I, T, K]{k}
	}
	return e.advance().retain(ctx, keys)
}
