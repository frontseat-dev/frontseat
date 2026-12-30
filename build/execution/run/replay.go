package run

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/frontseat-dev/frontseat/build/engine/plan"
	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/cache"
	"github.com/frontseat-dev/frontseat/build/execution/schedule"
	"github.com/frontseat-dev/frontseat/build/execution/stage"
	"github.com/frontseat-dev/frontseat/build/execution/tools"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

// batch holds the successful portion of a selection for which all
// prerequisites and all output were resident in one cache.
type batch struct {
	schedule.GroupedClosure[*tools.EnvironmentID]
	group cache.Group
}

func (p *stagedPlan) collect(actions []plan.Action) {
	b := &p.batch
	b.Retain(p.graph.Topology, p.environment, func(i, first int) bool {
		k := p.keys[i]
		if k == nil || !k.replayable || k.environment == nil {
			return false
		}
		if first != i && !sameEnvironment(&actions[first], &actions[i]) {
			return false
		}
		return b.group.Add(k.definition)
	})
}

// An environment identity may have been shared by platform aliases
// or equivalent tool sets. Validate together only identical requests.
func sameEnvironment(a, b *plan.Action) bool {
	return a.Repository == b.Repository && a.Declared.GetPlatform() == b.Declared.GetPlatform() &&
		slices.Equal(a.Declared.GetTools(), b.Declared.GetTools()) &&
		maps.Equal(a.Declared.GetCommand().GetEnvironment(), b.Declared.GetCommand().GetEnvironment())
}

func (p *stagedPlan) environment(i int) *tools.EnvironmentID {
	if k := p.keys[i]; k != nil {
		return k.environment
	}
	return nil
}

func (ing running) verified(ctx context.Context, actions []plan.Action) ([]int, cache.Hits, []int) {
	a := ing.runner.keys
	old := a.previous
	if old == nil || old.graph != a.next.graph || len(old.batch.Order()) == 0 || ing.runner.Packaged != nil {
		return nil, nil, nil
	}
	missing, usable := old.batch.group.Changes(ctx, ing.runner.Answers)
	if !usable {
		return nil, nil, nil
	}
	order, hits, envs, err := old.revalidate(ctx, ing.runner.Answers, a.changed, missing, func(i int) (bool, error) {
		current, err := stage.EnvironmentID(ctx, ing.source, actions[i], ing.tools)
		if err != nil {
			// Let the ordinary runner handle errors and grid restarts.
			a.failed = map[int]error{i: err}
			return false, err
		}
		return current == old.environment(i), nil
	})
	if err != nil || len(order) == 0 {
		return nil, nil, nil
	}

	if len(order) == len(old.batch.Order()) {
		// Every retained member and its position is unchanged.
		a.next.batch = old.batch
	}
	return order, hits, envs
}

func (p *stagedPlan) revalidate(ctx context.Context, answers *cache.Remembering, changed map[int]bool, missing []int, check func(int) (bool, error)) ([]int, cache.Hits, []int, error) {
	return schedule.Revalidate(p.batch.GroupedClosure, changed, missing, p.environment, check, func(n int, position func(int) int) (cache.Hits, []int) {
		hits, missing := p.batch.group.PinSelected(ctx, answers, n, position)
		if ctx.Err() != nil {
			return nil, nil
		}
		return hits, missing
	})
}

