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
	built := workspace.build(of(compile))
	spec.Expect(built.outcome()).To(Equal("SUCCESS"), built.diagnostics())
	spec.Expect(built.cameFrom(compile)).To(Equal("executed"))
	spec.Expect(workspace.build(of(compile)).cameFrom(compile)).NotTo(Equal("executed"))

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
