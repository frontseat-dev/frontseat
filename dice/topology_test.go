package dice

import (
	"errors"
	"fmt"
	"math/rand"
	"slices"
	"testing"
)

func TestDeclaredEdgesPreserveOrderAndVisitEachConsumerOnce(t *testing.T) {
	names := []string{"join", "left", "right", "input", "other"}
	deps := [][]string{{"right", "left"}, {"input"}, {"input"}, nil, nil}
	graph, err := Compile(len(names), func(i int) (string, []string) { return names[i], deps[i] })
	if err != nil {
		t.Fatal(err)
	}
	deps[0][0] = "other"
	if !slices.Equal(graph.Needs(0), []int{2, 1}) || !slices.Equal(graph.Users(3), []int{1, 2}) {
		t.Fatal(graph.Needs(0), graph.Users(3))
	}
	if got := graph.Order(); !slices.Equal(got, []int{3, 2, 1, 0, 4}) {
		t.Fatal(got)
	}
	direct := map[int]bool{3: true}
	var visited []int
	got := graph.Closed(func(i int) bool {
		visited = append(visited, i)
		return i != 2
	})
	if !slices.Equal(visited, []int{3, 2, 1, 4}) || !slices.Equal(got, []int{3, 1, 4}) {
		t.Fatal("visited a join with a rejected dependency", visited, got)
	}
	if got := graph.AffectedRoots(direct, len(names)); !slices.Equal(got, []int{0, 1, 2, 3}) || len(direct) != 1 {
		t.Fatal(got, direct)
	}
	if got := graph.AffectedRoots(map[int]bool{3: false, 1: true, 0: false}, 2); !slices.Equal(got, []int{0, 1}) {
		t.Fatalf("only true entries start propagation, and false entries do not block it: %v", got)
	}
	// Both branches leave the retained set. Their join must never be visited.
	visited = nil
	graph.VisitAffected(direct, func(i int) bool {
		visited = append(visited, i)
		return i == 3
	})
	slices.Sort(visited)
	if !slices.Equal(visited, []int{1, 2, 3}) {
		t.Fatalf("walk crossed a rejected branch: %v", visited)
	}
}

func TestDeclaredCycleRejectsTheGraphBeforeScheduling(t *testing.T) {
	for _, deps := range [][][]int{{{0}}, {{1}, {2}, {1}}} {
		graph, err := Compile(len(deps), func(i int) (int, []int) { return i, deps[i] })
		if graph != nil || !errors.Is(err, ErrCycle) {
			t.Fatalf("cycle %v admitted: %v", deps, err)
		}
	}
}

func TestSelectionFollowsRootOrderAndOnlyVisitsReachableDeclarations(t *testing.T) {
	names := []string{"a", "b", "shared", "unused"}
	needs := [][]string{{"shared"}, {"shared"}, nil, {"missing"}}
	got, err := SelectDeclarations(len(names), func(i int) (string, []string) { return names[i], needs[i] }, []string{"b", "a", "b"})
	if err != nil || !slices.Equal(got, []int{2, 1, 0}) {
		t.Fatalf("%v %v", got, err)
	}
	if _, err := SelectDeclarations(len(names), func(i int) (string, []string) { return names[i], needs[i] }, []string{"unused"}); err == nil {
		t.Fatal("accepted missing dependency")
	}
}

func TestRetainedClosureFiltersChangesWithoutRenumberingAnswers(t *testing.T) {
	deps := [][]int{{2}, nil, nil, {0, 2}, {1}}
	graph, err := Compile(len(deps), func(i int) (int, []int) { return i, deps[i] })
	if err != nil {
		t.Fatal(err)
	}
	kept := graph.Retain(func(i int) bool { return i != 1 })
	want := []int{2, 0, 3}
	if !slices.Equal(kept.Order(), want) || kept.Index(4) != -1 {
		t.Fatal(kept.Order())
	}
	for _, tc := range []struct {
		changes map[int]bool
		order   []int
		present bool
	}{
		{map[int]bool{1: true, 2: false}, want, true},
		{map[int]bool{3: true}, []int{2, 0}, true},
		{map[int]bool{0: true}, []int{2}, false},
		{map[int]bool{2: true}, nil, false},
	} {
		got, present := kept.Unaffected(tc.changes, []int{0})
		if !slices.Equal(got, tc.order) || present != tc.present {
			t.Fatalf("%v gave %v, present %t", tc.changes, got, present)
		}
		if !slices.Equal(kept.Order(), want) || kept.Index(3) != 2 {
			t.Fatal("changed previous positions")
		}
	}
}

