package dice

import (
	"context"
	"errors"
	"math/rand"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
)

func TestOnlyChangedOutputsReachConsumers(t *testing.T) {
	g := New[string, string](func(a, b string) bool { return a == b })
	text := "hello"
	var ran []string
	compute := func(ctx context.Context, key string, read Read[string, string]) (string, error) {
		ran = append(ran, key)
		switch key {
		case "source":
			return text, nil
		case "compile":
			s, err := read("source")
			return strings.TrimSpace(s), err
		case "app", "test":
			return read("compile")
		default:
			t.Fatalf("unexpected %q", key)
			return "", nil
		}
	}
	check := func(changed []string, want ...string) {
		t.Helper()
		ran = nil
		got, err := g.Evaluate(t.Context(), changed, []string{"app", "test"}, compute)
		if err != nil || !slices.Equal(ran, want) || !slices.Equal(got, []string{strings.TrimSpace(text), strings.TrimSpace(text)}) {
			t.Fatalf("got %q, %v, ran %q, want %q", got, err, ran, want)
		}
	}
	check(nil, "app", "compile", "source", "test")
	check(nil)
	text = "hello "
	check([]string{"source"}, "source", "compile")
	check(nil)
	text = "changed"
	check([]string{"source", "source"}, "source", "compile", "app", "test")
	check([]string{"unrelated"})
}

func TestEqualValueReplacesDependencies(t *testing.T) {
	g := New[string, string](func(a, b string) bool { return a == b })
	values := map[string]string{"choice": "a", "a": "same", "b": "same"}
	var ran []string
	compute := func(ctx context.Context, key string, read Read[string, string]) (string, error) {
		ran = append(ran, key)
		switch key {
		case "root":
			return read("selected")
		case "selected":
			k, err := read("choice")
			if err != nil {
				return "", err
			}
			return read(k)
		}
		return values[key], nil
	}
	check := func(changed, want string, calls ...string) {
		t.Helper()
		ran = nil
		got, err := g.Evaluate(t.Context(), []string{changed}, []string{"root"}, compute)
		if err != nil || !slices.Equal(got, []string{want}) || !slices.Equal(ran, calls) {
			t.Fatalf("got %v, %v, ran %q, want %q", got, err, ran, calls)
		}
	}
	check("choice", "same", "root", "selected", "choice", "a")
	values["choice"] = "b"
	check("choice", "same", "choice", "selected", "b")
	values["a"] = "irrelevant"
	check("a", "same")
	values["b"] = "new"
	check("b", "new", "b", "selected", "root")
}

func TestFailedRevisionPublishesNothing(t *testing.T) {
	g := New[string, string](func(a, b string) bool { return a == b })
	failure := errors.New("failed")
	calls := 0
	compute := func(ctx context.Context, k string, read Read[string, string]) (string, error) {
		if k == "bad" {
			return "", failure
		}
		if k == "output" {
			return read("input")
		}
		calls++
		return "value", nil
	}
	if _, err := g.Evaluate(t.Context(), nil, []string{"output"}, compute); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Evaluate(t.Context(), []string{"input"}, []string{"output", "bad"}, compute); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	if _, err := g.Evaluate(t.Context(), nil, []string{"output"}, compute); err != nil || calls != 3 {
		t.Fatalf("calls %d, %v", calls, err)
	}
}

func TestCycleAndCancellationCannotBecomeCachedValues(t *testing.T) {
	g := New[string, string](func(a, b string) bool { return a == b })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cycle := func(ctx context.Context, key string, read Read[string, string]) (string, error) {
		if key == "a" {
			return read("b")
		}
		_, _ = read("a")
		return "ignored error", nil
	}
	if _, err := g.Evaluate(ctx, nil, []string{"a"}, cycle); !errors.Is(err, ErrCycle) {
		t.Fatal(err)
	}
	if _, err := g.Evaluate(ctx, nil, []string{"a"}, func(context.Context, string, Read[string, string]) (string, error) { cancel(); return "stale", nil }); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	got, err := g.Evaluate(t.Context(), nil, []string{"a"}, func(context.Context, string, Read[string, string]) (string, error) { return "fresh", nil })
	if err != nil || !slices.Equal(got, []string{"fresh"}) {
		t.Fatal(got, err)
	}
}

