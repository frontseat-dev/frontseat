package evaluate

import (
	"fmt"
	"path"

	"github.com/frontseat-dev/frontseat/build/engine/engine/graph"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/build/engine/wire"
)

type placedHandoff struct {
	handoff graph.Handover
	into    string
}

// selectedHandoffs follows the project graph from only the requirements
// the action reads. Shared transitive handoffs are included once; requesting the
// same coordinate with conflicting placements is refused before arrangement.
func selectedHandoffs(resolved *graph.Graph, project graph.Project, inputs []*pluginv1.DependencyInput) ([]placedHandoff, error) {
	// Resolve a placement's union in one traversal. Reading several coordinates
	// must not traverse their shared transitive closure once per coordinate.
	type selection struct {
		into     string
		all      bool
		requires []graph.Requirement
	}
	var groups []selection
	byPlacement := map[string]int{}
	var required map[model.Coordinate]graph.Requirement
	for _, input := range inputs {
		index, exists := byPlacement[input.GetInto()]
		if !exists {
			index = len(groups)
			byPlacement[input.GetInto()] = index
			groups = append(groups, selection{into: input.GetInto()})
		}
		switch choice := input.GetSelection().(type) {
		case *pluginv1.DependencyInput_All:
			if choice.All == nil {
				return nil, fmt.Errorf("a dependency input selects all with nothing")
			}
			groups[index].all = true
		case *pluginv1.DependencyInput_Coordinate:
			if required == nil {
				required = make(map[model.Coordinate]graph.Requirement, len(project.Requires))
				for _, requirement := range project.Requires {
					required[requirement.Coordinate] = requirement
				}
			}
			coordinate := wire.ReadCoordinate(choice.Coordinate)
			requirement, exists := required[coordinate]
			if !exists {
				return nil, fmt.Errorf("dependency %s is not a declared requirement of %s", coordinate, project.Ref())
			}
			groups[index].requires = append(groups[index].requires, requirement)
		default:
			return nil, fmt.Errorf("a dependency input names no selection")
		}
	}
	var out []placedHandoff
	// A coordinate is handed once, by one provider: what requires it of
	// two repositories through one project could tell neither apart.
	type handedAt struct {
		into string
		from model.ProjectRef
	}
	seen := map[model.Coordinate]handedAt{}
	for _, group := range groups {
		selected := project
		if !group.all {
			selected.Requires = group.requires
		}
		for _, handed := range resolved.Handed(selected) {
			coordinate := handed.Provide.Coordinate
			if provides(project, coordinate) {
				return nil, &model.Mistake{Repository: handed.By.Repository, File: handed.Requirement.File, Line: int(handed.Requirement.Line),
					Message: fmt.Sprintf("%s provides %s itself and would be handed it by %s too, which %s requires in its own repository", project.Ref(), coordinate, handed.From.Ref(), handed.By)}
			}
			if at, duplicate := seen[coordinate]; duplicate {
				if from := handed.From.Ref(); at.from != from {
					return nil, &model.Mistake{Repository: handed.By.Repository, File: handed.Requirement.File, Line: int(handed.Requirement.Line),
						Message: fmt.Sprintf("%s would be handed %s by both %s and %s, each provided in its own repository to what requires it there", project.Ref(), coordinate, at.from, from)}
				}
				if at.into != group.into {
					first, err := handoffPlacement(project, handed, at.into)
					if err != nil {
						return nil, err
					}
					second, err := handoffPlacement(project, handed, group.into)
					if err != nil {
						return nil, err
					}
					if first != second {
						return nil, fmt.Errorf("dependency %s is placed at both %q and %q", coordinate, at.into, group.into)
					}
				}
				continue
			}
			seen[coordinate] = handedAt{into: group.into, from: handed.From.Ref()}
			out = append(out, placedHandoff{handoff: handed, into: group.into})
		}
	}
	return out, nil
}

// provides is whether a project provides a coordinate itself.
func provides(project graph.Project, coordinate model.Coordinate) bool {
	for _, provide := range project.Provides {
		if provide.Coordinate == coordinate {
			return true
		}
	}
	return false
}

// handoffPlacement is shared by staging selection and duplicate comparison:
// different templates can name the same directory. Artifact-only handoffs may
// be co-located; source handoffs at one root are refused.
func handoffPlacement(project graph.Project, handed graph.Handover, into string) (string, error) {
	if into == "{root}" && len(handed.Provide.Sources) == 0 && handed.From.Repository == project.Repository && path.Clean(handed.From.Root) == path.Clean(project.Root) {
		into = "."
	}
	placed, err := pluginhost.Placed(into, handed.Provide.Coordinate.Name, handed.From.Repository, project.Repository, project.Root, handed.From.Root)
	if err != nil {
		return "", err
	}
	return path.Clean(placed), nil
}
