package evaluate

import (
	"errors"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/graph"
	"github.com/frontseat-dev/frontseat/build/engine/model"
)

// A file a project requires that no project of the workspace provides is
// refused by name, where it was said, before anything runs. The
// controls: one a project provides, one resolved from outside, a
// requirement of another ecosystem, and a workspace where a project
// could not be planned, whose Plan might have provided it, are refused
// for nothing.
func TestAFileNoProjectProvidesIsRefusedByName(t *testing.T) {
	jar := model.Coordinate{Ecosystem: "file", Name: "app/target/app-1.0.0.jar"}
	other := model.Coordinate{Ecosystem: "file", Name: "app/target/other.jar"}
	evaluation := func(required model.Coordinate, mutate func(*graph.Requirement), unplanned bool) *Evaluation {
		provider := graph.Project{Root: "app", Plugin: "maven", Provides: []graph.Provide{{Coordinate: jar, Artifacts: []graph.Produced{{Action: "compile/package", Output: "target/app-1.0.0.jar"}}}}}
		requirement := graph.Requirement{Coordinate: required, File: "image/jib.yaml", Line: 9}
		if mutate != nil {
			mutate(&requirement)
		}
		reader := graph.Project{Root: "image", Plugin: "gib", Requires: []graph.Requirement{requirement}}
		e := &Evaluation{Projects: []graph.Project{provider, reader}}
		resolved, err := graph.Resolve(e.Projects)
		if err != nil {
			t.Fatal(err)
		}
		e.Graph = resolved
		if unplanned {
			e.Unplanned = map[model.ProjectRef]string{{Root: "lib", Plugin: "maven"}: "its evaluation failed"}
		}
		return e
	}
	var mistake *model.Mistake
	if err := provided(evaluation(other, nil, false)); !errors.As(err, &mistake) ||
		mistake.Rule != "graph/file-provided-by-nothing" || mistake.File != "image/jib.yaml" || mistake.Line != 9 {
		t.Fatalf("a file no project provides: %v", err)
	}
	for name, e := range map[string]*Evaluation{
		"provided":          evaluation(jar, nil, false),
		"outside":           evaluation(other, func(r *graph.Requirement) { r.Outside = true }, false),
		"another ecosystem": evaluation(model.Coordinate{Ecosystem: "maven", Name: "com.example:other"}, nil, false),
		"unplanned":         evaluation(other, nil, true),
	} {
		if err := provided(e); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
