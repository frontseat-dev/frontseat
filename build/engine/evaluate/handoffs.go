package evaluate

import (
	"fmt"
	"path"
	"slices"

	"github.com/frontseat-dev/frontseat/build/engine/graph"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/build/engine/wire"
)

type placedHandoff struct {
	handoff   graph.Handover
	excerpted []string
	into      string
}

// selectedHandoffs follows the project graph from only the requirements
// the action reads. Shared transitive handoffs are included once; requesting the
// same coordinate with conflicting placements is refused before arrangement.
func selectedHandoffs(resolved *graph.Graph, project graph.Project, inputs []*pluginv1.DependencyInput) ([]placedHandoff, error) {
	// Resolve a placement's union in one traversal. Reading several coordinates
	// must not traverse their shared transitive closure once per coordinate.
	type selection struct {
		into      string
		excerpted []string
		all       bool
		requires  []graph.Requirement
	}
	var groups []selection
	byPlacement := map[string][]int{}
	var required map[model.Coordinate]graph.Requirement
	for _, input := range inputs {
		into := input.GetInto()
		index := len(groups)
		for _, i := range byPlacement[into] {
			if slices.Equal(groups[i].excerpted, input.GetExcerpted()) {
				index = i
				break
			}
		}
		if index == len(groups) {
			byPlacement[into] = append(byPlacement[into], index)
			groups = append(groups, selection{into: into, excerpted: input.GetExcerpted()})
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
		into  string
		from  model.ProjectRef
		index int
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
				// When two paths disagree, give the dependency whole.
				if !slices.Equal(out[at.index].excerpted, group.excerpted) {
					out[at.index].excerpted = nil
				}
				continue
			}
			seen[coordinate] = handedAt{index: len(out), into: group.into, from: handed.From.Ref()}
			out = append(out, placedHandoff{handoff: handed, excerpted: group.excerpted, into: group.into})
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

// handedBeforePlanning holds what each evaluation is handed to what can
// be built before anything is planned (Evaluate): a project of its own
// repository that no evaluation covers, whose handoff is left by actions
// its Analyze declared that read no generated file and are handed
// nothing themselves. An evaluation that asks for a requirement that no
// such provider answers, one outside, or one of no project of the
// workspace, is refused by name.
func handedBeforePlanning(out *Evaluation) error {
	if !slices.ContainsFunc(out.Evaluations, func(evaluation plan.Action) bool {
		return len(evaluation.Handed) > 0 || len(pluginhost.Dependencies(evaluation.Declared.GetInputs())) > 0
	}) {
		return nil
	}
	byLabel, generators := declared(out)
	refused := func(evaluation plan.Action, why string) error {
		return &model.Mistake{Repository: evaluation.Repository, Message: fmt.Sprintf("%s is handed %s: an evaluation is handed only what is built before the workspace is planned", evaluation.Label, why)}
	}
	for _, evaluation := range out.Evaluations {
		if len(pluginhost.Dependencies(evaluation.Declared.GetInputs())) == 0 {
			continue
		}
		if len(evaluation.Handed) == 0 {
			return refused(evaluation, "nothing: what its project requires is provided by no project of the workspace, or is outside")
		}
		for _, handed := range evaluation.Handed {
			if handed.Repository != evaluation.Repository {
				return refused(evaluation, fmt.Sprintf("what a project of the repository %s provides", handed.Repository))
			}
			for _, artifact := range handed.Artifacts {
				if coveredBy(out.Evaluations, handed.Repository, handed.Root, artifact.From.Plugin) {
					return refused(evaluation, fmt.Sprintf("what %s provides, which an evaluation covers", path.Join(handed.Repository, handed.Root)))
				}
				if why := unbuilt(out, byLabel, generators, artifact.From, false); why != "" {
					return refused(evaluation, fmt.Sprintf("what %s", why))
				}
			}
		}
	}
	return nil
}

// declared is each action of the evaluation by its label, and which of
// them generate source, as unbuilt reads them.
func declared(out *Evaluation) (map[model.Label]plan.Action, map[model.Label]bool) {
	byLabel := make(map[model.Label]plan.Action, len(out.Actions))
	for _, action := range out.Actions {
		byLabel[action.Label] = action
	}
	generators := map[model.Label]bool{}
	for _, generated := range out.Generated {
		generators[generated.Producer] = true
	}
	return byLabel, generators
}

// unbuilt says why what an action leaves cannot be built before the
// workspace is planned, or nothing where it can: it and every action it
// needs are ones Analyze declared, generate no source, the action
// itself aside where it is a producer asked of (producing), and are
// handed nothing except the root producer’s verified source inputs.
func unbuilt(out *Evaluation, byLabel map[model.Label]plan.Action, generators map[model.Label]bool, from model.Label, producing bool) string {
	seen := map[model.Label]bool{}
	for next := []model.Label{from}; len(next) > 0; {
		label := next[len(next)-1]
		next = next[:len(next)-1]
		if seen[label] {
			continue
		}
		seen[label] = true
		producer, found := byLabel[label]
		switch {
		case !found:
			return fmt.Sprintf("%s leaves, which no action Analyze declared leaves", label)
		case generators[label] && !(producing && label == from):
			return fmt.Sprintf("%s leaves, which generates source", label)
		case len(producer.Handed) > 0 && !(producing && label == from && checkedInHandoffs(out, producer)):
			return fmt.Sprintf("%s leaves, which is handed what another project provides", label)
		case producing && len(producer.Handed) == 0 && len(pluginhost.Dependencies(producer.Declared.GetInputs())) > 0 && !checkedInHandoffs(out, producer):
			return fmt.Sprintf("%s leaves, whose dependency inputs are unresolved before planning", label)
		}
		next = append(next, producer.Needs...)
	}
	return ""
}

// checkedInHandoffs reports whether all the generator's selected requirements
// resolve during analysis to source providers whose declarations cannot change.
func checkedInHandoffs(out *Evaluation, action plan.Action) bool {
	inputs := pluginhost.Dependencies(action.Declared.GetInputs())
	if len(inputs) == 0 || out.Graph == nil {
		return false
	}
	ref := model.NewProjectRef(action.Repository, action.ProjectRoot, action.Label.Plugin)
	i := slices.IndexFunc(out.Projects, func(p graph.Project) bool { return p.Ref() == ref })
	if i < 0 {
		return false
	}
	project := out.Projects[i]
	// A closed project's requirements already include its transitive needs.
	// Follow an open provider once, even when two coordinates select it.
	seen := map[model.ProjectRef]bool{project.Ref(): true}
	var stable func(graph.Project, graph.Requirement) bool
	stable = func(of graph.Project, req graph.Requirement) bool {
		if req.Outside {
			return true
		}
		provider, found := out.Graph.ProvidedBy(of.Repository, req.Coordinate)
		if !found || provider.Repository != action.Repository ||
			coveredBy(out.Evaluations, provider.Repository, provider.Root, provider.Plugin) {
			return false
		}
		for _, provide := range provider.Provides {
			if provide.Coordinate == req.Coordinate && (len(provide.Generated) != 0 || len(provide.Artifacts) != 0) {
				return false
			}
		}
		if !of.Closed && !seen[provider.Ref()] {
			seen[provider.Ref()] = true
			for _, next := range provider.Requires {
				if !stable(provider, next) {
					return false
				}
			}
		}
		return true
	}
	for _, input := range inputs {
		for _, req := range project.Requires {
			if (input.GetAll() != nil || req.Coordinate == wire.ReadCoordinate(input.GetCoordinate())) && !stable(project, req) {
				return false
			}
		}
	}
	return true
}

// generatedBeforePlanning gives each evaluation what a producer
// generates where an input set it reads accepts it (plan.BindEvaluations),
// and holds each such producer to what can be built before anything is
// planned (Evaluate): an action Analyze declared, of a project no
// evaluation covers, that reads no generated file and may be handed checked-in
// sources. Its prerequisites must need no handoffs. A refusal names
// the evaluation and the producer.
func generatedBeforePlanning(out *Evaluation) error {
	if len(out.Evaluations) == 0 || len(out.Generated) == 0 {
		return nil
	}
	if err := bindEvaluations(out); err != nil {
		return err
	}
	return checkBoundGenerators(out)
}

func checkBoundGenerators(out *Evaluation) error {
	byLabel, generators := declared(out)
	for _, evaluation := range out.Evaluations {
		for _, bound := range evaluation.Artifacts {
			claim := bound.Source
			refused := func(why string) error {
				return &model.Mistake{Repository: evaluation.Repository, Message: fmt.Sprintf("%s is given what %s generates at %s: %s; an evaluation is given only what is built before the workspace is planned", evaluation.Label, claim.Producer, claim.Directory, why)}
			}
			if coveredBy(out.Evaluations, claim.Repository, claim.ProjectRoot, claim.Producer.Plugin) {
				return refused(fmt.Sprintf("an evaluation covers %s, whose Plan is still to be made", path.Join(claim.Repository, claim.ProjectRoot)))
			}
			if why := unbuilt(out, byLabel, generators, claim.Producer, true); why != "" {
				return refused(why)
			}
		}
	}
	return nil
}

// coveredBy says whether an evaluation of the plugin covers the project at
// root of the repository: its own, or one it says it covers.
func coveredBy(evaluations []plan.Action, repository, root, plugin string) bool {
	for _, evaluation := range evaluations {
		if evaluation.Repository != repository || evaluation.Label.Plugin != plugin {
			continue
		}
		if model.NewProjectRef(repository, evaluation.ProjectRoot, plugin).Root == model.NewProjectRef(repository, root, plugin).Root {
			return true
		}
		for _, cover := range evaluation.Declared.GetEvaluate().GetCovers() {
			if cover.GetRoot() == root {
				return true
			}
		}
	}
	return false
}
