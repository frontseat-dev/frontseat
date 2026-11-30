package evaluate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sync"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/engine/source"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
	"github.com/frontseat-dev/frontseat/testsupport/testmodule"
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
// time it is asked, and that counts the evaluations it ran.
type printing struct {
	mu   sync.Mutex
	said string
	ran  int
}

func (g *printing) run(_ context.Context, _ Source, _, evaluations []plan.Action) map[model.Label]Evaluated {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := map[model.Label]Evaluated{}
	for _, evaluation := range evaluations {
		g.ran++
		sum := sha256.Sum256([]byte(g.said))
		out[evaluation.Label] = Evaluated{Content: []byte(g.said), SHA256: hex.EncodeToString(sum[:])}
	}
	return out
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
				out, err := engine.operationSelected(t.Context(), retainedTake(t, files, root), typev1.Profile_PROFILE_DEVELOPMENT, []string{"app/"}, nil, projectPlan, nil)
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
			if moved.work.PlanRetained || plans != 1 || compiles(moved) != "second.txt" {
				t.Errorf("with the evaluation leaving something else: plan kept %v, %d plans, compiling %q; want it planned again, compiling second.txt", moved.work.PlanRetained, plans, compiles(moved))
			}
		})
	}
}

// trackingAll is a version control that tracks every file it is told.
type trackingAll struct{ files []string }

func (v trackingAll) Tracked(context.Context, string) ([]string, error) { return v.files, nil }
func (trackingAll) Ignored(context.Context, string) ([]string, error)   { return nil, nil }
func (trackingAll) Staged(context.Context, string) (map[string][]byte, []string, string, []string, error) {
	return nil, nil, "", nil, nil
}

// What a session kept of an evaluation is held to whether its repository
// is versioned: a directory that becomes a checkout has its evaluation
// given what version control now says is source (a tracked file beneath
// what it excludes), and is not given what it was given before. The
// control is the same directory asked again unchanged, whose evaluation
// is kept.
func TestADirectoryThatBecomesACheckoutIsEvaluatedAgain(t *testing.T) {
	plugins, root := evaluatingRoot(t)
	retainedWrite(t, root, "app/out/tracked.txt", "committed beneath out\n")
	grid := &printing{said: "build first.txt\n"}
	engine := &retainedEngine{plugins: plugins, answers: &Answers{}, retention: RetentionLimits{Records: 1 << 20, WireBytes: 1 << 30}, grid: grid.run, root: "/slot/build/action/root"}
	files := &source.Keeper{Versions: trackingAll{files: []string{"frontseat.yaml", "app/evaluating.txt", "app/first.txt", "app/out/tracked.txt"}}}
	given := func() (bool, Work) {
		t.Helper()
		out, err := engine.operationSelected(t.Context(), retainedTake(t, files, root), typev1.Profile_PROFILE_DEVELOPMENT, []string{"app/"}, nil, projectPlan, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, evaluation := range engine.result.evaluation.Evaluations {
			for _, group := range evaluation.Sources {
				if group.Accepts("app/out/tracked.txt") {
					return true, out.work
				}
			}
		}
		return false, out.work
	}
	if before, _ := given(); before {
		t.Fatalf("a directory that is no checkout gave its evaluation what is beneath out, which it excludes")
	}
	if _, again := given(); !again.Retained {
		t.Errorf("the control: asked again unchanged, the evaluation is not kept: %+v", again)
	}
	retainedWrite(t, root, ".git/HEAD", "ref: refs/heads/main\n")
	if after, work := given(); !after || work.Retained {
		t.Errorf("a directory that became a checkout: its tracked file beneath out given %v, the evaluation kept %v; want given, and evaluated again", after, work.Retained)
	}
}

// A build asked to keep only an evaluation is refused by its own reason
// before anything runs: the grid runs no evaluation for it. The control
// is a build that keeps the compile, which runs the evaluation its plan
// needs.
func TestABuildOfOnlyAnEvaluationIsRefusedBeforeAnythingRuns(t *testing.T) {
	plugins, root := evaluatingRoot(t)
	for name, c := range map[string]struct {
		only   string
		refuse bool
	}{"evaluate": {"evaluate", true}, "the control: compile": {"compile", false}} {
		t.Run(name, func(t *testing.T) {
			grid := &printing{said: "build first.txt\n"}
			engine := &retainedEngine{plugins: plugins, answers: &Answers{}, retention: RetentionLimits{Records: 1 << 20, WireBytes: 1 << 30}, grid: grid.run, root: "/slot/build/action/root"}
			_, err := engine.operationSelected(t.Context(), retainedTake(t, &source.Keeper{}, root), typev1.Profile_PROFILE_DEVELOPMENT, []string{"app/"}, []string{c.only}, projectPlan, nil)
			var mistake *model.Mistake
			refused := errors.As(err, &mistake) && mistake.Reason == "EVALUATION_NOT_BUILT"
			if refused != c.refuse || (c.refuse && grid.ran != 0) || (!c.refuse && (err != nil || grid.ran == 0)) {
				t.Errorf("only %s: %v, the grid ran %d evaluations; want refused %v, with nothing run where refused", c.only, err, grid.ran, c.refuse)
			}
		})
	}
}
