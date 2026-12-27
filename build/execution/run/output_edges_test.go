package run

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/source"
	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/cache"
	"github.com/frontseat-dev/frontseat/build/execution/tools"
	"github.com/frontseat-dev/frontseat/internal/testing/testgrid"
	"github.com/frontseat-dev/frontseat/internal/testing/testpins"
	"github.com/frontseat-dev/frontseat/internal/testing/testtelemetry"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
	semconv "go.opentelemetry.io/otel/semconv/v1.43.0"
)

type outputGrid struct {
	recoveringGrid
	library, report string
	executed        chan string
	fail            bool
}

func TestCheckReusesOutputReadsAndStillReports(t *testing.T) {
	root := t.TempDir()
	testpins.Go(t, root)
	grid := &outputGrid{executed: make(chan string, 12)}
	answers := &cache.Remembering{Executor: grid}
	shared := &tools.Shared{Executor: grid, Answers: answers, Platform: testgrid.Platform(), Root: execution.HeldRoot}
	defer shared.Join()
	compile := model.Label{Plugin: "x", Name: "compile"}
	actions := []plan.Action{
		{Label: compile, WorkspaceFiles: []string{"input"}, Declared: &pluginv1.Action{Name: "compile", Command: &pluginv1.Command{Arguments: []string{"compile"}}, Kind: &pluginv1.Action_Build{Build: &pluginv1.Build{}}, Outputs: []*pluginv1.Output{{Path: "lib"}, {Path: "report"}}}},
		{Label: model.Label{Plugin: "x", Name: "lint"}, Needs: []model.Label{compile}, Reads: []plan.Read{{From: compile, Output: "lib"}}, Declared: &pluginv1.Action{Name: "lint", Command: &pluginv1.Command{Arguments: []string{"lint"}}, Kind: &pluginv1.Action_Check{Check: &pluginv1.Check{}}}},
	}
	r := Runner{Executor: grid, Answers: answers, Platform: testgrid.Platform(), Tools: shared, Staging: new(Staging), Selection: checkedSelection(t, actions)}
	keeper := new(source.Keeper)
	reports := 0
	events := told(make(chan buildv1.Outcome, 8))
	events.Report = func(context.Context, plan.Action, int, []byte, []byte) ([]*typev1.Diagnostic, error) {
		reports++
		return nil, nil
	}
	for i, lib := range []string{"one", "one", "two", "two"} {
		if i == 3 {
			answers.Forget()
		}
		grid.library, grid.report = lib, fmt.Sprint(i)
		if err := os.WriteFile(filepath.Join(root, "input"), []byte(grid.report), 0600); err != nil {
			t.Fatal(err)
		}
		time.Sleep(30 * time.Millisecond)
		s := takeRunSnapshot(t, keeper, root)
		if _, _, err := s.Digest(t.Context(), "", "input"); err != nil {
			t.Fatal(err)
		}
		before := r.Staging.last.Load()
		if err := r.Run(t.Context(), s, actions, events); err != nil {
			t.Fatal(err)
		}
		key := r.Staging.last.Load().keys[1]
		if key.replayable || key.reads == nil || reports != i+1 {
			t.Fatalf("round %d: reads %v replayable %v reports %d", i, key.reads, key.replayable, reports)
		}
		if i == 1 && key.reads != before.keys[1].reads {
			t.Fatal("unchanged library lost its read graph")
		}
		ran := false
		for len(grid.executed) > 0 {
			if <-grid.executed == "//:x.lint" {
				ran = true
			}
		}
		if ran != (i != 1) {
			t.Fatalf("round %d: lint executed %t", i, ran)
		}
	}
}

func (g *outputGrid) Prepare(_ context.Context, a execution.Action) (execution.Prepared, error) {
	file := func(content string) execution.Held {
		return execution.Held{Digest: execution.Digest{Hash: fmt.Sprintf("%x", sha256.Sum256([]byte(content))), Size: int64(len(content))}}
	}
	key := a.Label + fmt.Sprint(a.Held)
	var result execution.Result
	if a.Label == "//:x.lib" {
		result.Outputs = map[string]execution.Held{"binary": file(g.library)}
	}
	if a.Label == "//:x.compile" {
		if g.fail {
			result.ExitCode = 1
		}
		key += g.library + g.report
		result.Outputs = map[string]execution.Held{"lib": file(g.library), "report": file(g.report)}
	}
	return execution.Prepared{Key: key, Execute: func(context.Context) (execution.Result, error) { g.executed <- a.Label; return result, nil }}, nil
}

