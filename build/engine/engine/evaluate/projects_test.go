package evaluate

import (
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/graph"
	"github.com/frontseat-dev/frontseat/build/engine/model"
)

// The graph API lists a project whose evaluation failed with why; the
// control is the same project with nothing failed, which says no
// failure.
func TestTheGraphListsWhyAProjectFailed(t *testing.T) {
	money := model.Coordinate{Ecosystem: "go", Name: "example.com/money"}
	listed := func(failure string) string {
		e := Evaluation{Projects: []graph.Project{
			{Repository: "libs", Root: "money", Plugin: "go", Failure: failure},
			{Repository: "platform", Root: "ledger", Plugin: "go", Requires: []graph.Requirement{{Coordinate: money, File: "ledger/go.mod", Line: 4}}},
		}}
		var err error
		if e.Graph, err = graph.Resolve(e.Projects); err != nil {
			t.Fatal(err)
		}
		return e.ProjectList().GetProjects()[0].GetFailure()
	}
	if failure := listed("its evaluation failed"); failure != "its evaluation failed" {
		t.Errorf("listed %q: want why it failed", failure)
	}
	if failure := listed(""); failure != "" {
		t.Errorf("the control: with nothing failed, listed %q", failure)
	}
}
