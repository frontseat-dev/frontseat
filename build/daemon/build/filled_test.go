package build

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/exec"
	runexec "github.com/frontseat-dev/frontseat/build/engine/exec/run"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
)

// fillingGrid holds one directory an evaluation's tool filled, by its
// files' digests, and brings and lists what it holds.
type fillingGrid struct {
	exec.Executor
	files map[string][]byte
}

func (g fillingGrid) List(context.Context, exec.Held) (map[string]exec.Held, error) {
	listed := map[string]exec.Held{"a": {Directory: true}}
	for name, content := range g.files {
		listed[name] = exec.Held{Digest: exec.Digest{Hash: "of-" + name, Size: int64(len(content))}}
	}
	return listed, nil
}

func (g fillingGrid) Materialize(_ context.Context, held exec.Held, into string) error {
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
	bs := &builds{answered: &exec.Remembering{Executor: fillingGrid{files: files}}}
	evaluation := plan.Action{ProjectRoot: "app", Declared: &pluginv1.Action{
		Name: "evaluate/linux-amd64", Command: &pluginv1.Command{Arguments: []string{"go", "list"}},
		Kind: &pluginv1.Action_Evaluate{Evaluate: &pluginv1.Evaluate{Directory: "_evaluated", Files: []string{"**/*-d"}}},
	}}
	ended := func(outputs map[string]exec.Held) evaluationEnded {
		return evaluationEnded{done: exec.Result{Outputs: outputs}}
	}
	directory := map[string]exec.Held{"_evaluated": {Directory: true, Digest: exec.Digest{Hash: "tree", Size: 10}}}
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
	if _, err := bs.filled(t.Context(), runexec.Runner{}, evaluation, ended(map[string]exec.Held{"_evaluated": {}}), "_evaluated", 3); err == nil || !strings.Contains(err.Error(), "left a file at _evaluated") {
		t.Errorf("a file left in the directory's place was not said: %v", err)
	}
	if _, err := bs.filled(t.Context(), runexec.Runner{}, evaluation, ended(directory), "_evaluated", plan.ReportAtMost-20); err == nil || !strings.Contains(err.Error(), "more than") {
		t.Errorf("files more than a Plan is given beside the result were not refused: %v", err)
	}
	if _, err := bs.filled(t.Context(), runexec.Runner{}, evaluation, ended(directory), "_evaluated", plan.ReportAtMost-31); err != nil {
		t.Errorf("the control: files exactly as many bytes as a Plan is given were refused: %v", err)
	}
}
