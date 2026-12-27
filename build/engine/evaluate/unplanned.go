package evaluate

import (
	"fmt"
	"slices"
	"strings"

	"github.com/frontseat-dev/frontseat/build/engine/graph"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	"github.com/frontseat-dev/frontseat/sdk/go/entity"
)

// reachingUnplanned says, of an evaluation some of whose projects could
// not be planned (Unplanned), what reaches each of them: by project,
// every one that is one, or requires, however indirectly, what one
// provides, as Analyze said it does, since only its Plan could say what
// it provides now; and by action, every one that reads what the Plan of
// one would have declared, by a reference or as a service's program of
// its tests. Each is said with why. analyzed is the evaluation as
// analysis left it.
func reachingUnplanned(analyzed, e *Evaluation) (map[model.ProjectRef]string, map[model.Label]string) {
	if len(e.Unplanned) == 0 {
		return nil, nil
	}
	// What a project that could not be planned provides is what Analyze
	// said it does.
	var said *graph.Graph
	if analyzed != nil {
		said, _ = graph.Resolve(analyzed.Projects)
	}
	byRef := make(map[model.ProjectRef]int, len(e.Projects))
	for index, project := range e.Projects {
		byRef[project.Ref()] = index
	}
	type dependent struct {
		index      int
		coordinate model.Coordinate
	}
	dependents := make([][]dependent, len(e.Projects))
	reaching := map[model.ProjectRef]string{}
	var failed []int
	for index, project := range e.Projects {
		if project.Failure != "" {
			reaching[project.Ref()] = project.Failure
			failed = append(failed, index)
			continue
		}
		for _, requirement := range project.Requires {
			if requirement.Outside {
				continue
			}
			provider, held := e.Graph.ProvidedBy(project.Repository, requirement.Coordinate)
			if !held && said != nil {
				provider, held = said.ProvidedBy(project.Repository, requirement.Coordinate)
			}
			if current, known := byRef[provider.Ref()]; held && known {
				dependents[current] = append(dependents[current], dependent{index, requirement.Coordinate})
			}
		}
	}
	// Walk from failures to their dependents. Each project enters the queue
	// once, even when several projects require each other.
	for next := 0; next < len(failed); next++ {
		current := failed[next]
		provider := e.Projects[current]
		why := reaching[provider.Ref()]
		for _, edge := range dependents[current] {
			project := e.Projects[edge.index]
			ref := project.Ref()
			if reaching[ref] == "" {
				reaching[ref] = fmt.Sprintf("%s requires %s, of %s: %s", project.Path(), edge.coordinate, provider.Path(), why)
				failed = append(failed, edge.index)
			}
		}
	}
	reaches := map[model.Label]string{}
	waits := waitsForPlan(slices.Concat(e.Actions, e.Evaluations), func(ref plan.Reference) []string { return unplannedAt(e.Projects, ref) })
	for _, action := range e.Actions {
		for _, ref := range action.References {
			if why := failureAt(e.Projects, ref); why != "" && waits(ref) {
				reaches[action.Label] = why
				break
			}
		}
	}
	for label, why := range e.servicesUnplanned {
		if _, said := reaches[label]; !said {
			reaches[label] = why
		}
	}
	return reaching, reaches
}

// failureAt is why a project at the path a reference names could not be
// planned: the one of the plugin it names an action of where one of
// that plugin there failed, the first there otherwise; empty where none
// there failed.
func failureAt(projects []graph.Project, ref plan.Reference) string {
	failed := failedAt(projects, ref.Path)
	if len(failed) == 0 {
		return ""
	}
	if plugin, _, named := strings.Cut(strings.TrimSuffix(ref.Rest, "/"), "."); named {
		for _, project := range failed {
			if project.Plugin == plugin {
				return project.Failure
			}
		}
	}
	return failed[0].Failure
}

