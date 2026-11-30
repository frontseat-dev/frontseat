package evaluate

import (
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/graph"
	"github.com/frontseat-dev/frontseat/build/engine/model"
)

// The graph API lists a project whose evaluation failed with why, and
// what another requires that it might provide as unresolved, provided by
// no project; the control is the same requirement with nothing failed,
// provided by the project that provides it.
func TestTheGraphListsWhyAProjectFailedAndWhatIsUnresolvedByIt(t *testing.T) {
	money := model.Coordinate{Ecosystem: "go", Name: "example.com/money"}
	listed := func(failed bool) (lib, app string, provided bool) {
		e := Evaluation{Projects: []graph.Project{
			{Repository: "libs", Root: "money", Plugin: "go", Provides: []graph.Provide{{Coordinate: money}}},
			{Repository: "platform", Root: "ledger", Plugin: "go", Requires: []graph.Requirement{{Coordinate: money, File: "ledger/go.mod", Line: 4}}},
		}}
		if failed {
			e.Projects[0].Failure = "its evaluation failed"
			e.Projects[1].Requires[0].Unresolved = "libs/money might provide it, and its evaluation failed"
		}
		var err error
		if e.Graph, err = graph.Resolve(e.Projects); err != nil {
			t.Fatal(err)
		}
		projects := e.ProjectList().GetProjects()
		requirement := projects[1].GetRequires()[0]
		return projects[0].GetFailure(), requirement.GetUnresolved(), requirement.GetProviderProject() != nil
	}
	if failure, unresolved, provided := listed(true); failure != "its evaluation failed" || unresolved != "libs/money might provide it, and its evaluation failed" || provided {
		t.Errorf("listed %q, %q, provided %v: want why it failed, what is unresolved and no provider", failure, unresolved, provided)
	}
	if failure, unresolved, provided := listed(false); failure != "" || unresolved != "" || !provided {
		t.Errorf("with nothing failed, listed %q, %q, provided %v", failure, unresolved, provided)
	}
}
