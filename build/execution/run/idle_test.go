package run

import (
	"context"
	"sync"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/source"
	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/schedule"
)

var (
	testBuild = model.Label{Path: "lab/fixtures", Plugin: "go", Name: "compile-tests"}
	labTree   = source.Tree{Paths: map[string]string{"lab": "lab"}}
)

// reading is a test that reads one program of what builds the tests,
// and says, or does not, that it has nothing to do without it.
func reading(name, program string, idle bool) plan.Action {
	read := plan.Read{From: testBuild, Repository: "lab", ProjectRoot: "fixtures", Output: program}
	action := plan.Action{
		Label: model.Label{Path: "lab/fixtures", Plugin: "go", Name: name}, Repository: "lab", ProjectRoot: "fixtures",
		Declared: &pluginv1.Action{Name: name, Kind: &pluginv1.Action_Test{Test: &pluginv1.Test{IdleWithoutInputs: idle}}, Inputs: []*pluginv1.Input{{Kind: &pluginv1.Input_Output{Output: program}}}},
		Reads:    []plan.Read{read},
		Needs:    []model.Label{testBuild},
	}
	// As Resolve leaves it: what its plugin named one by one.
	if idle {
		action.IdleWithout = []plan.Read{read}
	}
	return action
}

// An action that says so has nothing to do where an output it reads was
// not left: beside others its action left, and where its action left
// nothing at all, which is then not among what it is handed.
func TestAnActionHasNothingToDoWhereWhatItReadsWasNotLeft(t *testing.T) {
	others := []schedule.Handed{{From: testBuild, Left: map[string]execution.Held{"lab/fixtures/_tests/0/other.test": {}}}}
	its := []schedule.Handed{{From: testBuild, Left: map[string]execution.Held{"lab/fixtures/_tests/0/elsewhere.test": {}}}}
	test := reading("test/elsewhere", "_tests/0/elsewhere.test", true)
	for says, handed := range map[string][]schedule.Handed{"another program": others, "nothing at all": nil, "nothing, said": {{From: testBuild}}} {
		missing, idle := nothingToDo(labTree, test, handed)
		if !idle || missing != "//lab/fixtures:go.compile-tests left no _tests/0/elsewhere.test" {
			t.Errorf("its build left %s: idle %v, missing %q; want it idle for the program it reads", says, idle, missing)
		}
	}
	// The controls: its program left, and an action that does not say so.
	if missing, idle := nothingToDo(labTree, test, its); idle {
		t.Errorf("its program was left, and it is idle for %q", missing)
	}
	if _, idle := nothingToDo(labTree, reading("test/elsewhere", "_tests/0/elsewhere.test", false), others); idle {
		t.Error("an action that does not say it may have nothing to do is idle")
	}
}

// asked is a runner that says which actions would have nothing to do,
// with what the schedule hands them.
type asked struct {
	mu   sync.Mutex
	idle map[string]bool
}

func (a *asked) Run(_ context.Context, action plan.Action, handed []schedule.Handed) schedule.Ending {
	if action.Label == testBuild {
		return schedule.Ending{Outcome: schedule.Passed, Left: map[string]execution.Held{}}
	}
	_, idle := nothingToDo(labTree, action, handed)
	a.mu.Lock()
	a.idle[action.Label.Name] = idle
	a.mu.Unlock()
	return schedule.Ending{Outcome: schedule.Passed}
}

func (a *asked) Skip(plan.Action, model.Label, schedule.Outcome) {}

// Through the schedule, which is what hands: what builds a module's
// tests passes and leaves nothing, as where every test of the module is
// for another system, and each test has nothing to do.
func TestWhatLeftNothingAtAllLeavesItsReadersWithNothingToDo(t *testing.T) {
	build := plan.Action{Label: testBuild, Repository: "lab", ProjectRoot: "fixtures", Declared: &pluginv1.Action{Name: "compile-tests",
		Outputs: []*pluginv1.Output{{Path: "_tests/0/elsewhere.test", Optional: true}}}}
	runner := &asked{idle: map[string]bool{}}
	schedule.All(t.Context(), []plan.Action{build, reading("test/elsewhere", "_tests/0/elsewhere.test", true)}, 4, runner)
	if !runner.idle["test/elsewhere"] {
		t.Fatal("the test would be run without its program: what left nothing is not handed, and that was taken for nothing lacking")
	}
}

