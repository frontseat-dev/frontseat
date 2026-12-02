package build_test

import (
	"testing"

	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	. "github.com/onsi/gomega"
)

// pytest / A uv workspace's tests run by pytest over its install, one
// run for its root and each of its projects that holds a test module, in
// its own directory with its own configuration; a run that collects no test is idle, which
// fails nothing, and is kept, so that it runs again only where what it
// reads changed; a test of what collects none ends NO_TESTS_FOUND.
func TestAUvWorkspacesTestsRunByPytestOverItsInstall(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	// A uv workspace of two projects, which their tests import, with
	// pytest in the root's default dependency group, as uv wrote its lock.
	// Each project's tests are tests/test_app.py, and other's are found by
	// its own configuration (python_functions); the root's .python-version
	// says another Python than the one mise pins, which the install and
	// the tests both leave for the pinned one.
	workspace := spec.uvWorkspace("uv: {}, pytest: {}", "pytest", "uv", "pytest")
	const root, app, other = "//:pytest.test/.", "//:pytest.test/packages/app", "//:pytest.test/packages/other"
	tested := workspace.build(testsOnly()).succeeded()
	// The root holds no test module of its own, and has no test.
	spec.Expect(tested.actions()).NotTo(ContainElement(root), tested.diagnostics())
	spec.Expect(tested.outcomeOf(app)).To(Equal("passed"), tested.diagnostics())
	spec.Expect(tested.printed(app)).To(ContainSubstring("1 passed"))
	spec.Expect(tested.outcomeOf(other)).To(Equal("passed"), tested.diagnostics())
	spec.Expect(tested.printed(other)).To(ContainSubstring("1 passed"))
	for _, test := range []string{app, other} {
		spec.Expect(tested.printed(test)).NotTo(ContainSubstring("incompatible environment"))
	}

	// A file the workspace's projects do not hold changed, by a word no
	// build saw: neither the install nor pytest runs again.
	workspace.write("docs/notes.md", "# Notes\n\nChanged, and read by no test: "+nonce(spec)+"\n")
	unrelated := workspace.build(testsOnly()).succeeded()
	spec.Expect(unrelated.ranOnAWorker()).To(BeZero(), unrelated.diagnostics())
	spec.Expect(unrelated.outcomeOf(app)).To(Equal("passed"), unrelated.diagnostics())

	// The project changed so that its test fails, the test runs again and
	// fails.
	workspace.write("packages/app/src/app/__init__.py", "def greeting():\n    return \"goodbye\"\n")
	failed := workspace.build(testsOnly())
	spec.Expect(failed.outcomeOf(app)).To(Equal("failed"), failed.diagnostics())

	// No test left to collect in app: pytest exits 5, which its plugin
	// says is a run of no test, and app's test is idle; other's passes.
	workspace.write("packages/app/tests/test_app.py", "from app import greeting\n")
	none := workspace.build(testsOnly()).succeeded()
	spec.Expect(none.outcomeOf(app)).To(Equal("idle"), none.diagnostics())
	spec.Expect(none.printed(app)).To(ContainSubstring("no tests ran"))
	spec.Expect(none.outcomeOf(other)).To(Equal("passed"), none.diagnostics())

	// None left in other either: every test is idle, and the run ends
	// NO_TESTS_FOUND, 4, as Bazel's of no tests does.
	workspace.write("packages/other/tests/test_app.py", "import other\n")
	nothing := workspace.build(testsOnly())
	spec.Expect(nothing.outcomeOf(other)).To(Equal("idle"), nothing.diagnostics())
	spec.Expect(nothing.outcome()).To(Equal("NO_TESTS_FOUND"), nothing.diagnostics())
	spec.Expect(nothing.run.GetExitCode()).To(Equal(buildv1.ExitCode_EXIT_CODE_NO_TESTS_FOUND))

	// Built again with nothing changed, the idle test is not run again:
	// what it left is kept, as a passing test's is, and it is idle still.
	again := workspace.build(testsOnly())
	spec.Expect(again.cameFrom(other)).NotTo(Equal("executed"), again.diagnostics())
	spec.Expect(again.outcomeOf(other)).To(Equal("idle"), again.diagnostics())
	spec.Expect(again.outcome()).To(Equal("NO_TESTS_FOUND"), again.diagnostics())

	// The control: a file the test reads changed, by a word no build saw,
	// and it runs again, idle.
	workspace.appends("packages/other/src/other/__init__.py", "# "+nonce(spec)+"\n")
	edited := workspace.build(testsOnly())
	spec.Expect(edited.cameFrom(other)).To(Equal("executed"), edited.diagnostics())
	spec.Expect(edited.outcomeOf(other)).To(Equal("idle"), edited.diagnostics())

	// other holds no test module any more, and has no test; app's, idle,
	// is all there is.
	workspace.remove("packages/other/tests/test_app.py")
	gone := workspace.build(testsOnly())
	spec.Expect(gone.actions()).NotTo(ContainElement(other), gone.diagnostics())
	spec.Expect(gone.outcomeOf(app)).To(Equal("idle"), gone.diagnostics())
	spec.Expect(gone.outcome()).To(Equal("NO_TESTS_FOUND"), gone.diagnostics())
}
