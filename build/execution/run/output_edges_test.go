package run

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/source"
	"github.com/frontseat-dev/frontseat/build/engine/source/sourcetest"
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
	library, report, revision string
	warning                   string
	executed                  chan string
	fail                      bool
}

func TestUntracedReplayAllocatesOnlyResultDurationAndDigest(t *testing.T) {
	action := plan.Action{Label: model.Label{Path: "example", Plugin: "go", Name: "compile"}}
	key := &stagedKey{label: action.Label.String()}
	events := told(nil)
	var result *buildv1.ActionResult
	events.Finished = func(r *buildv1.ActionResult) { result = r }
	ctx := t.Context()
	allocs := testing.AllocsPerRun(100, func() {
		events.replay(ctx, "frontseat.action.replayed", action, time.Now(), execution.Result{Cached: true}, key)
	})
	if result.GetLabel() != action.Label.String() || result.GetActionDigest() == nil || result.GetDuration() == nil {
		t.Fatal(result)
	}
	if allocs > 3 {
		t.Fatalf("untraced replay allocated %g times", allocs)
	}
}

func TestCheckReplayRequiresTheSameReporterAndACleanResult(t *testing.T) {
	root := t.TempDir()
	testpins.Go(t, root)
	time.Sleep(30 * time.Millisecond)
	grid := &outputGrid{executed: make(chan string, 8)}
	actions := []plan.Action{{
		Label:    model.Label{Plugin: "x", Name: "lint"},
		Policy:   buildv1.RulePolicy_RULE_POLICY_COMPLIANCE_WARN,
		Declared: &pluginv1.Action{Name: "lint", Command: &pluginv1.Command{Arguments: []string{"lint"}}, Kind: &pluginv1.Action_Check{Check: &pluginv1.Check{}}},
	}}
	r := Runner{Executor: grid, Answers: &cache.Remembering{Executor: grid}, Platform: testgrid.Platform(), Staging: new(Staging), Selection: checkedSelection(t, actions)}
	r.Tools = &tools.Shared{Executor: grid, Answers: r.Answers, Platform: r.Platform, Root: execution.HeldRoot}
	defer r.Tools.Join()
	files := new(source.Keeper)
	events := told(nil)
	var result *buildv1.ActionResult
	events.Finished = func(done *buildv1.ActionResult) { result = done }
	calls := 0
	r.Reporter = NewCheckReporter(func(_ context.Context, _ *source.Snapshot, a plan.Action, _ int, _, _ []byte) ([]*typev1.Diagnostic, bool, error) {
		a.Declared.Command.Arguments[0] = "changed by reporter"
		calls++
		return nil, true, nil
	})
	run := func(wantCalls int, violation bool, message string) {
		t.Helper()
		result = nil
		if err := r.Run(t.Context(), sourcetest.Existing(t, files, root), actions, events); err != nil {
			t.Fatal(err)
		}
		if actions[0].Declared.Command.Arguments[0] != "lint" {
			t.Fatal("reporter changed the retained execution plan")
		}
		if calls != wantCalls || result.GetOutcome() != buildv1.Outcome_OUTCOME_PASSED || result.GetRule().GetPolicy() != actions[0].Policy || result.GetViolation() != violation || !strings.Contains(result.GetMessage(), message) || (len(result.GetDiagnostics()) != 0) != violation {
			t.Fatalf("reports %d, want %d, result %v", calls, wantCalls, result)
		}
	}
	run(1, false, "")
	first := r.Staging.last.Load()
	run(1, false, "")
	replay := r.Staging.last.Load()
	if first == replay || first.keys[0] == nil || first.keys[0] != replay.keys[0] {
		t.Fatal("verified replay copied the staging evidence")
	}
	r.Answers.Forget()
	run(2, false, "")
	if r.Staging.last.Load().keys[0] == first.keys[0] {
		t.Fatal("eviction reused the previous staging evidence")
	}
	r.Selection = checkedSelection(t, actions)
	run(3, false, "")
	r.Reporter = NewCheckReporter(func(context.Context, *source.Snapshot, plan.Action, int, []byte, []byte) ([]*typev1.Diagnostic, bool, error) {
		calls++
		if grid.warning == "" {
			return []*typev1.Diagnostic{{Message: "finding"}}, true, nil
		}
		return nil, true, nil
	})
	run(4, true, "found")
	run(5, true, "found")
	r.Answers.Forget()
	grid.warning = "warning: from worker"
	run(6, false, grid.warning)
	run(7, false, grid.warning)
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
	r.Reporter = NewCheckReporter(func(context.Context, *source.Snapshot, plan.Action, int, []byte, []byte) ([]*typev1.Diagnostic, bool, error) {
		reports++
		return nil, false, nil
	})
	for i, lib := range []string{"one", "one", "two", "two"} {
		if i == 3 {
			answers.Forget()
		}
		grid.library, grid.report = lib, fmt.Sprint(i)
		if err := os.WriteFile(filepath.Join(root, "input"), []byte(grid.report), 0600); err != nil {
			t.Fatal(err)
		}
		time.Sleep(30 * time.Millisecond)
		s := sourcetest.Existing(t, keeper, root)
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
	if a.Label == "//:x.compile/sdk" {
		key += g.library
		result.Outputs = map[string]execution.Held{".frontseat/home/lib": file(g.library)}
	}
	if a.Label == "//:x.lint" {
		result.Stderr = []byte(g.warning)
	}
	if a.Label == "//:x.lib" {
		result.Outputs = map[string]execution.Held{"binary": file(g.library)}
	}
	if a.Label == "//:x.compile" {
		if g.fail {
			result.ExitCode = 1
		}
		key += g.library + g.report + g.revision
		result.Outputs = map[string]execution.Held{"lib": file(g.library), "report": file(g.report)}
	}
	return execution.Prepared{Key: key, Execute: func(context.Context) (execution.Result, error) { g.executed <- a.Label; return result, nil }}, nil
}

func replayPair(t *testing.T) (Runner, []plan.Action, func() *stagedPlan) {
	t.Helper()
	root := t.TempDir()
	testpins.Go(t, root)
	grid := &outputGrid{executed: make(chan string, 8)}
	actions := make([]plan.Action, 2)
	for i, name := range []string{"one", "two"} {
		actions[i] = plan.Action{
			Label:    model.Label{Plugin: "x", Name: name},
			Declared: &pluginv1.Action{Name: name, Command: &pluginv1.Command{Arguments: []string{name}}, Kind: &pluginv1.Action_Build{Build: &pluginv1.Build{}}},
		}
	}
	r := Runner{Executor: grid, Answers: &cache.Remembering{Executor: grid}, Platform: testgrid.Platform(), Staging: new(Staging), Selection: checkedSelection(t, actions)}
	r.Tools = &tools.Shared{Executor: grid, Answers: r.Answers, Platform: r.Platform, Root: execution.HeldRoot}
	t.Cleanup(r.Tools.Join)
	files := new(source.Keeper)
	return r, actions, func() *stagedPlan {
		t.Helper()
		if err := r.Run(t.Context(), sourcetest.Existing(t, files, root), actions, told(make(chan buildv1.Outcome, len(actions)))); err != nil {
			t.Fatal(err)
		}
		p := r.Staging.last.Load()
		if len(p.batch.Order()) != 2 {
			t.Fatal(p.batch.Order())
		}
		return p
	}
}

func TestChangedEnvironmentOnlyRestagesItsReaders(t *testing.T) {
	r, actions, run := replayPair(t)
	first := run()
	// Simulate a different previously verified environment for the first
	// action. Keep the previous cache answers and selection unchanged.
	old := *first
	old.keys = slices.Clone(first.keys)
	stale := *old.keys[0]
	stale.environment = new(tools.EnvironmentID)
	old.keys[0] = &stale
	old.batch = batch{}
	old.collect(actions)
	r.Staging.last.Store(t.Context(), &old)
	next := run()
	if next.keys[0] == old.keys[0] || next.keys[1] != old.keys[1] {
		t.Fatal("changed environment reused or independent action restaged")
	}
	if restored := run(); restored.keys[0] != next.keys[0] || restored.keys[1] != next.keys[1] {
		t.Fatal("freshly validated actions did not rejoin the retained batch")
	}
}

func TestRebuildingABatchPreservesEarlierPositions(t *testing.T) {
	_, actions, run := replayPair(t)
	first := run()
	retained := first.batch.Order()[1]
	next := stagedGraph(t, actions)
	next.keys[retained] = first.keys[retained]
	next.collect(actions)
	if !slices.Equal(next.batch.Order(), []int{retained}) || next.batch.Index(retained) != 0 || first.batch.Index(retained) != 1 {
		t.Fatalf("positions before %v, after %v", first.batch.Order(), next.batch.Order())
	}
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
	run := func(lib, report string, want ...string) {
		t.Helper()
		grid.library, grid.report = lib, report
		if err := os.WriteFile(filepath.Join(root, "input"), []byte(lib+report+grid.revision), 0600); err != nil {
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
			if !slices.Contains(want, a.Label.String()) && (!grid.fail || a.Label == compile.Label) {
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
		var replayed []string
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
				replayed = append(replayed, label)
			}
		}
		slices.Sort(replayed)
		slices.Sort(want)
		if !slices.Equal(replayed, want) {
			t.Fatalf("library=%s report=%s replayed %q, want %q", lib, report, replayed, want)
		}
	}
	run("one", "a")
	first := runner.Staging.last.Load()
	grid.revision = "edit"
	run("one", "a", "//:x.lib", "//:x.report", pkg.Label.String())
	equal := runner.Staging.last.Load()
	if first.keys[0] == equal.keys[0] || reflect.ValueOf(first.keys[0].left).Pointer() != reflect.ValueOf(equal.keys[0].left).Pointer() {
		t.Fatal("recomputed producer must retain fresh execution evidence and share its equal outputs")
	}
	run("one", "b", "//:x.lib", pkg.Label.String())
	next := runner.Staging.last.Load()
	if first.keys[1] != next.keys[1] || first.keys[0] == next.keys[0] {
		t.Fatal("changed producer must get fresh evidence and unchanged library consumer must reuse its evidence")
	}
	run("two", "b", "//:x.report")
	run("three", "c")
	answers.Forget()
	run("three", "d")
	grid.fail = true
	run("three", "e")
}

func TestReplacingOneCachedAnswerKeepsIndependentReplay(t *testing.T) {
	r, actions, run := replayPair(t)
	first := run()
	if _, err := r.Answers.Execute(t.Context(), execution.Action{Label: actions[0].Label.String(), Observed: true, Fresh: true}); err != nil {
		t.Fatal(err)
	}
	if changed, ok := first.batch.group.Changes(t.Context(), r.Answers); !ok || !slices.Equal(changed, []int{0}) {
		t.Fatalf("replacement affected %v, usable %v", changed, ok)
	}
	// The cache changed after tool validation, before final pinning.
	pin := func(changed map[int]bool) ([]int, cache.Hits) {
		order, hits, _, err := first.revalidate(t.Context(), r.Answers, changed, nil, func(int) (bool, error) { return true, nil })
		if err != nil {
			t.Fatal(err)
		}
		return order, hits
	}
	kept, hits := pin(nil)
	if !slices.Equal(kept, []int{1}) || len(hits) != 1 || hits[0] == nil {
		t.Fatalf("late replacement dropped independent work: %v, %d answers", kept, len(hits))
	}
	remaining, selected := pin(map[int]bool{0: true})
	if !slices.Equal(remaining, kept) || len(selected) != 1 || selected[0] != hits[0] {
		t.Fatalf("earlier exclusion selected different answers for %v", remaining)
	}
	next := run()
	if next.keys[0] == first.keys[0] || next.keys[1] != first.keys[1] {
		t.Fatal("replacement replayed or independent evidence discarded")
	}
}

func TestSharedBuildReplaysOnlyUntilItsRepositoryInputChanges(t *testing.T) {
	root := t.TempDir()
	testpins.Go(t, root)
	producer := model.Label{Plugin: "x", Name: "compile/sdk"}
	consumer := model.Label{Path: "app", Plugin: "x", Name: "compile"}
	actions := []plan.Action{
		{Label: producer, Sources: []pattern.Group{{Patterns: []string{"sdk.rs"}, Committed: true}}, Declared: &pluginv1.Action{Name: producer.Name, Command: &pluginv1.Command{Arguments: []string{"build"}}, Kind: &pluginv1.Action_SharedBuild{SharedBuild: &pluginv1.SharedBuild{}}, Outputs: []*pluginv1.Output{{Path: "~/lib"}}}},
		{Label: consumer, ProjectRoot: "app", Needs: []model.Label{producer}, Reads: []plan.Read{{From: producer}}, Declared: &pluginv1.Action{Name: consumer.Name, Command: &pluginv1.Command{Arguments: []string{"link"}}, Kind: &pluginv1.Action_Build{Build: &pluginv1.Build{}}}},
	}
	grid := &outputGrid{executed: make(chan string, 6)}
	r := Runner{Selection: checkedSelection(t, actions), Staging: new(Staging), Executor: grid, Answers: &cache.Remembering{Executor: grid}, Platform: testgrid.Platform()}
	keeper := new(source.Keeper)
	for _, edit := range []struct {
		file, value string
		want        int
	}{{"sdk.rs", "one", 2}, {"other", "other", 0}, {"sdk.rs", "two", 2}} {
		if edit.file == "sdk.rs" {
			grid.library = edit.value
		}
		if err := os.WriteFile(filepath.Join(root, edit.file), []byte(edit.value), 0600); err != nil {
			t.Fatal(err)
		}
		snapshot := sourcetest.Existing(t, keeper, root)
		if err := r.Run(t.Context(), snapshot, actions, told(make(chan buildv1.Outcome, 2))); err != nil {
			t.Fatal(err)
		}
		if got := len(grid.executed); got != edit.want {
			t.Fatalf("after writing %s=%s ran %d actions, want %d", edit.file, edit.value, got, edit.want)
		}
		for len(grid.executed) > 0 {
			<-grid.executed
		}
	}
}
