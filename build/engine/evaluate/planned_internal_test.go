package evaluate

import (
	"context"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/common/record"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

// plannedWhole is the cold reference for retained evaluation tests.
func plannedWhole(ctx context.Context, src Source, plugins []*pluginhost.Plugin, answers asking, profile typev1.Profile, entities []record.Located, root, platform string, grid Grid) (Evaluation, error) {
	out, err := evaluateWithMetadata(ctx, src, plugins, answers, profile, entities, root, platform, &metadataPhase{src: src, grid: grid})
	if err != nil {
		return out, err
	}
	if len(out.Evaluations) == 0 {
		// Nothing is planned anew, so what Analyze said is held to what
		// the workspace provides here, as finish holds a Plan's.
		return out, provided(&out)
	}
	if grid == nil {
		return out, errNoGrid
	}
	var universe []plan.Action
	evaluator := func(ctx context.Context, evaluations []plan.Action) map[model.Label]Evaluated {
		_, left, _ := grid.run(ctx, src, universe, evaluations, nil)
		return left
	}
	_, err = plannedReads(ctx, src, plugins, answers, &out, evaluator, &universe)
	return out, err
}

func plannedReads(ctx context.Context, src Source, plugins []*pluginhost.Plugin, answers asking, out *Evaluation, evaluate Evaluator, universe *[]plan.Action) (map[model.ProjectRef]*askedPlan, error) {
	if len(out.Evaluations) == 0 {
		return nil, nil
	}
	p := newPlanner(src, plugins, answers, out, evaluate)
	p.universe = universe
	return p.planned(ctx)
}

// planned is plannedReads for a build, a run or a release of the whole
// workspace: refused where a project could not be planned, which the
// whole workspace reaches.
func planned(ctx context.Context, src Source, plugins []*pluginhost.Plugin, answers asking, out *Evaluation, evaluate Evaluator) error {
	if _, err := plannedReads(ctx, src, plugins, answers, out, evaluate, nil); err != nil {
		return err
	}
	return out.ReachesUnplanned(nil)
}

// listedAll is plannedReads for a query of the whole graph, which lists
// a project that could not be planned.
func listedAll(ctx context.Context, src Source, plugins []*pluginhost.Plugin, answers asking, out *Evaluation, evaluate Evaluator) error {
	_, err := plannedReads(ctx, src, plugins, answers, out, evaluate, nil)
	return err
}

// builtOf is what a build pointed at targets selects of what was planned,
// refused, as a build refuses it, where it reaches a project that could
// not be planned.
func builtOf(out Evaluation, targets ...string) error {
	if err := out.ReachesUnplanned(targets); err != nil {
		return err
	}
	needed, _, err := plan.Of(out.Actions, out.Entities, targets, nil)
	if err != nil {
		return err
	}
	return out.NeedsUnplanned(needed)
}
