// Copyright (c) Meta Platforms, Inc. and affiliates.
// Adapted from Buck2 903bfd7a61 dice/dice/src/epoch/tests/page_out.rs
// under the MIT license in compare/LICENSE-MIT.

package dice

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type countedPages struct {
	diskPages
	reads atomic.Int32
}

func (s *countedPages) Get(ctx context.Context, id [32]byte) ([]byte, error) {
	s.reads.Add(1)
	return s.diskPages.Get(ctx, id)
}

type pageInput struct {
	InjectedKey[*pageCalls, uint64]
	id uint64
}

func (pageInput) Equal(a, b uint64) bool { return a == b }

type pageGate struct{ started, release chan struct{} }
type pageModulo struct{ gate *pageGate }

func (m pageModulo) Compute(c *Computations[*pageCalls]) (uint64, error) {
	v, err := Compute(c, pageInput{})
	if m.gate != nil && v != 1 {
		close(m.gate.started)
		select {
		case <-m.gate.release:
		case <-c.Done():
			return 0, c.Err()
		}
	}
	return v % 2, err
}
func (pageModulo) Equal(a, b uint64) bool { return a == b }

type deferredPage struct {
	numberKey
	gate *pageGate
}

func (k deferredPage) Compute(c *Computations[*pageCalls]) (uint64, error) {
	c.Input.computed.Add(1)
	switch k.id {
	case 0:
		return Compute(c, pageModulo{k.gate})
	case 1:
		v, err := Compute(c, pageInput{})
		return v % 2, err
	case 2:
		selector, err := Compute(c, pageInput{id: 1})
		if err != nil {
			return 0, err
		}
		return Compute(c, pageInput{id: selector + 2})
	default:
		panic("unknown deferred key")
	}
}

type pageObserver struct{ key deferredPage }

func (k pageObserver) Compute(c *Computations[*pageCalls]) (uint64, error) {
	c.Input.consumed.Add(1)
	v, err := Compute(c, k.key)
	return v * 10, err
}
func (pageObserver) Equal(a, b uint64) bool { return a == b }

type pageCase struct {
	engine *Engine[*pageCalls]
	store  *countedPages
	pageCalls
}

func newPageCase(t *testing.T) *pageCase {
	return &pageCase{engine: NewEngine[*pageCalls](), store: &countedPages{diskPages: diskPages(t.TempDir())}}
}

func (s *pageCase) update(t *testing.T, first uint64, values ...uint64) *Transaction[*pageCalls] {
	t.Helper()
	u := s.engine.Updater(&s.pageCalls)
	for i, v := range values {
		if err := ChangedTo(u, pageInput{id: first + uint64(i)}, v); err != nil {
			t.Fatal(err)
		}
	}
	tx, err := u.Commit(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tx.Close)
	return tx
}

func (s *pageCase) evict(t *testing.T, want int) {
	t.Helper()
	if n, err := s.engine.PageOut(t.Context(), s.store, nil); err != nil || n != want {
		t.Fatalf("paged %d, want %d: %v", n, want, err)
	}
}

func (s *pageCase) counts(t *testing.T, computed, consumed, reads int32) {
	t.Helper()
	if a, b, c := s.computed.Load(), s.consumed.Load(), s.store.reads.Load(); a != computed || b != consumed || c != reads {
		t.Fatalf("computations, consumers, reads = %d,%d,%d, want %d,%d,%d", a, b, c, computed, consumed, reads)
	}
}

func checkPage[K Key[*pageCalls, uint64]](t *testing.T, tx *Transaction[*pageCalls], k K, want uint64) {
	t.Helper()
	if v, err := Compute(tx, k); err != nil || v != want {
		t.Fatalf("got %d, want %d: %v", v, want, err)
	}
}

