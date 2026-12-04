package evaluate

import (
	"context"

	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
)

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
