package stage

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/plan"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/source/sourcetest"
	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/common/confine"
)

// idling is a test, in a directory beneath its project, whose runner
// reports the run in report.xml and ends a run of no tests by code, or
// names no code where it is 0.
func idling(code int32) plan.Action {
	return plan.Action{Repository: "lab", ProjectRoot: "pkg", Declared: &pluginv1.Action{
		Kind: &pluginv1.Action_Test{Test: &pluginv1.Test{Report: &pluginv1.TestReport{
			Source: &pluginv1.ResultSource{Source: &pluginv1.ResultSource_File{File: "report.xml"}}, NoTestsExitCode: code,
		}}},
		Command: &pluginv1.Command{Arguments: []string{"true"}, Directory: "sub"},
	}}
}

// A test whose runner ends a run of no tests otherwise than 0 tells its
// confiner by which code, and asks the grid for the mark the confiner
// leaves, from where its command runs. The control: a test that names no
// code is told none and asks for no mark.
func TestATestThatMayRunNoTestAsksForTheMarkOfIt(t *testing.T) {
	snapshot := sourcetest.Taken(t, nil)
	told := func(action plan.Action) (confine.Action, []string) {
		t.Helper()
		spec, staged := confinedOf(t, snapshot, action)
		return spec, staged.Outputs
	}
	spec, outputs := told(idling(5))
	if spec.NoTests != 5 || !slices.Contains(outputs, "../../.frontseat/idle") {
		t.Errorf("a test that may run no test was told %v and asks for %v", spec.NoTests, outputs)
	}
	spec, outputs = told(idling(0))
	if spec.NoTests != 0 || slices.Contains(outputs, "../../.frontseat/idle") {
		t.Errorf("a test that names no code was told %v and asks for %v", spec.NoTests, outputs)
	}
}

// What a test's command ended by is the code its confiner's mark says,
// where it ended 0 for one its tool says is a run of no test. The
// controls: a mark that says another code, or anything else, a mark of
// an action that names no code, no mark, and a command that did not end
// 0, which says its own code.
func TestATestEndedByTheCodeItsMarkSays(t *testing.T) {
	mark := func(said string) map[string]execution.Held {
		sum := sha256.Sum256([]byte(said))
		return map[string]execution.Held{"../../.frontseat/idle": {Digest: execution.Digest{Hash: hex.EncodeToString(sum[:]), Size: int64(len(said))}}}
	}
	if code := Ended(idling(5), execution.Result{Outputs: mark("5")}); code != 5 {
		t.Errorf("a test marked 5 ended %d", code)
	}
	for name, c := range map[string]struct {
		action plan.Action
		done   execution.Result
		want   int
	}{
		"another code":     {idling(5), execution.Result{Outputs: mark("1")}, 0},
		"something else":   {idling(5), execution.Result{Outputs: mark("5\n")}, 0},
		"zero":             {idling(5), execution.Result{Outputs: mark("0")}, 0},
		"no code named":    {idling(0), execution.Result{Outputs: mark("5")}, 0},
		"no mark":          {idling(5), execution.Result{}, 0},
		"its own code":     {idling(5), execution.Result{ExitCode: 3, Outputs: mark("5")}, 3},
		"a mark elsewhere": {idling(5), execution.Result{Outputs: map[string]execution.Held{".frontseat/idle": mark("5")["../../.frontseat/idle"]}}, 0},
	} {
		if code := Ended(c.action, c.done); code != c.want {
			t.Errorf("%s: ended %d, want %d", name, code, c.want)
		}
	}
}