func TestConcurrentEditsUseOneRetainedOrder(t *testing.T) {
	graph, err := Compile(132, func(i int) (int, []int) {
		if i == 0 {
			return i, nil
		}
		return i, []int{i - 1}
	})
	if err != nil {
		t.Fatal(err)
	}
	kept := graph.Retain(func(int) bool { return true })
	for _, edit := range []int{0, 1, 63, 64, 65, 127, 128, 131} {
		t.Run(fmt.Sprint(edit), func(t *testing.T) {
			t.Parallel()
			order, ok := kept.Unaffected(map[int]bool{edit: true}, []int{64})
			if ok != (edit > 64) || !slices.Equal(order, graph.Order()[:edit]) || kept.Index(131) != 131 {
				t.Fatalf("edit %d returned %v, retained 64: %t", edit, order, ok)
			}
		})
	}
}

// Check reverse propagation against an independent forward walk of the
// original declarations, including roots that depend on other roots.
func TestAffectedRootsMatchFreshDependencyWalk(t *testing.T) {
	const n = 64
	rng := rand.New(rand.NewSource(73))
	for trial := range 200 {
		deps := make([][]int, n)
		for i := 0; i < n-1; i++ {
			for range rng.Intn(5) {
				deps[i] = append(deps[i], i+1+rng.Intn(n-i-1))
			}
		}
		graph, err := Compile(n, func(i int) (int, []int) { return i, deps[i] })
		if err != nil {
			t.Fatal(err)
		}
		direct := map[int]bool{}
		for range rng.Intn(15) {
			direct[rng.Intn(n)] = rng.Intn(3) != 0
		}
		roots := rng.Intn(n + 1)
		var want []int
		changed := make([]bool, n)
		for i := n - 1; i >= 0; i-- {
			changed[i] = direct[i]
			for _, j := range deps[i] {
				changed[i] = changed[i] || changed[j]
			}
		}
		for i := range roots {
			if changed[i] {
				want = append(want, i)
			}
		}
		if got := graph.AffectedRoots(direct, roots); !slices.Equal(got, want) {
			t.Fatalf("trial %d: got %v want %v", trial, got, want)
		}
	}
}

func TestGroupValidationKeepsIndependentWork(t *testing.T) {
	// Group B's first reader depends on A. When A changes, only the
	// independent reader may validate B. C belongs to a blocked join.
	deps := [][]int{nil, {0}, {1, 3}, nil, nil, nil}
	g, err := Compile(len(deps), func(i int) (int, []int) { return i, deps[i] })
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{"A", "B", "C", "B", "A", "D"}
	var c GroupedClosure[int, string]
	group := func(i int) string { return ids[i] }
	c.Retain(g, group, func(int, int) bool { return true })
	for _, tc := range []struct {
		edit               map[int]bool
		reject             string
		want, checks, reps []int
	}{
		{nil, "", []int{0, 1, 3, 2, 4, 5}, []int{0, 1, 2, 5}, []int{0, 1, 2, 5}},
		{nil, "A", []int{3, 5}, []int{0, 3, 5}, []int{3, 5}},
		{nil, "B", []int{0, 4, 5}, []int{0, 1, 5}, []int{0, 5}},
		{map[int]bool{0: true}, "B", []int{4, 5}, []int{3, 4, 5}, []int{4, 5}},
	} {
		var checks []int
		got, reps, err := c.Validate(tc.edit, group, func(i int) (bool, error) {
			checks = append(checks, i)
			return ids[i] != tc.reject, nil
		})
		if err != nil || !slices.Equal(got, tc.want) || !slices.Equal(checks, tc.checks) || !slices.Equal(reps, tc.reps) {
			t.Fatalf("%+v: got %v checks %v representatives %v error %v", tc, got, checks, reps, err)
		}
	}
}

func TestGroupValidationErrorAbortsTheSelection(t *testing.T) {
	g, err := Compile(3, func(i int) (int, []int) { return i, nil })
	if err != nil {
		t.Fatal(err)
	}
	identity := func(i int) int { return i }
	var c GroupedClosure[int, int]
	c.Retain(g, identity, func(i, first int) bool { return true })
	stop := errors.New("tool unavailable")
	for _, edits := range []map[int]bool{nil, {0: true}} {
		order, reps, err := c.Validate(edits, identity, func(i int) (bool, error) {
			if i == 1 {
				return false, stop
			}
			if i == 2 {
				t.Fatal("continued after validation error")
			}
			return true, nil
		})
		if !errors.Is(err, stop) || order != nil || reps != nil {
			t.Fatalf("partial validation: %v %v %v", order, reps, err)
		}
	}
}

