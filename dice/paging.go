package dice

import (
	"context"
	"crypto/sha256"
	"errors"
)

// PageStore holds immutable encoded values by SHA-256. The caller owns its
// lifetime. Concurrent Gets may use the same digest and must honor cancellation.
// Missing or damaged pages cost recomputation, never a missing build input.
type PageStore interface {
	Put(context.Context, [32]byte, []byte) error
	Get(context.Context, [32]byte) ([]byte, error)
}

// ValueCodec lets a Key opt its results into PageOut. Decoding a successful
// encoding must produce an interchangeable value. Codecs may run concurrently.
type ValueCodec[T any] interface {
	EncodeValue(T) ([]byte, error)
	DecodeValue([]byte) (T, error)
}

// A dirty, paged node stores this loader in place of its box. It captures
// only the key, the store, the digest and the listener, never the old value.
type page func(context.Context) (any, bool)

type pageable interface {
	storePage(context.Context, PageStore, any, func(any, error)) (page, error)
}

func (q query[I, T, K]) storePage(ctx context.Context, store PageStore, value any, failed func(any, error)) (page, error) {
	codec, ok := any(q.k).(ValueCodec[T])
	if !ok {
		return nil, nil
	}
	data, err := codec.EncodeValue(value.(box[T]).value)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	if err := store.Put(ctx, sum, data); err != nil {
		return nil, err
	}
	return func(ctx context.Context) (any, bool) {
		data, err := store.Get(ctx, sum)
		if err == nil && sha256.Sum256(data) != sum {
			err = errors.New("dice page digest mismatch")
		}
		if err == nil {
			var v T
			v, err = codec.DecodeValue(data)
			if err == nil {
				return box[T]{v}, true
			}
		}
		if failed != nil && ctx.Err() == nil {
			failed(q.k, err)
		}
		return nil, false
	}, nil
}

// PageOut replaces clean computed values in the idle head with references
// to caller-provided storage. Supplied inputs always stay resident. The store
// and codecs must not call back into the engine while it is paging out.
// On a write failure the graph is unchanged. A later read failure calls
// failed(key, err) from the worker, if supplied, then recomputes the key.
// The listener may be called concurrently and must not block the worker.
func (e *Engine[I]) PageOut(ctx context.Context, store PageStore, failed func(any, error)) (int, error) {
	if store == nil {
		return 0, errors.New("dice paging requires storage")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.active != nil {
		return 0, errors.New("dice paging requires an idle graph")
	}
	g := e.graph
	var keys []dependency[I]
	var pages []page
	for k, n := range g.nodes {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if n.dirty || n.transient || n.asserted != nil {
			continue
		}
		p, ok := k.(pageable)
		if !ok {
			continue
		}
		load, err := p.storePage(ctx, store, n.value, failed)
		if err != nil {
			return 0, err
		}
		if load != nil {
			keys = append(keys, k)
			pages = append(pages, load)
		}
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	// Reuse the graph's normal validation path. Only a successful load
	// preserves the value revision. When a load fails, the old value is
	// unavailable for equality and its consumers must see the new revision.
	g.invalidate(keys)
	for i, k := range keys {
		n := g.writable(k)
		n.value, n.paged, n.force = pages[i], true, false
		n.first, n.last = 0, len(n.deps)
	}
	return len(keys), nil
}

func (n *node[K, V]) hydrate(ctx context.Context) (*result[K, V], bool) {
	v, ok := any(n.value).(page)(ctx)
	if !ok {
		return nil, false
	}
	resident := n.result
	resident.value = v.(V)
	return &resident, true
}
