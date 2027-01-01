package dice

import (
	"context"
	"fmt"
	"runtime"
)

// Each active key has one worker. Roots and dependencies both count as
// waiters, so abandoning one root cannot cancel another's shared input.
type request[I any] struct {
	flight[dependency[I], any]
	waiters int
	drain   *requestDrain // last root reader owns cleanup until Close
	cancel  context.CancelFunc
	value   *result[dependency[I], any]
	err     error
}

// ComputeContext lets a caller stop waiting for a transaction root.
// Independent requests may compute concurrently. Inputs must support
// concurrent reads. Each successful key publishes independently, while
// ComputeMany remains an atomic batch.
func ComputeContext[I, T any, K Key[I, T]](ctx context.Context, tx *Transaction[I], k K) (T, error) {
	tx.life.RLock()
	defer tx.life.RUnlock()
	var zero T
	if err := tx.status(); err != nil {
		return zero, err
	}
	v, err := tx.request(ctx, tx, nil, query[I, T, K]{k})
	if stale := tx.status(); stale != nil {
		return zero, stale
	}
	if err != nil {
		return zero, err
	}
	return unpack[T](v.value, nil)
}

// admit returns with mu held on success. A batch has exclusive admission.
// Only one queued request waits for that batch at the graph gate. The
// others can cancel independently or join its admission when it opens.
func (s *snapshot[I]) admit(ctx, view context.Context) error {
	s.mu.Lock()
	for len(s.requests) == 0 {
		if wait := s.admitting; wait != nil {
			s.mu.Unlock()
			select {
			case <-wait:
				s.mu.Lock()
				continue
			case <-ctx.Done():
				return ctx.Err()
			case <-view.Done():
				return view.Err()
			}
		}
		select {
		case s.graph.gate <- struct{}{}:
		default:
			s.admitting = make(chan struct{})
			s.mu.Unlock()
			var err error
			select {
			case s.graph.gate <- struct{}{}:
			case <-ctx.Done():
				err = ctx.Err()
			case <-view.Done():
				err = view.Err()
			}
			s.mu.Lock()
			close(s.admitting)
			s.admitting = nil
			if err != nil {
				s.mu.Unlock()
				return err
			}
		}
		break
	}
	if err := ctx.Err(); err != nil || view.Err() != nil {
		if len(s.requests) == 0 {
			s.graph.leave()
		}
		s.mu.Unlock()
		if err != nil {
			return err
		}
		return view.Err()
	}
	return nil
}

// Concurrent requests share one admission to the graph. The first enters
// and the last leaves. Under mu we inspect nodes, link waits and publish
// results. User computation and all waits happen outside mu.
func (s *snapshot[I]) request(ctx context.Context, tx *Transaction[I], parent *worker[dependency[I], any], key dependency[I]) (*result[dependency[I], any], error) {
	view := ctx
	if tx != nil {
		// The root holds tx.life for the request. A reopened version
		// may reuse this graph, but has a distinct snapshot and epoch.
		if tx.snapshot != s {
			return nil, ErrClosed
		}
		view = tx.ctx
	}
	for {
		if err := s.admit(ctx, view); err != nil {
			return nil, err
		}
		g := s.graph
		n := g.lookupNode(key)
		if g.current(key, n) && !n.paged {
			g.requestPlaced(key, n)
			if len(s.requests) == 0 {
				g.leave()
			}
			s.mu.Unlock()
			return &n.result, nil
		}
		r := s.requests[key]
		start := r == nil
		if start {
			work, cancel := context.WithCancelCause(s.base)
			rev := &revision[dependency[I], any]{ctx: work, cancel: cancel, graph: g, number: g.revision + 1, compute: s.compute}
			w := &worker[dependency[I], any]{revision: rev, requestMu: &s.mu, limit: max(2, runtime.GOMAXPROCS(0))}
			rev.lookup = func(branch *worker[dependency[I], any], dep dependency[I]) (*result[dependency[I], any], error) {
				return s.request(branch.ctx, nil, branch, dep)
			}
			r = &request[I]{cancel: func() { cancel(nil) }}
			r.owner, r.done = w, make(chan struct{})
			if s.requests == nil {
				s.requests = make(map[dependency[I]]*request[I])
			}
			s.requests[key] = r
		} else if r.waiters == 0 {
			// The last reader cancelled this computation. Drain it before retrying.
			s.mu.Unlock()
			select {
			case <-r.done:
				continue
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-view.Done():
				return nil, view.Err()
			}
		} else if parent != nil && r.owner.reaches(parent, make(map[*worker[dependency[I], any]]bool)) {
			s.mu.Unlock()
			return nil, fmt.Errorf("%w at %v", ErrCycle, key)
		}
		if parent != nil {
			parent.waiting = &r.flight
		}
		r.waiters++
		s.mu.Unlock()
		if start {
			g.options.spawn(func() { s.runRequest(key, n, r) })
		}
		var err error
		select {
		case <-r.done:
		case <-ctx.Done():
			err = ctx.Err()
		case <-view.Done():
			err = view.Err()
		}
		s.mu.Lock()
		if parent != nil {
			parent.waiting = nil
		}
		r.waiters--
		last := err != nil && r.waiters == 0 && r.owner != nil
		if last && tx != nil {
			// Transfer cleanup while the caller still holds the view's read
			// lock. A retry waits on done, even if this caller has returned.
			tx.drain.pending.Add(1)
			tx.drain.workers.Add(1)
			r.drain = &tx.drain
		}
		s.mu.Unlock()
		if err == nil {
			return r.value, r.err
		}
		if last {
			r.cancel()
			if parent != nil {
				// Nested workers drain with their parent, which owns the
				// lifetime of the whole cancelled dependency chain.
				<-r.done
			}
		}
		return nil, err
	}
}

func (s *snapshot[I]) runRequest(key dependency[I], n *node[dependency[I], any], r *request[I]) {
	defer r.cancel()
	// A worker can terminate without returning a value (runtime.Goexit).
	// Always release the flight, its waiters and any pending Close.
	var value *result[dependency[I], any]
	err := context.Canceled
	defer func() { s.finishRequest(key, r, value, err) }()
	value, err = r.owner.resolve(key, n)
}

func (s *snapshot[I]) finishRequest(key dependency[I], r *request[I], value *result[dependency[I], any], err error) {
	w := r.owner
	s.mu.Lock()
	defer s.mu.Unlock()
	if err == nil {
		err = w.ctx.Err()
	}
	if err == nil && r.waiters > 0 {
		g := w.graph
		g.publish.Lock()
		g.ownIndex()
		g.revision++
		g.ensureNode(key)
		g.install(key, value, nil)
		g.publish.Unlock()
	}
	r.value, r.err = value, err
	r.owner = nil
	delete(s.requests, key)
	if len(s.requests) == 0 {
		s.graph.leave()
	}
	close(r.done)
	if r.drain != nil {
		r.drain.pending.Add(-1)
		r.drain.workers.Done()
	}
}