func TestBuck2EpochPageEqualRecompute(t *testing.T) {
	s := newPageCase(t)
	k := pageObserver{deferredPage{numberKey: numberKey{id: 1}}}
	tx := s.update(t, 0, 1)
	checkPage(t, tx, k, 10)
	tx.Close()
	s.evict(t, 1)
	checkPage(t, s.update(t, 0, 3), k, 10)
	s.counts(t, 2, 1, 1)
	s.checkIO(t, PagingIO{BytesWritten: 8, BytesRead: 8, AfterRecompute: 1})
}

func TestBuck2EpochPageFailedComparison(t *testing.T) {
	s := newPageCase(t)
	k := pageObserver{deferredPage{numberKey: numberKey{id: 1, fail: true}}}
	tx := s.update(t, 0, 1)
	checkPage(t, tx, k, 10)
	id := query[*pageCalls, uint64, deferredPage]{k.key}
	original := tx.graph.node(id).changed
	tx.Close()
	s.evict(t, 1)
	// Same result, but without a readable old value there is no evidence
	// of equality. Publish a fresh revision and re-evaluate the observer.
	tx = s.update(t, 0, 3)
	checkPage(t, tx, k, 10)
	if tx.graph.node(id).changed == original {
		t.Fatal("failed comparison preserved a revision")
	}
	tx.Close()
	checkPage(t, s.update(t, 0), k, 10)
	s.counts(t, 2, 2, 1)
	s.checkIO(t, PagingIO{BytesWritten: 8, BytesRead: 8})
}

func TestBuck2EpochPageSelectorChanged(t *testing.T) {
	s := newPageCase(t)
	k := deferredPage{numberKey: numberKey{id: 2}}
	tx := s.update(t, 1, 0, 7, 7)
	checkPage(t, tx, k, 7)
	tx.Close()
	s.evict(t, 1)
	tx = s.update(t, 1, 1)
	checkPage(t, tx, k, 7)
	s.counts(t, 2, 0, 0)
	s.checkIO(t, PagingIO{BytesWritten: 8})
	tx.Close()
	checkPage(t, s.update(t, 3, 9), k, 9)
	s.counts(t, 3, 0, 0)
}

type pageJoin struct{ numberKey }

func (pageJoin) Compute(c *Computations[*pageCalls]) (uint64, error) {
	c.Input.computed.Add(1)
	parallel, err := Compute(c, pageInput{})
	if err != nil {
		return 0, err
	}
	keys := []pageInput{{id: 1}, {id: 2}}
	if parallel != 0 {
		values, err := ComputeJoin(c, keys)
		if err != nil {
			return 0, err
		}
		return values[0] + values[1], nil
	}
	a, err := Compute(c, keys[0])
	if err != nil {
		return 0, err
	}
	b, err := Compute(c, keys[1])
	return a + b, err
}

// Buck2 deps/graph.rs compares the series-parallel structure even when
// dependency keys are identical and appear in the same order.
func TestPagingJoinStructureChanged(t *testing.T) {
	s := newPageCase(t)
	tx := s.update(t, 0, 0, 2, 3)
	checkPage(t, tx, pageJoin{}, 5)
	tx.Close()
	s.evict(t, 1)
	checkPage(t, s.update(t, 0, 1), pageJoin{}, 5)
	s.counts(t, 2, 0, 0)
}

func TestBuck2EpochPageHydrate(t *testing.T) {
	store := &countedPages{diskPages: diskPages(t.TempDir())}
	k := numberKey{id: 7}
	e, in := pageNumber(t, k, store, nil)
	checkPage(t, pageTx(t, e, in), k, 700)
	if in.computed.Load() != 1 || store.reads.Load() != 1 {
		t.Fatalf("computed %d, reads %d", in.computed.Load(), store.reads.Load())
	}
}

func TestBuck2EpochPageStaysResident(t *testing.T) {
	s := newPageCase(t)
	k := numberKey{id: 3}
	tx := s.update(t, 0)
	checkPage(t, tx, k, 300)
	id := query[*pageCalls, uint64, numberKey]{k}
	original := tx.graph.node(id).changed
	tx.Close()
	s.evict(t, 1)
	for range 6 {
		tx = s.update(t, 0)
		checkPage(t, tx, k, 300)
		if tx.graph.node(id).changed != original || s.engine.PagingStatus().PagedOut != 0 {
			t.Fatal("hydration lost the resident revision")
		}
		tx.Close()
		s.counts(t, 1, 0, 1)
	}
	s.evict(t, 0)
	s.checkIO(t, PagingIO{BytesWritten: 8, BytesRead: 8, Match: 1})
}

