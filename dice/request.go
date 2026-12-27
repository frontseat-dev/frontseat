package dice

import "context"

// A request counts callers of one root in a transaction. Dependency
// sharing inside an evaluation remains the graph worker's responsibility.
type request struct {
	waiters int
	cancel  context.CancelFunc
	done    chan struct{}
	value   any
	err     error
}

// ComputeContext lets a caller stop waiting for a transaction root.
// The computation uses the transaction's context and values. Its last
// caller cancels and joins it before releasing the input snapshot.
func ComputeContext[I, T any, K Key[I, T]](ctx context.Context, tx *Transaction[I], k K) (T, error) {
	v, err := tx.request(ctx, query[I, T, K]{k})
	return unpack[T](v, err)
}

func (tx *Transaction[I]) request(ctx context.Context, key dependency[I]) (any, error) {
	tx.life.RLock()
	defer tx.life.RUnlock()
	if tx.graph == nil {
		return nil, ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := tx.ctx.Err(); err != nil {
		return nil, err
	}
	// Serve clean values without creating a task. Never wait here: the
	// caller may need to register interest in a root already computing.
	g := tx.graph
	select {
	case g.gate <- struct{}{}:
		if n := g.nodes[key]; n != nil && !n.dirty {
			v := n.value
			g.leave()
			return v, nil
		}
		g.leave()
	default:
	}

	tx.mu.Lock()
	r := tx.requests[key]
	if r == nil {
		work, cancel := context.WithCancel(tx.ctx)
		r = &request{cancel: cancel, done: make(chan struct{})}
		if tx.requests == nil {
			tx.requests = make(map[dependency[I]]*request)
		}
		tx.requests[key] = r
		go tx.runRequest(work, key, r)
	}
	r.waiters++
	tx.mu.Unlock()

	select {
	case <-r.done:
		return r.value, r.err
	case <-ctx.Done():
		tx.mu.Lock()
		r.waiters--
		last := r.waiters == 0
		if last && tx.requests[key] == r {
			delete(tx.requests, key)
		}
		tx.mu.Unlock()
		if last {
			r.cancel()
			<-r.done
		}
		return nil, ctx.Err()
	}
}

func (tx *Transaction[I]) runRequest(ctx context.Context, key dependency[I], r *request) {
	defer r.cancel()
	g := tx.graph
	r.err = g.enter(ctx)
	if r.err == nil {
		// Retire the request before another lookup enters this graph.
		defer g.leave()
		var values []any
		values, r.err = tx.evaluateLocked(ctx, []dependency[I]{key}, 1)
		if r.err == nil {
			r.value = values[0]
		}
	}
	tx.mu.Lock()
	if tx.requests[key] == r {
		delete(tx.requests, key)
	}
	close(r.done)
	tx.mu.Unlock()
}
