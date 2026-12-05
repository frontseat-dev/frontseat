package build_test

import (
	"strings"
	"testing"

	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	. "github.com/onsi/gomega"
)

// pytest / A uv workspace's tests run by pytest over its install, kept
// by what they read, and fail where a test does.
func TestAUvWorkspacesTestsRunByPytestOverItsInstall(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	// A uv workspace of one project, which its tests import, with pytest
	// in its default dependency group, as uv wrote its lock.
	workspace := spec.uvWorkspace("uv: {}, pytest: {}", "pytest", "uv", "pytest")
	workspace.write("packages/app/tests/conftest.py", `import os
import shutil
import sys
from pathlib import Path

def pytest_sessionstart(session):
    environment = Path(os.environ["VIRTUAL_ENV"])
    assert environment == Path.cwd() / ".venv"
    assert Path(sys.prefix) == environment
    assert Path(shutil.which("python")).parent == environment / "bin"
`)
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
}

// pytest / A run of pytest that collects no test is idle, as pytest's own
// report says, and fails nothing: a test of it alone ends
// NO_TESTS_FOUND, as Bazel's of no tests does, and is kept, so that it
// runs again only where what it reads changed. The controls: a run that
// collects and passes passes; and a run that ends 5, pytest's code for
// none, whose report says tests ran, fails, saying so.
func TestPytestThatCollectsNothingEndsNoTestsFoundAndIsNotRunAgain(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := spec.uvWorkspace("uv: {}, pytest: {}", "pytest", "uv", "pytest")
	const test = "//:pytest.test"
	workspace.appends("packages/app/src/app/__init__.py", "# "+nonce(spec)+"\n")
	tested := workspace.build(testsOnly()).succeeded()
	spec.Expect(tested.outcomeOf(test)).To(Equal("passed"), tested.diagnostics())

	// A run that passed, made to end 5 whatever it ran: its report says a
	// test ran, and it fails.
	workspace.write("packages/app/tests/conftest.py", "def pytest_sessionfinish(session, exitstatus):\n    session.exitstatus = 5\n")
	forced := workspace.build(testsOnly())
	spec.Expect(forced.outcomeOf(test)).To(Equal("failed"), forced.diagnostics())
	spec.Expect(forced.saysOf(test)).To(ContainSubstring("it ended 5, which its plugin says is a run of none"))
	workspace.remove("packages/app/tests/conftest.py")

	// No test left to collect: pytest exits 5, and its report says none
	// ran: the test is idle; the run, of no other test, ends
	// NO_TESTS_FOUND, 4.
	workspace.remove("packages/app/tests/test_app.py")
	none := workspace.build(testsOnly())
	spec.Expect(none.outcomeOf(test)).To(Equal("idle"), none.diagnostics())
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

// pytest / Whether a workspace is a suite is uv's to say: what its
// install, `uv sync`, would install on the worker, as uv answers it
// (`uv sync --dry-run --output-format json`), and not a reading of its
// lock. pytest locked for another platform alone is installed by no
// worker, and a test of the workspace ends NO_TESTS_FOUND rather than
// failing for want of pytest. The control: the same workspace with
// pytest for every platform runs its test, which passes.
func TestPytestTheInstallDoesNotInstallOnTheWorkerIsNoSuite(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := spec.uvWorkspace("uv: {}, pytest: {}", "pytest", "uv", "pytest")
	const test = "//:pytest.test"
	tested := workspace.build(testsOnly()).succeeded()
	spec.Expect(tested.outcomeOf(test)).To(Equal("passed"), tested.diagnostics())

	// pytest in the default group for Windows alone, as uv 0.13.10 locks
	// it.
	manifest := workspace.file("pyproject.toml")
	workspace.write("pyproject.toml", strings.Replace(manifest, `dev = ["pytest==8.4.2"]`, `dev = ["pytest==8.4.2; sys_platform == 'win32'"]`, 1))
	locked := workspace.file("uv.lock")
	for from, to := range map[string]string{
		`    { name = "colorama", marker = "sys_platform == 'win32'" },`: `    { name = "colorama" },`,
		"dev = [\n    { name = \"pytest\" },\n]":                         "dev = [\n    { name = \"pytest\", marker = \"sys_platform == 'win32'\" },\n]",
		`dev = [{ name = "pytest", specifier = "==8.4.2" }]`:             `dev = [{ name = "pytest", marker = "sys_platform == 'win32'", specifier = "==8.4.2" }]`,
	} {
		spec.Expect(locked).To(ContainSubstring(from))
		locked = strings.Replace(locked, from, to, 1)
	}
	workspace.write("uv.lock", locked)
	none := workspace.build(testsOnly())
	spec.Expect(none.outcome()).To(Equal("NO_TESTS_FOUND"), none.diagnostics())
	spec.Expect(none.run.GetExitCode()).To(Equal(buildv1.ExitCode_EXIT_CODE_NO_TESTS_FOUND))

	workspace.write("pyproject.toml", manifest)
	stale := workspace.build(testsOnly())
	spec.Expect(stale.outcome()).To(Equal("BUILD_FAILURE"), stale.diagnostics())
}

// pytest / An installed environment runs at the test's own root beside a service.
func TestPytestRunsTheInstalledEnvironmentBesideAService(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := spec.uvWorkspace("uv: {}, pytest: {}, backstage: {}, container: {}", "pytest", "uv", "pytest", "backstage", "container")
	// uv accepts a writable cache's symlinks locally. The environment
	// handed to the service test must survive the install's cache.
	workspace.write("uv.toml", "link-mode = \"symlink\"\n")
	workspace.write("catalog-info.yaml", greeterComponent(true)+"---\n"+greeterResource(greeterService))
	workspace.write("packages/app/tests/test_service.py", `import os
import subprocess
import sys
from pathlib import Path

def test_environment_beside_service():
    assert os.environ["GREETER_ADDR"]
    prefix = Path.cwd() / ".venv"
    assert Path(sys.prefix) == prefix
    child = subprocess.check_output(["python", "-c", "import sys; print(sys.prefix)"], text=True)
    assert Path(child.strip()) == prefix
    subprocess.run(["pytest", "--version"], check=True)
`)
	tested := workspace.build(testsOnly())
	const test = "//:pytest.test"
	spec.Expect(tested.outcomeOf(test)).To(Equal("passed"), "%s\n%s", tested.diagnostics(), tested.printed(test))
}
