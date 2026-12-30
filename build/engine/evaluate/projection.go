package evaluate

import (
	"slices"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	"github.com/frontseat-dev/frontseat/common/record"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	"github.com/frontseat-dev/frontseat/sdk/go/entity"
)

// projectionKind names what a request takes of the evaluation that is
// kept: its projects as the graph API lists them, the plan of what was
// asked for, or the evaluation's facts.
type projectionKind uint8

const (
	projectProjects projectionKind = iota + 1
	projectPlan
	projectCommitted
	projectFacts
	// projectPlanned is the facts of the whole workspace as a build of it
	// plans them: each project with an evaluation planned from what it
	// left, an evaluation that fails failing it.
	projectPlanned
	// projectGenerating is the plan of what was asked for, made for a
	// build that keeps what generates source: what it points at is not
	// refused for reaching a project that could not be planned, since
	// what it builds is only the producers it holds and what they need,
	// which its caller holds to it (BuildPlan.Unplanned).
	projectGenerating
)

// Work belongs to one operation, never to a retained evaluation. Counters are
// successful query answers actually obtained during validation/reconstruction.
// A full retained-value hit has no query replays. Equal changed answers can
// perform query work while retaining the derived evaluation.
type Work struct {
	Asked, Again           int
	Retained, PlanRetained bool
}

// BuildPlan is the owned execution selection and observations of this request.
type BuildPlan struct {
	// Checkout is populated only when committed source evidence was requested.
	Checkout []*buildv1.Entity
	// Selection identifies the immutable plan from which these actions
	// were copied. It changes whenever the selection is rebuilt.
	Selection     *plan.Selection
	Needed, Asked []plan.Action
	// Publishes are the actions of the workspace that publish, whatever
	// the build was pointed at: no build runs them, and a release does.
	Publishes []plan.Action
	Entities  []record.Located
	// Found are the generator configurations the plugins' patterns select
	// in the whole workspace, each with what generates from it or the line
	// that would enable it.
	Found []plan.Found
	// Unplanned refuses actions that reach a project that could not be
	// planned, of the evaluation the plan was made of: what a build that
	// generates holds the producers it keeps, and what they need, to.
	Unplanned func([]plan.Action) error
	// PointedAt refuses targets that point at a project that could not be
	// planned, saying why (Evaluation.PointsAtUnplanned).
	PointedAt func([]string) error
	// Verify is what a build runs of a selection it has filtered: the
	// selection, and each action that generates in place that a project
	// of it reads, with what that needs (plan.Verifying).
	Verify func([]plan.Action) ([]plan.Action, error)
	Work   Work
}

// projectionResult is one request's own result: the work the request did,
// and the projection it asked for.
type projectionResult struct {
	checkout  []*buildv1.Entity
	selection *plan.Selection
	work      Work
	facts     Evaluation
	projects  *buildv1.ListProjectsResponse
	plan      selectedPlan
	// publishes are the request's own copies of the actions that
	// publish, of the whole evaluation.
	publishes []plan.Action
	// found are the request's own copies of the generator
	// configurations found, of the whole evaluation.
	found []plan.Found
	// unplanned holds actions to the projects of the evaluation that
	// could not be planned.
	unplanned func([]plan.Action) error
	pointedAt func([]string) error
	verify    func([]plan.Action) ([]plan.Action, error)
}

// selectedPlan contains the full execution payloads, asked roots and ownership
// records needed by the run. It is not merely the public planned-event summary.
type selectedPlan struct {
	Needed, Asked []plan.Action
	Entities      []record.Located
}

// plan.Of has already checked the entire graph and formed the dependency
// closure. Clone only those complete action payloads and the ownership records.
func ownSelection(needed, asked []plan.Action, entities []record.Located) selectedPlan {
	out := selectedPlan{Needed: plan.CloneActions(needed), Asked: slices.Clone(asked), Entities: slices.Clone(entities)}

	positions := make(map[model.Label]int, len(out.Needed))
	for i, a := range out.Needed {
		positions[a.Label] = i
	}
	for i, a := range out.Asked {
		out.Asked[i] = out.Needed[positions[a.Label]]
	}
	return out
}

func (e *Evaluation) checkoutEntities() []*buildv1.Entity {
	var out []*buildv1.Entity
	for _, known := range e.Catalog.Entities() {
		out = append(out, &buildv1.Entity{Ref: entity.Proto(known.Ref), Repository: known.Repository, Roots: slices.Clone(known.Roots), Manifest: known.Manifest, DependsOn: entity.Protos(e.DependsOn[known.Ref])})
	}
	return out
}
