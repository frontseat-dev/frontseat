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
	pool     *pool[K, V]
	waiting  *flight[K, V]
	limit    int
	children []worker[K, V]
}

type pool[K comparable, V any] struct {
	mu     sync.Mutex // protects pending, active and wait edges
	active map[K]*flight[K, V]
	cancel context.CancelCauseFunc
}

type flight[K comparable, V any] struct {
	owner *worker[K, V]
	done  chan struct{} // allocated only on contention
}

func (r *revision[K, V]) parallel(roots []K, out []V, limit int) error {
	ctx, cancel := context.WithCancelCause(r.ctx)
	defer cancel(nil)
	r.ctx = ctx
	r.pending = make(map[K]*result[K, V])
	p := &pool[K, V]{active: make(map[K]*flight[K, V]), cancel: cancel}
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
func (w *worker[K, V]) run(count int, task func(*worker[K, V], int) error) error {
	if count == 1 {
		return task(w, 0)
	}
	n := min(count, w.limit)
	children := make([]worker[K, V], n)
	for i := range children {
		budget := w.limit / n
		if i < w.limit%n {
			budget++
		}
		children[i] = worker[K, V]{revision: w.revision, pool: w.pool, limit: budget}
	}
	w.pool.mu.Lock()
	w.children = children
	w.pool.mu.Unlock()
	var next atomic.Int64
	work := func(child *worker[K, V]) {
		for {
			i := int(next.Add(1) - 1)
			if i >= count {
				return
			}
			if err := task(child, i); err != nil {
				w.pool.cancel(err)
				return
			}
		}
	}
	var wg sync.WaitGroup
	for i := 1; i < n; i++ {
		wg.Go(func() { work(&children[i]) })
	}
	work(&children[0])
	wg.Wait()
	w.pool.mu.Lock()
	w.children = nil
	w.pool.mu.Unlock()
	return context.Cause(w.ctx)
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

func (w *worker[K, V]) shared(k K, n *node[K, V]) (*result[K, V], error) {
	p := w.pool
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
		return v, context.Cause(w.ctx)
	}
	if err := context.Cause(w.ctx); err != nil {
		p.mu.Unlock()
		return nil, err
	}
	f := &flight[K, V]{owner: w}
	p.active[k] = f
	p.mu.Unlock()

	v, err := w.resolve(k, n)
	if err != nil {
		p.cancel(err)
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
	return v, err
}
