package dice

import (
	"errors"
	"testing"
)

// Buck2 epoch/tests/general.rs, set_injected_multiple_times_per_commit.
// A duplicate must not publish even the other changes in the batch.
func TestBuck2DuplicateChangeRejectsBatch(t *testing.T) {
	for _, order := range []string{"supply-supply", "supply-equal", "supply-force", "force-supply", "force-force"} {
		t.Run(order, func(t *testing.T) {
			e := NewEngine[*inputs]()
			before := inject(t, e, 1, 2)
			expectValue(t, before, layer{0, 1}, 1)
			revision := before.graph.revision
			u := e.Updater(new(inputs))
			ChangedTo(u, layer{1, 0}, 4)
			k := layer{0, 0}
			switch order {
			case "force-supply", "force-force":
				Changed(u, k)
			default:
				ChangedTo(u, k, 3)
			}
			var duplicate error
			switch order {
			case "force-force", "supply-force":
				duplicate = Changed(u, k)
			case "supply-equal":
				duplicate = ChangedTo(u, k, 3)
			default:
				duplicate = ChangedTo(u, k, 5)
			}
			if !errors.Is(duplicate, ErrDuplicateChange) {
				t.Fatalf("staging: %v", duplicate)
			}
			tx, err := u.Commit(t.Context())
			if tx != nil {
				tx.Close()
			}
			if !errors.Is(err, ErrDuplicateChange) || tx != nil {
				t.Fatal("duplicate key committed")
			}
			after := inject(t, e)
			if after.graph.revision != revision {
				t.Fatal("rejected batch advanced revision")
			}
			expectValue(t, after, layer{1, 0}, 2)
			expectValue(t, after, layer{0, 1}, 1)
			if after.input.builds != 0 {
				t.Fatal("rejected batch invalidated consumer")
			}
			next := inject(t, e, 3, 4)
			expectValue(t, next, k, 3)
			expectValue(t, next, layer{1, 0}, 4)
		})
	}
}

// Buck2 updater.rs rejects transient ChangeType::UpdateValue entries.
func TestBuck2InvalidChangeCannotBecomePersistent(t *testing.T) {
	e := NewEngine[*availability]()
	in := new(availability)
	first, err := e.Updater(in).Commit(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	expect := func(tx *Transaction[*availability], key subtotal, want int) {
		t.Helper()
		if got, err := Compute(tx, key); err != nil || got != want {
			t.Fatalf("key %d: %d, %v; want %d", key, got, err, want)
		}
	}
	expect(first, 0, -1)
	u := e.Updater(in)
	ChangedTo(u, subtotal(11), 23)
	rejected := ChangedTo(u, subtotal(0), -1)
	bad, err := u.Commit(t.Context())
	if bad != nil {
		bad.Close()
	}
	if !errors.Is(rejected, ErrInvalidChange) || !errors.Is(err, ErrInvalidChange) || bad != nil {
		t.Fatal("temporary input accepted")
	}
	expect(first, 0, -1)
	check, err := e.Updater(in).Commit(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer check.Close()
	expect(check, 11, 42)
	u = e.Updater(in)
	if err := ChangedTo(u, subtotal(0), 8); err != nil {
		t.Fatal(err)
	}
	next, err := u.Commit(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	expect(next, 0, 8)
	expect(first, 0, -1)
}

type injectedNumber struct {
	InjectedKey[*inputs, int]
	index int
}

func (injectedNumber) Equal(a, b int) bool { return a == b }

// Buck2 api/injected.rs and updater.rs. Only a supplied value can
// replace an input. Clear and a rejected batch both preserve it.
func TestBuck2InjectedKeyRejectsInvalidation(t *testing.T) {
	e := NewEngine[*inputs]()
	first, other := injectedNumber{index: 1}, injectedNumber{index: 2}
	initial := inject(t, e)
	if _, err := Compute(initial, first); !errors.Is(err, ErrMissingInjectedValue) {
		t.Fatal(err)
	}
	u := e.Updater(new(inputs))
	ChangedTo(u, first, 1)
	old := commitSnapshot(t, u)
	expectValue(t, old, first, 1)
	u = e.Updater(new(inputs))
	ChangedTo(u, other, 2)
	if err := Changed(u, first); !errors.Is(err, ErrInjectedKeyInvalidated) {
		t.Fatal(err)
	}
	if tx, err := u.Commit(t.Context()); tx != nil || !errors.Is(err, ErrInjectedKeyInvalidated) {
		t.Fatal(tx, err)
	}
	check := inject(t, e)
	expectValue(t, check, first, 1)
	if _, err := Compute(check, other); !errors.Is(err, ErrMissingInjectedValue) {
		t.Fatal(err)
	}
	u = e.Updater(new(inputs))
	ChangedTo(u, first, 3)
	next := commitSnapshot(t, u)
	expectValue(t, next, first, 3)
	expectValue(t, old, first, 1)
	u = e.Updater(new(inputs))
	u.Clear()
	if err := Changed(u, first); !errors.Is(err, ErrInjectedKeyInvalidated) {
		t.Fatal(err)
	}
	expectValue(t, inject(t, e), first, 3)
}

type shadowedInput struct{ injectedNumber }

func (shadowedInput) Compute(*Computations[*inputs]) (int, error) {
	panic("computed an injected value")
}

func TestInjectedKeyCannotOverrideMissingValue(t *testing.T) {
	e := NewEngine[*inputs]()
	key := shadowedInput{}
	if _, err := Compute(inject(t, e), key); !errors.Is(err, ErrMissingInjectedValue) {
		t.Fatal(err)
	}
	u := e.Updater(new(inputs))
	ChangedTo(u, key, 42)
	expectValue(t, commitSnapshot(t, u), key, 42)
}

// Buck2 updater.rs::changes_are_recorded.
func TestBuck2RecordedChanges(t *testing.T) {
	u := NewEngine[*inputs]().Updater(new(inputs))
	for k := constant(1); k <= 4; k++ {
		var err error
		if k <= 2 {
			err = Changed(u, k)
		} else {
			err = ChangedTo(u, k, int(k))
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if len(u.pending) != 4 || len(u.changed) != 2 {
		t.Fatal("changes collapsed before commit")
	}
	for k := constant(1); k <= 4; k++ {
		id := query[*inputs, int, constant]{k}
		v, ok := u.pending[id]
		if !ok || priorityOf[*inputs](id) != InvalidationNormal {
			t.Fatal(k)
		}
		if k <= 2 {
			if v != nil {
				t.Fatal("invalidation supplied an answer")
			}
		} else if v == nil || v.value.(box[int]).value != int(k) {
			t.Fatal(k, v)
		}
	}
	if !errors.Is(Changed(u, constant(1)), ErrDuplicateChange) {
		t.Fatal("accepted repeated edit")
	}
}
