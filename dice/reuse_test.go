package dice

import (
	"context"
	"sync/atomic"
	"testing"
)

// Record entries into the test computation, independently of the
// scheduler, dirty flags and reported graph revisions.
type countProducts struct{}
type productRuns [len(scenario{})]atomic.Int32

func observeProducts(t *testing.T, u *TransactionUpdater[scenario]) (*Transaction[scenario], *productRuns) {
	t.Helper()
	runs := new(productRuns)
	tx, err := u.Commit(context.WithValue(t.Context(), countProducts{}, runs))
	if err != nil {
		t.Fatal(err)
	}
	return tx, runs
}

// Buck2 903bfd7a61, dice/fuzzy_dice/src/execution.rs,
// force_dirty_reevaluates_eval_var. Product 1 reads product 0.
// The control advances the version by editing only an unrelated input.
func TestBuck2ForceDirtyReevaluatesProvider(t *testing.T) {
	for _, force := range []bool{false, true} {
		e := NewEngine[scenario]()
		s := scenario{1}
		initial := e.Updater(s)
		ChangedTo(initial, selector(2), 0)
		read := func(u *TransactionUpdater[scenario], want int32) {
			t.Helper()
			tx, runs := observeProducts(t, u)
			defer tx.Close()
			for range 2 {
				v, err := Compute(tx, product(1))
				if err != nil || v.number != 1 || runs[0].Load() != want {
					t.Fatalf("forced=%t: result %v, error %v, provider ran %d times, want %d", force, v, err, runs[0].Load(), want)
				}
			}
		}
		read(initial, 1)
		if force {
			u := e.Updater(s)
			Changed(u, product(0))
			read(u, 1)
		} else {
			s[2] = 1
			u := e.Updater(s)
			ChangedTo(u, selector(2), 1)
			read(u, 0)
		}
	}
}

// Buck2 903bfd7a61, dice/dice_tests/src/multiversion.rs,
// injected_key_returning_to_earlier_value_revalidates_dependents.
// Product 3 originally reads provider 1. While it is not requested,
// switch to provider 2, edit one provider, then restore the selector.
// Restoring the selector alone cannot certify the other dependency.
func TestSkippedRevisionsRecheckTheOriginalProvider(t *testing.T) {
	for _, tc := range []struct {
		name        string
		edit, value byte
	}{
		{"original provider changed", 1, 4},
		{"original provider recomputed equal", 1, 7},
		{"temporary provider changed", 2, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := NewEngine[scenario]()
			var s scenario
			commit := func(key, value byte) (referenceSnapshot, *productRuns) {
				t.Helper()
				u, _ := s.edit(e, key, value)
				tx, runs := observeProducts(t, u)
				t.Cleanup(tx.Close)
				return referenceSnapshot{tx, s.fresh()}, runs
			}
			read := func(view referenceSnapshot) {
				t.Helper()
				got, err := ComputeContext(t.Context(), view.tx, product(3))
				if err != nil || got.number != view.want[3] {
					t.Fatalf("got %v, %v, want %d", got, err, view.want[3])
				}
			}
			first, _ := commit(3, 1)
			read(first)
			switched, _ := commit(3, 2)
			edited, _ := commit(tc.edit, tc.value)
			restored, runs := commit(3, 1)
			read(restored)
			read(edited)
			read(switched)
			read(restored)
			if got := runs[1].Load(); got > 1 || (got == 1) != (tc.edit == 1) {
				t.Fatalf("after editing provider %d the original provider ran %d times", tc.edit, got)
			}
			if got := runs[2].Load(); got != 0 {
				t.Fatalf("restored consumer ran the temporary provider %d times", got)
			}
			var want int32
			if first.want[1] != restored.want[1] {
				want = 1
			}
			if got := runs[3].Load(); got != want {
				t.Fatalf("restored consumer ran %d times, want %d", got, want)
			}
		})
	}
}

// Frontseat-specific strengthening of fuzzy_dice's upper bound. Between
// rounds every product is resident. A product must run exactly once if
// forced, if its selector changed, or if its provider's value changed.
// A provider switch always changes the selector, even for equal results.
func FuzzProductReuse(f *testing.F) {
	// Rewire 2 to an equal provider, then edit that provider.
	f.Add([]byte{1, 6, 0, 2, 2, 1, 0, 2, 1, 1, 0, 2})
	// A direct edit by a multiple of seven preserves the output of 1.
	// Then force a clean key and request an unrelated product first.
	f.Add([]byte{2, 1, 0, 2, 1, 7, 0, 2, 1, 7, 129, 3})
	// Recompute selector zero, then validate its consumers in parallel.
	f.Add([]byte{144, 1, 0, 192})
	f.Fuzz(func(t *testing.T, program []byte) {
		if len(program) < 4 {
			return
		}
		e := NewEngine[scenario]()
		var before scenario
		var all [len(scenario{})]product
		for i := range all {
			all[i] = product(i)
		}
		warm, err := e.Updater(before).Commit(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		_, err = ComputeMany(warm, all[:], 1)
		warm.Close()
		if err != nil {
			t.Fatal(err)
		}
		for step := 0; len(program) >= 4 && step < 24; step++ {
			op := program[:4]
			program = program[4:]
			before = checkProductEdit(t, e, all[:], before, step, op)
		}
	})
}

func checkProductEdit(t *testing.T, e *Engine[scenario], all []product, before scenario, step int, op []byte) scenario {
	t.Helper()
	after := before
	u, edit := after.edit(e, op[0], op[1])
	forced := -1
	if op[2]&128 != 0 {
		forced = int(op[2]&127) % len(all)
		Changed(u, product(forced))
	}
	tx, runs := observeProducts(t, u)
	defer tx.Close()
	root := int(op[3]) % len(all)
	old, want := before.fresh(), after.fresh()
	var expected [len(scenario{})]int32
	for i, v := range after {
		if i == forced || before[i] != v || (i > 0 && old[v%i] != want[v%i]) {
			expected[i] = 1
		}
	}
	// Trace the current root's path directly from the generated input.
	var partial [len(scenario{})]int32
	for i := root; ; i = after[i] % i {
		partial[i] = expected[i]
		if i == 0 {
			break
		}
	}
	check := func(phase string, counts [len(scenario{})]int32) {
		t.Helper()
		for i, n := range counts {
			if got := runs[i].Load(); got != n {
				t.Fatalf("step %d %s: edit %d=%d, force %d, root %d, product %d ran %d times, want %d", step, phase, edit, op[1], forced, root, i, got, n)
			}
		}
	}
	v, err := ComputeContext(t.Context(), tx, product(root))
	if err != nil || v.number != want[root] {
		t.Fatalf("step %d root %d: got %v, %v, want %d", step, root, v, err, want[root])
	}
	check("partial", partial)
	for _, limit := range []int{1 + int(op[3]>>6), 1} {
		values, err := ComputeMany(tx, all, limit)
		if err != nil {
			t.Fatal(err)
		}
		for i, value := range values {
			if value.number != want[i] {
				t.Fatalf("step %d product %d: got %d, want %d", step, i, value.number, want[i])
			}
		}
		check("full", expected)
	}
	return after
}
