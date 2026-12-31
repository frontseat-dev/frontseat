package dice

import (
	"context"
	"crypto/sha256"
	"errors"
	"reflect"
	"slices"
	"strings"
	"sync"
	"time"
)

// PageStore holds immutable encoded values by SHA-256. The caller owns its
// lifetime. Calls may overlap, including Get and Put for the same digest.
// Publish complete values atomically and honor cancellation.
// Keep supplied pages available until their last reader closes. A missing
// computed result can be recomputed, but a lost assertion fails its read.
type PageStore interface {
	Put(context.Context, [32]byte, []byte) error
	Get(context.Context, [32]byte) ([]byte, error)
}

// ValueCodec lets a Key opt its results into PageOut. Decoding a successful
// encoding must produce an interchangeable value. Codecs may run concurrently.
// EncodeValue can return errors.ErrUnsupported to keep a key resident for
// its retained lifetime, including subsequent edits. Other errors abort
// the entire page-out batch without changing any graph entries.
type ValueCodec[T any] interface {
	EncodeValue(T) ([]byte, error)
	DecodeValue([]byte) (T, error)
}

// AlwaysUnequal lets a key skip loading an old page for equality comparison.
// When AlwaysUnequal returns true, Equal must already return false for every
// pair of values. This hint never replaces the resident comparison.
type AlwaysUnequal interface {
	AlwaysUnequal() bool
}

// PagingStatus describes the latest published graph. TotalNodes includes
// injected inputs. Other counts cover ordinary keys, including overrides.
// Candidates are clean, persistent values with a codec whose keys have
// never paged out or declined encoding while retained.
type PagingStatus struct {
	TotalNodes, Resident, PagedOut, Candidates int
	ByType                                     []PagingTypeStatus
	IO                                         PagingIO
}

// PagingTypeStatus counts values of a single key type.
type PagingTypeStatus struct {
	KeyType            string
	Resident, PagedOut int
}

// PagingIO counts encoded bytes transferred by successful Get and Put calls
// over the engine lifetime, including bytes that later fail validation. Only
// successful hydrations count towards the three page-in phases. A value
// with no dependencies loads directly (Match). Otherwise the worker loads
// it after validating its dependencies or to compare a recomputed value.
type PagingIO struct {
	BytesWritten, BytesRead                          uint64
	Match, AfterDependencyValidation, AfterRecompute uint64
}

// Loaders retain only these counters, never the engine or its active graphs.
type pagingMetrics struct {
	writer sync.Mutex
	mu     sync.Mutex
	io     PagingIO
	byType map[string]PageInMetrics
}

// PagingStatus takes a snapshot even while transactions are active. Types
// are ordered by descending total count, breaking ties by key type name.
func (e *Engine[I]) PagingStatus() PagingStatus {
	e.mu.Lock()
	g := e.graph
	g.publish.Lock()
	status := PagingStatus{TotalNodes: g.nodeCount()}
	counts := make(map[string]PagingTypeStatus)
	for k, n := range g.allNodes() {
		if _, injectedKey := keyOf(k).(injected); injectedKey {
			continue
		}
		name, codec := k.(pageable).pageType()
		c := counts[name]
		c.KeyType = name
		if n.paged {
			c.PagedOut++
			status.PagedOut++
		} else {
			c.Resident++
			status.Resident++
			if codec && !n.keepResident && !n.transient && g.current(k, n) {
				status.Candidates++
			}
		}
		counts[name] = c
	}
	g.publish.Unlock()
	if m := e.paging; m != nil {
		m.mu.Lock()
		status.IO = m.io
		m.mu.Unlock()
	}
	e.mu.Unlock()
	status.ByType = make([]PagingTypeStatus, 0, len(counts))
	for _, c := range counts {
		status.ByType = append(status.ByType, c)
	}
	slices.SortFunc(status.ByType, func(a, b PagingTypeStatus) int {
		if d := b.Resident + b.PagedOut - (a.Resident + a.PagedOut); d != 0 {
			return d
		}
		return strings.Compare(a.KeyType, b.KeyType)
	})
	return status
}

type pagePhase uint8

const (
	pageMatch pagePhase = iota
	pageValidated
	pageRecomputed
)

