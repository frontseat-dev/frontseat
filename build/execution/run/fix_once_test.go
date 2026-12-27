package run

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/source/sourcetest"
	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/cache"
	"github.com/frontseat-dev/frontseat/build/execution/tools/toolstest"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
)

// lettingOnce is a grid that runs nothing and, the first time it is
// asked for a check, says it let go of something the check was handed.
type lettingOnce struct {
	toolstest.Configured
	mu  sync.Mutex
	let bool
}

func (l *lettingOnce) Execute(ctx context.Context, action execution.Action) (execution.Result, error) {
	l.mu.Lock()
	first := !l.let && strings.Contains(action.Label, "lint")
	l.let = l.let || first
	l.mu.Unlock()
	if first {
		return execution.Result{}, fmt.Errorf("%s: %w", action.Label, execution.ErrNotKept)
	}
	return l.Configured.Execute(ctx, action)
}

// A check's fix the run wrote is not run again when the run starts over
// because the grid let something go: what it wrote stays written once,
// and the check passes over it, saying what was written. The control is
// a run that does not start over, which writes it once too.
func TestAFixTheRunWroteIsNotRunAgainWhenTheRunStartsOver(t *testing.T) {
	for _, restarts := range []bool{false, true} {
		snapshot := sourcetest.Workspace(t, map[string]string{"x": "."}, map[string]string{"app/f.txt": "as it is\n"})
		check := fixing([]string{"sh", "-c", "echo fixed >> f.txt"})
		var grid execution.Executor = &toolstest.Configured{}
		if restarts {
			grid = &lettingOnce{}
		}
		runner := Runner{Executor: grid, Answers: &cache.Remembering{Executor: grid}, Fix: true, Kept: t.TempDir()}
		results := make(chan *buildv1.ActionResult, 4)
		events := told(nil)
		events.Finished = func(result *buildv1.ActionResult) { results <- result }
		if err := runner.Run(t.Context(), snapshot, []plan.Action{check}, events); err != nil {
			t.Fatal(err)
		}
		close(results)
		var last *buildv1.ActionResult
		for each := range results {
			last = each
		}
		got, err := os.ReadFile(filepath.Join(snapshot.Root, "app", "f.txt"))
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != "as it is\nfixed\n" {
			t.Errorf("starting over %v: the file says %q; want the fix written once", restarts, got)
		}
		if last.GetOutcome() != buildv1.Outcome_OUTCOME_PASSED || !strings.Contains(last.GetMessage(), "wrote") || len(last.GetRewrites()) != 1 {
			t.Errorf("starting over %v: the check ended %v, %q, with %d rewrites; want passed, saying what was written", restarts, last.GetOutcome(), last.GetMessage(), len(last.GetRewrites()))
		}
	}
}

// fixing is a check of app/f.txt in the repository x whose fix runs a
// command with some tools, and which runs nothing on the grid.
func fixing(fix []string, tools ...string) plan.Action {
	return plan.Action{
		Label: model.Label{Path: "app", Plugin: "custom", Name: "lint"}, Repository: "x", ProjectRoot: "app",
		Sources: []pattern.Group{{Directory: "app", Patterns: []string{"f.txt"}}},
		Declared: &pluginv1.Action{
			Name: "lint", Tools: tools,
			Kind:    &pluginv1.Action_Check{Check: &pluginv1.Check{Fix: &pluginv1.Command{Arguments: fix}, Rewrites: []string{"f.txt"}}},
			Inputs:  []*pluginv1.Input{{Kind: &pluginv1.Input_Source{Source: "f.txt"}}},
			Command: &pluginv1.Command{Arguments: []string{"true"}},
		},
	}
}
