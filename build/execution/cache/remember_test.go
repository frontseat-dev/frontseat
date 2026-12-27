package cache_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/cache"
)

// counting is an executor that knows an action by its label and its
// arguments, counts what it is asked to run, and answers as a test
// says.
type counting struct {
	ran  map[string]int
	exit map[string]int
	err  map[string]error
}

func (c *counting) Prepare(_ context.Context, action execution.Action) (execution.Prepared, error) {
	return byKey(c, action, fmt.Sprint(action.Label, action.Arguments)), nil
}

// byKey is an action an executor knows by a key, to be answered by it
// as it is.
func byKey(executor execution.Executor, action execution.Action, key string) execution.Prepared {
	return execution.Prepared{Key: key, Execute: func(ctx context.Context) (execution.Result, error) { return executor.Execute(ctx, action) }}
}

func (c *counting) Execute(_ context.Context, action execution.Action) (execution.Result, error) {
	if c.ran == nil {
		c.ran = map[string]int{}
	}
	c.ran[action.Label]++
	if err := c.err[action.Label]; err != nil {
		return execution.Result{}, err
	}
	return execution.Result{Queued: new(time.Second), ExitCode: c.exit[action.Label], Stdout: []byte("ran " + action.Label), Outputs: map[string]execution.Held{"out": {Digest: execution.Digest{Hash: action.Label, Size: 1}}}}, nil
}

func asked(t *testing.T, e execution.Executor, label string, arguments ...string) execution.Result {
	t.Helper()
	result, err := e.Execute(context.Background(), execution.Action{Label: label, Arguments: arguments})
	if err != nil {
		t.Fatal(err)
	}
	return result
}

// What the grid answered for an action is what it answers for the same
// action: the daemon keeps the answer, and does not ask again.
func TestAnActionAnsweredForIsNotAskedAgain(t *testing.T) {
	grid := &counting{}
	kept := &cache.Remembering{Executor: grid}

	first := asked(t, kept, "//a:compile", "go", "build")
	again := asked(t, kept, "//a:compile", "go", "build")
	if first.Queued == nil || again.Queued != nil {
		t.Error("only the first request should have a grid queue time")
	}

	if grid.ran["//a:compile"] != 1 {
		t.Errorf("the grid was asked %d times; want once", grid.ran["//a:compile"])
	}
	if first.Cached || !again.Cached {
		t.Errorf("the first answer says it was kept: %v, the second: %v; want only the second to", first.Cached, again.Cached)
	}
	if string(again.Stdout) != "ran //a:compile" || again.Outputs["out"].Digest.Hash != "//a:compile" {
		t.Errorf("answered again with %q and %v; want what the grid answered", again.Stdout, again.Outputs)
	}
	// The control: another action is another question.
	asked(t, kept, "//a:compile", "go", "build", "-race")
	if grid.ran["//a:compile"] != 2 {
		t.Errorf("an action with other arguments was asked of the grid %d times in all; want it asked", grid.ran["//a:compile"])
	}
}

// Only what the grid keeps is kept: an action that failed is run again
// by the grid, and so it is asked again; one that could not be run has
// no answer at all.
func TestWhatFailedIsAskedAgain(t *testing.T) {
	grid := &counting{exit: map[string]int{"//a:test": 1}, err: map[string]error{"//a:lint": errors.New("the grid is away")}}
	kept := &cache.Remembering{Executor: grid}

	asked(t, kept, "//a:test")
	asked(t, kept, "//a:test")
	for range 2 {
		if _, err := kept.Execute(context.Background(), execution.Action{Label: "//a:lint"}); err == nil {
			t.Fatal("an action the grid could not run was answered for")
		}
	}

	if grid.ran["//a:test"] != 2 || grid.ran["//a:lint"] != 2 {
		t.Errorf("the grid was asked %v; want each asked both times", grid.ran)
	}
}

// What was answered names content the grid may since have let go. An
// action handed such content says so, and then nothing kept is gone by:
// everything is asked again.
func TestWhatIsKeptIsLetGoWhenTheGridHasLetGo(t *testing.T) {
	grid := &counting{err: map[string]error{"//b:compile": execution.ErrNotKept}}
	kept := &cache.Remembering{Executor: grid}
	asked(t, kept, "//a:compile")

	if _, err := kept.Execute(context.Background(), execution.Action{Label: "//b:compile"}); !errors.Is(err, execution.ErrNotKept) {
		t.Fatalf("err %v; want what the grid said", err)
	}
	asked(t, kept, "//a:compile")

	if grid.ran["//a:compile"] != 2 {
		t.Errorf("the grid was asked %d times; want it asked again once it had let something go", grid.ran["//a:compile"])
	}
}

// plain is an executor that cannot say what an action is.
type plain struct{ ran int }

func (p *plain) Execute(context.Context, execution.Action) (execution.Result, error) {
	p.ran++
	return execution.Result{}, nil
}

// An executor that cannot say whether two actions are the same is asked
// every time.
func TestAnExecutorThatCannotTellActionsApartIsAlwaysAsked(t *testing.T) {
	grid := &plain{}
	kept := &cache.Remembering{Executor: grid}

	asked(t, kept, "//a:compile")
	asked(t, kept, "//a:compile")

	if grid.ran != 2 {
		t.Errorf("asked %d times; want both", grid.ran)
	}
}
