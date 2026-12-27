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
// prerequisites and all output are resident in one cache revision.
type batch struct {
	group        cache.Group
	order        []int
	environments []int
}

func (p *stagedPlan) collect(actions []plan.Action) {
	b := &p.batch
	envs := make(map[*tools.EnvironmentID]int)
	count := 0
	b.order = p.graph.Closed(func(i int) bool {
		k := &p.keys[i]
		if !k.replayable || k.environment == nil {
			return false
		}
		first, seen := envs[k.environment]
		if seen && !sameEnvironment(&actions[first], &actions[i]) {
			return false
		}
		if !b.group.Add(k.definition) {
			return false
		}
		if !seen {
			envs[k.environment] = i
			b.environments = append(b.environments, i)
		}
		k.member = count
		count++
		return true
	})
}

// An environment identity may have been shared by platform aliases
// or equivalent tool sets. Validate together only identical requests.
func sameEnvironment(a, b *plan.Action) bool {
	return a.Repository == b.Repository && a.Declared.GetPlatform() == b.Declared.GetPlatform() &&
		slices.Equal(a.Declared.GetTools(), b.Declared.GetTools()) &&
		maps.Equal(a.Declared.GetCommand().GetEnvironment(), b.Declared.GetCommand().GetEnvironment())
}

// unaffected picks the first remaining user of each tool environment.
// An excluded consumer must never provision tools before its producer runs.
func (p *stagedPlan) unaffected(changed map[int]bool) ([]int, []int) {
	if len(changed) == 0 {
		return p.batch.order, p.batch.environments
	}
	excluded := p.graph.Affected(changed)
	seen := map[*tools.EnvironmentID]bool{}
	var envs []int
	order := make([]int, 0, len(p.batch.order))
	for _, i := range p.batch.order {
		if excluded[i] {
			continue
		}
		order = append(order, i)
		if id := p.keys[i].environment; !seen[id] {
			seen[id] = true
			envs = append(envs, i)
		}
	}
	return order, envs
}

func (ing running) verified(ctx context.Context, actions []plan.Action) ([]int, cache.Hits, []int) {
	a := ing.runner.keys
	old := a.previous
	if old == nil || old.graph != a.next.graph || len(old.batch.order) == 0 || ing.runner.Packaged != nil {
		return nil, nil, nil
	}
	order, envs := old.unaffected(a.changed)
	if len(order) == 0 {
		return nil, nil, nil
	}
	if !old.batch.group.Current(ctx, ing.runner.Answers) {
		return nil, nil, nil
	}
	for _, i := range envs {
		id := old.keys[i].environment
		current, err := stage.EnvironmentID(ctx, ing.source, actions[i], ing.tools)
		if err != nil {
			// Let the ordinary runner handle errors and grid restarts.
			a.failed = map[int]error{i: err}
			return nil, nil, nil
		}
		if current != id {
			return nil, nil, nil
		}
	}
	hits := old.batch.group.Lookup(ctx, ing.runner.Answers)
	if hits == nil {
		return nil, nil, nil
	}
	if len(order) == len(old.batch.order) {
		// Every retained member and its position is unchanged.
		a.next.batch = old.batch
	}
	return order, hits, envs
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
		if len(order) < len(a.previous.batch.order) && len(envs) > 0 {
			e.verifiedEnv = make(map[*tools.EnvironmentID]int, len(envs))
			for _, i := range envs {
				e.verifiedEnv[a.previous.keys[i].environment] = i
			}
		}
		r = e
	}
	graph.Run(ctx, actions, atOnce, r, order, func(task context.Context, i int) map[string]execution.Held {
		action := actions[i]
		key := &a.previous.keys[i]
		a.next.keys[i] = *key
		ing.events.Started(action)
		return ing.events.replay(task, "frontseat.action.replayed", action, time.Now(), hits.Answer(key.member), key)
	})
}

type edgeRunner struct {
	running
	actions     []plan.Action
	verifiedEnv map[*tools.EnvironmentID]int
}

func (ing *edgeRunner) Candidate(i int) bool {
	a := ing.runner.keys
	return a.previous.keys[i].replayable && !a.changed[i] && a.failed[i] == nil && len(ing.actions[i].Artifacts) == 0
}

// A verified batch member or a completed prerequisite with the same
// tool request proves the environment.
// Never provision tools or list generated directories on this worker.
func (ing *edgeRunner) ReplayEdge(ctx context.Context, i int, needs []int, handed []schedule.Handed, unchanged bool) (map[string]execution.Held, bool) {
	a := ing.runner.keys
	action := &ing.actions[i]
	old := &a.previous.keys[i]
	if old.environment == nil || !canReuse(*action) || ctx.Err() != nil {
		return nil, false
	}
	example, verified := ing.verifiedEnv[old.environment]
	matched := verified && sameEnvironment(action, &ing.actions[example])
	if !matched {
		for _, from := range needs {
			if old.environment == a.next.keys[from].environment && sameEnvironment(action, &ing.actions[from]) {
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
		ing.events.Started(*action)
		return ing.events.replay(ctx, "frontseat.action.edge_replayed", *action, time.Now(), done, key), true
	}
	if !unchanged {
		selected.replayMiss = true
		a.selected.Store(action.Label, selected)
	}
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
	runner.keys.next.keys[pos] = *old
	runner.keys.added()
	return old, hits.Answer(0)
}

func (events Events) replay(ctx context.Context, marker attribute.Key, action plan.Action, started time.Time, done execution.Result, key *stagedKey) map[string]execution.Held {
	trace.SpanFromContext(ctx).SetAttributes(marker.Bool(true))
	result := events.result(ctx, action, done, started, true, false)
	result.Outcome = buildv1.Outcome_OUTCOME_PASSED
	events.Finished(result)
	return key.left
}
