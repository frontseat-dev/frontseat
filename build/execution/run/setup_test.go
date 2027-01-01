package run

import (
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/source"
	"github.com/frontseat-dev/frontseat/build/engine/source/sourcetest"
	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/cache"
	"github.com/frontseat-dev/frontseat/build/execution/tools/toolstest"
	"github.com/frontseat-dev/frontseat/internal/testing/testgrid"
	"github.com/frontseat-dev/frontseat/internal/testing/testpins"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
)

func goRunner(t testing.TB, grid execution.Executor) (Runner, *source.Snapshot) {
	t.Helper()
	root := t.TempDir()
	testpins.Go(t, root)
	runner := Runner{Executor: grid, Answers: &cache.Remembering{Executor: grid}, Platform: testgrid.Platform()}
	return runner, sourcetest.Existing(t, new(source.Keeper), root)
}

func TestSharedEnvironmentIsReadyBeforeConsumersStart(t *testing.T) {
	grid := new(toolstest.Configured)
	runner, snapshot := goRunner(t, grid)
	var actions []plan.Action
	for _, name := range []string{"a", "b"} {
		actions = append(actions, plan.Action{Label: model.Label{Name: name}, Declared: &pluginv1.Action{Name: name, Tools: []string{"go"}, Command: &pluginv1.Command{Arguments: []string{"go", "build"}}, Kind: &pluginv1.Action_Build{Build: &pluginv1.Build{}}}})
	}
	finished := make(chan buildv1.Outcome, len(actions))
	events := told(finished)
	events.Started = func(label string) {
		if n := len(grid.Asked()); n != 1 {
			t.Errorf("%s started after %d environment requests, want one", label, n)
		}
	}
	if err := runner.Run(t.Context(), snapshot, actions, events); err != nil {
		t.Fatal(err)
	}
	if len(finished) != len(actions) || len(grid.Asked()) != 1 {
		t.Fatalf("%d outcomes, %d environments", len(finished), len(grid.Asked()))
	}
	close(finished)
	for result := range finished {
		if result != buildv1.Outcome_OUTCOME_PASSED {
			t.Errorf("outcome %v", result)
		}
	}
}

func TestSetupFailureReportsEvaluationOnEachAttempt(t *testing.T) {
	grid := new(failedInstall)
	r, snapshot := goRunner(t, grid)
	evaluations := 0
	r.Evaluated = func(a plan.Action, result *buildv1.ActionResult, _ execution.Result, left map[string]execution.Held, _ plan.ProjectionCheck) {
		evaluations++
		if result.GetOutcome() != buildv1.Outcome_OUTCOME_ERRORED || len(left) != 0 {
			t.Errorf("failed setup reported %v, %v", result, left)
		}
	}
	a := plan.Action{Label: model.Label{Name: "evaluate"}, Declared: &pluginv1.Action{Name: "evaluate", Tools: []string{"go"}, Command: &pluginv1.Command{Arguments: []string{"go", "list"}}, Kind: &pluginv1.Action_Evaluate{Evaluate: &pluginv1.Evaluate{}}}}
	if err := r.Run(t.Context(), snapshot, []plan.Action{a}, told(make(chan buildv1.Outcome, 2))); err != nil {
		t.Fatal(err)
	}
	if evaluations != 2 {
		t.Fatalf("%d evaluation reports, want one per attempt", evaluations)
	}
}
