package run

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/engine/source/sourcetest"
	"github.com/frontseat-dev/frontseat/build/engine/exec"
	"github.com/frontseat-dev/frontseat/build/engine/exec/tools"
	"github.com/frontseat-dev/frontseat/build/engine/exec/tools/toolstest"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
)

// A check's fix whose tool the grid let go of after an earlier run of
// the build asked for it has the run start over, as an action handed
// such a tool does, and the fix runs with the tool asked for again. The
// control is the same fix with the tool held, which runs at once.
func TestAFixWhoseToolTheGridLetGoOfStartsTheRunOver(t *testing.T) {
	for _, let := range []bool{false, true} {
		said := filepath.Join(t.TempDir(), "said")
		files := toolstest.Pins(".", "thing", tools.DaemonPlatform())
		files["app/f.txt"] = "as it is\n"
		snapshot := sourcetest.Workspace(t, map[string]string{"x": "."}, files)
		check := plan.Action{
			Label: model.Label{Path: "app", Plugin: "custom", Name: "lint"}, Repository: "x", ProjectRoot: "app",
			Sources: []pattern.Group{{Directory: "app", Patterns: []string{"f.txt"}}},
			Declared: &pluginv1.Action{
				Name: "lint", Tools: []string{"thing"},
				Kind:    &pluginv1.Action_Check{Check: &pluginv1.Check{Fix: &pluginv1.Command{Arguments: []string{"thing", said}}, Rewrites: []string{"f.txt"}}},
				Inputs:  []*pluginv1.Input{{Kind: &pluginv1.Input_Source{Source: "f.txt"}}},
				Command: &pluginv1.Command{Arguments: []string{"true"}},
			},
		}
		grid := &toolstest.Letting{Tool: "thing"}
		shared := &tools.Shared{Executor: grid, Platform: toolstest.Here(), Root: exec.HeldRoot}
		// An earlier run of the build asked for the tool; the grid let it
		// go since.
		grid.Asked(t, shared.Current(), snapshot.Root, snapshot, let)
		runner := Runner{Executor: grid, Answers: &exec.Remembering{Executor: grid}, Fix: true, Kept: t.TempDir(), Tools: shared, Platform: toolstest.Here()}
		finished := make(chan buildv1.Outcome, 4)
		err := runner.Run(t.Context(), snapshot, []plan.Action{check}, told(finished))
		shared.Join()
		if err != nil {
			t.Fatal(err)
		}
		close(finished)
		var outcomes []buildv1.Outcome
		for each := range finished {
			outcomes = append(outcomes, each)
		}
		if len(outcomes) == 0 || outcomes[len(outcomes)-1] != buildv1.Outcome_OUTCOME_PASSED {
			t.Fatalf("let go %v: the check ended %v; want it passed at last", let, outcomes)
		}
		if ran, err := os.ReadFile(said); err != nil || string(ran) != "ran\n" {
			t.Errorf("let go %v: the fix's tool wrote %q, %v; want it run", let, ran, err)
		}
		if want := map[bool]int{false: 1, true: 2}[let]; grid.Installs() != want || slices.Contains(outcomes[:len(outcomes)-1], buildv1.Outcome_OUTCOME_PASSED) {
			t.Errorf("let go %v: the tool was installed %d times, want %d; outcomes %v", let, grid.Installs(), want, outcomes)
		}
	}
}
