package build_test

import (
	"testing"

	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	. "github.com/onsi/gomega"
)

// pytest / A uv workspace's tests run by pytest over its install, and a
// run that collects no test is idle, which fails nothing: a test of it
// alone ends NO_TESTS_FOUND, as Bazel's of no tests does, and is kept,
// so that it runs again only where what it reads changed.
func TestAUvWorkspacesTestsRunByPytestOverItsInstall(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	// A uv workspace of one project, which its tests import, with pytest
	// in its default dependency group, as uv wrote its lock.
	workspace := spec.uvWorkspace("uv: {}, pytest: {}", "pytest", "uv", "pytest")
	const test = "//:pytest.test"
	tested := workspace.build(testsOnly()).succeeded()
	spec.Expect(tested.outcomeOf(test)).To(Equal("passed"), tested.diagnostics())
	spec.Expect(tested.printed(test)).To(ContainSubstring("1 passed"))
	// The root's .python-version says another Python than the one mise
	// pins: the install was made with the pinned one, and the tests are
	// run with it too, not with an environment uv takes for another.
	spec.Expect(tested.printed(test)).NotTo(ContainSubstring("incompatible environment"))

	// A file the workspace's projects do not hold changed, by a word no
	// build saw: neither the install nor pytest runs again.
	workspace.write("docs/notes.md", "# Notes\n\nChanged, and read by no test: "+nonce(spec)+"\n")
	unrelated := workspace.build(testsOnly()).succeeded()
	spec.Expect(unrelated.ranOnAWorker()).To(BeZero(), unrelated.ranSince(tested))
	spec.Expect(unrelated.outcomeOf(test)).To(Equal("passed"), unrelated.diagnostics())

	// The project changed so that its test fails, the test runs again and
	// fails.
	workspace.write("packages/app/src/app/__init__.py", "def greeting():\n    return \"goodbye\"\n")
	failed := workspace.build(testsOnly())
	spec.Expect(failed.outcomeOf(test)).To(Equal("failed"), failed.diagnostics())

	// No test left to collect: pytest exits 5, which its plugin says is
	// a run of no test, and the test is idle; the run, of no other test,
	// ends NO_TESTS_FOUND, 4.
	workspace.remove("packages/app/tests/test_app.py")
	none := workspace.build(testsOnly())
	spec.Expect(none.outcomeOf(test)).To(Equal("idle"), none.diagnostics())
	spec.Expect(none.printed(test)).To(ContainSubstring("no tests ran"))
	spec.Expect(none.outcome()).To(Equal("NO_TESTS_FOUND"), none.diagnostics())
	spec.Expect(none.run.GetExitCode()).To(Equal(buildv1.ExitCode_EXIT_CODE_NO_TESTS_FOUND))

	// Built again with nothing changed, the idle test is not run again:
	// what it left is kept, as a passing test's is, and it is idle still.
	again := workspace.build(testsOnly())
	spec.Expect(again.cameFrom(test)).NotTo(Equal("executed"), again.diagnostics())
	spec.Expect(again.outcomeOf(test)).To(Equal("idle"), again.diagnostics())
	spec.Expect(again.outcome()).To(Equal("NO_TESTS_FOUND"), again.diagnostics())

	// The control: a file the test reads changed, by a word no build saw,
	// and it runs again, idle.
	workspace.appends("packages/app/src/app/__init__.py", "# "+nonce(spec)+"\n")
	edited := workspace.build(testsOnly())
	spec.Expect(edited.cameFrom(test)).To(Equal("executed"), edited.diagnostics())
	spec.Expect(edited.outcomeOf(test)).To(Equal("idle"), edited.diagnostics())
}
