package service

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/tools/toolstest"
	"github.com/frontseat-dev/frontseat/internal/testing/testpins"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
)

// directives is a workspace of two Go modules, app, one of whose files
// holds a directive, and lib, which holds none, its files settled as a
// checkout's are.
func directives(t testing.TB, directive bool) string {
	t.Helper()
	workspace := t.TempDir()
	main := "package main\n\nfunc main() {}\n"
	if directive {
		main = "package main\n\n//go:generate echo generated\n\nfunc main() {}\n"
	}
	write(t, workspace, "app/go.mod", "module example.com/app\n\ngo 1.27\n")
	write(t, workspace, "app/main.go", main)
	write(t, workspace, "app/main_test.go", "package main\n\nimport \"testing\"\n\nfunc TestMain(t *testing.T) {}\n")
	write(t, workspace, "lib/go.mod", "module example.com/lib\n\ngo 1.27\n")
	write(t, workspace, "lib/lib.go", "package lib\n\nconst A = 1\n")
	testpins.Go(t, workspace)
	settled(t, workspace)
	return workspace
}

// builtWith builds the workspace, generating where generates, holds the run to
// having passed, and says the labels of the actions it ran or found.
func builtWith(t *testing.T, c clients, generates bool) []string {
	t.Helper()
	op := buildv1.BuildOperation_BUILD_OPERATION_BUILD
	if generates {
		op = buildv1.BuildOperation_BUILD_OPERATION_GENERATE
	}
	created, err := c.builds.CreateBuild(context.Background(), &buildv1.CreateBuildRequest{Operation: op})
	if err != nil {
		t.Fatal(err)
	}
	run := wait(t, c.builds, created.GetBuild().GetId())
	ended := actions(t, c, run)
	if run.GetExitCode() != buildv1.ExitCode_EXIT_CODE_SUCCESS {
		var failed []string
		for label, action := range ended {
			if action.GetOutcome() != buildv1.Outcome_OUTCOME_PASSED && action.GetOutcome() != buildv1.Outcome_OUTCOME_IDLE {
				failed = append(failed, label+" "+action.GetOutcome().String()+": "+action.GetMessage())
			}
		}
		t.Fatalf("generates %t: the run ended %v %s: %s %v", generates, run.GetState(), run.GetExitCode(), run.GetFailure(), failed)
	}
	return slices.Sorted(maps.Keys(ended))
}

// askedSince says, of the spans of the runs from one of them on, how many
// plugin calls were made, and which evaluations ran or were made ready.
func askedSince(recorder *tracetest.SpanRecorder, from int) (asked int, evaluated []string) {
	for _, span := range recorder.Ended()[from:] {
		if span.Name() == "plugin" {
			asked++
		}
		if span.Name() != "action" {
			continue
		}
		for _, attribute := range span.Attributes() {
			if label := attribute.Value.Emit(); strings.Contains(label, ".evaluate") {
				evaluated = append(evaluated, label)
			}
		}
	}
	return asked, evaluated
}

