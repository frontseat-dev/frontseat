package evaluate

import (
	"context"
	"errors"
	"slices"

	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
)

// Grid runs evaluations on a grid, of a source, with what each needs of
// the actions given (plan.With), and says what each left, by label, as an
// Evaluator does.
type Grid func(ctx context.Context, src Source, actions, evaluations []plan.Action) map[model.Label]Evaluated

// errNoGrid is a workspace whose projects have evaluations, asked of an
// engine that runs nothing on a grid.
var errNoGrid = errors.New("the workspace's projects ask their own tools what they are made of, and nothing here runs those evaluations on a grid")

// keptPlanning is what was planned of a kept evaluation for what a build
// reached: the plan, and what holds it: each evaluation that ran, as it
// was given, with the digests of what it left, and what each Plan read.
// It is used again for the same request while the evaluation is kept and
// each evaluation, run again, leaves the same; what failed is never kept.
type keptPlanning struct {
	targets, only []string
	listing       bool
	result        retainedResult
	asked         []plan.Action
	ran           []plan.Action
	needed        []plan.Action
	left          map[model.Label][]string
	reads         map[model.ProjectRef][]pluginhost.Read
}

// planEvaluations plans a kept evaluation whose projects have
// evaluations for a request: for a build, the projects its targets reach
// (planned), and for a query of the whole graph, every one (listedAll).
// It gives what was kept for the same request where that still holds.
func (p *retainedEngine) planEvaluations(ctx context.Context, src Source, result retainedResult, targets, only []string, build bool) (retainedResult, []plan.Action, bool, error) {
	// A build asked to keep an evaluation is refused before anything
	// runs, as analysis declared its evaluations; and again once it is
	// planned, of what Plans declared.
	if build {
		if err := plan.Unbuilt(result.evaluation.Actions, result.evaluation.Evaluations, only); err != nil {
			return retainedResult{}, nil, false, err
		}
	}
	if p.grid == nil {
		if build {
			return retainedResult{}, nil, false, errNoGrid
		}
		// A query asked where nothing runs evaluations lists what Analyze
		// found: each project with an evaluation as a guess.
		return result, nil, false, nil
	}
	var universe []plan.Action
	evaluate := func(ctx context.Context, evaluations []plan.Action) map[model.Label]Evaluated {
		return p.grid(ctx, src, universe, evaluations)
	}
	if kept := p.reached; kept != nil && kept.listing == !build && slices.Equal(kept.targets, targets) && slices.Equal(kept.only, only) {
		if held, err := kept.holds(ctx, src, p.grid); err != nil {
			return retainedResult{}, nil, false, err
		} else if held {
			return kept.result, kept.asked, true, nil
		}
	}
	p.reached = nil
	e := result.evaluation.Clone()
	e.Root, e.Temporary = p.root, p.temporary
	traced := &keptPlanning{targets: slices.Clone(targets), only: slices.Clone(only), listing: !build, left: map[model.Label][]string{}}
	tracing := func(ctx context.Context, evaluations []plan.Action) map[model.Label]Evaluated {
		left := evaluate(ctx, evaluations)
		for _, need := range plan.With(universe, evaluations) {
			if !slices.ContainsFunc(evaluations, func(a plan.Action) bool { return a.Label == need.Label }) && !slices.ContainsFunc(traced.needed, func(a plan.Action) bool { return a.Label == need.Label }) {
				traced.needed = append(traced.needed, need)
			}
		}
		for _, evaluation := range evaluations {
			traced.ran = append(traced.ran, evaluation)
			traced.left[evaluation.Label] = digestsOf(left[evaluation.Label])
		}
		return left
	}
	var err error
	var reads map[model.ProjectRef][]pluginhost.Read
	if build {
		reads, err = plannedReads(ctx, src, p.plugins, p.answers, &e, targets, tracing, &universe)
	} else {
		reads, err = listedReads(ctx, src, p.plugins, p.answers, &e, tracing, &universe)
	}
	if err != nil {
		return retainedResult{}, nil, false, err
	}
	traced.reads = reads
	kept := retainedResult{evaluation: e}
	for _, a := range e.Actions {
		if a.IsPublish() {
			kept.publishes = append(kept.publishes, a)
		}
	}
	if build {
		if err := plan.Unbuilt(e.Actions, e.Evaluations, only); err != nil {
			return retainedResult{}, nil, false, err
		}
		actions, asked, err := plan.Of(e.Actions, e.Entities, targets, only)
		if err != nil {
			return retainedResult{}, nil, false, err
		}
		p.plans++
		kept.actions, traced.asked = actions, asked
	}
	traced.result = kept
	p.reached = traced
	return kept, traced.asked, false, nil
}

// holds says whether what was planned still holds: each evaluation that
// ran, run again as it was given, leaves the same, none fails, and each
// Plan read what it read.
func (k *keptPlanning) holds(ctx context.Context, src Source, grid Grid) (bool, error) {
	left := grid(ctx, src, k.needed, k.ran)
	for _, evaluation := range k.ran {
		if !slices.Equal(digestsOf(left[evaluation.Label]), k.left[evaluation.Label]) {
			return false, ctx.Err()
		}
	}
	for ref, reads := range k.reads {
		same, err := pluginhost.Same(ctx, repositoryView{source: src, repository: ref.Repository}, reads)
		if err != nil || !same {
			return false, err
		}
	}
	return true, nil
}

// digestsOf is what an evaluation left, by digest: its own file's and
// each project's it covers, in order; none where it failed.
func digestsOf(left Evaluated) []string {
	if left.Failed != nil || left.SHA256 == "" {
		return nil
	}
	out := []string{left.SHA256}
	shards := make([]string, 0, len(left.Shards))
	for root := range left.Shards {
		shards = append(shards, root)
	}
	slices.Sort(shards)
	for _, root := range shards {
		out = append(out, root+"\x00"+left.Shards[root].SHA256)
	}
	return out
}
