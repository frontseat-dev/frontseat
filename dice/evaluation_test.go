package dice

import (
	"slices"
	"testing"
)

func TestDeclaredEvaluationReleasesEachConsumerOnce(t *testing.T) {
	deps := [][]int{nil, nil, nil, {0, 1, 2}, {3}, {0, 2}, {5, 5}}
	g, err := Compile(len(deps), func(i int) (int, []int) { return i, deps[i] })
	if err != nil {
		t.Fatal(err)
	}
	for _, failure := range []bool{true, false} {
		e := NewEvaluation(g, func(value int) bool { return value > 0 })
		var ready []int
		release := func(i int) { ready = append(ready, i) }
		check := func(want ...int) {
			t.Helper()
			slices.Sort(ready)
			if !slices.Equal(ready, want) {
				t.Fatalf("released %v, want %v", ready, want)
			}
			ready = nil
		}
		e.Seed(0, 10)
		e.Start(release)
		check(1, 2)
		if failure {
			e.Publish(1, -1, release)
			check(3)
			if j, blocked := e.BlockedBy(3); !blocked || j != 1 {
				t.Fatal(j, blocked)
			}
			e.Publish(3, -2, release)
			check(4)
			e.Publish(2, 30, release)
			check(5)
		} else {
			e.Publish(2, 30, release)
			check(5)
			e.Publish(1, 20, release)
			check(3)
			if _, blocked := e.BlockedBy(3); blocked {
				t.Fatal("previous failure leaked")
			}
		}
		e.Publish(5, e.Value(0)+e.Value(2), release)
		check(6)
		if !e.Complete(5) || e.Value(5) != 40 || e.Complete(6) {
			t.Fatal("wrong publication")
		}
	}
}

func TestDeclaredFailureUsesFirstFailedDependencyInReadOrder(t *testing.T) {
	deps := [][]int{nil, nil, {0, 1}}
	g, err := Compile(len(deps), func(i int) (int, []int) { return i, deps[i] })
	if err != nil {
		t.Fatal(err)
	}
	e := NewEvaluation(g, func(ok bool) bool { return ok })
	var ready []int
	release := func(i int) { ready = append(ready, i) }
	e.Start(release)
	ready = nil
	e.Publish(1, false, release)
	if len(ready) != 0 {
		t.Fatal("consumer released before earlier producer")
	}
	e.Publish(0, false, release)
	if j, blocked := e.BlockedBy(2); !blocked || j != 0 || !slices.Equal(ready, []int{2}) {
		t.Fatal(j, blocked, ready)
	}
}

func TestDeclaredValidityIsDecidedOncePerProducer(t *testing.T) {
	const n = 1000
	g, err := Compile(n+1, func(i int) (int, []int) {
		if i == 0 {
			return i, nil
		}
		return i, []int{0}
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, seed := range []bool{false, true} {
		checked, released := 0, 0
		e := NewEvaluation(g, func(v int) bool { checked++; return v == 1 })
		release := func(i int) {
			if i != 0 {
				released++
			}
		}
		if seed {
			e.Seed(0, 1)
		}
		e.Start(release)
		if !seed {
			e.Publish(0, 1, release)
		}
		if checked != 1 || released != n {
			t.Fatalf("seed %t: checked %d times, released %d", seed, checked, released)
		}
	}
}

func TestDeclaredSnapshotsKeepOnlySuccessfulValuesAcrossBranches(t *testing.T) {
	g, err := Compile(1, func(i int) (int, []int) { return i, nil })
	if err != nil {
		t.Fatal(err)
	}
	branch := func(old *Snapshot[int, int], next int, want bool) *Snapshot[int, int] {
		t.Helper()
		e := NewEvaluation(g, func(v int) bool { return v > 0 })
		e.Start(func(int) {})
		v, same := e.Resolve(0, old, func(int) int { return next }, func(a, b int) bool { return a == b })
		if same != want || v != next {
			t.Fatalf("value=%d same=%v want %d %v", v, same, next, want)
		}
		e.Publish(0, v, func(int) {})
		return e.Snapshot()
	}
	base := branch(nil, 1, false)
	failed := branch(base, -1, false)
	branch(failed, -1, false)
	branch(failed, 1, false)
	other := branch(base, 2, false)
	branch(other, 2, true)
	branch(base, 1, true)
}
