package dice

import (
	"sync/atomic"
	"testing"
)

// Adapted from Buck2 903bfd7a61 dice/dice/src/epoch/tests/transients.rs.
// Only the leaf reports a transient value. Its readers translate that
// answer into a different value that would be valid on its own.
type availability struct {
	ready atomic.Bool
	calls [13]atomic.Int32
}
type subtotal int

func (subtotal) Equal(a, b int) bool  { return a == b }
func (subtotal) Valid(value int) bool { return value != -1 }
func (k subtotal) Compute(c *Computations[*availability]) (int, error) {
	c.Input.calls[k].Add(1)
	if k == 12 {
		return Compute(c, subtotal(10))
	}
	if k == 11 {
		return 42, nil
	}
	if k == 0 {
		if !c.Input.ready.Load() {
			return -1, nil
		}
		return 1, nil
	}
	total := 0
	for i := range k {
		v, err := Compute(c, i)
		if err != nil {
			return 0, err
		}
		if v < 0 {
			return -2, nil
		}
		total += v
	}
	return total, nil
}

func startTotals(t *testing.T, e *Engine[*availability], in *availability, change ...subtotal) *Transaction[*availability] {
	t.Helper()
	u := e.Updater(in)
	for _, key := range change {
		Changed(u, key)
	}
	tx, err := u.Commit(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tx.Close)
	return tx
}

func checkTotal(t *testing.T, tx *Transaction[*availability], k subtotal, want int, calls int32) {
	t.Helper()
	v, err := ComputeContext(t.Context(), tx, k)
	if err != nil || v != want || tx.input.calls[k].Load() != calls {
		t.Fatalf("key %d got %d, %v in %d calls, want %d in %d calls", k, v, err, tx.input.calls[k].Load(), want, calls)
	}
}

func TestBuck2TransientSharesOnlyWhileVersionIsLive(t *testing.T) {
	for _, closeNewest := range []bool{true, false} {
		e, in := NewEngine[*availability](), new(availability)
		a := startTotals(t, e, in)
		checkTotal(t, a, 0, -1, 1)
		checkTotal(t, a, 0, -1, 1)
		b := startTotals(t, e, in)
		checkTotal(t, b, 0, -1, 1)
		if closeNewest {
			b.Close()
		} else {
			a.Close()
		}
		c := startTotals(t, e, in)
		checkTotal(t, c, 0, -1, 1)
		a.Close()
		b.Close()
		c.Close()
		d := startTotals(t, e, in)
		checkTotal(t, d, 0, -1, 2)
		checkTotal(t, d, 0, -1, 2)
	}
}

func TestBuck2TransientPropagatesThroughValidConsumers(t *testing.T) {
	e, in := NewEngine[*availability](), new(availability)
	first := startTotals(t, e, in)
	checkTotal(t, first, 11, 42, 1)
	checkTotal(t, first, 12, -2, 1)
	checkTotal(t, first, 10, -2, 1)
	in.ready.Store(true)
	checkTotal(t, first, 10, -2, 1)
	first.Close()
	next := startTotals(t, e, in)
	checkTotal(t, next, 12, 512, 2)
	checkTotal(t, next, 10, 512, 2)
	checkTotal(t, next, 11, 42, 1)
	next.Close()
	checkTotal(t, startTotals(t, e, in), 10, 512, 2)
}

func TestTransientExpiryDoesNotInvalidateEarlierReaders(t *testing.T) {
	e, in := NewEngine[*availability](), new(availability)
	old := startTotals(t, e, in)
	got, err := ComputeMany(old, []subtotal{1, 2, 10}, 3)
	if err != nil || got[2] != -2 {
		t.Fatal(got, err)
	}
	in.ready.Store(true)
	current := startTotals(t, e, in, 11)
	checkTotal(t, current, 10, 512, 2)
	checkTotal(t, old, 10, -2, 2)
	checkTotal(t, old, 0, -1, 2)
}

// An explicitly supplied input can be equal in content to a temporary
// value. Only a persistent replacement may be supplied.
type temporaryObject bool

type objectValue struct {
	number    int
	temporary bool
}

func (k temporaryObject) Compute(c *Computations[*inputs]) (*objectValue, error) {
	if k {
		return Compute(c, temporaryObject(false))
	}
	return &objectValue{number: 1, temporary: true}, nil
}
func (temporaryObject) Equal(a, b *objectValue) bool { return a.number == b.number }
func (k temporaryObject) Valid(v *objectValue) bool  { return bool(k) || !v.temporary }

func TestSuppliedInputCannotAdoptAnExpiredInstance(t *testing.T) {
	for _, k := range []temporaryObject{false, true} {
		e := NewEngine[*inputs]()
		old := commitSnapshot(t, e.Updater(new(inputs)))
		original, err := Compute(old, k)
		if err != nil {
			t.Fatal(err)
		}
		replacement := &objectValue{number: original.number}
		u := e.Updater(new(inputs))
		ChangedTo(u, k, replacement)
		next := commitSnapshot(t, u)
		if got, err := Compute(next, k); err != nil || got != replacement {
			t.Fatalf("key %t retained expired instance, error %v", k, err)
		}
		if got, err := Compute(old, k); err != nil || got != original {
			t.Fatalf("key %t lost live instance, error %v", k, err)
		}
	}
}

func TestUnchangedAssertionsAndPruningRespectLiveTemporaryResults(t *testing.T) {
	e, in := NewEngine[*availability](), new(availability)
	var versions Versions
	open := func(version Version) *Transaction[*availability] {
		t.Helper()
		u := e.Updater(in)
		ChangedTo(u, subtotal(11), 42)
		tx, err := u.Commit(version.Bind(t.Context()))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(tx.Close)
		return tx
	}
	stale, current := versions.Next(), versions.Next()
	first := open(current)
	checkTotal(t, first, 12, -2, 1)
	second := open(current)
	checkTotal(t, second, 12, -2, 1)
	open(stale).Close()
	CloseRetaining(second, subtotal(12), subtotal(11))
	third := open(current)
	checkTotal(t, third, 12, -2, 1)
	CloseRetaining(third, subtotal(0), subtotal(11))
	checkTotal(t, first, 12, -2, 1)
	first.Close()
	in.ready.Store(true)
	next := open(versions.Next())
	checkTotal(t, next, 12, 512, 2)
	checkTotal(t, next, 0, 1, 2)
}
