package build_test

import (
	"testing"

	. "github.com/onsi/gomega"
)

// reporting is a workspace of one project whose test runs script, held
// to the JUnit report it writes to .frontseat-report.xml, its runner
// ending a run of no tests by code, 0 for none
// (sdk/plugin/examples/evaluating.rs).
func reporting(spec *scenario, code, script string) *Workspace {
	spec.Helper()
	workspace := evaluatingWorkspace(spec)
	workspace.write("app/evaluating.txt", "report-test "+code+" "+script+" # "+nonce(spec)+"\n")
	return workspace
}

const reportedTest = "//app:evaluating.test"

// writes is a script that writes report to the test's report.
func writes(report string) string {
	return "printf '%s' '" + report + "' > .frontseat-report.xml"
}

const (
	oneRan   = `<testsuites><testsuite name="s"><testcase name="a"/></testsuite></testsuites>`
	noneRan  = `<testsuites><testsuite name="s"><testcase name="a"><skipped/></testcase></testsuite></testsuites>`
	unfinish = `<testsuites><testsuite name="s"><testcase name="a"/>`
)

// A test whose runner ended 0 and reports that it ran none is idle, and
// a run of tests of it alone ends NO_TESTS_FOUND. The control: a report
// of one that ran passes.
func TestATestWhoseRunnerRanNoneEndsNoTestsFound(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	none := reporting(spec, "0", writes(noneRan)).build(testsOnly())
	spec.Expect(none.outcomeOf(reportedTest)).To(Equal("idle"), none.diagnostics())
	spec.Expect(none.outcome()).To(Equal("NO_TESTS_FOUND"), none.diagnostics())

	passesByItsReport(spec, reporting(spec, "0", writes(oneRan)))
}

// A test that says its runner reports the run, and ended 0 with no
// report, fails, saying so. The control: the same test writing its
// report passes.
func TestATestThatExitedZeroWithNoReportFails(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	failsSaying(spec, reporting(spec, "0", "true"), "left no report")

	passesByItsReport(spec, reporting(spec, "0", writes(oneRan)))
}

// A test whose runner ended 0 with a report that does not finish fails:
// a runner that stopped part way never passes. The control: the whole
// report passes.
func TestATestWhoseReportDidNotFinishFails(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	failsSaying(spec, reporting(spec, "0", writes(unfinish)), "did not finish")
	passesByItsReport(spec, reporting(spec, "0", writes(oneRan)))
}

// A report the checkout holds where the test's runner writes its own is
// never taken for the run's: the test is not given it, and one whose
// runner wrote none fails. The control: the runner writes it, and the
// test passes.
func TestAReportInTheCheckoutIsNeverTakenForTheRun(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	stale := reporting(spec, "0", "true")
	stale.write("app/.frontseat-report.xml", oneRan)
	failsSaying(spec, stale, "left no report")

	fresh := reporting(spec, "0", writes(oneRan))
	fresh.write("app/.frontseat-report.xml", noneRan)
	passesByItsReport(spec, fresh)
}

// failsSaying is that the workspace's test fails, saying says.
func failsSaying(spec *scenario, workspace *Workspace, says string) {
	spec.Helper()
	failed := workspace.build(testsOnly())
	spec.Expect(failed.outcomeOf(reportedTest)).To(Equal("failed"), failed.diagnostics())
	spec.Expect(failed.saysOf(reportedTest)).To(ContainSubstring(says))
}

// passesByItsReport is that the workspace's test passes.
func passesByItsReport(spec *scenario, workspace *Workspace) {
	spec.Helper()
	ran := workspace.build(testsOnly()).succeeded()
	spec.Expect(ran.outcomeOf(reportedTest)).To(Equal("passed"), ran.diagnostics())
}