// A build and a generate over one source are one evaluation and one
// planning: whichever a daemon is asked first, the other, and each again,
// asks no plugin and runs no evaluation, each keeping the module's
// producer, which the build holds the checkout to. The control: a body
// edit of the file that holds the directive, given to the module's
// listing whole, lists that module again, and not the other.
func TestSwitchingBetweenABuildAndAGenerateEvaluatesAndPlansNothingAgain(t *testing.T) {
	t.Parallel()
	workspace := directives(t, true)
	c, recorder, grid := generatingOver(t, workspace)
	const producer = "//app:go.generate"
	if built := builtWith(t, c, false); !slices.Contains(built, producer) {
		t.Fatalf("a build did not run %s", producer)
	}
	first, err := c.daemon.graph.session.Stats(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	from := len(recorder.Ended())
	for i, generates := range []bool{true, false, true} {
		if got := builtWith(t, c, generates); !slices.Contains(got, producer) {
			t.Errorf("run %d, generates %t, did not run %s", i, generates, producer)
		}
	}
	asked, evaluated := askedSince(recorder, from)
	if asked != 0 || len(evaluated) != 0 {
		t.Errorf("switching between a build and a generate asked plugins %d times and ran evaluations %v; want none", asked, evaluated)
	}
	after, err := c.daemon.graph.session.Stats(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if after.Evaluations != first.Evaluations || after.Plans != first.Plans {
		t.Errorf("switching: evaluated %d times and planned %d, after %d and %d; want neither again", after.Evaluations, after.Plans, first.Evaluations, first.Plans)
	}

	// The control: the file that holds the directive edited in its body.
	file := filepath.Join(workspace, "app", "main.go")
	held, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	write(t, workspace, "app/main.go", string(held)+"\nvar edited = 1\n")
	grid.mu.Lock()
	clear(grid.actions)
	grid.mu.Unlock()
	builtWith(t, c, true)
	grid.mu.Lock()
	sent := slices.Sorted(maps.Keys(grid.actions))
	grid.mu.Unlock()
	listing := func(module string) bool {
		return slices.ContainsFunc(sent, func(label string) bool {
			return strings.HasPrefix(label, module) && strings.Contains(label, ".evaluate")
		})
	}
	if !listing("//app:") || listing("//lib:") {
		t.Errorf("with app's directive file edited in its body, the grid ran %v; want app's listings run again and none of lib's", sent)
	}
}

// sending is a grid that keeps each action it was asked to run, by label,
// and answers one that generates source in place as a worker that
// records does: it touched and changed nothing.
type sending struct {
	asking
	mu      sync.Mutex
	actions map[string]execution.Action
}

func (s *sending) Execute(ctx context.Context, action execution.Action) (execution.Result, error) {
	// What a build's tools are is asked once, by whichever action needs
	// a tool first, told what that one is told: no part of any one plan.
	if !toolstest.Asks(action) {
		s.mu.Lock()
		s.actions[action.Label] = action
		s.mu.Unlock()
	}
	if action.Changes {
		return execution.Result{Observation: &execution.Observation{Files: map[string]execution.Entry{}}}, nil
	}
	return s.asking.Execute(ctx, action)
}

// Prepare implements execution.Preparing, as the grid it wraps does, running
// the action here.
func (s *sending) Prepare(ctx context.Context, action execution.Action) (execution.Prepared, error) {
	return keyed(ctx, s, s.Key, action)
}

// generatingOver serves a workspace over a grid that keeps what it was
// sent (sending), recording the spans of its runs.
func generatingOver(t *testing.T, workspace string) (clients, *tracetest.SpanRecorder, *sending) {
	t.Helper()
	recorder, telemetry := recording(t)
	grid := &sending{asking: asking{edited: &sync.Once{}}, actions: map[string]execution.Action{}}
	return serveAs(t, configuration{Workspace: workspace, Mounted: true, Executor: grid, Telemetry: telemetry}), recorder, grid
}

// resolved is what a build sent the grid of an action, as it is sent
// wherever the workspace is: its command, environment, platform, inputs
// and outputs, what it is handed by its digest, and the names of the
// files written in its place; and not where it was staged.
type resolved struct {
	Arguments, Inputs, Outputs, Written []string
	WorkingDirectory                    string
	Environment, Platform               map[string]string
	Held                                map[string]execution.Held
	Told                                string
	Observed, Changes                   bool
	StdoutAtMost                        int64
}

// sentOf builds a workspace once and says what it sent the grid of each
// action, by label.
func sentOf(t *testing.T, workspace string) map[string]resolved {
	t.Helper()
	c, _, grid := generatingOver(t, workspace)
	builtWith(t, c, false)
	out := map[string]resolved{}
	for label, action := range grid.actions {
		out[label] = resolved{
			Arguments: action.Arguments, Inputs: action.Inputs, Outputs: action.Outputs,
			Written:          slices.Sorted(maps.Keys(action.Written)),
			WorkingDirectory: action.WorkingDirectory, Environment: action.Environment, Platform: action.Platform,
			Held: action.Held, Told: string(action.Told), Observed: action.Observed, Changes: action.Changes,
			StdoutAtMost: action.StdoutAtMost,
		}
	}
	return out
}

// A build of a module with a directive sends the grid what a build of
// the same module without it sends, action for action, each with the
// same command, environment, platform, inputs, outputs and what it is
// handed, and its producer besides, which holds the checkout to what it
// generates: nothing else is added, asked or gathered. What differs is
// the bytes of the file that holds the directive, which every action
// given it is given (what is written in a file's place is compared by
// its name alone). The control: a generate of the same workspace runs the
// producer.
func TestABuildOfAModuleWithADirectiveRunsWhatItRunsWithoutAndItsProducer(t *testing.T) {
	t.Parallel()
	with := directives(t, true)
	directed, undirected := sentOf(t, with), sentOf(t, directives(t, false))
	if _, held := directed["//app:go.generate"]; !held {
		t.Fatalf("a build of a module with a directive ran %v; want its producer among them", slices.Sorted(maps.Keys(directed)))
	}
	delete(directed, "//app:go.generate")
	if !slices.Equal(slices.Sorted(maps.Keys(directed)), slices.Sorted(maps.Keys(undirected))) {
		t.Fatalf("a build of a module with a directive ran %v; without it %v", slices.Sorted(maps.Keys(directed)), slices.Sorted(maps.Keys(undirected)))
	}
	for label, action := range directed {
		other := undirected[label]
		if !slices.Equal(action.Arguments, other.Arguments) || !slices.Equal(action.Inputs, other.Inputs) || !slices.Equal(action.Outputs, other.Outputs) ||
			!slices.Equal(action.Written, other.Written) || action.WorkingDirectory != other.WorkingDirectory ||
			!maps.Equal(action.Environment, other.Environment) || !maps.Equal(action.Platform, other.Platform) ||
			!maps.Equal(action.Held, other.Held) || action.Told != other.Told || action.Observed != other.Observed ||
			action.Changes != other.Changes || action.StdoutAtMost != other.StdoutAtMost {
			t.Errorf("%s was sent\n%+v\nwith the directive, and\n%+v\nwithout it", label, action, other)
		}
	}
	c, _, _ := generatingOver(t, with)
	if generated := builtWith(t, c, true); !slices.Contains(generated, "//app:go.generate") {
		t.Errorf("a generate of the module with a directive ran %v; want its producer", generated)
	}
}