// A dirty, paged node stores this loader in place of its box. It captures
// the codec, key, store, digest, metrics and listener, never the old value.
type page func(context.Context, pagePhase) (any, bool)

type pageable interface {
	pageType() (string, bool)
	storePage(context.Context, PageStore, any, func(any, error), *pagingMetrics) (page, error)
}

func (q query[I, T, K]) pageType() (string, bool) {
	_, ok := any(q.k).(ValueCodec[T])
	return reflect.TypeFor[K]().String(), ok
}

func (q query[I, T, K]) storePage(ctx context.Context, store PageStore, value any, failed func(any, error), m *pagingMetrics) (page, error) {
	codec, ok := any(q.k).(ValueCodec[T])
	if !ok {
		return nil, nil
	}
	data, err := codec.EncodeValue(value.(box[T]).value)
	if errors.Is(err, errors.ErrUnsupported) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	if err := store.Put(ctx, sum, data); err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.io.BytesWritten += uint64(len(data))
	m.mu.Unlock()
	return func(ctx context.Context, phase pagePhase) (any, bool) {
		if phase == pageRecomputed {
			if k, ok := any(q.k).(AlwaysUnequal); ok && k.AlwaysUnequal() {
				return nil, false
			}
		}
		var v T
		start := time.Now()
		data, err := store.Get(ctx, sum)
		if err == nil {
			sample := pageInSample{fetch: time.Since(start), bytes: uint64(len(data))}
			if sha256.Sum256(data) != sum {
				err = errors.New("dice page digest mismatch")
			} else {
				start = time.Now()
				if measured, ok := codec.(MeasuredValueCodec[T]); ok {
					v, sample.restored, err = measured.DecodeValueMeasured(data)
				} else {
					v, err = codec.DecodeValue(data)
				}
				sample.decode = time.Since(start)
			}
			keyType, _ := q.pageType()
			m.recordRead(keyType, phase, sample, err)
		}
		if err == nil {
			return box[T]{v}, true
		}
		if failed != nil && ctx.Err() == nil {
			failed(q.k, err)
		}
		return nil, false
	}, nil
}

type pageCandidate[I any] struct {
	key               dependency[I]
	node              *node[dependency[I], any]
	changed, verified uint64
	value             any
	load              page
}

// PageOut starts on an idle head. It writes immutable computed values outside
// the engine lock. If a transaction starts during serialization, only a
// closed candidate still awaiting validation can be evicted. Workers keep
// their original instance. A nil store is a no-op.
// InjectedKey inputs stay resident. A computed key supplied by ChangedTo
// can page out. It must be restored from storage or its read fails.
// On a write failure the graph is unchanged. A later read failure calls
// failed(key, err) from the worker, if supplied, then recomputes ordinary results.
// The listener may be called concurrently and must not block the worker.
func (e *Engine[I]) PageOut(ctx context.Context, store PageStore, failed func(any, error)) (int, error) {
	if store == nil {
		return 0, nil
	}
	batch, metrics, err := e.beginPageOut(ctx)
	if err != nil {
		return 0, err
	}
	defer metrics.writer.Unlock()
	for i := range batch {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		c := &batch[i]
		c.load, err = c.key.(pageable).storePage(ctx, store, c.value, failed, metrics)
		if err != nil {
			return 0, err
		}
	}
	return e.installPages(ctx, batch)
}

func (e *Engine[I]) beginPageOut(ctx context.Context) ([]pageCandidate[I], *pagingMetrics, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.active != nil {
		return nil, nil, errors.New("dice paging requires an idle graph")
	}
	g := e.graph
	if err := g.enablePaging(ctx); err != nil {
		return nil, nil, err
	}
	batch := make([]pageCandidate[I], 0, len(g.pages.candidates.keys))
	for k := range g.pages.candidates.keys {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		if n := g.node(k); g.current(k, n) {
			batch = append(batch, pageCandidate[I]{key: k, node: n, changed: n.changed, verified: n.verified, value: n.value})
		}
	}
	if e.paging == nil {
		e.paging = new(pagingMetrics)
	}
	if !e.paging.writer.TryLock() {
		return nil, nil, errors.New("dice page-out already in progress")
	}
	return batch, e.paging, nil
}