func TestOnlyReadersOfChangedOutputsLeaveReplay(t *testing.T) {
	root := t.TempDir()
	testpins.Go(t, root)
	grid := &outputGrid{executed: make(chan string, 16)}
	answers := &cache.Remembering{Executor: grid}
	shared := &tools.Shared{Executor: grid, Answers: answers, Platform: testgrid.Platform(), Root: execution.HeldRoot}
	defer shared.Join()
	action := func(name string) plan.Action {
		return plan.Action{Label: model.Label{Plugin: "x", Name: name}, Declared: &pluginv1.Action{Name: name, Command: &pluginv1.Command{Arguments: []string{name}}, Kind: &pluginv1.Action_Build{Build: &pluginv1.Build{}}}}
	}
	compile := action("compile")
	compile.WorkspaceFiles = []string{"input"}
	compile.Declared.Outputs = []*pluginv1.Output{{Path: "lib"}, {Path: "report"}}
	actions := []plan.Action{compile}
	for _, output := range []string{"lib", "report"} {
		consumer := action(output)
		consumer.Needs = []model.Label{compile.Label}
		consumer.Reads = []plan.Read{{From: compile.Label, Output: output}}
		actions = append(actions, consumer)
	}
	actions[1].Declared.Outputs = []*pluginv1.Output{{Path: "binary"}}
	pkg := action("package")
	pkg.Needs = []model.Label{actions[1].Label}
	actions = append(actions, pkg)
	runner := Runner{Executor: grid, Answers: answers, Platform: testgrid.Platform(), Tools: shared, Staging: new(Staging), Selection: checkedSelection(t, actions)}
	keeper := new(source.Keeper)
	provider, spans := testtelemetry.Recorder(t)
	ctx, parent := provider.Tracer("test").Start(t.Context(), "execute")
	defer parent.End()
	run := func(lib, report, want string) {
		t.Helper()
		grid.library, grid.report = lib, report
		if err := os.WriteFile(filepath.Join(root, "input"), []byte(lib+report), 0600); err != nil {
			t.Fatal(err)
		}
		time.Sleep(30 * time.Millisecond)
		s, err := keeper.Take(ctx, source.Tree{Root: root, Paths: map[string]string{"": "."}})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.Digest(ctx, "", "input"); err != nil {
			t.Fatal(err)
		}
		from := len(spans.Ended())
		results := make(chan buildv1.Outcome, len(actions))
		if err := runner.Run(ctx, s, actions, told(results)); err != nil {
			t.Fatal(err)
		}
		close(results)
		if len(results) != len(actions) {
			t.Fatalf("received %d outcomes for %d actions", len(results), len(actions))
		}
		var executed, expected []string
		for len(grid.executed) > 0 {
			executed = append(executed, <-grid.executed)
		}
		for _, a := range actions {
			if a.Label.String() != want && !(want == "//:x.lib" && a.Label == pkg.Label) && (!grid.fail || a.Label == compile.Label) {
				expected = append(expected, a.Label.String())
			}
		}
		slices.Sort(executed)
		slices.Sort(expected)
		if !slices.Equal(executed, expected) {
			t.Fatalf("executed %v, want %v", executed, expected)
		}
		if grid.fail {
			if first := <-results; first != buildv1.Outcome_OUTCOME_FAILED {
				t.Fatal(first)
			}
			for outcome := range results {
				if outcome != buildv1.Outcome_OUTCOME_SKIPPED {
					t.Fatal(outcome)
				}
			}
			return
		}
		for result := range results {
			if result != buildv1.Outcome_OUTCOME_PASSED {
				t.Fatal(result)
			}
		}
		var replayed string
		for _, span := range spans.Ended()[from:] {
			var label string
			var hit bool
			for _, attr := range span.Attributes() {
				if attr.Key == semconv.CICDPipelineTaskNameKey {
					label = attr.Value.AsString()
				}
				if attr.Key == "frontseat.action.edge_replayed" {
					hit = attr.Value.AsBool()
				}
			}
			if hit {
				replayed += label
			}
		}
		if want == "//:x.lib" {
			want += pkg.Label.String()
		}
		if replayed != want {
			t.Fatalf("library=%s report=%s replayed %q, want %q", lib, report, replayed, want)
		}
	}
	run("one", "a", "")
	run("one", "b", "//:x.lib")
	run("two", "b", "//:x.report")
	run("three", "c", "")
	answers.Forget()
	run("three", "d", "")
	grid.fail = true
	run("three", "e", "")
}
