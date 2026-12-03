package stage

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/engine/source/sourcetest"
	"github.com/frontseat-dev/frontseat/build/engine/exec"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/common/confine"
)

// idling is a test, in a directory beneath its project, whose tool says
// it ran no test by the codes given.
func idling(codes ...int32) plan.Action {
	return plan.Action{Repository: "lab", ProjectRoot: "pkg", Declared: &pluginv1.Action{
		Kind:    &pluginv1.Action_Test{Test: &pluginv1.Test{IdleExitCodes: codes}},
		Command: &pluginv1.Command{Arguments: []string{"true"}, Directory: "sub"},
	}}
}

// A test whose tool may say it ran no test tells its confiner by which
// codes, and asks the grid for the mark the confiner leaves, from where
// its command runs. The control: a test that names no code is told
// none and asks for no mark.
func TestATestThatMayRunNoTestAsksForTheMarkOfIt(t *testing.T) {
	snapshot := sourcetest.Taken(t, nil)
	told := func(action plan.Action) (confine.Spec, []string) {
		t.Helper()
		spec, staged := confinedOf(t, snapshot, action)
		return spec, staged.Outputs
	}
	spec, outputs := told(idling(5))
	if !slices.Equal(spec.Idle, []int{5}) || !slices.Contains(outputs, "../../.frontseat/idle") {
		t.Errorf("a test that may run no test was told %v and asks for %v", spec.Idle, outputs)
	}
	spec, outputs = told(idling())
	if spec.Idle != nil || slices.Contains(outputs, "../../.frontseat/idle") {
		t.Errorf("a test that names no code was told %v and asks for %v", spec.Idle, outputs)
	}
}

// What a test's command ended by is the code its confiner's mark says,
// where it ended 0 for one its tool says is a run of no test. The
// controls: a mark that says another code, or anything else, a mark of
// an action that names no code, no mark, and a command that did not end
// 0, which says its own code.
func TestATestEndedByTheCodeItsMarkSays(t *testing.T) {
	mark := func(said string) map[string]exec.Held {
		sum := sha256.Sum256([]byte(said))
		return map[string]exec.Held{"../../.frontseat/idle": {Digest: exec.Digest{Hash: hex.EncodeToString(sum[:]), Size: int64(len(said))}}}
	}
	if code := Ended(idling(5), exec.Result{Outputs: mark("5")}); code != 5 {
		t.Errorf("a test marked 5 ended %d", code)
	}
	for name, c := range map[string]struct {
		action plan.Action
		done   exec.Result
		want   int
	}{
		"another code":     {idling(5), exec.Result{Outputs: mark("1")}, 0},
		"something else":   {idling(5), exec.Result{Outputs: mark("5\n")}, 0},
		"zero":             {idling(0, 5), exec.Result{Outputs: mark("0")}, 0},
		"no code named":    {idling(), exec.Result{Outputs: mark("5")}, 0},
		"no mark":          {idling(5), exec.Result{}, 0},
		"its own code":     {idling(5), exec.Result{ExitCode: 3, Outputs: mark("5")}, 3},
		"a mark elsewhere": {idling(5), exec.Result{Outputs: map[string]exec.Held{".frontseat/idle": mark("5")["../../.frontseat/idle"]}}, 0},
	} {
		if code := Ended(c.action, c.done); code != c.want {
			t.Errorf("%s: ended %d, want %d", name, code, c.want)
		}
	}
}

// marking is a test, in a directory beneath its project, whose tool
// leaves the marker given where it ran no test.
func marking(marker string) plan.Action {
	action := idling()
	action.Declared.GetTest().IdleMarker = marker
	return action
}

// A test whose tool may leave a marker of no test asks the grid for it,
// from where its command runs, and tells its confiner no code. The
// control: a test that names no marker asks for none.
func TestATestThatMayLeaveAMarkerOfNoTestAsksForIt(t *testing.T) {
	snapshot := sourcetest.Taken(t, nil)
	spec, staged := confinedOf(t, snapshot, marking("target/mojo-io/idle"))
	if len(spec.Idle) != 0 || !slices.Contains(staged.Outputs, "../target/mojo-io/idle") {
		t.Errorf("a test that may leave a marker was told %v and asks for %v", spec.Idle, staged.Outputs)
	}
	if _, staged := confinedOf(t, snapshot, marking("")); slices.Contains(staged.Outputs, "../target/mojo-io/idle") {
		t.Errorf("a test that names no marker asks for %v", staged.Outputs)
	}
}

// A test that ended 0 and left its marker ran no test. The controls:
// the same exit without the marker, which passed; the marker left by a
// run that failed, which is what its code says; a directory where the
// marker is; and a marker of a test that names none.
func TestATestThatEndedZeroAndLeftItsMarkerRanNone(t *testing.T) {
	left := map[string]exec.Held{"../target/mojo-io/idle": {}}
	if !Marked(marking("target/mojo-io/idle"), exec.Result{Outputs: left}) {
		t.Error("a test that ended 0 and left its marker ran some")
	}
	for name, c := range map[string]struct {
		action plan.Action
		done   exec.Result
	}{
		"no marker left":    {marking("target/mojo-io/idle"), exec.Result{}},
		"a run that failed": {marking("target/mojo-io/idle"), exec.Result{ExitCode: 1, Outputs: left}},
		"a directory":       {marking("target/mojo-io/idle"), exec.Result{Outputs: map[string]exec.Held{"../target/mojo-io/idle": {Directory: true}}}},
		"no marker named":   {marking(""), exec.Result{Outputs: left}},
	} {
		if Marked(c.action, c.done) {
			t.Errorf("%s: the test ran none", name)
		}
	}
}
