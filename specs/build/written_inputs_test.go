package build_test

import (
	"fmt"
	"testing"
	"time"

	. "github.com/onsi/gomega"
)

// An action reads a file its plugin wrote for it (Input.file), where the
// plugin put it, on the grid. The file is part of what the action is:
// with the same content the action is not run again, and with other
// content it is another action, and runs. One where a file of the
// source the action reads already is, is refused, and nothing replaces
// the other. The control of the refusal: the same action with no such
// source file runs.
func TestAnActionReadsAFileItsPluginWroteAndIsAnotherActionWhenItChanges(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := spec.runtimeInputs()
	const compile = "//given:input-fixture.compile"
	// Of this run alone, so that the grid has kept nothing of it.
	says := fmt.Sprintf("as the plugin wrote it at %d", time.Now().UnixNano())
	workspace.write("given/input-fixture.toml", "role = \"written\"\nsays = \""+says+"\\n\"\n")
	workspace.write("given/expected.txt", says)
	spec.runsOnceAndIsKept(workspace, compile)

	workspace.write("given/input-fixture.toml", "role = \"written\"\nsays = \"otherwise\\n\"\n")
	changed := workspace.build(of(compile))
	spec.Expect(changed.outcome()).To(Equal("BUILD_FAILURE"), changed.diagnostics())
	spec.Expect(changed.cameFrom(compile)).To(Equal("executed"))

	workspace.write("given/written.txt", "otherwise")
	workspace.write("given/expected.txt", "otherwise")
	refused := workspace.build(of(compile))
	spec.Expect(refused.outcome()).To(Equal("BUILD_FAILURE"), refused.diagnostics())
	spec.Expect(refused.diagnostics()).To(ContainSubstring("which is a file it is given"))
}

// An action names its root in an argument of its command
// ({frontseat.root}), and is given it where it runs, on the grid: the
// file it names by its root is the file beside it. The root is no part
// of what the action is asked as, so a second build runs nothing. The
// control is the command itself: a name that was not filled is no file,
// and fails it.
func TestAnActionNamesItsRootAndIsGivenItWhereItRuns(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := spec.runtimeInputs()
	const compile = "//deep/within:input-fixture.compile"
	workspace.write("deep/within/input-fixture.toml", "role = \"rooted\"\n")
	// Of this run alone, so that the grid has kept nothing of it.
	workspace.write("deep/within/here.txt", fmt.Sprintf("the file its root names, at %d", time.Now().UnixNano()))
	spec.runsOnceAndIsKept(workspace, compile)
}

// runsOnceAndIsKept builds an action, which runs and passes, and builds
// it again, which runs nothing.
func (spec *scenario) runsOnceAndIsKept(workspace *Workspace, label string) {
	spec.Helper()
	built := workspace.build(of(label))
	spec.Expect(built.outcome()).To(Equal("SUCCESS"), built.diagnostics())
	spec.Expect(built.cameFrom(label)).To(Equal("executed"))
	spec.Expect(workspace.build(of(label)).cameFrom(label)).NotTo(Equal("executed"))
}