// Compare against a fresh walk using only the original forward edges.
// Each declaration depends on earlier positions, so their numeric order
// is also a valid order for the independent evaluation.
func TestGroupedClosureMatchesFreshWalk(t *testing.T) {
	rng := rand.New(rand.NewSource(101))
	const n = 80
	for trial := range 300 {
		var deps [n][]int
		var ids [n]int
		var retain, allowed [n]bool
		changes := map[int]bool{}
		for i := range n {
			if i > 0 {
				for range rng.Intn(4) {
					deps[i] = append(deps[i], rng.Intn(i))
				}
			}
			ids[i] = rng.Intn(12)
			retain[i] = rng.Intn(10) > 0
			allowed[i] = rng.Intn(4) > 0
			if rng.Intn(12) == 0 {
				changes[i] = true
			}
		}
		g, err := Compile(n, func(i int) (int, []int) { return i, deps[i] })
		if err != nil {
			t.Fatal(err)
		}
		group := func(i int) int { return ids[i] }
		var c GroupedClosure[int, int]
		c.Retain(g, group, func(i, first int) bool { return retain[i] })
		var valid, seen [n]bool
		var want, wantChecks, wantReps []int
		for i, id := range ids {
			if changes[i] || !retain[i] || slices.ContainsFunc(deps[i], func(j int) bool { return !valid[j] }) {
				continue
			}
			if !seen[id] {
				seen[id] = true
				wantChecks = append(wantChecks, i)
				if allowed[id] {
					wantReps = append(wantReps, i)
				}
			}
			if allowed[id] {
				valid[i] = true
				want = append(want, i)
			}
		}
		var checks []int
		got, reps, err := c.Validate(changes, group, func(i int) (bool, error) {
			checks = append(checks, i)
			return allowed[ids[i]], nil
		})
		if err != nil || !slices.Equal(want, got) || !slices.Equal(wantChecks, checks) || !slices.Equal(wantReps, reps) {
			t.Fatalf("trial %d: actions %v want %v, checks %v want %v, reps %v want %v, err %v", trial, got, want, checks, wantChecks, reps, wantReps, err)
		}
		var missing, survivors []int
		for j, i := range want {
			if rng.Intn(5) == 0 {
				missing = append(missing, j)
				valid[i] = false
			} else if slices.ContainsFunc(deps[i], func(k int) bool { return !valid[k] }) {
				valid[i] = false
			} else {
				survivors = append(survivors, i)
			}
		}
		kept, answers := Prune(c, got, slices.Clone(got), missing)
		if !slices.Equal(kept, survivors) || !slices.Equal(answers, survivors) || !slices.Equal(got, want) {
			t.Fatalf("trial %d: missing %v left %v with answers %v, want %v", trial, missing, kept, answers, survivors)
		}
	}
}

func retainedGraph(t *testing.T, deps [][]int) (GroupedClosure[int, int], func(int) int) {
	t.Helper()
	g, err := Compile(len(deps), func(i int) (int, []int) { return i, deps[i] })
	if err != nil {
		t.Fatal(err)
	}
	var c GroupedClosure[int, int]
	group := func(i int) int { return i }
	c.Retain(g, group, func(int, int) bool { return true })
	return c, group
}

func TestLateInvalidationKeepsOnlyIndependentAnswers(t *testing.T) {
	// Validation already removed position 0. The first remaining answer
	// belongs to 2, whose consumers are 1 and 4. The other branch survives.
	deps := [][]int{nil, {2}, nil, nil, {1, 3}, {3}}
	c, group := retainedGraph(t, deps)
	order, _, err := c.Validate(map[int]bool{0: true}, group, func(int) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	before := slices.Clone(order)
	values := make([]int, len(order))
	for j, i := range order {
		values[j] = 100 + i
	}
	kept, answers := Prune(c, order, values, []int{slices.Index(order, 2)})
	if !slices.Equal(kept, []int{3, 5}) || !slices.Equal(answers, []int{103, 105}) || !slices.Equal(order, before) {
		t.Fatalf("order %v answers %v original %v", kept, answers, order)
	}
}

func TestRevalidationKeepsAnswerOffsetsAcrossBothEvictions(t *testing.T) {
	deps := [][]int{{2}, nil, nil, {1}, nil, nil}
	c, group := retainedGraph(t, deps)
	direct := map[int]bool{4: true}
	order, values, _, err := Revalidate(c, direct, []int{c.Index(2)}, group, func(i int) (bool, error) {
		if i == 2 || i == 0 || i == 4 {
			t.Fatal("checked excluded action", i)
		}
		return true, nil
	}, func(n int, position func(int) int) ([]int, []int) {
		ids := make([]int, n)
		for j := range ids {
			ids[j] = c.Order()[position(j)]
		}
		return ids, []int{slices.Index(ids, 1)}
	})
	if err != nil || !slices.Equal(order, []int{5}) || !slices.Equal(values, order) || len(direct) != 1 {
		t.Fatal(order, values, direct, err)
	}
}
