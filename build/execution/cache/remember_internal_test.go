package cache

import (
	"context"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/build/execution"
)

// once is an executor that knows every action as the same one, and
// counts what it is asked.
type once struct{ ran int }

func (o *once) Prepare(_ context.Context, action execution.Action) (execution.Prepared, error) {
	return execution.Prepared{Key: "the action", Execute: func(ctx context.Context) (execution.Result, error) { return o.Execute(ctx, action) }}, nil
}

func (o *once) Execute(context.Context, execution.Action) (execution.Result, error) {
	o.ran++
	return execution.Result{}, nil
}

// A grid says what it holds when it answers, and is free to let it go
// later. What it answered is gone by for as long as Bazel goes by what
// a remote cache answered, and then it is asked again.
func TestAnAnswerIsGoneByForAWhileAndThenAskedForAgain(t *testing.T) {
	grid := &once{}
	now := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	kept := &Remembering{Executor: grid, now: func() time.Time { return now }}
	ask := func() {
		t.Helper()
		if _, err := kept.Execute(context.Background(), execution.Action{}); err != nil {
			t.Fatal(err)
		}
	}
	ask()

	now = now.Add(execution.CacheLifetime - time.Second)
	ask()
	if grid.ran != 1 {
		t.Fatalf("a second short of how long an answer lasts, the grid was asked %d times; want once", grid.ran)
	}

	now = now.Add(2 * time.Second)
	ask()
	if grid.ran != 2 {
		t.Errorf("a second past how long an answer lasts, the grid was asked %d times; want it asked again", grid.ran)
	}
	// What it answered then lasts as long again.
	now = now.Add(execution.CacheLifetime - time.Second)
	ask()
	if grid.ran != 2 {
		t.Errorf("the grid was asked %d times; want the newer answer gone by", grid.ran)
	}
}

// What is kept beside the actions is gone by as long as an answer is,
// and then let go of.
func TestWhatIsKeptBesideTheActionsIsGoneByForAWhile(t *testing.T) {
	now := time.Now()
	kept := &Remembering{now: func() time.Time { return now }}
	kept.Keep(t.Context(), "tool", "tree", kept.Since())
	now = now.Add(execution.CacheLifetime - time.Second)
	if _, there := kept.Recall(t.Context(), "tool"); !there {
		t.Fatal("the control: within its while, it was not recalled")
	}
	now = now.Add(2 * time.Second)
	if got, there := kept.Recall(t.Context(), "tool"); there {
		t.Errorf("after its while, recalled %v; want nothing", got)
	}
	kept.Begin(t.Context())
	if len(kept.kept) != 0 {
		t.Errorf("a run began and kept %v; want what is too old let go of", kept.kept)
	}
}

type validatingGrid struct {
	once
	host, replaced bool
}

func (g *validatingGrid) RequiresPreparation() bool           { return g.host }
func (g *validatingGrid) Vouch(context.Context) (bool, error) { return !g.replaced, nil }

func TestRetainedDefinitionStillRequiresACurrentAnswer(t *testing.T) {
	grid := new(validatingGrid)
	now := time.Now()
	r := &Remembering{Executor: grid, now: func() time.Time { return now }}
	ctx := t.Context()
	var d Definition
	ask := func(fresh bool) {
		t.Helper()
		_, err := r.ExecuteRecording(ctx, execution.Action{Files: told{}, Fresh: fresh}, &d)
		if err != nil {
			t.Fatal(err)
		}
	}
	check := func(want bool) {
		t.Helper()
		answer, ok := r.Reuse(ctx, d)
		if ok != want || ok && !answer.Cached {
			t.Fatalf("reuse=%v cached=%v want %v", ok, answer.Cached, want)
		}
	}
	ask(false)
	check(true)
	grid.host = true
	check(false)
	grid.host = false
	check(true)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, hit := r.Reuse(canceled, d); hit {
		t.Fatal("canceled lookup returned a hit")
	}
	now = now.Add(execution.CacheLifetime)
	check(false)
	ask(false)
	check(true)
	grid.replaced = true
	r.Begin(ctx)
	check(false)
	r.Settle()
	grid.replaced = false
	ask(false)
	check(true)
	ask(true)
	check(false)
}

func TestGroupRequiresCurrentAnswersFromOneCache(t *testing.T) {
	grid := new(validatingGrid)
	now := time.Now()
	r := &Remembering{Executor: grid, now: func() time.Time { return now }}
	ask := func() Group {
		t.Helper()
		var d Definition
		_, err := r.ExecuteRecording(t.Context(), execution.Action{Files: told{}}, &d)
		if err != nil {
			t.Fatal(err)
		}
		var g Group
		if !g.Add(d) || g.Lookup(t.Context(), r) == nil {
			t.Fatal("successful answer not grouped")
		}
		return g
	}
	g := ask()
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if g.Lookup(canceled, r) != nil {
		t.Fatal("canceled group lookup")
	}
	grid.host = true
	if g.Lookup(t.Context(), r) != nil {
		t.Fatal("skipped required host preparation")
	}
	grid.host = false
	if hits := g.Lookup(t.Context(), r); len(hits) != 1 || !hits.Answer(0).Cached {
		t.Fatal("lost the valid answer")
	}
	if g.Lookup(t.Context(), &Remembering{Executor: grid}) != nil {
		t.Fatal("crossed caches")
	}
	now = now.Add(execution.CacheLifetime)
	if g.Lookup(t.Context(), r) != nil {
		t.Fatal("expired")
	}
	g = ask()
	if _, err := r.Execute(t.Context(), execution.Action{Files: told{}, Fresh: true}); err != nil {
		t.Fatal(err)
	}
	if g.Lookup(t.Context(), r) != nil {
		t.Fatal("replaced answer")
	}
	g = ask()
	grid.replaced = true
	r.Begin(t.Context())
	defer r.Settle()
	if g.Lookup(t.Context(), r) != nil {
		t.Fatal("changed grid")
	}
}
