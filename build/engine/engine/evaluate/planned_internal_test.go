package evaluate

import (
	"context"

	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
)

// planned is plannedReads for a build, a run or a release.
func planned(ctx context.Context, src Source, plugins []*pluginhost.Plugin, answers asking, out *Evaluation, evaluate Evaluator) error {
	_, err := plannedReads(ctx, src, plugins, answers, out, evaluate, nil, false)
	return err
}

// listedAll is plannedReads for a query of the whole graph.
func listedAll(ctx context.Context, src Source, plugins []*pluginhost.Plugin, answers asking, out *Evaluation, evaluate Evaluator) error {
	_, err := plannedReads(ctx, src, plugins, answers, out, evaluate, nil, true)
	return err
}