func (ing running) schedule(ctx context.Context, actions []plan.Action, graph *schedule.Graph) {
	a := ing.runner.keys
	if a == nil {
		graph.All(ctx, actions, atOnce, ing)
		return
	}
	order, hits, envs := ing.verified(ctx, actions)
	var r schedule.Runner = ing
	if a.previous != nil && a.previous.graph == a.next.graph && ing.runner.Packaged == nil && len(ing.conflicts) == 0 {
		e := &edgeRunner{running: ing, actions: actions}
		if len(order) < len(a.previous.batch.Order()) && len(envs) > 0 {
			e.verifiedEnv = make(map[*tools.EnvironmentID]int, len(envs))
			for _, i := range envs {
				e.verifiedEnv[a.previous.keys[i].environment] = i
			}
		}
		r = e
	}
	var previous *schedule.History
	if a.previous != nil {
		previous = a.previous.history
	}
	a.next.history = graph.RunRetained(ctx, actions, atOnce, r, order, func(task context.Context, i, offset int) map[string]execution.Held {
		action := actions[i]
		key := a.previous.keys[i]
		a.next.keys[i] = key
		ing.events.Started(key.label)
		return ing.events.replay(task, "frontseat.action.replayed", action, time.Now(), hits.Answer(offset), key)
	}, previous, func(i int, left map[string]execution.Held) {
		// Replayed evidence is shared and immutable. Only a newly staged
		// key needs the canonical output map.
		if k := a.next.keys[i]; k != nil && k.replayable && k != a.previous.keys[i] {
			k.left = left
		}
	})
}

type edgeRunner struct {
	running
	actions     []plan.Action
	verifiedEnv map[*tools.EnvironmentID]int
}

func (ing *edgeRunner) Candidate(i int) bool {
	a := ing.runner.keys
	key := a.previous.keys[i]
	return key != nil && key.replayable && !a.changed[i] && a.failed[i] == nil && len(ing.actions[i].Artifacts) == 0
}

// A verified batch member or a completed prerequisite with the same
// tool request proves the environment.
// Never provision tools or list generated directories on this worker.
func (ing *edgeRunner) ReplayEdge(ctx context.Context, i int, needs []int, handed []schedule.Handed, unchanged bool) (map[string]execution.Held, bool) {
	a := ing.runner.keys
	action := &ing.actions[i]
	old := a.previous.keys[i]
	if old.environment == nil || !canReuse(*action) || ctx.Err() != nil {
		return nil, false
	}
	example, verified := ing.verifiedEnv[old.environment]
	matched := verified && sameEnvironment(action, &ing.actions[example])
	if !matched {
		for _, from := range needs {
			if producer := a.next.keys[from]; producer != nil && old.environment == producer.environment && sameEnvironment(action, &ing.actions[from]) {
				matched = true
				break
			}
		}
	}
	if !matched {
		return nil, false
	}
	var selected selectedOutputs
	if !unchanged {
		var err error
		selected, err = ing.runner.selectOutputs(ctx, ing.source.Tree, *action, handed)
		if err != nil {
			return nil, false
		}
		if selected.matching == nil {
			a.selected.Store(action.Label, selected)
			return nil, false
		}
	}
	if key, done := ing.runner.acceptOutputs(ctx, i, old); key != nil {
		ing.events.Started(key.label)
		return ing.events.replay(ctx, "frontseat.action.edge_replayed", *action, time.Now(), done, key), true
	}
	selected.replayMiss = true
	a.selected.Store(action.Label, selected)
	return nil, false
}

func (runner Runner) acceptOutputs(ctx context.Context, pos int, old *stagedKey) (*stagedKey, execution.Result) {
	var group cache.Group
	if !group.Add(old.definition) {
		return nil, execution.Result{}
	}
	hits := group.Lookup(ctx, runner.Answers)
	if hits == nil {
		return nil, execution.Result{}
	}
	runner.keys.next.keys[pos] = old
	runner.keys.added()
	return old, hits.Answer(0)
}

func (events Events) replay(ctx context.Context, marker attribute.Key, action plan.Action, started time.Time, done execution.Result, key *stagedKey) map[string]execution.Held {
	if span := trace.SpanFromContext(ctx); span.IsRecording() {
		span.SetAttributes(marker.Bool(true))
	}
	result := events.result(ctx, action, key.label, done, started, true, false)
	result.Outcome = buildv1.Outcome_OUTCOME_PASSED
	if action.IsCheck() {
		applyRule(result, action.Rule(), false)
	}
	events.Finished(result)
	return key.left
}
