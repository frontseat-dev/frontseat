package stage

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/source/sourcetest"
	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/cache"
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
	staged, err := Of(t.Context(), snapshot, nil, told(), installed(), nil, nil)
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
	stage := func(change func(*plan.Action), left map[string]execution.Held) error {
		action := told()
		change(&action)
		_, err := Of(t.Context(), snapshot, nil, action, installed(), nil, left)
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
	held := execution.Held{Digest: execution.Digest{Hash: strings.Repeat("ab", 32), Size: 3}}
	for _, refused := range []struct {
		name   string
		change func(*plan.Action)
		left   map[string]execution.Held
		says   string
	}{
		{"a file of the source", over("go.mod"), nil, "a file it is given"},
		{"a file Arrange writes", arranged("app/_compile/embedcfg"), nil, "arranged"},
		{"what another action left", func(*plan.Action) {}, map[string]execution.Held{".frontseat/home/compile/importcfg": held}, "another action left"},
		{"a directory Arrange writes a file beneath", arranged("app/_compile/embedcfg/x"), nil, "as though it were a directory"},
	} {
		if err := stage(refused.change, refused.left); err == nil || !strings.Contains(err.Error(), refused.says) {
			t.Errorf("a file told over %s was not refused for it: %v", refused.name, err)
		}
	}
	for _, beside := range []struct {
		name   string
		change func(*plan.Action)
		left   map[string]execution.Held
	}{
		{"the source", over("go.work"), nil},
		{"what Arrange writes", arranged("app/go.work"), nil},
		{"what another action left", func(*plan.Action) {}, map[string]execution.Held{".frontseat/home/compile/other.a": held}},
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
	staged, err := Of(t.Context(), snapshot, nil, evaluation("_evaluated"), installed(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(staged.Outputs, "_evaluated") {
		t.Errorf("the directory is not asked of the grid: %q", staged.Outputs)
	}
	if !strings.Contains(string(staged.Told), "app/_evaluated") {
		t.Errorf("the confiner is not told to clear the directory: %s", staged.Told)
	}
	plain, err := Of(t.Context(), snapshot, nil, evaluation(""), installed(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(plain.Outputs, "_evaluated") || strings.Contains(string(plain.Told), "app/_evaluated") {
		t.Errorf("an evaluation that fills no directory asks the grid for one: %q", plain.Outputs)
	}
	held, there, err := Filled(evaluation("_evaluated"), execution.Result{Outputs: map[string]execution.Held{"_evaluated": {Directory: true}}})
	if err != nil || !there || !held.Directory {
		t.Errorf("what the grid holds at the directory is not found: %v %v %v", held, there, err)
	}
}

// readied is an executor that counts the actions it makes ready and
// knows each by what is written for it.
type readied struct{ made int }

func (r *readied) Prepare(ctx context.Context, action execution.Action) (execution.Prepared, error) {
	r.made++
	key := ""
	for _, at := range slices.Sorted(maps.Keys(action.Written)) {
		key += fmt.Sprintf("%s=%q,%v;", at, action.Written[at].Content, action.Written[at].Executable)
	}
	return execution.Prepared{Key: key, Execute: func(ctx context.Context) (execution.Result, error) { return r.Execute(ctx, action) }}, nil
}

func (*readied) Execute(context.Context, execution.Action) (execution.Result, error) {
	return execution.Result{Outputs: map[string]execution.Held{}}, nil
}

// What an action is told is part of what the daemon knows it by before
// it is made ready (its definition): each told file changed alone, its
// content, whether it runs or where it is, has the action made ready
// again. The control: the action staged again as it was is answered from
// what was kept, and not made ready.
func TestAnActionWhoseToldFilesChangeIsMadeReadyAgain(t *testing.T) {
	snapshot := sourcetest.Taken(t, map[string]string{"app/go.mod": "module a.com/app\n"})
	for name, change := range map[string]func(*plan.Action){
		"what a told file holds":   func(a *plan.Action) { a.Declared.Files[0].Content = []byte("packagefile fmt=std/fmt2.a\n") },
		"whether a told file runs": func(a *plan.Action) { a.Declared.Files[1].Executable = false },
		"where a told file is":     func(a *plan.Action) { a.Declared.Files[1].Path = "_compile/embedcfg2" },
		"a told file more": func(a *plan.Action) {
			a.Declared.Files = append(a.Declared.Files, &pluginv1.File{Path: "_compile/more", Content: []byte("more")})
		},
	} {
		t.Run(name, func(t *testing.T) {
			grid := &readied{}
			kept := &cache.Remembering{Executor: grid}
			run := func(action plan.Action) {
				t.Helper()
				staged, err := Of(t.Context(), snapshot, nil, action, installed(), nil, nil)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := kept.Execute(t.Context(), staged); err != nil {
					t.Fatal(err)
				}
			}
			run(told())
			run(told())
			if grid.made != 1 {
				t.Fatalf("the same action was made ready %d times; want once", grid.made)
			}
			action := told()
			change(&action)
			run(action)
			if grid.made != 2 {
				t.Errorf("once %s changed, the action was made ready %d times in all; want twice", name, grid.made)
			}
		})
	}
}

func TestStageMarksOnlyActionIDArguments(t *testing.T) {
	snapshot := sourcetest.Taken(t, map[string]string{"app/go.mod": "module a.com/app\n"})
	a := told()
	a.Declared.Command.Arguments = []string{"compile", "-buildid", "{frontseat.action_id}"}
	staged, err := Of(t.Context(), snapshot, nil, a, installed(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(staged.ActionIDArguments, []int{2}) {
		t.Fatalf("ID positions %v", staged.ActionIDArguments)
	}
}
