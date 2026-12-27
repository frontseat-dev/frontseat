package run

import (
	"context"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/source"
	"github.com/frontseat-dev/frontseat/build/engine/source/sourcetest"
	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/cache"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
)

// finding is a grid that holds files beneath one directory, and finds
// each by its path, as one that reads only the directories on the way.
type finding struct {
	execution.Executor
	files  map[string]execution.Held
	looked [][]string
}

func (f *finding) Find(_ context.Context, _ execution.Held, paths []string) (map[string]execution.Held, error) {
	f.looked = append(f.looked, paths)
	out := map[string]execution.Held{}
	for _, each := range paths {
		if held, there := f.files[each]; there {
			out[each] = held
		}
	}
	return out, nil
}

// What an action exports of what its tool reported is the files the
// report names, each looked up alone beneath the directory it is within:
// what else is there, a link or a tree too big to list among it, is
// looked at by no one. A report that names a file twice, one it did not
// leave, a directory, a link, one above the directory or beside it, fails
// the action, saying which. The control: the files named, in place of the
// directory.
func TestWhatAnActionExportsIsOnlyWhatItsReportNames(t *testing.T) {
	stdout := &pluginv1.ResultSource{Source: &pluginv1.ResultSource_Stdout{Stdout: &pluginv1.StandardOutput{}}}
	action := plan.Action{Repository: "lab", ProjectRoot: "app", Declared: &pluginv1.Action{Name: "compile", Exports: []*pluginv1.Export{{
		Name: "bundle", Contents: &pluginv1.Export_Reported{Reported: &pluginv1.ReportedExport{Report: stdout, Within: "out/"}},
	}}}}
	a := execution.Held{Digest: execution.Digest{Hash: "a", Size: 1}}
	for name, c := range map[string]struct {
		named []string
		says  string
	}{
		"the control: what it named":   {[]string{"out/a.js", "out/css/b.css"}, ""},
		"the control: nothing named":   {nil, ""},
		"a file named twice":           {[]string{"out/a.js", "out/a.js"}, `names "out/a.js" twice`},
		"a file it did not leave":      {[]string{"out/gone.js"}, `"out/gone.js" as what it exports as bundle, which it did not leave as a file`},
		"a directory":                  {[]string{"out/css"}, `"out/css" as what it exports as bundle, which it did not leave as a file`},
		"a link":                       {[]string{"out/link.js"}, `"out/link.js" as what it exports as bundle, which it did not leave as a file`},
		"a place above the directory":  {[]string{"out/../secret"}, `"out/../secret" as what it exports as bundle, which is not a file beneath out`},
		"the directory's parent":       {[]string{"out/.."}, `"out/.." as what it exports as bundle, which is not a file beneath out`},
		"a place beside the directory": {[]string{"src/a.go"}, `"src/a.go" as what it exports as bundle, which is not a file beneath out`},
		"the directory itself":         {[]string{"out/"}, `"out/" as what it exports as bundle, which is not a file beneath out`},
	} {
		grid := &finding{files: map[string]execution.Held{"a.js": a, "css/b.css": a}}
		left := map[string]execution.Held{"lab/app/out": {Directory: true, Digest: execution.Digest{Hash: "out", Size: 1}}, "lab/app/make.log": a}
		events := Events{Exported: func(context.Context, plan.Action, string, Report) ([]string, string, error) { return c.named, "", nil }}
		why, err := Runner{Answers: &cache.Remembering{Executor: grid}}.exported(t.Context(), events, source.Tree{Paths: map[string]string{"lab": "lab"}}, action, execution.Result{Stdout: []byte("report")}, left)
		switch {
		case err != nil:
			t.Errorf("%s: %v", name, err)
		case c.says == "" && why != "":
			t.Errorf("%s: failed: %s", name, why)
		case c.says != "" && !strings.Contains(why, c.says):
			t.Errorf("%s: %q, want it failed saying %q", name, why, c.says)
		case c.says == "":
			want := map[string]execution.Held{"lab/app/make.log": a}
			for _, each := range c.named {
				want["lab/app/"+each] = a
			}
			if !maps.Equal(left, want) {
				t.Errorf("%s: it left %v, want %v", name, left, want)
			}
			var asked []string
			for _, each := range c.named {
				asked = append(asked, strings.TrimPrefix(each, "out/"))
			}
			if len(asked) > 0 && (len(grid.looked) != 1 || !slices.Equal(grid.looked[0], asked)) {
				t.Errorf("%s: the grid was asked of %v, want of %v alone", name, grid.looked, asked)
			}
		}
	}
}

// kept is a grid that answered a test once and keeps that answer, and
// answers a run asked fresh as a worker runs it now: what each says its
// runner reported.
type kept struct {
	mu            sync.Mutex
	cached, fresh string
	asked         []bool
}

