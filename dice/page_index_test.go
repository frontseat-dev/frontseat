// Copyright (c) Meta Platforms, Inc. and affiliates.
// Adapted from Buck2 903bfd7a61 dice/dice/src/core/graph/tests.rs
// under the MIT license in compare/LICENSE-MIT.

package dice

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

type selectivePage struct{ numberKey }

func (k selectivePage) EncodeValue(v uint64) ([]byte, error) {
	switch v {
	case 200:
		return nil, fmt.Errorf("cannot encode: %w", errors.ErrUnsupported)
	case 300:
		return nil, errEncodePage
	}
	return k.numberKey.EncodeValue(v)
}

var errEncodePage = errors.New("page encoding failed")

func TestBuck2PageOutIndexTracksValues(t *testing.T) {
	s := newPageCase(t)
	e := s.engine
	counts := func(resident, paged, candidates int) {
		t.Helper()
		got := e.PagingStatus()
		if got.Resident != resident || got.PagedOut != paged || got.Candidates != candidates {
			t.Fatalf("unexpected status %+v", got)
		}
		if index := e.graph.pages; index != nil && (len(index.paged.keys) != paged || len(index.candidates.keys) != candidates) {
			t.Fatalf("index has %d pages, %d candidates", len(index.paged.keys), len(index.candidates.keys))
		}
	}
	tx := s.update(t, 0, 12)
	counts(0, 0, 0)
	a, b := numberKey{id: 1}, selectivePage{numberKey{id: 2}}
	checkPage(t, tx, a, 100)
	checkPage(t, tx, b, 200)
	tx.Close()
	counts(2, 0, 2)
	if e.graph.pages != nil {
		t.Fatal("ordinary computations or inspection enabled paging")
	}

	// As in the core test, evict only the first key.
	batch, m, err := e.beginPageOut(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	m.writer.Unlock()
	if len(batch) != 2 || e.graph.pages == nil {
		t.Fatal("expected two indexed candidates")
	}
	if keyOf(batch[0].key) != a {
		batch[0], batch[1] = batch[1], batch[0]
	}
	first := &batch[0]
	first.load, err = first.key.(pageable).storePage(t.Context(), s.store, first.value, nil, m)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := e.installPages(t.Context(), batch[:1]); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	counts(1, 1, 1)
	tx = s.update(t, 0)
	checkPage(t, tx, a, 100)
	tx.Close()
	counts(2, 0, 1)
	// A stale storage completion must not evict the rehydrated value.
	if n, err := e.installPages(t.Context(), batch[:1]); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	counts(2, 0, 1)
	s.evict(t, 0)
	counts(2, 0, 0)
	s.checkIO(t, PagingIO{BytesWritten: 8, BytesRead: 8, Match: 1})
	e.Updater(&s.pageCalls).Clear()
	counts(0, 0, 0)
	tx = s.update(t, 0)
	checkPage(t, tx, pageInput{}, 12)
	if e.graph.nodeCount() != 1 {
		t.Fatal("clear retained computed keys")
	}
	// Go knows at registration that a key without a codec cannot page.
	checkPage(t, tx, residentNumber(2), 14)
	tx.Close()
	s.evict(t, 0)
	counts(1, 0, 0)
}

func TestPagingCodecDeclineAndFailure(t *testing.T) {
	for _, fail := range []bool{true, false} {
		s := newPageCase(t)
		tx := s.update(t, 0)
		a, b := numberKey{id: 1}, selectivePage{numberKey{id: 2}}
		checkPage(t, tx, a, 100)
		checkPage(t, tx, b, 200)
		if fail {
			checkPage(t, tx, selectivePage{numberKey{id: 3}}, 300)
		}
		tx.Close()
		if fail {
			n, err := s.engine.PageOut(t.Context(), s.store, nil)
			status := s.engine.PagingStatus()
			if n != 0 || !errors.Is(err, errEncodePage) || status.PagedOut != 0 || status.Candidates != 3 {
				t.Fatal(n, err, status)
			}
			continue
		}
		s.evict(t, 1)
		if got := s.engine.PagingStatus(); got.PagedOut != 1 || got.Candidates != 0 {
			t.Fatal(got)
		}
		// Buck2's NonPageable state follows the retained key across edits.
		u := s.engine.Updater(&s.pageCalls)
		if err := ChangedTo(u, b, uint64(201)); err != nil {
			t.Fatal(err)
		}
		tx, err := u.Commit(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		checkPage(t, tx, b, 201)
		tx.Close()
		s.evict(t, 0)
	}
}

func TestPagingStaleDeclineDoesNotExcludeNewValue(t *testing.T) {
	s := newPageCase(t)
	k := selectivePage{numberKey{id: 2}}
	tx := s.update(t, 0)
	checkPage(t, tx, k, 200)
	tx.Close()
	batch, m, err := s.engine.beginPageOut(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	m.writer.Unlock()
	if len(batch) != 1 {
		t.Fatal(batch)
	}
	c := &batch[0]
	c.load, err = c.key.(pageable).storePage(t.Context(), s.store, c.value, nil, m)
	if err != nil || c.load != nil {
		t.Fatal("expected declined encoding", err)
	}
	u := s.engine.Updater(&s.pageCalls)
	if err := ChangedTo(u, k, uint64(201)); err != nil {
		t.Fatal(err)
	}
	tx, err = u.Commit(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	tx.Close()
	if n, err := s.engine.installPages(t.Context(), batch); n != 0 || err != nil {
		t.Fatal(n, err)
	}
	s.evict(t, 1)
	checkPage(t, s.update(t, 0), k, 201)
}

type pausedPageRead struct {
	diskPages
	pageGate
}

func (s *pausedPageRead) Get(ctx context.Context, id [32]byte) ([]byte, error) {
	close(s.started)
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.release:
		return s.diskPages.Get(ctx, id)
	}
}

func TestPagingStaleReadStaysInOriginalFork(t *testing.T) {
	store := &pausedPageRead{diskPages(t.TempDir()), pageGate{make(chan struct{}), make(chan struct{})}}
	k := numberKey{id: 7}
	e, in := pageNumber(t, k, store, nil)
	old := pageTx(t, e, in)
	release := sync.OnceFunc(func() { close(store.release) })
	defer release()
	done := make(chan struct{})
	go func() {
		defer close(done)
		if v, err := ComputeContext(t.Context(), old, k); v != 700 || err != nil {
			t.Errorf("old value %d: %v", v, err)
		}
	}()
	select {
	case <-store.started:
	case <-done:
		t.Fatal("did not request stale page")
	case <-time.After(10 * time.Second):
		t.Fatal("did not begin loading")
	}
	u := e.Updater(in)
	if err := ChangedTo(u, k, uint64(42)); err != nil {
		t.Fatal(err)
	}
	fresh, err := u.Commit(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	checkPage(t, fresh, k, 42)
	release()
	<-done
	old.Close()
	checkPage(t, fresh, k, 42)
	if status := e.PagingStatus(); status.PagedOut != 0 || status.Resident != 1 || status.Candidates != 0 {
		t.Fatal(status)
	}
}

func TestPageIndexSurvivesForkAndPrune(t *testing.T) {
	s := newPageCase(t)
	s.evict(t, 0)
	first := s.update(t, 0, 1)
	checkPage(t, first, numberKey{id: 1}, 100)
	second := s.update(t, 0, 2)
	checkPage(t, second, numberKey{id: 2}, 200)
	checkPage(t, first, numberKey{id: 3}, 300)
	a, b := first.graph.pages, second.graph.pages
	if a == b || len(a.candidates.keys) != 2 || len(b.candidates.keys) != 2 {
		t.Fatal("fork shared mutable candidates")
	}
	first.Close()
	second.Close()
	if err := Retain(t.Context(), s.engine, numberKey{id: 2}); err != nil {
		t.Fatal(err)
	}
	s.evict(t, 1)
	tx := s.update(t, 0)
	child := s.update(t, 0, 7)
	checkPage(t, child, numberKey{id: 4}, 400)
	if child.graph.pages.paged.owner != tx.graph.pages.paged.owner {
		t.Fatal("adding a candidate copied the unchanged page set")
	}
	checkPage(t, tx, numberKey{id: 2}, 200)
	if len(tx.graph.pages.paged.keys) != 0 || len(child.graph.pages.paged.keys) != 1 {
		t.Fatal("loading a page changed its sibling snapshot")
	}
	checkPage(t, child, numberKey{id: 2}, 200)
	s.counts(t, 4, 0, 2)
}