func (e *Engine[I]) installPages(ctx context.Context, batch []pageCandidate[I]) (int, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	g := e.graph
	g.publish.Lock()
	defer g.publish.Unlock()
	live := e.active != nil
	if live && (g.pages == nil || g.shared) {
		return 0, ctx.Err()
	}
	keys := make([]dependency[I], 0, len(batch))
	// A node can be overwritten in place. Require both the original slot
	// and the exact publication, even if a later result compared equal.
	for _, c := range batch {
		n := g.node(c.key)
		if n != c.node || n.changed != c.changed || n.verified != c.verified || n.keepResident {
			continue
		}
		if live {
			// Never invalidate an active transaction. Only swap an already
			// closed claim, without changing its certificate or its consumers.
			if n.asserted != nil || g.core.candidateAt(c.key, g.core.tip()) == nil {
				continue
			}
		} else if !g.current(c.key, n) {
			continue
		}
		batch[len(keys)] = c
		keys = append(keys, c.key)
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if len(keys) == 0 {
		return 0, nil
	}
	g.ownIndex()
	// Only computed values need dependency validation. Assertions remain
	// current and can only be restored from their pages.
	computed := keys[:0]
	evicted := 0
	var assertions map[*any]*any
	var readers map[dependency[I]]struct{}
	for i, k := range keys {
		n := g.writable(k)
		if live {
			// A validator may have captured the resident pointer before this swap.
			replacement := *n
			n = &replacement
			g.putNode(k, n)
		}
		n.keepResident = true
		if batch[i].load == nil {
			// The codec declined this exact value. Its dependents remain valid.
			g.indexPage(k, n)
			continue
		}
		n.value, n.paged = batch[i].load, true
		evicted++
		g.indexPage(k, n)
		if live {
			continue
		}
		n.first, n.last = 0, len(n.deps)
		if n.asserted == nil {
			computed = append(computed, k)
			continue
		}
		if assertions == nil {
			assertions = make(map[*any]*any)
			readers = make(map[dependency[I]]struct{})
		}
		handle := n.value
		assertions[n.asserted] = &handle
		n.asserted = &handle
		for user := range n.users {
			readers[user] = struct{}{}
		}
	}
	if len(computed) > 0 {
		g.core.closeKeys(g.core.tip().branch, computed, nil, g.visitConsumers)
	}
	// Repeated reads can share an assertion. Copy each affected dependency
	// list once, leaving the edges of older snapshots untouched.
	for user := range readers {
		n := g.writable(user)
		n.deps = slices.Clone(n.deps)
		for i, d := range n.deps {
			if handle := assertions[d.asserted]; handle != nil {
				n.deps[i].asserted = handle
			}
		}
	}
	return evicted, nil
}

// Only graphs with paging enabled can replace a slot while a batch is
// reading. Hold publication for the lookup alone, never during user code.
func (g *Graph[K, V]) lookupNode(k K) *node[K, V] {
	if g.pages == nil {
		return g.node(k)
	}
	g.publish.Lock()
	defer g.publish.Unlock()
	return g.node(k)
}

func (n *node[K, V]) hydrate(ctx context.Context, phase pagePhase) (*result[K, V], bool) {
	v, ok := any(n.value).(page)(ctx, phase)
	if !ok {
		return nil, false
	}
	resident := n.result
	resident.value = v.(V)
	if resident.asserted != nil {
		resident.asserted = &resident.value
	}
	return &resident, true
}

// As in Buck2's epoch worker, restore a comparison candidate only when
// the new computation read the same keys in the same order and parallel
// groups, ignoring revisions.
func (n *node[K, V]) comparePage(ctx context.Context, k K, next *result[K, V], equal func(K, V, V) bool) error {
	if next.transient || len(n.deps) != len(next.deps) || !slices.Equal(n.joins, next.joins) {
		return nil
	}
	for i, dep := range n.deps {
		if dep.key != next.deps[i].key {
			return nil
		}
	}
	old, ok := any(n.value).(page)(ctx, pageRecomputed)
	if err := ctx.Err(); err != nil {
		return err
	}
	if ok && equal(k, old.(V), next.value) {
		next.value, next.changed = old.(V), n.changed
	}
	return nil
}
