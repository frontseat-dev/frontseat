package stage

import (
	"slices"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/engine/source/sourcetest"
	"github.com/frontseat-dev/frontseat/build/engine/exec"
	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
)

// told is a compile of the project at app told an import configuration
// in its home and an embedding configuration in its own directory, as
// a Go module's per-package compile is, given the module's go.mod.
func told() plan.Action {
	return plan.Action{
		ProjectRoot: "app",
		Sources:     []pattern.Group{{Patterns: []string{"app/go.mod"}}},
		Declared: &pluginv1.Action{
			Name:    "compile/internal/ui",
			Command: &pluginv1.Command{Arguments: []string{"go", "tool", "compile", "-importcfg", "importcfg"}},
			Files: []*pluginv1.File{
				{Path: "~/compile/importcfg", Content: []byte("packagefile fmt=std/fmt.a\n")},
				{Path: "_compile/embedcfg", Content: []byte("{}"), Executable: true},
			},
			Kind: &pluginv1.Action_Build{Build: &pluginv1.Build{}},
		},
	}
}

// What an action is told (Action.files) is written where it runs before
// it runs, as a shared fetch's files are: of its home in its home, and
// the rest in its project's directory, each as it was told, so each is
// part of what the action is.
func TestWhatAnActionIsToldIsWrittenWhereItRuns(t *testing.T) {
	snapshot := sourcetest.Taken(t, map[string]string{"app/go.mod": "module a.com/app\n"})
	staged, err := Of(t.Context(), snapshot, told(), installed(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if written := staged.Written[".frontseat/home/compile/importcfg"]; string(written.Content) != "packagefile fmt=std/fmt.a\n" || written.Executable {
		t.Errorf("the import configuration is not written in the home: %v", keysOf(staged.Written))
	}
	if written := staged.Written["app/_compile/embedcfg"]; string(written.Content) != "{}" || !written.Executable {
		t.Errorf("the embedding configuration is not written in the project, executable: %v", keysOf(staged.Written))
	}
}

// What an action is told never stands where a file it is given of the
// source is, nor where a file Arrange writes for it is, nor where what
// another action left is given it: one would replace the other without
// a word. The controls are each beside it.
func TestWhatAnActionIsToldStandsInPlaceOfNothingItIsGiven(t *testing.T) {
	snapshot := sourcetest.Taken(t, map[string]string{"app/go.mod": "module a.com/app\n"})
	stage := func(change func(*plan.Action), left map[string]exec.Held) error {
		action := told()
		change(&action)
		_, err := Of(t.Context(), snapshot, action, installed(), nil, left)
		return err
	}
	over := func(at string) func(*plan.Action) {
		return func(action *plan.Action) { action.Declared.Files[1].Path = at }
	}
	arranged := func(at string) func(*plan.Action) {
		return func(action *plan.Action) {
			action.Arranged = []plan.Arranged{{Path: at, Content: []byte("go 1.21\n")}}
		}
	}
	held := exec.Held{Digest: exec.Digest{Hash: strings.Repeat("ab", 32), Size: 3}}
	for _, refused := range []struct {
		name   string
		change func(*plan.Action)
		left   map[string]exec.Held
		says   string
	}{
		{"a file of the source", over("go.mod"), nil, "a file it is given"},
		{"a file Arrange writes", arranged("app/_compile/embedcfg"), nil, "arranged"},
		{"what another action left", func(*plan.Action) {}, map[string]exec.Held{".frontseat/home/compile/importcfg": held}, "another action left"},
		{"a directory Arrange writes a file beneath", arranged("app/_compile/embedcfg/x"), nil, "as though it were a directory"},
	} {
		if err := stage(refused.change, refused.left); err == nil || !strings.Contains(err.Error(), refused.says) {
			t.Errorf("a file told over %s was not refused for it: %v", refused.name, err)
		}
	}
	for _, beside := range []struct {
		name   string
		change func(*plan.Action)
		left   map[string]exec.Held
	}{
		{"the source", over("go.work"), nil},
		{"what Arrange writes", arranged("app/go.work"), nil},
		{"what another action left", func(*plan.Action) {}, map[string]exec.Held{".frontseat/home/compile/other.a": held}},
	} {
		if err := stage(beside.change, beside.left); err != nil {
			t.Errorf("a file told beside %s was refused: %v", beside.name, err)
		}
	}
}

// The directory an evaluation's tool fills for its Plan
// (Evaluate.directory) is asked of the grid as one more output and
// cleared before the command runs, as a result's file is, so only this
// run's files are read. The control is the same evaluation with none.
func TestTheDirectoryAnEvaluationFillsIsAskedOfTheGridAndClearedBeforeItRuns(t *testing.T) {
	snapshot := sourcetest.Taken(t, map[string]string{"app/go.mod": "module a.com/app\n"})
	evaluation := func(directory string) plan.Action {
		return plan.Action{
			ProjectRoot: "app",
			Sources:     []pattern.Group{{Patterns: []string{"app/go.mod"}}},
			Declared: &pluginv1.Action{
				Name:    "evaluate/linux-amd64",
				Command: &pluginv1.Command{Arguments: []string{"go", "list", "-test", "./..."}, Environment: map[string]string{"GOCACHE": "_evaluated"}},
				Kind:    &pluginv1.Action_Evaluate{Evaluate: &pluginv1.Evaluate{Result: &pluginv1.ResultSource{Source: &pluginv1.ResultSource_Stdout{Stdout: &pluginv1.StandardOutput{}}}, Directory: directory}},
			},
		}
	}
	staged, err := Of(t.Context(), snapshot, evaluation("_evaluated"), installed(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(staged.Outputs, "_evaluated") {
		t.Errorf("the directory is not asked of the grid: %q", staged.Outputs)
	}
	if !slices.ContainsFunc(staged.Arguments, func(argument string) bool { return strings.Contains(argument, "app/_evaluated") }) {
		t.Errorf("the confiner is not told to clear the directory: %q", staged.Arguments)
	}
	plain, err := Of(t.Context(), snapshot, evaluation(""), installed(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(plain.Outputs, "_evaluated") || slices.ContainsFunc(plain.Arguments, func(argument string) bool { return strings.Contains(argument, "app/_evaluated") }) {
		t.Errorf("an evaluation that fills no directory asks the grid for one: %q", plain.Outputs)
	}
	held, there, err := Filled(evaluation("_evaluated"), exec.Result{Outputs: map[string]exec.Held{"_evaluated": {Directory: true}}})
	if err != nil || !there || !held.Directory {
		t.Errorf("what the grid holds at the directory is not found: %v %v %v", held, there, err)
	}
}
