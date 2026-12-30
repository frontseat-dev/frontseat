package evaluate

import (
	"slices"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
)

// Keep global discovery. Only the grid evaluations and Plan calls are
// selective. Covering evaluations and services may introduce projects
// outside the ordinary project graph, so plan those workspaces together.
func requestedProjects(e *Evaluation, targets []string) map[model.ProjectRef]bool {
	if len(targets) == 0 || e.Graph == nil || len(e.planning.assembly.started) > 0 || len(applications(e.planning.assembly.tests)) > 0 {
		return nil
	}
	for _, a := range e.Evaluations {
		if len(a.Declared.GetEvaluate().GetCovers()) > 0 {
			return nil
		}
	}
	wanted := map[model.ProjectRef]bool{}
	// A labelled action may first be declared by Plan. Match its project
	// before consulting the existing path and entity selector.
	candidates := slices.Concat(e.Actions, e.Evaluations)
	for _, target := range targets {
		if label, err := model.ParseLabel(target); err == nil {
			found := false
			for _, project := range e.Projects {
				if project.Path() == label.Path && project.Plugin == label.Plugin {
					wanted[project.Ref()] = true
					found = true
				}
			}
			if !found {
				return nil
			}
			continue
		}
		reached := plan.Reached(candidates, e.Entities, []string{target})
		if len(reached) == 0 {
			return nil
		}
		for _, a := range reached {
			wanted[model.NewProjectRef(a.Repository, a.ProjectRoot, a.Label.Plugin)] = true
		}
	}
	for _, project := range e.Projects {
		if wanted[project.Ref()] {
			for _, provider := range e.Graph.Handed(project) {
				wanted[provider.From.Ref()] = true
			}
		}
	}
	// A plan covering every evaluation can serve narrower requests too.
	for _, a := range e.Evaluations {
		if !wanted[model.NewProjectRef(a.Repository, a.ProjectRoot, a.Label.Plugin)] {
			return wanted
		}
	}
	return nil
}

// A Plan may replace the interface from Analyze. A missing provider may
// first be named by another project's Plan. Expand in the current planner
// so completed evaluations are reused and the same checks still apply.
func (p *planner) needsProviders(e *Evaluation) bool {
	for _, project := range e.Projects {
		for _, r := range project.Requires {
			if r.Outside || (!p.demand[project.Ref()] && r.Coordinate.Ecosystem != "file") {
				continue
			}
			provider, ok := e.Graph.ProvidedBy(project.Repository, r.Coordinate)
			if !ok || !p.demand[provider.Ref()] {
				return true
			}
		}
	}
	return false
}

func needsWorkspace(e *Evaluation) bool {
	for _, actions := range [][]plan.Action{e.Actions, e.Evaluations} {
		for _, a := range actions {
			for _, ref := range a.References {
				if ref.Plugin != a.Label.Plugin || ref.Plugin == "" || ref.Path != a.Label.Path {
					return true
				}
			}
			if a.InPlace() || len(a.Declared.GetEvaluate().GetCovers()) > 0 {
				return true
			}
		}
	}
	return false
}

// Catalog inputs are attached after plugin planning. A test can name a
// product of a deferred project. Keep that edge pending until selection
// tells us whether the test or any of its consumers needs the product.
type deferredTests struct {
	evaluations []plan.Action
	targets     []string
	pending     map[model.Label]bool
}

func (d *deferredTests) reached(e *Evaluation, demand map[model.ProjectRef]bool) bool {
	// A catalog input can resolve to an action from Analyze even when
	// its project or a provider it needs still awaits planning.
	if len(d.evaluations) > 0 {
		outside := make(map[model.Label]bool)
		for _, a := range e.Actions {
			if !demand[model.NewProjectRef(a.Repository, a.ProjectRoot, a.Label.Plugin)] {
				outside[a.Label] = true
			}
		}
		for _, action := range e.Actions {
			if !plainTest(action) {
				continue
			}
			for _, need := range action.Needs {
				if outside[need] {
					d.pending[action.Label] = true
					break
				}
			}
		}
	}
	if len(d.pending) == 0 {
		return false
	}
	for _, a := range plan.Reached(e.Actions, e.Entities, d.targets) {
		if d.pending[a.Label] {
			return true
		}
	}
	// Other operations can add prerequisites to the selection (for example
	// generators). Only defer leaf tests that no other action needs.
	for _, a := range e.Actions {
		for _, need := range a.Needs {
			if d.pending[need] {
				return true
			}
		}
	}
	return false
}