// Whether a test ran tests is its runner's report's to say, as its
// plugin reads it, where the run ended 0 or by the code its runner ends a
// run of none by: a complete report of none is a run of none; an
// incomplete one, one over what a plugin is given, and one
// that ended by the code for none whose report says tests ran, fail,
// saying why. The controls: a complete report of tests that ran, a run
// that failed by another code, which its plugin is not asked of, and a
// test that says no report.
func TestATestRanWhatItsRunnersReportSays(t *testing.T) {
	test := func(code int32) plan.Action {
		return plan.Action{Declared: &pluginv1.Action{Name: "test", Kind: &pluginv1.Action_Test{Test: &pluginv1.Test{Report: &pluginv1.TestReport{
			Source: &pluginv1.ResultSource{Source: &pluginv1.ResultSource_Stdout{Stdout: &pluginv1.StandardOutput{}}}, NoTestsExitCode: code,
		}}}}}
	}
	saying := func(executed uint64, complete bool, why string) (Events, *int) {
		asked := new(int)
		return Events{Tested: func(_ context.Context, _ plan.Action, _ int, report Report) (*pluginv1.TestResult, string, error) {
			*asked++
			if string(report.Content) != "the report" {
				t.Errorf("the plugin was given %q", report.Content)
			}
			if why != "" {
				return nil, why, nil
			}
			return &pluginv1.TestResult{Executed: executed, Complete: complete}, "", nil
		}}, asked
	}
	printed := execution.Result{Stdout: []byte("the report")}
	ended := func(code int) execution.Result { done := printed; done.ExitCode = code; return done }
	for name, c := range map[string]struct {
		action   plan.Action
		done     execution.Result
		executed uint64
		complete bool
		want     tested
		asked    int
		refused  string
	}{
		"a report its plugin serves no Report to read": {action: test(0), done: printed, want: tested{why: "plugin p says test reports whether tests ran, and serves no Report to read it"}, asked: 1, refused: "plugin p says test reports whether tests ran, and serves no Report to read it"},
		"a report its plugin cannot read":              {action: test(0), done: printed, want: tested{why: "plugin p could not read whether tests ran of test from its tool's report: not XML"}, asked: 1, refused: "plugin p could not read whether tests ran of test from its tool's report: not XML"},
		"a complete report of none":                    {test(0), printed, 0, true, tested{none: true}, 1, ""},
		"pytest's 5 with a report of none":             {test(5), ended(5), 0, true, tested{none: true}, 1, ""},
		"an incomplete report":                         {test(0), printed, 3, false, tested{why: "its runner's report says the run did not finish"}, 1, ""},
		"the code for none with a report of tests run": {test(5), ended(5), 2, true, tested{why: "it ended 5, which its plugin says is a run of none, and its runner's report says 2 tests ran"}, 1, ""},
		"a report over what a plugin is given":         {test(0), execution.Result{StdoutNotBrought: plan.ReportAtMost + 1}, 0, true, tested{why: "it reported 16777217 bytes, more than the 16777216 its plugin is given; nothing is cut"}, 0, ""},
		"the control: a report of tests that ran":      {test(0), printed, 3, true, tested{}, 1, ""},
		"the control: a run that failed":               {test(5), ended(1), 0, true, tested{}, 0, ""},
		"the control: a test that says no report":      {plan.Action{Declared: &pluginv1.Action{Name: "test", Kind: &pluginv1.Action_Test{Test: &pluginv1.Test{}}}}, printed, 0, true, tested{}, 0, ""},
	} {
		events, asked := saying(c.executed, c.complete, c.refused)
		got, err := Runner{}.tested(t.Context(), events, c.action, c.done)
		if err != nil || got != c.want || *asked != c.asked {
			t.Errorf("%s: %+v, %v, asked %d times; want %+v, asked %d", name, got, err, *asked, c.want, c.asked)
		}
	}
}