func TestPartialBuildsMatchFreshEvaluation(t *testing.T) {
	// Each node uses a mutable selector and two lower numbered nodes.
	// Keep requesting different roots while changing the selectors so some
	// consumers skip many revisions before they are next requested.
	g := New[int, int](func(a, b int) bool { return a == b })
	rng := rand.New(rand.NewSource(17))
	var state [64]int
	compute := func(ctx context.Context, k int, read Read[int, int]) (int, error) {
		if k < 4 {
			return state[k], nil
		}
		a, err := read((k + state[k]) % k)
		if err != nil {
			return 0, err
		}
		b, err := read(k / 2)
		return (a + b + state[k]) % 13, err
	}
	for range 500 {
		key := rng.Intn(len(state))
		state[key] = rng.Intn(31)
		target := rng.Intn(len(state))
		got, err := g.Evaluate(t.Context(), []int{key}, []int{target}, compute)
		var want [64]int
		for i := range want {
			want[i], _ = compute(t.Context(), i, func(k int) (int, error) { return want[k], nil })
		}
		if err != nil || got[0] != want[target] {
			t.Fatalf("changed %d, requested %d: got %v, %v, expected %d", key, target, got, err, want[target])
		}
	}
}

func TestCanceledWaiterLeavesActiveRevisionAlone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := New[int, int](func(a, b int) bool { return a == b })
		release := make(chan struct{})
		done := make(chan error, 2)
		calls := 0
		compute := func(context.Context, int, Read[int, int]) (int, error) { calls++; <-release; return 8, nil }
		request := func(ctx context.Context) { _, err := g.Evaluate(ctx, nil, []int{1}, compute); done <- err }
		go request(t.Context())
		synctest.Wait()
		ctx, cancel := context.WithCancel(t.Context())
		go request(ctx)
		synctest.Wait()
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		close(release)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		v, err := g.Evaluate(t.Context(), nil, []int{1}, compute)
		if err != nil || v[0] != 8 || calls != 1 {
			t.Fatalf("got %v, %v, calls %d", v, err, calls)
		}
	})
}

func TestRetainKeepsOnlyReachableDependencies(t *testing.T) {
	g := New[int, int](func(a, b int) bool { return a == b })
	calls := 0
	compute := func(ctx context.Context, k int, read Read[int, int]) (int, error) {
		calls++
		if k < 2 {
			return read(2)
		}
		return k, nil
	}
	if _, err := g.Evaluate(t.Context(), nil, []int{0, 1}, compute); err != nil {
		t.Fatal(err)
	}
	if err := g.Retain(t.Context(), []int{0}); err != nil {
		t.Fatal(err)
	}
	if g.nodeCount() != 2 || len(g.node(2).users) != 1 {
		t.Fatal("did not drop discarded edges")
	}
	if _, err := g.Evaluate(t.Context(), []int{2}, []int{0, 1}, compute); err != nil || calls != 5 {
		t.Fatalf("calls %d: %v", calls, err)
	}
	if err := g.Retain(t.Context(), nil); err != nil || g.nodeCount() != 0 {
		t.Fatal("graph was not cleared")
	}
}

func TestOnlyAffectedDependenciesNeedValidation(t *testing.T) {
	g := New[int, int](func(a, b int) bool { return a == b })
	var values [1000]int
	const root = 1000
	compute := func(_ context.Context, k int, read Read[int, int]) (int, error) {
		if k != root {
			return values[k], nil
		}
		sum := 0
		for i := range values {
			v, err := read(i)
			if err != nil {
				return 0, err
			}
			sum += v
		}
		return sum, nil
	}
	eval := func(changed, roots []int) []int {
		t.Helper()
		got, err := g.Evaluate(t.Context(), changed, roots, compute)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	eval(nil, []int{root})
	eval([]int{700}, nil)
	if deps := g.node(root).affected(); len(deps) != 1 || deps[0].key != 700 {
		t.Fatalf("checking %d dependencies for one edit", len(deps))
	}
	values[20] = 2
	eval([]int{20}, []int{20})
	values[900] = 3
	if got := eval([]int{900}, []int{root}); got[0] != 5 {
		t.Fatalf("lost an earlier edit, got %v", got)
	}
}
