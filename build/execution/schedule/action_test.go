package schedule

import (
	"context"
	"fmt"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/plan"
	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/dice"
)

func TestActionKeySharesSuccessAndRetriesFailure(t *testing.T) {
	actions := []plan.Action{action("compile"), action("package", "compile")}
	g, err := Compile(actions, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := &recorder{fails: map[string]bool{"compile": true}}
	a := &attempt{ctx: t.Context(), runner: r, actions: actions, Evaluation: dice.NewEvaluation(g.Topology, successful)}
	a.Start(func(int) {})
	if successful(a.run(0).Value()) {
		t.Fatal("failure admitted as a successful key")
	}
	delete(r.fails, "compile")
	a.Publish(0, a.run(0), func(int) {})
	a.Publish(1, a.run(1), func(int) {})
	if !successful(a.run(1).Value()) {
		t.Fatal("published result lost")
	}
	if got := sorted(r.ran); got != "compile; compile; package out/compile" {
		t.Fatal(got)
	}
}

func TestActionKeyOnlyAcceptsSuccessfulPublishedResults(t *testing.T) {
	actions := []plan.Action{action("compile"), action("verified")}
	g, err := Compile(actions, nil)
	if err != nil {
		t.Fatal(err)
	}
	a := &attempt{ctx: t.Context(), actions: actions, runner: new(recorder), Evaluation: dice.NewEvaluation(g.Topology, successful)}
	a.Seed(1, Ending{Outcome: Passed})
	a.Start(func(int) {})
	a.Publish(0, a.Result(0, Ending{Outcome: Failed}), func(int) {})
	if successful(a.run(0).Value()) {
		t.Fatal("already reported failure returned as a success")
	}
	if v := a.run(1); !v.Unchanged() || !successful(v.Value()) {
		t.Fatal("verified action reran", v)
	}
}

func BenchmarkReplayedPrerequisites(b *testing.B) {
	const n = 1000
	actions := make([]plan.Action, n+1)
	names := make([]string, n)
	order := make([]int, n)
	for i := range n {
		order[i] = i
		names[i] = fmt.Sprint(i)
		actions[i] = action(names[i])
	}
	actions[n] = action("join", names...)
	g, err := Compile(actions, nil)
	if err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		r := new(recorder)
		g.Run(b.Context(), actions, 1, r, order, func(context.Context, int, int) map[string]execution.Held { return nil })
		if len(r.ran) != 1 || r.ran[0] != "join" {
			b.Fatal("verified producer ran")
		}
	}
}

func TestRetainedActionsCutOffEqualOutputAfterReexecution(t *testing.T) {
	actions := []plan.Action{action("compile"), action("link", "compile")}
	g, err := Compile(actions, nil)
	if err != nil {
		t.Fatal(err)
	}
	build := func(previous *History, fail bool, want int) *History {
		t.Helper()
		r := &recorder{fails: map[string]bool{"compile": fail}}
		equal := make(chan int, len(actions))
		h := g.RunRetained(t.Context(), actions, 2, r, nil, nil, previous, func(i int, left map[string]execution.Held) {
			equal <- i
		})
		if len(equal) != want || len(r.ran) != len(actions)-len(r.skipped) {
			t.Fatalf("equal=%d want=%d ran=%v skipped=%v", len(equal), want, r.ran, r.skipped)
		}
		return h
	}
	base := build(nil, false, 0)
	broken := build(base, true, 0)
	build(broken, false, 0)
	build(base, false, 2)
	seeded := g.RunRetained(t.Context(), actions, 1, new(recorder), []int{0, 1}, func(context.Context, int, int) map[string]execution.Held { return nil }, base, nil)
	build(seeded, false, 0)
}

type staleRunner struct{ instant }

func (staleRunner) Run(context.Context, plan.Action, []Handed) Ending {
	return Ending{Outcome: Passed}
}

func TestRunnerCannotClaimOutputEquality(t *testing.T) {
	actions := []plan.Action{action("stale")}
	g, err := Compile(actions, nil)
	if err != nil {
		t.Fatal(err)
	}
	a := &attempt{ctx: t.Context(), runner: staleRunner{}, actions: actions, Evaluation: dice.NewEvaluation(g.Topology, successful)}
	a.Start(func(int) {})
	if got := a.run(0); !successful(got.Value()) || got.Unchanged() {
		t.Fatal(got)
	}
}
