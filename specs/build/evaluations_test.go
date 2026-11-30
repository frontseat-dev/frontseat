package build_test

import (
	"strings"
	"testing"

	. "github.com/onsi/gomega"

	"github.com/frontseat-dev/frontseat/testsupport/testmodule"
)

// A project whose own tool says what it is made of is planned from what
// that tool said, run on the grid: the plugin's evaluation prints the
// project's file, and its Plan, reading what was printed, declares the
// compile of the file it names (sdk/plugin/examples/evaluating.rs). The
// evaluation is no step of the build. The project's file changed to name
// another file, the build compiles that one: the control that what the
// compile reads is what the evaluation said, and nothing Analyze said.
func TestAProjectIsBuiltAsItsOwnToolSaysItIsMadeOnTheGrid(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	module, err := testmodule.SDKExample("evaluating")
	spec.Expect(err).NotTo(HaveOccurred())
	workspace := spec.goWorkspace(module)
	workspace.write("frontseat.yaml", "plugins: {evaluating: {}}\n")
	workspace.write("app/evaluating.txt", "build first.txt\n")
	workspace.write("app/first.txt", "what the first file holds\n")
	workspace.write("app/second.txt", "what the second file holds\n")

	build := workspace.build(of("app/")).succeeded()
	spec.Expect(build.outcomeOf("//app:evaluating.compile")).To(Equal("passed"), build.diagnostics())
	spec.Expect(build.printed("//app:evaluating.compile")).To(ContainSubstring("what the first file holds"))
	for _, action := range build.actions() {
		spec.Expect(strings.HasSuffix(action, ".evaluate")).To(BeFalse(), "the evaluation %s is a step of the build", action)
	}

	workspace.write("app/evaluating.txt", "build second.txt\n")
	again := workspace.build(of("app/")).succeeded()
	spec.Expect(again.printed("//app:evaluating.compile")).To(ContainSubstring("what the second file holds"), again.diagnostics())
}
