package build_test

import (
	"testing"

	. "github.com/onsi/gomega"
)

// pytest / A uv workspace's tests run by pytest over its install, and a
// run that collects no test fails, as it fails a developer's.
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
	spec.Expect(unrelated.ranOnAWorker()).To(BeZero(), unrelated.diagnostics())
	spec.Expect(unrelated.outcomeOf(test)).To(Equal("passed"), unrelated.diagnostics())

	// The project changed so that its test fails, the test runs again and
	// fails.
	workspace.write("packages/app/src/app/__init__.py", "def greeting():\n    return \"goodbye\"\n")
	failed := workspace.build(testsOnly())
	spec.Expect(failed.outcomeOf(test)).To(Equal("failed"), failed.diagnostics())

	// No test left to collect: pytest exits 5, and the run fails.
	workspace.remove("packages/app/tests/test_app.py")
	none := workspace.build(testsOnly())
	spec.Expect(none.outcomeOf(test)).To(Equal("failed"), none.diagnostics())
	spec.Expect(none.printed(test)).To(ContainSubstring("no tests ran"))
}
