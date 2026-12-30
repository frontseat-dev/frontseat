package dice

import (
	"errors"
	"math/rand"
	"sync"
	"testing"
)

// Independent forward evaluation is the authority for this domain. An
// input selects a lower-numbered provider, so a single forward sweep
// computes all answers without using the incremental engine or its edges.
type scenario [48]int
type selector int
type product int
type output struct{ number int }

func (s scenario) fresh() [48]int {
	var out [48]int
	for i, v := range s {
		out[i] = v
		if i > 0 {
			out[i] = (out[v%i] + v) % 7
		}
	}
	return out
}
func (k selector) Compute(c *Computations[scenario]) (int, error) { return c.Input[k], nil }
func (selector) Equal(a, b int) bool                              { return a == b }

var errRejected = errors.New("rejected request")

func (k product) Compute(c *Computations[scenario]) (*output, error) {
	if k < 0 {
		if _, err := Compute(c, product(-k-1)); err != nil {
			return nil, err
		}
		return nil, errRejected
	}
	if counts, ok := c.Value(countProducts{}).(*productRuns); ok {
		counts[k].Add(1)
	}
	v, err := Compute(c, selector(k))
	if err != nil {
		return nil, err
	}
	if k == 0 {
		return &output{v}, nil
	}
	dep, err := Compute(c, product(v%int(k)))
	if err != nil {
		return nil, err
	}
	return &output{(dep.number + v) % 7}, nil
}
func (product) Equal(a, b *output) bool { return a.number == b.number }

// Buck2's when_equal_return_same_instance and
// recompute_to_equal_value_reuses_revision, with a new provider.
func TestCanonicalValueFollowsReplacementReads(t *testing.T) {
	e := NewEngine[scenario]()
	read := func(s scenario, changed selector) *output {
		t.Helper()
		u := e.Updater(s)
		Changed(u, changed)
		tx, err := u.Commit(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Close()
		answer, err := Compute(tx, product(2))
		if err != nil {
			t.Fatal(err)
		}
		return answer
	}
	a := read(scenario{0, 6, 0}, 2)
	b := read(scenario{0, 6, 1}, 2)
	if a != b || b.number != 0 {
		t.Fatal("equal answer replaced the resident value")
	}
	c := read(scenario{0, 1, 1}, 1)
	if c == b || c.number != 2 {
		t.Fatal("new provider was not tracked")
	}
	u := e.Updater(scenario{})
	ChangedTo(u, product(2), &output{2})
	tx, err := u.Commit(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Close()
	if got, err := Compute(tx, product(2)); err != nil || got != c {
		t.Fatalf("equal injection replaced resident value: %v", err)
	}
}

type referenceSnapshot struct {
	tx   *Transaction[scenario]
	want [48]int
}

func TestOverlappingSnapshotsMatchIndependentEvaluation(t *testing.T) {
	rng := rand.New(rand.NewSource(87))
	e := NewEngine[scenario]()
	var snapshots []referenceSnapshot
	var s scenario
	for round := range 240 {
		i := rng.Intn(len(s))
		s[i] = rng.Intn(100)
		u := e.Updater(s)
		if round%2 == 0 {
			Changed(u, selector(i))
		} else {
			ChangedTo(u, selector(i), s[i])
		}
		tx, err := u.Commit(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		snapshots = append(snapshots, referenceSnapshot{tx, s.fresh()})
		if len(snapshots) > 5 {
			snapshots[0].tx.Close()
			snapshots = snapshots[1:]
		}
		if round%9 == 0 {
			if err := Retain(t.Context(), e, product(17), product(35)); err != nil {
				t.Fatal(err)
			}
		}
		for _, j := range rng.Perm(len(snapshots)) {
			view := snapshots[j]
			roots := []product{product(rng.Intn(len(s))), product(rng.Intn(len(s))), 47}
			if round%7 == 0 {
				if _, err := ComputeMany(view.tx, []product{roots[0], -roots[1] - 1}, 2); !errors.Is(err, errRejected) {
					t.Fatalf("round %d: %v", round, err)
				}
			}
			got, err := ComputeMany(view.tx, roots, 1+rng.Intn(3))
			if err != nil {
				t.Fatal(err)
			}
			for pos, k := range roots {
				if got[pos].number != view.want[k] {
					t.Fatalf("round %d snapshot %d key %d: got %d want %d", round, j, k, got[pos].number, view.want[k])
				}
			}
		}
	}
	for _, view := range snapshots {
		view.tx.Close()
	}
}

func TestConcurrentRequestsMatchFreshResultsDuringFork(t *testing.T) {
	e := NewEngine[scenario]()
	var s scenario
	rng := rand.New(rand.NewSource(5))
	var prior *Transaction[scenario]
	var readers sync.WaitGroup
	for round := range 60 {
		i := rng.Intn(len(s))
		s[i] = rng.Intn(90)
		u := e.Updater(s)
		Changed(u, selector(i))
		tx, err := u.Commit(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		readers.Wait()
		if prior != nil {
			prior.Close()
		}
		prior = tx
		want := s.fresh()
		for k := range s {
			readers.Go(func() {
				v, err := ComputeContext(t.Context(), tx, product(k))
				if err != nil || v.number != want[k] {
					t.Errorf("round %d, key %d: got %v, %v, want %d", round, k, v, err, want[k])
				}
			})
		}
	}
	readers.Wait()
	prior.Close()
}

// Both fuzzers encode the selector and update method in the first
// byte and its replacement value in the second.
func (s *scenario) edit(e *Engine[scenario], which, value byte) (*TransactionUpdater[scenario], int) {
	i := int(which) % len(s)
	s[i] = int(value)
	u := e.Updater(*s)
	if which&128 == 0 {
		ChangedTo(u, selector(i), s[i])
	} else {
		Changed(u, selector(i))
	}
	return u, i
}

// Like fuzzy_dice, vary both the graph and the order of historical
// requests. Go's fuzzer minimizes the byte sequence on failure. Each
// four-byte instruction edits one selector and reads a live snapshot.
func FuzzVersionedReads(f *testing.F) {
	f.Add([]byte{0, 1, 0, 47, 0, 2, 0, 47, 0, 1, 1, 47})
	f.Add([]byte{2, 1, 0, 2, 1, 6, 0, 2, 2, 0, 2, 2, 1, 3, 1, 2})
	// Alternate injected and computed values for selector zero. Read
	// the edited version, then revisit the earlier computed snapshot.
	f.Add([]byte{0, 1, 0, 47, 144, 2, 1, 47, 0, 3, 1, 47, 144, 4, 3, 47})
	f.Fuzz(func(t *testing.T, program []byte) {
		var s scenario
		var versions []referenceSnapshot
		e := NewEngine[scenario]()
		for step := 0; len(program) >= 4 && step < 64; step++ {
			op := program[:4]
			program = program[4:]
			u, _ := s.edit(e, op[0], op[1])
			tx, err := u.Commit(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(tx.Close)
			versions = append(versions, referenceSnapshot{tx, s.fresh()})
			j := int(op[2]) % len(versions)
			k := product(int(op[3]) % len(s))
			view := versions[j]
			want := view.want
			got, err := ComputeContext(t.Context(), view.tx, k)
			if err != nil || got.number != want[k] {
				t.Fatalf("step %d version %d key %d returned %v, %v, want %d", step, j, k, got, err, want[k])
			}
		}
	})
}
