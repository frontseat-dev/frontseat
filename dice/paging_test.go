package dice

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

type diskPages string

func (d diskPages) name(id [32]byte) string {
	return filepath.Join(string(d), fmt.Sprintf("%x", id))
}
func (d diskPages) Put(_ context.Context, id [32]byte, data []byte) error {
	f, err := os.CreateTemp(string(d), "page-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), d.name(id))
}
func (d diskPages) Get(_ context.Context, id [32]byte) ([]byte, error) {
	return os.ReadFile(d.name(id))
}

type pageCalls struct{ computed, consumed atomic.Int32 }
type numberKey struct {
	id   uint64
	fail bool
}

func (k numberKey) Compute(c *Computations[*pageCalls]) (uint64, error) {
	c.Input.computed.Add(1)
	return k.id * 100, nil
}
func (numberKey) Equal(a, b uint64) bool { return a == b }
func (numberKey) EncodeValue(v uint64) ([]byte, error) {
	return binary.BigEndian.AppendUint64(nil, v), nil
}

var errDecode = errors.New("simulated hydrate failure")

func (k numberKey) DecodeValue(data []byte) (uint64, error) {
	if k.fail {
		return 0, errDecode
	}
	return binary.BigEndian.Uint64(data), nil
}

type consumeNumber struct{ k numberKey }

func (k consumeNumber) Compute(c *Computations[*pageCalls]) (uint64, error) {
	c.Input.consumed.Add(1)
	v, err := Compute(c, k.k)
	return v + 1, err
}
func (consumeNumber) Equal(a, b uint64) bool { return a == b }

func pageTx(t *testing.T, e *Engine[*pageCalls], in *pageCalls) *Transaction[*pageCalls] {
	t.Helper()
	tx, err := e.Updater(in).Commit(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tx.Close)
	return tx
}

func pageNumber(t *testing.T, k numberKey, store PageStore, failed func(any, error)) (*Engine[*pageCalls], *pageCalls) {
	t.Helper()
	e, in := NewEngine[*pageCalls](), new(pageCalls)
	tx := pageTx(t, e, in)
	if v, err := Compute(tx, k); err != nil || v != 700 {
		t.Fatal(v, err)
	}
	tx.Close()
	if n, err := e.PageOut(t.Context(), store, failed); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	return e, in
}

// Buck2 dice_tests/src/paging.rs: failed_hydrate_of_paged_out_value_recomputes.
func TestBuck2FailedHydrateRecomputes(t *testing.T) {
	k := numberKey{7, true}
	e, in := pageNumber(t, k, diskPages(t.TempDir()), nil)
	tx := pageTx(t, e, in)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for range 2 {
		if v, err := ComputeContext(ctx, tx, k); err != nil || v != 700 {
			t.Fatal(v, err)
		}
	}
	if n := in.computed.Load(); n != 2 {
		t.Fatalf("computed %d times", n)
	}
}

// Buck2 dice_tests/src/paging.rs: failed_hydrate_reports_a_hydration_failed_event.
func TestBuck2HydrationFailedEvent(t *testing.T) {
	k := numberKey{7, true}
	var events atomic.Int32
	e, in := pageNumber(t, k, diskPages(t.TempDir()), func(got any, err error) {
		if got != k || !errors.Is(err, errDecode) {
			t.Errorf("event: %v %v", got, err)
		}
		events.Add(1)
	})
	tx := pageTx(t, e, in)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if v, err := ComputeContext(ctx, tx, k); err != nil || v != 700 {
		t.Fatal(v, err)
	}
	if n := events.Load(); n != 1 {
		t.Fatalf("received %d events", n)
	}
}

func TestPagingValidatesConsumers(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprint(fail), func(t *testing.T) {
			e, in := NewEngine[*pageCalls](), new(pageCalls)
			k := consumeNumber{numberKey{7, fail}}
			tx := pageTx(t, e, in)
			if v, err := Compute(tx, k); err != nil || v != 701 {
				t.Fatal(v, err)
			}
			store := diskPages(t.TempDir())
			if _, err := e.PageOut(t.Context(), store, nil); err == nil {
				t.Fatal("paged active graph")
			}
			tx.Close()
			if n, err := e.PageOut(t.Context(), store, nil); err != nil || n != 1 {
				t.Fatal(n, err)
			}
			tx = pageTx(t, e, in)
			if v, err := Compute(tx, k); err != nil || v != 701 {
				t.Fatal(v, err)
			}
			want := int32(1)
			if fail {
				want++
			}
			if a, b := in.computed.Load(), in.consumed.Load(); a != want || b != 1 {
				t.Fatalf("computations %d, consumers %d, want %d and 1", a, b, want)
			}
		})
	}
}