func TestBuck2EpochPageUnchangedDependency(t *testing.T) {
	s := newPageCase(t)
	k := deferredPage{}
	tx := s.update(t, 0, 1)
	checkPage(t, tx, k, 1)
	tx.Close()
	s.evict(t, 1)
	checkPage(t, s.update(t, 0, 3), k, 1)
	s.counts(t, 1, 0, 1)
	s.checkIO(t, PagingIO{BytesWritten: 8, BytesRead: 8, AfterDependencyValidation: 1})
}

func TestBuck2EpochPageValidationBeforeDemand(t *testing.T) {
	s := newPageCase(t)
	k := pageObserver{deferredPage{}}
	tx := s.update(t, 0, 1)
	checkPage(t, tx, k, 10)
	tx.Close()
	s.evict(t, 1)
	tx = s.update(t, 0, 3)
	checkPage(t, tx, k, 10)
	s.counts(t, 1, 1, 1)
	checkPage(t, tx, k.key, 1)
	s.counts(t, 1, 1, 1)
}

type residentNumber uint64

func (k residentNumber) Compute(c *Computations[*pageCalls]) (uint64, error) {
	c.Input.consumed.Add(1)
	return uint64(k) * 7, nil
}
func (residentNumber) Equal(a, b uint64) bool { return a == b }

func TestBuck2EpochPageNoCodec(t *testing.T) {
	s := newPageCase(t)
	tx := s.update(t, 0)
	checkPage(t, tx, residentNumber(5), 35)
	tx.Close()
	s.evict(t, 0)
	checkPage(t, s.update(t, 0), residentNumber(5), 35)
	s.counts(t, 0, 1, 0)
}

func TestBuck2EpochPageWithoutStorage(t *testing.T) {
	s := newPageCase(t)
	tx := s.update(t, 0)
	k := numberKey{id: 7}
	checkPage(t, tx, k, 700)
	tx.Close()
	if n, err := s.engine.PageOut(t.Context(), nil, nil); n != 0 || err != nil {
		t.Fatal(n, err)
	}
	checkPage(t, s.update(t, 0), k, 700)
	s.counts(t, 1, 0, 0)
}

func (s *pageCase) checkIO(t *testing.T, want PagingIO) {
	t.Helper()
	if got := s.engine.PagingStatus().IO; got != want {
		t.Fatalf("paging IO %+v, want %+v", got, want)
	}
}

func TestBuck2EpochPageResidentCounts(t *testing.T) {
	s := newPageCase(t)
	tx := s.update(t, 0)
	checkPage(t, tx, numberKey{id: 1}, 100)
	checkPage(t, tx, numberKey{id: 2}, 200)
	checkPage(t, tx, residentNumber(9), 63)
	tx.Close()
	check := func(wantPaged int) {
		t.Helper()
		got := s.engine.PagingStatus()
		want := []PagingTypeStatus{
			{KeyType: "dice.numberKey", Resident: 2 - wantPaged, PagedOut: wantPaged},
			{KeyType: "dice.residentNumber", Resident: 1},
		}
		if got.TotalNodes != 3 || got.Resident != 3-wantPaged || got.PagedOut != wantPaged || got.Candidates != 2-wantPaged || !slices.Equal(got.ByType, want) {
			t.Fatalf("status %+v, want %d pages and types %+v", got, wantPaged, want)
		}
	}
	check(0)
	s.evict(t, 2)
	check(2)
	s.checkIO(t, PagingIO{BytesWritten: 16})
}

