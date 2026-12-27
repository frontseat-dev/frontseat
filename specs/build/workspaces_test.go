package build_test

import (
	. "github.com/onsi/gomega"
	"testing"
)

func TestAWorkspaceSomethingElseMadeIsBuiltAsItStands(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.workspaceSomethingElseMade("gateway", "platform")

	spec.Expect(workspace.build().covers()).To(Equal([]string{"platform/gateway"}))
}

// Workspaces / What something else brought is what the workspace holds.
func TestWhatSomethingElseBroughtIsWhatTheWorkspaceHolds(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.workspaceSomethingElseMade("gateway", "platform")

	spec.Expect(workspace.directoriesOf("platform")).To(ConsistOf("gateway"))
}

// Workspaces / A build covers exactly what the workspace holds.
func TestABuildCoversExactlyWhatTheWorkspaceHolds(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.workspaceOf("gateway")

	spec.Expect(workspace.build().covers()).To(Equal([]string{"platform/gateway", "services/greet"}))
}

// Workspaces / A workspace that holds nothing cannot be built.
func TestAWorkspaceThatHoldsNothingCannotBeBuilt(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	_, refusal := spec.emptyWorkspace().ask()

	spec.Expect(refusal).To(BeRefusedSaying("holds no repository"))
}
