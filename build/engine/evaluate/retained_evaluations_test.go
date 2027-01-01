package evaluate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/build/engine/source"
	"github.com/frontseat-dev/frontseat/internal/testing/testmodule"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

// evaluatingLoaded is the SDK's example of a plugin that plans a project
// from what its own tool says of it, compiled once.
var evaluatingLoaded = sync.OnceValues(func() ([]*pluginhost.Plugin, error) {
	host, err := pluginhost.New(context.Background())
	if err != nil {
		return nil, err
	}
	module, err := testmodule.SDKExample("evaluating")
	if err != nil {
		return nil, err
	}
	plugin, err := host.Load(context.Background(), module)
	if err != nil {
		return nil, err
	}
	return []*pluginhost.Plugin{plugin}, nil
})

// evaluatingRoot is the evaluating example, loaded, and a repository of
// one project it plans, whose evaluation names first.txt.
func evaluatingRoot(t *testing.T) ([]*pluginhost.Plugin, string) {
	t.Helper()
	plugins, err := evaluatingLoaded()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	retainedWrite(t, root, "frontseat.yaml", "plugins: {evaluating: {}}\n")
	retainedWrite(t, root, "app/evaluating.txt", "build first.txt\n")
	retainedWrite(t, root, "app/first.txt", "first\n")
	return plugins, root
}

// printing is a grid whose evaluations print what it says (said), each
// time it is asked, or fail for the reason it says (why) where it says
// one, and that counts the evaluations it ran.
type printing struct {
	mu   sync.Mutex
	said string
	why  string
	ran  int
}

func (g *printing) run(_ context.Context, _ Source, _, evaluations []plan.Action) map[model.Label]Evaluated {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := map[model.Label]Evaluated{}
	for _, evaluation := range evaluations {
		g.ran++
		if g.why != "" {
			out[evaluation.Label] = Evaluated{Failed: errors.New(g.why)}
			continue
		}
		sum := sha256.Sum256([]byte(g.said))
		out[evaluation.Label] = Evaluated{Content: []byte(g.said), SHA256: hex.EncodeToString(sum[:])}
	}
	return out
}

func TestTargetedEvaluationIsScopedToTheRequestedProjects(t *testing.T) {
	plugins, root := evaluatingRoot(t)
	retainedWrite(t, root, "lib/evaluating.txt", "build first.txt\n")
	retainedWrite(t, root, "lib/first.txt", "first\n")
	files := new(source.Keeper)
	var ran []string
	grid := func(_ context.Context, _ Source, _ []plan.Action, actions []plan.Action) map[model.Label]Evaluated {
		out := map[model.Label]Evaluated{}
		for _, a := range actions {
			ran = append(ran, a.ProjectRoot)
			out[a.Label] = evaluatedOf("build first.txt\n")
		}
		return out
	}
	engine := &retainedEngine{plugins: plugins, answers: &Answers{}, retention: RetentionLimits{Records: 8192, WireBytes: 8 << 20}, grid: grid}
	check := func(kind projectionKind, targets []string, expected string) {
		t.Helper()
		ran = nil
		result, err := engine.operationSelected(t.Context(), retainedTake(t, files, root), typev1.Profile_PROFILE_DEVELOPMENT, targets, nil, kind, nil)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Join(ran, ",") != expected {
			t.Fatalf("%v evaluated %v, want %s", targets, ran, expected)
		}
		if kind == projectPlan && len(result.plan.Asked) == 0 {
			t.Fatal("empty plan")
		}
	}
	check(projectPlan, []string{"//app:evaluating.compile"}, "app")
	check(projectPlan, []string{"lib/"}, "lib")
	check(projectFacts, nil, "app,lib")
	check(projectPlan, nil, "")
	check(projectPlan, []string{"app/"}, "")
	retainedWrite(t, root, "lib/first.txt", "edited\n")
	check(projectPlan, []string{"app/"}, "app")
	check(projectPlan, []string{"app/"}, "")
}

