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
	return os.WriteFile(d.name(id), data, 0600)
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
			if a, b := in.computed.Load(), in.consumed.Load(); a != want || b != want {
				t.Fatalf("computations %d, consumers %d, want %d", a, b, want)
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
		t.Fatalf("supplied input: %d pages, %v", n, err)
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
	if n, err := e.PageOut(t.Context(), diskPages(t.TempDir()), nil); err != nil || n != 1 {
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