func (k *kept) Execute(_ context.Context, action execution.Action) (execution.Result, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.asked = append(k.asked, action.Fresh)
	if action.Fresh {
		return execution.Result{Stdout: []byte(k.fresh)}, nil
	}
	return execution.Result{Stdout: []byte(k.cached), Cached: true}, nil
}

// A failure a test's report says of a run a cache kept is that run's,
// which may be no run of the test's now: the test is run again, fresh,
// once, and what that run's report says stands, a failure as much as a
// pass. The controls: a run that was not kept, which fails and is not run
// again, and a kept run whose report passes, which is not run again.
func TestAFailureAKeptRunsReportSaysIsRunAgainFreshOnce(t *testing.T) {
	stdout := &pluginv1.ResultSource{Source: &pluginv1.ResultSource_Stdout{Stdout: &pluginv1.StandardOutput{}}}
	test := plan.Action{
		Label: model.Label{Path: "app", Plugin: "custom", Name: "test"}, Repository: "x", ProjectRoot: "app",
		Declared: &pluginv1.Action{Name: "test", Command: &pluginv1.Command{Arguments: []string{"true"}}, Kind: &pluginv1.Action_Test{Test: &pluginv1.Test{Report: &pluginv1.TestReport{Source: stdout}}}},
	}
	for name, c := range map[string]struct {
		cached, fresh string
		outcome       buildv1.Outcome
		asked         []bool
	}{
		"a kept run cut short, run again whole": {"cut short", "3 ran", buildv1.Outcome_OUTCOME_PASSED, []bool{false, true}},
		"a kept run cut short, cut short again": {"cut short", "cut short", buildv1.Outcome_OUTCOME_FAILED, []bool{false, true}},
		"the control: a kept run that passes":   {"3 ran", "", buildv1.Outcome_OUTCOME_PASSED, []bool{false}},
	} {
		grid := &kept{cached: c.cached, fresh: c.fresh}
		outcome := tests(t, test, grid, func(_ context.Context, _ plan.Action, _ int, report Report) (*pluginv1.TestResult, string, error) {
			return &pluginv1.TestResult{Executed: 3, Complete: string(report.Content) == "3 ran"}, "", nil
		})
		if outcome != c.outcome || !slices.Equal(grid.asked, c.asked) {
			t.Errorf("%s: %v, the grid asked fresh %v; want %v, asked %v", name, outcome, grid.asked, c.outcome, c.asked)
		}
	}
}

// A test whose runner's report says it ran none, and that did not leave
// what it says it writes, failed: it says it writes it, whether or not it
// had tests to run. The control is the same test leaving nothing it
// says, which ran none.
func TestATestThatRanNoneAndLeftLessThanItSaysFails(t *testing.T) {
	stdout := &pluginv1.ResultSource{Source: &pluginv1.ResultSource_Stdout{Stdout: &pluginv1.StandardOutput{}}}
	for name, c := range map[string]struct {
		outputs []*pluginv1.Output
		outcome buildv1.Outcome
	}{
		"a test that says it writes coverage.out": {[]*pluginv1.Output{{Path: "coverage.out"}}, buildv1.Outcome_OUTCOME_FAILED},
		"the control: one that says nothing":      {nil, buildv1.Outcome_OUTCOME_IDLE},
	} {
		test := plan.Action{
			Label: model.Label{Path: "app", Plugin: "custom", Name: "test"}, Repository: "x", ProjectRoot: "app",
			Declared: &pluginv1.Action{Name: "test", Command: &pluginv1.Command{Arguments: []string{"true"}}, Outputs: c.outputs, Kind: &pluginv1.Action_Test{Test: &pluginv1.Test{Report: &pluginv1.TestReport{Source: stdout}}}},
		}
		outcome := tests(t, test, &kept{fresh: "none ran"}, func(context.Context, plan.Action, int, Report) (*pluginv1.TestResult, string, error) {
			return &pluginv1.TestResult{Complete: true}, "", nil
		})
		if outcome != c.outcome {
			t.Errorf("%s: %v, want %v", name, outcome, c.outcome)
		}
	}
}

// tests runs a test over a workspace of one file on the grid given, its
// report read by tested, and says how it ended.
func tests(t *testing.T, test plan.Action, grid *kept, tested func(context.Context, plan.Action, int, Report) (*pluginv1.TestResult, string, error)) buildv1.Outcome {
	t.Helper()
	snapshot := sourcetest.Workspace(t, map[string]string{"x": "."}, map[string]string{"app/f.txt": "f\n"})
	finished := make(chan buildv1.Outcome, 1)
	events := told(finished)
	events.Tested = tested
	runner := Runner{Executor: grid, Answers: &cache.Remembering{Executor: grid}, Kept: t.TempDir()}
	if err := runner.Run(t.Context(), snapshot, []plan.Action{test}, events); err != nil {
		t.Fatal(err)
	}
	return <-finished
}