// A session keeps what it planned of a workspace whose projects have
// evaluations, and gives it again for the same request while each
// evaluation, run again, leaves the same and nothing the plan read
// changed: the Plan is not asked again. Where an evaluation leaves
// something else, the project is planned again from it. The control is
// a session that keeps nothing (its limits zero), which plans every
// request anew.
func TestAKeptPlanIsGivenAgainWhileItsEvaluationsLeaveTheSame(t *testing.T) {
	plugins, err := evaluatingLoaded()
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		limits RetentionLimits
		kept   bool
	}{
		"kept":                                 {RetentionLimits{Records: 1 << 20, WireBytes: 1 << 30}, true},
		"the control: a session keeps nothing": {RetentionLimits{}, false},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			retainedWrite(t, root, "frontseat.yaml", "plugins: {evaluating: {}}\n")
			retainedWrite(t, root, "app/evaluating.txt", "build first.txt\n")
			retainedWrite(t, root, "app/first.txt", "first\n")
			retainedWrite(t, root, "app/second.txt", "second\n")
			grid := &printing{said: "build first.txt\n"}
			engine := &retainedEngine{plugins: plugins, answers: &Answers{}, retention: c.limits, grid: grid.run, root: "/slot/build/action/root"}
			files := &source.Keeper{}
			planned := func() (projectionResult, int) {
				t.Helper()
				before := engine.plans
				// The fake grid can change its answer independently of the files.
				// Expose only Source so a settled snapshot cannot skip the grid.
				src := struct{ Source }{retainedTake(t, files, root)}
				out, err := engine.operationSelected(t.Context(), src, typev1.Profile_PROFILE_DEVELOPMENT, []string{"app/"}, nil, projectPlan, nil)
				if err != nil {
					t.Fatal(err)
				}
				return out, engine.plans - before
			}
			compiles := func(out projectionResult) string {
				for _, action := range out.plan.Needed {
					if action.Label.Name == "evaluating.compile" || action.Name() == "compile" {
						return action.Declared.GetCommand().GetArguments()[len(action.Declared.GetCommand().GetArguments())-1]
					}
				}
				return ""
			}
			if first, plans := planned(); plans != 1 || compiles(first) != "first.txt" {
				t.Fatalf("the first request made %d plans, compiling %q; want one, compiling first.txt", plans, compiles(first))
			}
			again, plans := planned()
			if got := again.work.PlanRetained; got != c.kept || (plans == 0) != c.kept {
				t.Errorf("the same request again: plan kept %v, %d plans made; want kept %v", got, plans, c.kept)
			}
			if grid.ran != 2 {
				t.Errorf("the grid ran %d evaluations, want the first and the one run again to hold what was kept to it", grid.ran)
			}
			grid.said = "build second.txt\n"
			moved, plans := planned()
			if grid.ran != 3 {
				t.Errorf("three requests ran %d evaluations, want one per request including the changed reply", grid.ran)
			}
			if moved.work.PlanRetained || plans != 1 || compiles(moved) != "second.txt" {
				t.Errorf("with the evaluation leaving something else: plan kept %v, %d plans, compiling %q; want it planned again, compiling second.txt", moved.work.PlanRetained, plans, compiles(moved))
			}
		})
	}
}

// A build asked to keep only an evaluation is refused as one asked to
// keep a name no action has: an evaluation is no step of a build. The
// control is a build that keeps the compile, which runs the evaluation
// its plan needs.
func TestABuildOfOnlyAnEvaluationIsRefusedAsNoActions(t *testing.T) {
	plugins, root := evaluatingRoot(t)
	for name, c := range map[string]struct {
		only   string
		refuse bool
	}{"evaluate": {"evaluate", true}, "the control: compile": {"compile", false}} {
		t.Run(name, func(t *testing.T) {
			grid := &printing{said: "build first.txt\n"}
			engine := &retainedEngine{plugins: plugins, answers: &Answers{}, retention: RetentionLimits{Records: 1 << 20, WireBytes: 1 << 30}, grid: grid.run, root: "/slot/build/action/root"}
			_, err := engine.operationSelected(t.Context(), retainedTake(t, &source.Keeper{}, root), typev1.Profile_PROFILE_DEVELOPMENT, []string{"app/"}, []string{c.only}, projectPlan, nil)
			refused := err != nil && strings.Contains(err.Error(), "no action is named evaluate")
			if refused != c.refuse || (!c.refuse && (err != nil || grid.ran == 0)) {
				t.Errorf("only %s: %v, the grid ran %d evaluations; want refused %v", c.only, err, grid.ran, c.refuse)
			}
		})
	}
}

type planDigestProbe struct {
	*source.Snapshot
	digests int
}

func (s *planDigestProbe) Digest(ctx context.Context, repo, path string) (string, bool, error) {
	if path == "lib/evaluating.txt" {
		s.digests++
	}
	return s.Snapshot.Digest(ctx, repo, path)
}

