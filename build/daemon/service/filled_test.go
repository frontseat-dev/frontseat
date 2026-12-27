package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/evaluate"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/source"
	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/cache"
	runexec "github.com/frontseat-dev/frontseat/build/execution/run"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
)

// fillingGrid holds one directory an evaluation's tool filled, by its
// files' digests, and brings and lists what it holds.
type fillingGrid struct {
	execution.Executor
	files map[string][]byte
}

func (g fillingGrid) List(context.Context, execution.Held) (map[string]execution.Held, error) {
	listed := map[string]execution.Held{"a": {Directory: true}}
	for name, content := range g.files {
		listed[name] = execution.Held{Digest: execution.Digest{Hash: "of-" + name, Size: int64(len(content))}}
	}
	return listed, nil
}

func (g fillingGrid) Materialize(_ context.Context, held execution.Held, into string) error {
	content, there := g.files[strings.TrimPrefix(held.Digest.Hash, "of-")]
	if !there {
		return fmt.Errorf("the grid holds nothing of %s", held.Digest.Hash)
	}
	return os.WriteFile(into, content, 0o644)
}

// What an evaluation's tool left beneath the directory it fills for its
// Plan (Evaluate.directory) that its patterns select (Evaluate.files) is
// brought whole, each file by its path relative to the evaluation's
// project, sorted, and no directory, nor a file they do not select,
// which is not counted either (the control, exactly as many bytes as a
// Plan is given, holds the record beside the test mains); one
// that left nothing there leaves no file; a file in its place, or more
// than a Plan is given with the result, fails it, and nothing is brought.
// The control is the same directory within what a Plan is given.
func TestWhatAnEvaluationFilledForItsPlanIsBroughtByPath(t *testing.T) {
	files := map[string][]byte{"9e/main-d": []byte("package main\n"), "1a/main-d": []byte("package main // 1\n"), "9e/main-a": []byte("v1 main 1797013951690523000, written now\n")}
	bs := &builds{answered: &cache.Remembering{Executor: fillingGrid{files: files}}}
	evaluation := plan.Action{ProjectRoot: "app", Declared: &pluginv1.Action{
		Name: "evaluate/linux-amd64", Command: &pluginv1.Command{Arguments: []string{"go", "list"}},
		Kind: &pluginv1.Action_Evaluate{Evaluate: &pluginv1.Evaluate{Directory: "_evaluated", Files: []string{"**/*-d"}}},
	}}
	ended := func(outputs map[string]execution.Held) evaluationEnded {
		return evaluationEnded{done: execution.Result{Outputs: outputs}}
	}
	directory := map[string]execution.Held{"_evaluated": {Directory: true, Digest: execution.Digest{Hash: "tree", Size: 10}}}
	filled, err := bs.filled(t.Context(), runexec.Runner{}, evaluation, ended(directory), "_evaluated", 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(filled) != 2 || filled[0].Path != "_evaluated/1a/main-d" || string(filled[0].Content) != "package main // 1\n" || filled[0].SHA256 != "of-1a/main-d" || filled[1].Path != "_evaluated/9e/main-d" {
		t.Errorf("filled = %+v, want each file by its path, sorted", filled)
	}
	if none, err := bs.filled(t.Context(), runexec.Runner{}, evaluation, ended(nil), "_evaluated", 3); err != nil || none != nil {
		t.Errorf("a directory not left gave %v, %v; want no file", none, err)
	}
	if _, err := bs.filled(t.Context(), runexec.Runner{}, evaluation, ended(map[string]execution.Held{"_evaluated": {}}), "_evaluated", 3); err == nil || !strings.Contains(err.Error(), "left a file at _evaluated") {
		t.Errorf("a file left in the directory's place was not said: %v", err)
	}
	if _, err := bs.filled(t.Context(), runexec.Runner{}, evaluation, ended(directory), "_evaluated", plan.ReportAtMost-20); err == nil || !strings.Contains(err.Error(), "more than") {
		t.Errorf("files more than a Plan is given beside the result were not refused: %v", err)
	}
	if _, err := bs.filled(t.Context(), runexec.Runner{}, evaluation, ended(directory), "_evaluated", plan.ReportAtMost-31); err != nil {
		t.Errorf("the control: files exactly as many bytes as a Plan is given were refused: %v", err)
	}
}

// graphGrid is a grid whose evaluation prints a module's whole graph, more
// than the daemon keeps of an answer, says the digest it holds that by,
// and fills a directory for its Plan; it counts each run and each file
// it hands back.
type graphGrid struct {
	files  map[string][]byte
	ran    map[string]int
	handed map[string]int
}

func (g *graphGrid) Prepare(_ context.Context, action execution.Action) (execution.Prepared, error) {
	return execution.Prepared{Key: fmt.Sprint(action.Label, action.Arguments), Execute: func(ctx context.Context) (execution.Result, error) { return g.Execute(ctx, action) }}, nil
}

func (g *graphGrid) Execute(_ context.Context, action execution.Action) (execution.Result, error) {
	g.ran[action.Label]++
	printed := g.files["stdout"]
	sum := sha256.Sum256(printed)
	return execution.Result{
		Stdout:      printed,
		StdoutHeld:  execution.Digest{Hash: hex.EncodeToString(sum[:]), Size: int64(len(printed))},
		Outputs:     map[string]execution.Held{"_evaluated": {Directory: true, Digest: execution.Digest{Hash: "tree", Size: 10}}},
		Observation: &execution.Observation{},
	}, nil
}

func (g *graphGrid) List(context.Context, execution.Held) (map[string]execution.Held, error) {
	listed := map[string]execution.Held{}
	for name, content := range g.files {
		if name != "stdout" {
			listed[name] = execution.Held{Digest: execution.Digest{Hash: "of-" + name, Size: int64(len(content))}}
		}
	}
	return listed, nil
}

func (g *graphGrid) Materialize(_ context.Context, held execution.Held, into string) error {
	name, named := strings.CutPrefix(held.Digest.Hash, "of-")
	if !named {
		name = "stdout"
	}
	g.handed[name]++
	content, there := g.files[name]
	if !there {
		return fmt.Errorf("the grid holds nothing of %s", held.Digest.Hash)
	}
	return os.WriteFile(into, content, 0o644)
}

// An evaluation of a module built one package at a time prints the
// module's whole graph, more than an answer is kept with, and fills a
// directory with the test mains its Plan reads. In a build in which
// nothing changed it is asked of no grid, and what it filled is not
// brought again: only what it printed is, by its digest, and the
// evaluation leaves what it left. The control: an evaluation that
// changed is asked of the grid.
func TestAnEvaluationThatPrintedMuchAndFilledADirectoryIsAskedOfNoGridWhereNothingChanged(t *testing.T) {
	grid := &graphGrid{
		files:  map[string][]byte{"stdout": []byte(strings.Repeat("Pexample.com/app\x00L\x00", 1<<13)), "9e/main-d": []byte("package main\n"), "1a/main-d": []byte("package main // 1\n")},
		ran:    map[string]int{},
		handed: map[string]int{},
	}
	bs := &builds{answered: &cache.Remembering{Executor: grid}}
	runner := runexec.Runner{Answers: bs.answered}
	stdout := &pluginv1.ResultSource{Source: &pluginv1.ResultSource_Stdout{Stdout: &pluginv1.StandardOutput{}}}
	label, err := model.ParseLabel("//app:go.evaluate/graph/linux-amd64")
	if err != nil {
		t.Fatal(err)
	}
	evaluation := plan.Action{Label: label, ProjectRoot: "app", Declared: &pluginv1.Action{
		Name: "evaluate/graph/linux-amd64", Command: &pluginv1.Command{Arguments: []string{"go", "list"}},
		Kind: &pluginv1.Action_Evaluate{Evaluate: &pluginv1.Evaluate{Result: stdout, Directory: "_evaluated", Files: []string{"**/*-d"}}},
	}}
	evaluated := func(arguments ...string) evaluate.Evaluated {
		t.Helper()
		done, err := bs.answered.Execute(t.Context(), execution.Action{Label: evaluation.Label.String(), Arguments: arguments})
		if err != nil {
			t.Fatal(err)
		}
		left := bs.evaluated(t.Context(), runner, source.Tree{}, evaluation, evaluationEnded{result: &buildv1.ActionResult{Outcome: buildv1.Outcome_OUTCOME_PASSED}, done: done, left: done.Outputs})
		if left.Failed != nil {
			t.Fatal(left.Failed)
		}
		return left
	}

	first := evaluated("go", "list")
	again := evaluated("go", "list")

	if grid.ran[evaluation.Label.String()] != 1 {
		t.Errorf("the grid was asked to run the evaluation %d times; want once", grid.ran[evaluation.Label.String()])
	}
	if grid.handed["9e/main-d"] != 1 || grid.handed["1a/main-d"] != 1 {
		t.Errorf("what it filled was brought %v; want each file once", grid.handed)
	}
	if !reflect.DeepEqual(first, again) {
		t.Errorf("answered again, it left %d bytes and %d files; want what it left first, %d bytes and %d files", len(again.Content), len(again.Files), len(first.Content), len(first.Files))
	}
	// The control.
	evaluated("go", "list", "-e")
	if grid.ran[evaluation.Label.String()] != 2 {
		t.Errorf("an evaluation that changed was run %d times in all; want it run again", grid.ran[evaluation.Label.String()])
	}
}

func TestEvaluationRequiresAReadRecordOnlyOnObservingWorkers(t *testing.T) {
	stdout := &pluginv1.ResultSource{Source: &pluginv1.ResultSource_Stdout{Stdout: &pluginv1.StandardOutput{}}}
	action := plan.Action{Declared: &pluginv1.Action{Kind: &pluginv1.Action_Evaluate{Evaluate: &pluginv1.Evaluate{Result: stdout}}}}
	end := evaluationEnded{result: &buildv1.ActionResult{Outcome: buildv1.Outcome_OUTCOME_PASSED}, done: execution.Result{Stdout: []byte("result")}}
	evaluateOn := func(root string) evaluate.Evaluated {
		bs := &builds{executionRoot: root}
		return bs.evaluated(t.Context(), runexec.Runner{}, source.Tree{}, action, end)
	}
	if got := evaluateOn(""); got.Failed != nil || string(got.Content) != "result" || len(got.Touched) != 0 {
		t.Fatalf("plain worker: %+v", got)
	}
	if got := evaluateOn(execution.HeldRoot); !got.Unrun || !errors.Is(got.Failed, execution.ErrUnobserved) {
		t.Fatalf("missing observation: %+v", got)
	}
	end.done.Observation = &execution.Observation{}
	if got := evaluateOn(execution.HeldRoot); got.Failed != nil {
		t.Fatal(got.Failed)
	}
}