// ReachesUnplanned refuses targets that point at a project that could
// not be planned (Unplanned), or at one that reaches it, by the first it
// finds: none at all point at every project, a path at those at or
// under it, an entity at those of its directories, and an action at its
// project, though a Plan never made would have declared it. What a project that could not be
// planned would be built of only its Plan could say.
func (e Evaluation) ReachesUnplanned(targets []string) error {
	if len(targets) == 0 && len(e.missingParents) != 0 {
		return missingParent(e.missingParents[0])
	}
	if len(e.Unplanned) == 0 && len(e.missingParents) == 0 && len(e.refusedGenerators) == 0 {
		return nil
	}
	for _, target := range targets {
		if len(e.missingParents) != 0 && e.Catalog != nil {
			if err := e.checkMemberTarget(target); err != nil {
				return err
			}
		}
		if label, err := model.ParseLabel(target); err == nil {
			for _, project := range e.Projects {
				if why := e.reaching[project.Ref()]; why != "" && project.Path() == label.Path && project.Plugin == label.Plugin {
					return unplannedMistake(target, why)
				}
			}
		}
	}
	reached := plan.Reached(slices.Concat(e.Actions, e.Evaluations), e.Entities, targets)
	if len(e.missingParents) != 0 {
		owners := graph.Owning(e.Entities)
		for _, action := range reached {
			if !action.IsShared() {
				if err := e.checkOwner(owners, action.Label.Path); err != nil {
					return err
				}
			}
		}
	}
	return e.needsPlanned(reached)
}

// PointsAtUnplanned refuses targets, by the first it finds, where one
// points at a project that could not be planned itself: what a build
// that generates is pointed at is said why, though what it builds, the
// producers it keeps and what they need, is held to NeedsUnplanned
// alone. None points at nothing.
func (e Evaluation) PointsAtUnplanned(targets []string) error {
	// The workspace's own directory is all of it, as no target is.
	targets = slices.DeleteFunc(slices.Clone(targets), func(target string) bool {
		at, ok := entity.TargetDirectory(target)
		return ok && at == ""
	})
	if len(targets) == 0 || len(e.Unplanned) == 0 {
		return nil
	}
	for _, action := range plan.Reached(slices.Concat(e.Actions, e.Evaluations), e.Entities, targets) {
		if action.IsShared() {
			continue
		}
		if why := e.Unplanned[model.NewProjectRef(action.Repository, action.ProjectRoot, action.Label.Plugin)]; why != "" {
			return unplannedMistake(action.Label.String(), why)
		}
	}
	for _, target := range targets {
		at, ok := entity.TargetDirectory(target)
		if !ok {
			continue
		}
		for _, project := range e.Projects {
			where := project.Path()
			if why := e.Unplanned[project.Ref()]; why != "" && (where == at || strings.HasPrefix(where, at+"/") || strings.HasPrefix(at, where+"/")) {
				return unplannedMistake(target, why)
			}
		}
	}
	return nil
}

// NeedsUnplanned refuses actions, by the first it finds, where one
// reaches a project that could not be planned (Unplanned): it is of
// one, of a project that requires what one provides, however
// indirectly, or reads what the Plan of one would have declared. What
// reaches none is built, run or released as it would be.
func (e Evaluation) NeedsUnplanned(actions []plan.Action) error {
	if len(e.missingParents) != 0 {
		owners := graph.Owning(e.Entities)
		for _, action := range actions {
			if !action.IsShared() {
				if err := e.checkActionMembership(owners, action); err != nil {
					return err
				}
			}
		}
	}
	return e.needsPlanned(actions)
}

func (e Evaluation) needsPlanned(actions []plan.Action) error {
	if err := e.RefusesRepositories(actions); err != nil {
		return err
	}
	if len(e.Unplanned) == 0 {
		return nil
	}
	for _, action := range actions {
		if action.IsShared() {
			continue
		}
		if why := e.reaches[action.Label]; why != "" {
			return unplannedMistake(action.Label.String(), why)
		}
		if why := e.reaching[model.NewProjectRef(action.Repository, action.ProjectRoot, action.Label.Plugin)]; why != "" {
			return unplannedMistake(action.Label.String(), why)
		}
	}
	return nil
}

// unplannedMistake is what reaches a project that could not be planned,
// refused with why.
func unplannedMistake(what, why string) error {
	return &model.Mistake{Message: fmt.Sprintf("%s reaches a project that could not be planned: %s", what, why)}
}