func TestRetainedPlanGraphRechecksThePluginThatReadTheEditedManifest(t *testing.T) {
	plugins, root := evaluatingRoot(t)
	retainedWrite(t, root, "lib/evaluating.txt", "build first.txt\n")
	retainedWrite(t, root, "lib/first.txt", "first\n")
	grid := func(_ context.Context, _ Source, _ []plan.Action, actions []plan.Action) map[model.Label]Evaluated {
		out := map[model.Label]Evaluated{}
		for _, action := range actions {
			text := "build first.txt\n"
			if action.ProjectRoot == "app" {
				text += "requires lib\n"
			}
			out[action.Label] = evaluatedOf(text)
		}
		return out
	}
	engine := &retainedEngine{plugins: plugins, answers: &Answers{}, retention: RetentionLimits{Records: 1 << 20, WireBytes: 1 << 30}, grid: grid}
	files := planRetainedApp(t, engine, root)
	kept := engine.reached[wholeRoot]
	if kept == nil || kept.plans == nil || len(kept.ran) != 2 {
		t.Fatal("Plan discovered a provider but did not expand to both projects")
	}
	// Another call can own the same answer. Replacing the current call
	// must leave the other owner's slot alone.
	call := kept.plans.calls[kept.plans.refs[0]]
	shared := kept.rested[call.slot]
	kept.rested = append(kept.rested, shared)
	slots := len(kept.rested)
	check := func(want int) {
		t.Helper()
		work := new(Work)
		src := &planDigestProbe{Snapshot: retainedTake(t, files, root)}
		ok, err := engine.holds(t.Context(), src, kept, nil, work, new(checkedBatch))
		if !ok || err != nil || work.Asked != want {
			t.Fatalf("held=%v work=%+v err=%v, want %d Plan calls", ok, work, err, want)
		}
		if want == 1 && src.digests != 1 {
			t.Errorf("Plan validation checked %d digests for the edit, want 1", src.digests)
		}
		if len(kept.rested) != slots || kept.rested[slots-1] != shared {
			t.Fatal("Plan validation appended an answer or replaced another owner's answer")
		}
	}
	check(0)
	for i := 2; i <= 4; i++ {
		retainedWrite(t, root, "lib/evaluating.txt", "build first.txt"+strings.Repeat("\n", i))
		check(1)
		check(0)
	}
	// Require evidence the plugin cannot supply. The answer has already
	// entered the cache when validation rejects it. Retry with the real
	// requirements and use the independently verified replacement.
	before := slices.Clone(kept.rested)
	retainedWrite(t, root, "lib/evaluating.txt", "build first.txt\n")
	manifests := call.manifests
	call.manifests = []string{"missing"}
	if ok, err := engine.holds(t.Context(), retainedTake(t, files, root), kept, nil, new(Work), new(checkedBatch)); ok || err != nil || !slices.Equal(before, kept.rested) {
		t.Fatalf("rejected Plan changed retained answers, held=%v err=%v", ok, err)
	}
	call.manifests = manifests
	work := new(Work)
	if ok, err := engine.holds(t.Context(), retainedTake(t, files, root), kept, nil, work, new(checkedBatch)); !ok || err != nil || work.Again != 1 || kept.rested[call.slot] == before[call.slot] {
		t.Fatalf("retry failed to reuse a verified alternate, held=%v err=%v work=%+v", ok, err, work)
	}
}