type heldPage struct {
	diskPages
	started chan struct{}
	reads   atomic.Int32
}

func (s *heldPage) Get(ctx context.Context, id [32]byte) ([]byte, error) {
	if s.reads.Add(1) == 1 {
		close(s.started)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return s.diskPages.Get(ctx, id)
}

func TestPagingCloseCancelsLoadAndRetryHydrates(t *testing.T) {
	k := numberKey{7, false}
	store := &heldPage{diskPages: diskPages(t.TempDir()), started: make(chan struct{})}
	e, in := pageNumber(t, k, store, func(_ any, err error) { t.Errorf("unexpected hydration error: %v", err) })
	blocked := pageTx(t, e, in)
	done := make(chan error, 1)
	go func() { _, err := ComputeContext(t.Context(), blocked, k); done <- err }()
	select {
	case <-store.started:
	case err := <-done:
		t.Fatalf("page was not requested: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("page read blocked before storage")
	}
	blocked.Close()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	tx := pageTx(t, e, in)
	got, err := ComputeMany(tx, []numberKey{k, k}, 2)
	if err != nil || len(got) != 2 || got[0] != 700 || got[1] != 700 || store.reads.Load() != 2 || in.computed.Load() != 1 {
		t.Fatalf("retry: values %v, error %v, reads %d, computations %d", got, err, store.reads.Load(), in.computed.Load())
	}
}

func TestPagingOverrideDoesNotReadReplacedValue(t *testing.T) {
	k := numberKey{7, true}
	e, in := pageNumber(t, k, diskPages(t.TempDir()), func(_ any, err error) { t.Errorf("replaced page read: %v", err) })
	u := e.Updater(in)
	ChangedTo(u, k, uint64(42))
	tx, err := u.Commit(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if v, err := Compute(tx, k); v != 42 || err != nil {
		t.Fatal(v, err)
	}
	tx.Close()
	if n, err := e.PageOut(t.Context(), diskPages(t.TempDir()), nil); n != 0 || err != nil {
		t.Fatalf("supplied computed key: %d pages, %v", n, err)
	}
}

func TestPagingCorruptBytesNeverReachDecoder(t *testing.T) {
	k := numberKey{7, false}
	store := diskPages(t.TempDir())
	var events atomic.Int32
	e, in := pageNumber(t, k, store, func(any, error) { events.Add(1) })
	files, err := os.ReadDir(string(store))
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
	// A truncated value would panic in numberKey.DecodeValue.
	if err := os.Truncate(filepath.Join(string(store), files[0].Name()), 1); err != nil {
		t.Fatal(err)
	}
	tx := pageTx(t, e, in)
	if v, err := Compute(tx, k); err != nil || v != 700 || events.Load() != 1 || in.computed.Load() != 2 {
		t.Fatalf("value %d, error %v, events %d, computations %d", v, err, events.Load(), in.computed.Load())
	}
}

// An input edit must take precedence over even a perfectly readable page.
type twice struct{ numberKey }

func (k twice) Compute(c *Computations[*pageCalls]) (uint64, error) {
	v, err := Compute(c, k.numberKey)
	return 2 * v, err
}

func TestPagingEditSupersedesValidPage(t *testing.T) {
	e, in := NewEngine[*pageCalls](), new(pageCalls)
	k := twice{numberKey{7, false}}
	supply := func(v uint64) *Transaction[*pageCalls] {
		u := e.Updater(in)
		ChangedTo(u, k.numberKey, v)
		tx, err := u.Commit(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(tx.Close)
		return tx
	}
	tx := supply(21)
	if v, err := Compute(tx, k); err != nil || v != 42 {
		t.Fatal(v, err)
	}
	tx.Close()
	if n, err := e.PageOut(t.Context(), diskPages(t.TempDir()), nil); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	older := pageTx(t, e, in)
	newer := supply(24)
	if v, err := Compute(newer, k); err != nil || v != 48 {
		t.Fatal(v, err)
	}
	if v, err := Compute(older, k); err != nil || v != 42 {
		t.Fatal(v, err)
	}
	if v, err := Compute(newer, k); err != nil || v != 48 {
		t.Fatal(v, err)
	}
}

func TestBuck2AssertedComputedPages(t *testing.T) {
	for _, fail := range []bool{false, true} {
		e, in := NewEngine[*pageCalls](), new(pageCalls)
		k := numberKey{7, fail}
		u := e.Updater(in)
		ChangedTo(u, k, uint64(42))
		tx, err := u.Commit(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		tx.Close()
		check := func(resident, paged, candidates int) {
			t.Helper()
			s := e.PagingStatus()
			if s.Resident != resident || s.PagedOut != paged || s.Candidates != candidates {
				t.Fatalf("unexpected paging status %+v", s)
			}
		}
		check(1, 0, 1)
		if n, err := e.PageOut(t.Context(), diskPages(t.TempDir()), nil); err != nil || n != 1 {
			t.Fatal(n, err)
		}
		check(0, 1, 0)
		e.Updater(in).Clear()
		check(0, 1, 0)
		tx = pageTx(t, e, in)
		got, err := Compute(tx, k)
		tx.Close()
		if in.computed.Load() != 0 {
			t.Fatal("recomputed supplied value")
		}
		if fail {
			if err == nil {
				t.Fatal("unreadable assertion succeeded")
			}
			check(0, 1, 0)
			continue
		}
		if err != nil || got != 42 {
			t.Fatal(got, err)
		}
		check(1, 0, 0)
		e.Updater(in).Clear()
		check(1, 0, 0)
		if got, err := Compute(pageTx(t, e, in), k); err != nil || got != 42 {
			t.Fatal(got, err)
		}
	}
}

func TestBuck2RepeatedPagedCertificate(t *testing.T) {
	for _, input := range []uint64{1, 3} {
		s := newPageCase(t)
		k := deferredPage{numberKey: numberKey{id: 1}}
		id := query[*pageCalls, uint64, deferredPage]{k}
		tx := s.update(t, 0, 1)
		checkPage(t, tx, k, 1)
		original := tx.graph.node(id).changed
		tx.Close()

		s.evict(t, 1)
		tx = s.update(t, 0, input)
		g := tx.graph
		leaf := query[*pageCalls, uint64, pageInput]{pageInput{}}
		incoming := &result[dependency[*pageCalls], any]{value: box[uint64]{1}, changed: g.revision + 1, deps: []edge[dependency[*pageCalls], any]{g.node(leaf).edge(leaf)}}
		g.revision++
		w := worker[dependency[*pageCalls], any]{revision: &revision[dependency[*pageCalls], any]{graph: g}}
		w.adoptCertificate(id, g.node(id), incoming)
		g.install(id, incoming, nil)
		n := g.node(id)
		if n.paged || (n.changed == original) != (input == 1) || n.changed != incoming.changed {
			t.Fatalf("input %d: revision %d, originally %d", input, n.changed, original)
		}
		checkPage(t, tx, k, 1)
		tx.Close()
		s.evict(t, 0)
		s.counts(t, 1, 0, 0)
	}
}

func TestBuck2ValidatePagedCertificate(t *testing.T) {
	s := newPageCase(t)
	k := deferredPage{}
	id := query[*pageCalls, uint64, deferredPage]{k}
	tx := s.update(t, 0, 1)
	checkPage(t, tx, k, 1)
	tx.Close()
	s.evict(t, 1)
	tx = s.update(t, 0, 3)
	checkPage(t, tx, pageModulo{}, 1)
	g := tx.graph
	n := g.node(id)
	revision := n.changed
	// Reissue the validated trace without requesting its contents.
	g.install(id, &n.result, nil)
	if status := s.engine.PagingStatus(); status.PagedOut != 1 || status.Candidates != 0 || !g.current(id, g.node(id)) {
		t.Fatal(status)
	}
	s.counts(t, 1, 0, 0)
	checkPage(t, tx, k, 1)
	if g.node(id).changed != revision {
		t.Fatal("lost validated revision")
	}
	tx.Close()
	s.evict(t, 0)
	s.counts(t, 1, 0, 1)
	s.checkIO(t, PagingIO{BytesWritten: 8, BytesRead: 8, Match: 1})
}

func TestPagedAssertionForce(t *testing.T) {
	e, in := NewEngine[*pageCalls](), new(pageCalls)
	k := numberKey{7, false}
	u := e.Updater(in)
	if err := ChangedTo(u, k, uint64(42)); err != nil {
		t.Fatal(err)
	}
	tx, err := u.Commit(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	tx.Close()
	if n, err := e.PageOut(t.Context(), diskPages(t.TempDir()), nil); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	u = e.Updater(in)
	if err := Changed(u, k); err != nil {
		t.Fatal(err)
	}
	tx, err = u.Commit(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Close()
	if v, err := ComputeContext(t.Context(), tx, k); err != nil || v != 700 {
		t.Fatal(v, err)
	}
}
