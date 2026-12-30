package service

import (
	"io"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	statuspb "google.golang.org/genproto/googleapis/rpc/status"
)

// An action that never reached a grid ran no test, whatever kind it is.
func TestATestThatWasNeverRunIsABuildThatFailed(t *testing.T) {
	t.Parallel()
	label := "//a:go.test"
	for name, c := range map[string]struct {
		provenance buildv1.Provenance
		want       buildv1.ExitCode
	}{
		"it ran":       {buildv1.Provenance_PROVENANCE_EXECUTED, exitTestsFailed},
		"it never ran": {buildv1.Provenance_PROVENANCE_UNSPECIFIED, exitBuildFailure},
	} {
		r := &build{tests: map[string]bool{label: true}, results: map[string]*buildv1.ActionResult{label: {Label: label, Outcome: buildv1.Outcome_OUTCOME_FAILED, Provenance: c.provenance}}}
		if got := r.exitCode(); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
}

// A run of tests whose every test ended idle ran no test, and ends as
// Bazel's of no tests does; the controls: one test of them that passed
// or failed, and a build that is no run of tests.
func TestARunOfTestsWhoseEveryTestWasIdleFoundNoTests(t *testing.T) {
	t.Parallel()
	idle, other := "//a:pytest.test", "//b:pytest.test"
	ended := func(outcome buildv1.Outcome) *buildv1.ActionResult {
		return &buildv1.ActionResult{Label: other, Outcome: outcome, Provenance: buildv1.Provenance_PROVENANCE_EXECUTED}
	}
	for name, c := range map[string]struct {
		testsOnly bool
		other     *buildv1.ActionResult
		want      buildv1.ExitCode
	}{
		"every test idle":           {true, ended(buildv1.Outcome_OUTCOME_IDLE), exitNoTests},
		"one passed":                {true, ended(buildv1.Outcome_OUTCOME_PASSED), exitSuccess},
		"one failed":                {true, ended(buildv1.Outcome_OUTCOME_FAILED), exitTestsFailed},
		"no run of tests, all idle": {false, ended(buildv1.Outcome_OUTCOME_IDLE), exitSuccess},
	} {
		r := &build{testsOnly: c.testsOnly, tests: map[string]bool{idle: true, other: true}, results: map[string]*buildv1.ActionResult{
			idle:  {Label: idle, Outcome: buildv1.Outcome_OUTCOME_IDLE, Provenance: buildv1.Provenance_PROVENANCE_EXECUTED},
			other: c.other,
		}}
		if got := r.exitCode(); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
}

// kept is a run's record that keeps nothing.
type kept struct{}

func (kept) Event(*buildv1.BuildEvent) error                { return nil }
func (kept) Written() error                                 { return nil }
func (kept) Close() error                                   { return nil }
func (kept) Print([]byte) (*buildv1.Digest, error)          { return nil, nil }
func (kept) Printed(*buildv1.Digest) (io.ReadCloser, error) { return nil, nil }

// A test its plugin refuses ran no test: a run that ends it failed is a
// build that failed. The control: a test a worker ran and that failed is
// a test that failed.
func TestATestItsPluginRefusesIsABuildThatFailed(t *testing.T) {
	t.Parallel()
	test := func(refused bool) plan.Action {
		declared := &pluginv1.Action{Name: "test", Kind: &pluginv1.Action_Test{Test: &pluginv1.Test{}}}
		if refused {
			declared.Refusal = &statuspb.Status{Code: 12, Message: "the tests run in Karma"}
		}
		return plan.Action{Label: model.Label{Path: "a", Plugin: "angular", Name: "test"}, Declared: declared}
	}
	for name, c := range map[string]struct {
		refused    bool
		provenance buildv1.Provenance
		want       buildv1.ExitCode
	}{
		"refused":     {true, buildv1.Provenance_PROVENANCE_DAEMON, exitBuildFailure},
		"the control": {false, buildv1.Provenance_PROVENANCE_EXECUTED, exitTestsFailed},
	} {
		r := &build{record: kept{}, state: &buildv1.Build{Counts: &buildv1.Counts{}}, tests: map[string]bool{}, results: map[string]*buildv1.ActionResult{}}
		action := test(c.refused)
		new(builds).planned(t.Context(), r, nil, nil, []plan.Action{action}, []string{action.Label.String()})
		label := action.Label.String()
		r.results[label] = &buildv1.ActionResult{Label: label, Outcome: buildv1.Outcome_OUTCOME_FAILED, Provenance: c.provenance}
		if got := r.exitCode(); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
}