func TestNewEvaluationDiscardsBothPreviousPlansBeforeSelection(t *testing.T) {
	plugins, root := evaluatingRoot(t)
	retainedWrite(t, root, "lib/evaluating.txt", "build first.txt\n")
	retainedWrite(t, root, "lib/first.txt", "first\n")
	grid := &printing{said: "build first.txt\n"}
	engine := &retainedEngine{plugins: plugins, answers: &Answers{}, retention: RetentionLimits{Records: 1 << 20, WireBytes: 1 << 30}, grid: grid.run}
	files := new(source.Keeper)
	run := func(kind projectionKind) error {
		_, err := engine.operationSelected(t.Context(), retainedTake(t, files, root), typev1.Profile_PROFILE_DEVELOPMENT, []string{"app/"}, nil, kind, nil)
		return err
	}
	for _, k := range []projectionKind{projectPlan, projectFacts} {
		if err := run(k); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range engine.reached {
		if p == nil {
			t.Fatal("control requires both plans")
		}
	}
	for _, project := range []string{"app", "lib"} {
		if err := os.Remove(filepath.Join(root, project, "evaluating.txt")); err != nil {
			t.Fatal(err)
		}
	}
	if err := run(projectPlan); err == nil {
		t.Fatal("removed target was selected")
	}
	if engine.evaluations != 2 || len(engine.result.evaluation.Evaluations) != 0 {
		t.Fatal("expected new evaluation without projects")
	}
	for _, p := range engine.reached {
		if p != nil {
			t.Fatal("old plan survived replacement")
		}
	}
}

func TestAnalysisLocalizesAnInputFirstReadByTheGrid(t *testing.T) {
	plugins, root := evaluatingRoot(t)
	retainedWrite(t, root, "app/grid.txt", "initial")
	time.Sleep(50 * time.Millisecond) // Allow initial reads to settle for snapshot reuse.
	grid := &printing{said: "build first.txt\n"}
	engine := &retainedEngine{plugins: plugins, answers: &Answers{}, retention: RetentionLimits{Records: 1 << 20, WireBytes: 1 << 30}}
	engine.grid = func(ctx context.Context, src Source, needed, actions []plan.Action) map[model.Label]Evaluated {
		if _, found, err := src.Digest(ctx, "", "app/grid.txt"); err != nil || !found {
			t.Fatal(found, err)
		}
		return grid.run(ctx, src, needed, actions)
	}
	files := planRetainedApp(t, engine, root)
	retainedWrite(t, root, "app/grid.txt", "edited")
	now := retainedTake(t, files, root)
	for _, held := range []any{engine.reached[wholeRoot].held, engine.trace.held} {
		changed, ok := now.InputChanges(t.Context(), held)
		if !ok || len(changed[""]) != 1 || changed[""][0] != "app/grid.txt" {
			t.Fatalf("grid edit was not localized: %v %v", changed, ok)
		}
	}
}

func planRetainedApp(t *testing.T, engine *retainedEngine, root string) *source.Keeper {
	t.Helper()
	files := new(source.Keeper)
	_, err := engine.operationSelected(t.Context(), retainedTake(t, files, root), typev1.Profile_PROFILE_DEVELOPMENT, []string{"app/"}, nil, projectPlan, nil)
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// A graph query and an ordinary build can have identical roots. Checking
// the old grid results before checking mode could start unwanted fetches.
func TestFollowUpRetentionRequiresTheSameSelection(t *testing.T) {
	build := planningMode{kind: projectUntested}
	query := planningMode{kind: projectFacts}
	filter := planningMode{kind: projectPlan, filter: func(_, _ []plan.Action) ([]plan.Action, error) { return nil, nil }}
	app, format := []string{"app/"}, []string{"format"}
	kept := &keptPlanning{conditional: true, kind: build.kind}
	if !kept.matches(build, nil, nil) || kept.matches(query, nil, nil) || kept.matches(build, app, nil) || kept.matches(build, nil, format) {
		t.Fatal("only the same build can validate its follow-up results")
	}
	kept.kind = query.kind
	if !kept.matches(query, nil, nil) || kept.matches(build, nil, nil) {
		t.Fatal("a query has no follow-up results for a build")
	}
	kept.kind, kept.filtered = projectPlan, true
	if kept.matches(filter, nil, nil) || kept.matches(planningMode{kind: projectPlan}, nil, nil) {
		t.Fatal("another rule filter can select other consumers")
	}
	kept.conditional = false
	if !kept.matches(filter, app, format) || !kept.matches(query, nil, nil) {
		t.Fatal("ordinary plans can still be selected again")
	}
}

func TestDiagnosisExplainsTheUnplannedProjectWithoutSelectingAnyActions(t *testing.T) {
	plugins, root := evaluatingRoot(t)
	files := new(source.Keeper)
	s := newSession(t, plugins, RetentionLimits{Records: 8192, WireBytes: 8 << 20}, 1, &Answers{}, takesTree(files, root))
	defer s.Close()
	grid := &printing{why: "initial evaluation failed"}
	s.Evaluating(heldRoot, "", grid.run)
	for _, fail := range []bool{true, false} {
		if !fail {
			grid.why, grid.said = "", "build first.txt\n"
		}
		result, err := s.Diagnose(t.Context(), retainedTake(t, files, root), typev1.Profile_PROFILE_DEVELOPMENT, nil)
		if err != nil || result.PointedAt == nil || result.Selection != nil || len(result.Needed) != 0 {
			t.Fatalf("diagnosis selected actions or could not explain a failure: %v", err)
		}
		err = result.PointedAt([]string{"app/"})
		if fail != (err != nil) || (fail && !strings.Contains(err.Error(), grid.why)) {
			t.Fatalf("failure %t: got %v", fail, err)
		}
	}
}