func TestBuck2EpochPageTypeOrder(t *testing.T) {
	s := newPageCase(t)
	tx := s.update(t, 0, 9)
	for _, i := range []uint64{1, 2} {
		checkPage(t, tx, residentNumber(i), 7*i)
		checkPage(t, tx, numberKey{id: i}, 100*i)
	}
	want := []PagingTypeStatus{{KeyType: "dice.numberKey", Resident: 2}, {KeyType: "dice.residentNumber", Resident: 2}}
	for range 10 {
		got := s.engine.PagingStatus()
		if got.TotalNodes != 5 || got.Resident != 4 || !slices.Equal(got.ByType, want) {
			t.Fatalf("status %+v, want types %+v", got, want)
		}
	}
	checkPage(t, tx, residentNumber(3), 21)
	if got := s.engine.PagingStatus().ByType; len(got) != 2 || got[0].KeyType != "dice.residentNumber" {
		t.Fatalf("largest type should come first: %+v", got)
	}
}

func TestPagingStatusDuringParallelLoad(t *testing.T) {
	s := newPageCase(t)
	tx := s.update(t, 0)
	keys := make([]numberKey, 32)
	for i := range keys {
		keys[i].id = uint64(i)
		checkPage(t, tx, keys[i], uint64(i)*100)
	}
	tx.Close()
	s.evict(t, len(keys))
	tx = s.update(t, 0)
	done := make(chan error, 1)
	go func() { _, err := ComputeMany(tx, keys, 4); done <- err }()
	for range keys {
		got := s.engine.PagingStatus()
		if got.Resident+got.PagedOut != len(keys) || got.IO.BytesRead != 8*got.IO.Match {
			t.Fatalf("inconsistent snapshot: %+v", got)
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	s.checkIO(t, PagingIO{BytesWritten: 256, BytesRead: 256, Match: 32})
}

type unequalPage struct{ deferredPage }

func (unequalPage) Equal(a, b uint64) bool { return false }
func (unequalPage) AlwaysUnequal() bool    { return true }

func TestBuck2EpochPageAlwaysUnequal(t *testing.T) {
	s := newPageCase(t)
	k := unequalPage{deferredPage{numberKey: numberKey{id: 1}}}
	tx := s.update(t, 0, 1)
	checkPage(t, tx, k, 1)
	tx.Close()
	tx = s.update(t, 0, 2)
	checkPage(t, tx, k, 0)
	tx.Close()
	s.counts(t, 2, 0, 0)
	s.evict(t, 1)
	checkPage(t, s.update(t, 0, 5), k, 1)
	s.counts(t, 3, 0, 0)
}

type serializingPage struct {
	deferredPage
	serialization *pageGate
}

func (k serializingPage) EncodeValue(v uint64) ([]byte, error) {
	close(k.serialization.started)
	select {
	case <-k.serialization.release:
		return k.numberKey.EncodeValue(v)
	case <-time.After(5 * time.Second):
		return nil, errors.New("serialization blocked concurrent commit")
	}
}

func (s *pageCase) pausePageOut(t *testing.T, ctx context.Context, gate *pageGate) (serializingPage, func(int, error)) {
	t.Helper()
	serialization := &pageGate{make(chan struct{}), make(chan struct{})}
	k := serializingPage{deferredPage{gate: gate}, serialization}
	tx := s.update(t, 0, 1)
	checkPage(t, tx, k, 1)
	tx.Close()
	release := sync.OnceFunc(func() { close(serialization.release) })
	t.Cleanup(release)
	done := make(chan struct{})
	var n int
	var err error
	go func() {
		n, err = s.engine.PageOut(ctx, s.store, nil)
		close(done)
	}()
	select {
	case <-serialization.started:
	case <-done:
		t.Fatalf("serialization did not start: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("page-out blocked")
	}
	return k, func(want int, wantErr error) {
		t.Helper()
		release()
		select {
		case <-done:
			if n != want || !errors.Is(err, wantErr) {
				t.Fatalf("page-out returned %d, %v, want %d, %v", n, err, want, wantErr)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("page-out did not finish")
		}
	}
}

func TestBuck2EpochPageRacingReuse(t *testing.T) {
	for _, tc := range []struct {
		name        string
		request     bool
		input, want uint64
		calls       int32
	}{
		{"batch", false, 3, 1, 1}, {"request", true, 3, 1, 1},
		{"batch changed", false, 2, 0, 2}, {"request changed", true, 2, 0, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newPageCase(t)
			gate := &pageGate{make(chan struct{}), make(chan struct{})}
			k, finish := s.pausePageOut(t, t.Context(), gate)
			tx := s.update(t, 0, tc.input)
			release := sync.OnceFunc(func() { close(gate.release) })
			defer release()
			done := make(chan struct{})
			go func() {
				defer close(done)
				var v uint64
				var err error
				if tc.request {
					v, err = ComputeContext(t.Context(), tx, k)
				} else {
					v, err = Compute(tx, k)
				}
				if v != tc.want || err != nil {
					t.Errorf("got %d, want %d: %v", v, tc.want, err)
				}
			}()
			select {
			case <-gate.started:
			case <-done:
				t.Fatal("did not validate dependency")
			case <-time.After(10 * time.Second):
				t.Fatal("validation blocked")
			}
			// The worker owns its candidate, but the stored value can be evicted.
			finish(1, nil)
			if status := s.engine.PagingStatus(); status.PagedOut != 1 || status.IO.BytesWritten != 8 {
				t.Error(status)
			}
			release()
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("validation did not finish")
			}
			if status := s.engine.PagingStatus(); status.PagedOut != 0 || status.Candidates != 0 {
				t.Fatal(status)
			}
			tx.Close()
			checkPage(t, s.update(t, 0), k, tc.want)
			s.counts(t, tc.calls, 0, 0)
		})
	}
}

func TestBuck2EpochPageRacingRecompute(t *testing.T) {
	s := newPageCase(t)
	k, finish := s.pausePageOut(t, t.Context(), nil)
	tx := s.update(t, 0, 2)
	checkPage(t, tx, k, 0)
	tx.Close()
	finish(0, nil)
	if status := s.engine.PagingStatus(); status.PagedOut != 0 || status.IO.BytesWritten != 8 {
		t.Fatal(status)
	}
	checkPage(t, s.update(t, 0), k, 0)
	s.counts(t, 2, 0, 0)
}

func TestPagingCancelledSerializationInstallsNothing(t *testing.T) {
	s := newPageCase(t)
	tx := s.update(t, 0)
	checkPage(t, tx, numberKey{id: 7}, 700)
	tx.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	k, finish := s.pausePageOut(t, ctx, nil)
	cancel()
	finish(0, context.Canceled)
	if status := s.engine.PagingStatus(); status.PagedOut != 0 || status.Candidates != 2 {
		t.Fatal(status)
	}
	tx = s.update(t, 0)
	checkPage(t, tx, k, 1)
	checkPage(t, tx, numberKey{id: 7}, 700)
	s.counts(t, 2, 0, 0)
}

func TestPagingOnlyEvictsUnchangedCandidates(t *testing.T) {
	s := newPageCase(t)
	tx := s.update(t, 0)
	checkPage(t, tx, numberKey{id: 7}, 700)
	tx.Close()
	k, finish := s.pausePageOut(t, t.Context(), nil)
	tx = s.update(t, 0, 2)
	tx.Close()
	finish(1, nil)
	tx = s.update(t, 0)
	checkPage(t, tx, k, 0)
	s.counts(t, 3, 0, 0)
	checkPage(t, tx, numberKey{id: 7}, 700)
	s.counts(t, 3, 0, 1)
}

func TestPagingRejectsOverlappingWriter(t *testing.T) {
	s := newPageCase(t)
	k, finish := s.pausePageOut(t, t.Context(), nil)
	if n, err := s.engine.PageOut(t.Context(), s.store, nil); n != 0 || err == nil {
		t.Fatalf("overlapping writer: %d, %v", n, err)
	}
	finish(1, nil)
	checkPage(t, s.update(t, 0), k, 1)
	s.counts(t, 1, 0, 1)
}
