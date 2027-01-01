package dice

import (
	"slices"
	"testing"
)

func declaredTopology(t testing.TB, deps [][]int) *Topology[int] {
	t.Helper()
	g, err := Compile(len(deps), func(i int) (int, []int) { return i, deps[i] })
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestDeclaredEvaluationReleasesEachConsumerOnce(t *testing.T) {
	deps := [][]int{nil, nil, nil, {0, 1, 2}, {3}, {0, 2}, {5, 5}}
	g := declaredTopology(t, deps)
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
			e.Publish(1, e.Result(1, -1), release)
			check(3)
			if j, blocked := e.BlockedBy(3); !blocked || j != 1 {
				t.Fatal(j, blocked)
			}
			e.Publish(3, e.Result(3, -2), release)
			check(4)
			e.Publish(2, e.Result(2, 30), release)
			check(5)
		} else {
			e.Publish(2, e.Result(2, 30), release)
			check(5)
			e.Publish(1, e.Result(1, 20), release)
			check(3)
			if _, blocked := e.BlockedBy(3); blocked {
				t.Fatal("previous failure leaked")
			}
		}
		e.Publish(5, e.Result(5, e.Value(0)+e.Value(2)), release)
		check(6)
		if !e.Complete(5) || e.Value(5) != 40 || e.Complete(6) {
			t.Fatal("wrong publication")
		}
	}
}

func TestDeclaredFailureUsesFirstFailedDependencyInReadOrder(t *testing.T) {
	deps := [][]int{nil, nil, {0, 1}}
	g := declaredTopology(t, deps)
	e := NewEvaluation(g, func(ok bool) bool { return ok })
	var ready []int
	release := func(i int) { ready = append(ready, i) }
	e.Start(release)
	ready = nil
	e.Publish(1, e.Result(1, false), release)
	if len(ready) != 0 {
		t.Fatal("consumer released before earlier producer")
	}
	e.Publish(0, e.Result(0, false), release)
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
			e.Publish(0, e.Result(0, 1), release)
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
		resultOfKey := e.Resolve(0, old, func(int) int { return next }, func(a, b int) bool { return a == b })
		v, same := resultOfKey.Value(), resultOfKey.Unchanged()
		if same != want || v != next {
			t.Fatalf("value=%d same=%v want %d %v", v, same, next, want)
		}
		e.Publish(0, resultOfKey, func(int) {})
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

func TestDeclaredEqualityCannotResurrectFailedProducer(t *testing.T) {
	g, err := Compile(2, func(i int) (int, []int) {
		if i == 1 {
			return i, []int{0}
		}
		return i, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	type result struct {
		output string
		passed bool
	}
	valid := func(r result) bool { return r.passed }
	base := NewEvaluation(g, valid)
	base.Seed(0, result{"lib", true})
	old := base.Snapshot()
	for _, passed := range []bool{true, false} {
		e := NewEvaluation(g, valid)
		e.Start(func(int) {})
		next := result{"lib", passed}
		resultOfKey := e.Resolve(0, old, func(int) result { return next }, func(a, b result) bool { return a.output == b.output })
		got, same := resultOfKey.Value(), resultOfKey.Unchanged()
		if got != next || same != passed {
			t.Fatalf("produced %+v, resolved %+v, equal=%v", next, got, same)
		}
		e.Publish(0, resultOfKey, func(int) {})
		if _, blocked := e.BlockedBy(1); blocked == passed {
			t.Fatalf("passed=%v blocked=%v", passed, blocked)
		}
	}
}

func TestDeclaredPublicationRequiresItsOwnResolution(t *testing.T) {
	g, err := Compile(2, func(i int) (int, []int) { return i, nil })
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []string{"own", "foreign", "other key"} {
		t.Run(tc, func(t *testing.T) {
			e := NewEvaluation(g, func(v int) bool { return v > 0 })
			e.Start(func(int) {})
			r := e.Replay(0, 1)
			i := 0
			switch tc {
			case "foreign":
				other := NewEvaluation(g, func(int) bool { return true })
				other.Start(func(int) {})
				r = other.Replay(0, -1)
			case "other key":
				i = 1
			}
			defer func() {
				if tc == "own" {
					if recover() != nil || !e.Unchanged(i) || e.Value(i) != 1 {
						t.Fatal("own replay rejected")
					}
				} else if recover() == nil || e.Complete(i) {
					t.Fatal("unrelated resolution published")
				}
			}()
			e.Publish(i, r, func(int) {})
		})
	}
}

func BenchmarkDeclaredReplay(b *testing.B) {
	const width = 256
	deps := make([]int, width)
	for i := range deps {
		deps[i] = i
	}
	g, err := Compile(2*width, func(i int) (int, []int) {
		if i < width {
			return i, nil
		}
		return i, deps
	})
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		e := NewEvaluation(g, func(v int) bool { return v > 0 })
		for i := range width {
			e.Seed(i, 1)
		}
		released := 0
		e.Start(func(i int) {
			if !e.DependenciesUnchanged(i) {
				b.Fatal(i)
			}
			released++
		})
		if released != width {
			b.Fatal(released)
		}
	}
}

func TestDeclaredDependencyVerdictAtRelease(t *testing.T) {
	deps := [][]int{nil, nil, nil, nil, {0, 1, 2, 3}, {0, 2, 3}, {1, 2}, {1, 3}, {4}}
	g := declaredTopology(t, deps)
	e := NewEvaluation(g, func(v int) bool { return v > 0 })
	e.Seed(0, 1)
	var released []int
	release := func(i int) {
		released = append(released, i)
		_, blocked := e.BlockedBy(i)
		want := !blocked && e.DependenciesMatch(i, e.Unchanged)
		if got := e.DependenciesUnchanged(i); got != want {
			t.Fatalf("key %d unchanged = %v, want %v", i, got, want)
		}
	}
	e.Start(release)
	e.Publish(1, e.Result(1, 2), release)
	e.Publish(3, e.Replay(3, 1), release)
	if e.DependenciesUnchanged(5) {
		t.Fatal("accepted an unresolved dependency")
	}
	e.Publish(2, e.Replay(2, 1), release)
	e.Publish(4, e.Resolve(4, nil, func(int) int { return 0 }, nil), release)
	if !slices.Equal(released, []int{1, 2, 3, 7, 4, 5, 6, 8}) {
		t.Fatal(released)
	}
}

func TestSharedPrerequisiteJoinsDeclaredInputs(t *testing.T) {
	g := declaredTopology(t, [][]int{nil, {0}, nil})
	for _, first := range []bool{true, false} {
		e := NewEvaluation(g, func(v int) bool { return v > 0 })
		var p Prerequisite[int, int]
		e.Require(1, &p)
		e.Require(2, &p)
		var ready []int
		release := func(i int) { ready = append(ready, i) }
		e.Start(release)
		if !slices.Equal(ready, []int{0}) {
			t.Fatal(ready)
		}
		if first {
			p.Publish(nil, release)
			if !slices.Equal(ready, []int{0, 2}) {
				t.Fatal(ready)
			}
		}
		e.Publish(0, e.Result(0, 1), release)
		if !first {
			if !slices.Equal(ready, []int{0}) {
				t.Fatal(ready)
			}
			p.Publish(nil, release)
		}
		slices.Sort(ready)
		if !slices.Equal(ready, []int{0, 1, 2}) {
			t.Fatal(ready)
		}
	}
}
