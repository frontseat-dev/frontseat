package build

import (
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	"testing"
)

// An action that never reached a grid ran no test, whatever kind it is.
func TestATestThatWasNeverRunIsABuildThatFailed(t *testing.T) {
	label := "//a:go.test"
	for name, c := range map[string]struct {
		provenance buildv1.Provenance
		want       buildv1.ExitCode
	}{
		"it ran":       {buildv1.Provenance_PROVENANCE_EXECUTED, exitTestsFailed},
		"it never ran": {buildv1.Provenance_PROVENANCE_UNSPECIFIED, exitBuildFailure},
	} {
		r := &run{tests: map[string]bool{label: true}, results: map[string]*buildv1.ActionResult{label: {Label: label, Outcome: buildv1.Outcome_OUTCOME_FAILED, Provenance: c.provenance}}}
		if got := r.exitCode(); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
}

// A run of tests whose every test ended idle ran no test, and ends as
// Bazel's of no tests does; the controls: one test of them that passed
// or failed, and a build that is no run of tests.
func TestARunOfTestsWhoseEveryTestWasIdleFoundNoTests(t *testing.T) {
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
		r := &run{testsOnly: c.testsOnly, tests: map[string]bool{idle: true, other: true}, results: map[string]*buildv1.ActionResult{
			idle:  {Label: idle, Outcome: buildv1.Outcome_OUTCOME_IDLE, Provenance: buildv1.Provenance_PROVENANCE_EXECUTED},
			other: c.other,
		}}
		if got := r.exitCode(); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
}
