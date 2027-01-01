package dice

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
)

// A worker either waits for one flight or joins a set of child workers.
// Its budget includes its own goroutine.
type worker[K comparable, V any] struct {
	*revision[K, V]
	pool      *pool[K, V]
	requestMu *sync.Mutex // request wait edges are owned by the snapshot
	waiting   *flight[K, V]
	limit     int
	children  []worker[K, V]
}

type pool[K comparable, V any] struct {
	mu     sync.Mutex // protects pending, active and wait edges
	active map[K]*flight[K, V]
}

type flight[K comparable, V any] struct {
	owner *worker[K, V]
	done  chan struct{} // allocated only on contention
}

func (r *revision[K, V]) parallel(roots []K, out []V, limit int) error {
	ctx, cancel := context.WithCancelCause(r.ctx)
	defer cancel(nil)
	r.ctx, r.cancel = ctx, cancel
	r.pending = make(map[K]*result[K, V])
	p := &pool[K, V]{active: make(map[K]*flight[K, V])}
	w := worker[K, V]{revision: r, pool: p, limit: limit}
	return w.run(len(roots), func(w *worker[K, V], i int) error {
		v, err := w.get(roots[i])
		if err == nil {
			out[i] = v.value
		}
		return err
	})
}

// Partition the budget before forking. One branch always runs inline, so
// even a deeply nested join never waits to acquire another worker.
func (w *worker[K, V]) run(count int, task func(*worker[K, V], int) error) (result error) {
	if count == 1 {
		return task(w, 0)
	}
	// Requests share the snapshot wait graph. Each joined branch must
	// own its wait edge, and failure cancels only this join's readers.
	rev := w.revision
	mu := w.requestMu
	if mu == nil {
		mu = &w.pool.mu
	} else {
		local := *rev
		local.ctx, local.cancel = context.WithCancelCause(rev.ctx)
		defer local.cancel(nil)
		rev = &local
	}
	n := min(count, w.limit)
	children := make([]worker[K, V], n)
	for i := range children {
		budget := w.limit / n
		if i < w.limit%n {
			budget++
		}
		children[i] = worker[K, V]{revision: rev, pool: w.pool, requestMu: w.requestMu, limit: budget}
	}
	mu.Lock()
	w.children = children
	mu.Unlock()
	var next atomic.Int64
	work := func(child *worker[K, V]) {
		// An edge observer can terminate the goroutine before it owns a key.
		returned := false
		defer func() {
			if !returned {
				child.cancel(context.Canceled)
			}
		}()
		for {
			i := int(next.Add(1) - 1)
			if i >= count {
				break
			}
			if err := task(child, i); err != nil {
				if child.ctx.Err() == nil {
					child.cancel(err)
				}
				break
			}
		}
		returned = true
	}
	var wg sync.WaitGroup
	for i := 1; i < n; i++ {
		wg.Add(1)
		w.graph.options.spawn(func() { defer wg.Done(); work(&children[i]) })
	}
	// Inline execution can unwind without returning. The batch must
	// still own its children until they have all stopped.
	defer func() {
		wg.Wait()
		mu.Lock()
		w.children = nil
		mu.Unlock()
		result = context.Cause(rev.ctx)
	}()
	work(&children[0])
	return nil
}

// Called under pool.mu before adding a wait edge. Joined branches may
// converge on a shared flight, so visit each worker at most once.
func (w *worker[K, V]) reaches(target *worker[K, V], seen map[*worker[K, V]]bool) bool {
	for w != nil && !seen[w] {
		if w == target {
			return true
		}
		seen[w] = true
		for i := range w.children {
			if w.children[i].reaches(target, seen) {
				return true
			}
		}
		if w.waiting == nil {
			return false
		}
		w = w.waiting.owner
	}
	return false
}

// As in Buck2's check_dependencies, the first changed branch decides the
// result. The caller owns the remaining work until it receives its error.
func (w *worker[K, V]) checkJoin(deps []edge[K, V], a *activity) (bool, <-chan error, error) {
	first := make(chan struct{})
	done := make(chan error, 1)
	var changed atomic.Bool
	w.graph.options.spawn(func() {
		err := context.Canceled
		defer func() { done <- err }()
		err = w.run(len(deps), func(child *worker[K, V], i int) error {
			dep := deps[i]
			if a != nil {
				a.edge(dep.key)
			}
			v, err := child.get(dep.key)
			if err == nil && dep.changed != v.changed && changed.CompareAndSwap(false, true) {
				close(first)
			}
			return err
		})
	})
	select {
	case <-first:
		return false, done, nil
	case err := <-done:
		return !changed.Load(), nil, err
	}
}

func (w *worker[K, V]) shared(k K, n *node[K, V]) (*result[K, V], error) {
	p := w.pool
retry:
	p.mu.Lock()
	if v := w.pending[k]; v != nil {
		p.mu.Unlock()
		return v, nil
	}
	if f := p.active[k]; f != nil {
		if f.owner.reaches(w, make(map[*worker[K, V]]bool)) {
			p.mu.Unlock()
			return nil, fmt.Errorf("%w at %v", ErrCycle, k)
		}
		if f.done == nil {
			f.done = make(chan struct{})
		}
		w.waiting = f
		p.mu.Unlock()
		select {
		case <-f.done:
		case <-w.ctx.Done():
		}
		p.mu.Lock()
		w.waiting = nil
		v := w.pending[k]
		p.mu.Unlock()
		// An abandoned spawned child may have owned this flight. Only
		// its own context was cancelled. A live waiter needs a new owner.
		if v == nil && w.ctx.Err() == nil {
			goto retry
		}
		return v, context.Cause(w.ctx)
	}
	if err := context.Cause(w.ctx); err != nil {
		p.mu.Unlock()
		return nil, err
	}
	f := &flight[K, V]{owner: w}
	p.active[k] = f
	p.mu.Unlock()

	return w.resolveFlight(k, n, f)
}

// Goexit unwinds defers without returning a result. Complete the flight
// and wake every waiter before this worker leaves its parallel group.
func (w *worker[K, V]) resolveFlight(k K, n *node[K, V], f *flight[K, V]) (v *result[K, V], err error) {
	p := w.pool
	err = context.Canceled
	defer func() {
		if cause := context.Cause(w.ctx); cause != nil {
			err = cause
		} else if err != nil {
			w.cancel(err)
		}
		p.mu.Lock()
		delete(p.active, k)
		f.owner = nil
		if err == nil {
			w.pending[k] = v
		}
		if f.done != nil {
			close(f.done)
		}
		p.mu.Unlock()
	}()
	return w.resolve(k, n)
}

// Report a changed branch immediately. Always drain siblings before
// releasing the worker, even if the observer exits the goroutine.
func (w *worker[K, V]) finishJoin(a *activity, remaining <-chan error) (err error) {
	returned := false
	defer func() {
		if !returned {
			w.cancel(context.Canceled)
		}
		err = <-remaining
	}()
	if a != nil {
		a.emit(CheckDepsFinished)
	}
	returned = true
	return nil
}
