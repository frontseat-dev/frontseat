package run

import (
	"context"
	"sync"
	"sync/atomic"

	"github.com/frontseat-dev/frontseat/build/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/source"
	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/cache"
	"github.com/frontseat-dev/frontseat/build/execution/schedule"
	"github.com/frontseat-dev/frontseat/build/execution/stage"
	"github.com/frontseat-dev/frontseat/build/execution/tools"
)

// Staging belongs to one daemon. It holds only the last plan's input
// evidence and cache keys. The answer cache alone owns the results.
type Staging struct{ last plan.Latest[stagedPlan] }

type stagedPlan struct {
	reporter    *CheckReporter
	definitions *stage.Definitions
	inputs      *plan.DefinitionInputs
	held        any
	graph       *schedule.Graph
	history     *schedule.History
	keys        []*stagedKey
	batch       batch
}

// Once published, a key is immutable. A verified replay shares it across
// attempts. A nil slot means the action supplied no staging evidence.
type stagedKey struct {
	label       string
	confirmed   map[string]bool
	definition  cache.Definition
	inputs      stage.Inputs
	environment *tools.EnvironmentID
	reads       *schedule.OutputReads
	replayable  bool
	left        map[string]execution.Held
}

type attemptKeys struct {
	comparisons    *stage.Comparisons
	selected       sync.Map // model.Label -> selectedOutputs after a failed edge replay
	previous, next *stagedPlan
	changed        map[int]bool
	failed         map[int]error
	expanded       atomic.Bool
}

// Each scheduled action owns one slot. Workers never mutate the old plan
// or either index. No attempt is published until its workers have joined.
func (runner Runner) prepare(ctx context.Context, s *source.Snapshot, actions []plan.Action) (*schedule.Graph, *attemptKeys, error) {
	reusable := runner.Staging != nil && runner.Selection != nil && runner.Selection.Inputs() != nil && !runner.Fix && runner.Answers.Reusable()
	var old *stagedPlan
	var previous *schedule.Graph
	if reusable {
		old = runner.Staging.last.Load()
		if old != nil && old.inputs == runner.Selection.Inputs() && old.reporter == runner.Reporter {
			previous = old.graph
		}
	}
	graph, err := schedule.Compile(actions, previous)
	if err != nil || !reusable {
		return graph, nil, err
	}
	next := &stagedPlan{reporter: runner.Reporter, graph: graph, inputs: runner.Selection.Inputs(), keys: make([]*stagedKey, len(actions))}
	if previous == graph && old != nil {
		next.definitions = old.definitions
	}
	if next.definitions == nil {
		next.definitions = new(stage.Definitions)
	}
	a := &attemptKeys{next: next}
	if previous == nil {
		return graph, a, nil
	}
	// An old target's hidden lookups must not expand this run's watch set.
	if next.graph != old.graph && !s.CoversLookups(old.held) {
		return graph, a, nil
	}
	if files, ok := plan.Since(ctx, s, old.held); ok {
		a.previous = old
		var edits stage.Edits
		if len(files) > 0 {
			a.changed = runner.Selection.Readers(files, next.graph.Position, plan.ReaderChecks{
				Confirmed: func(i int, repo, name string) bool {
					action := &actions[i]
					if repo != action.Repository {
						return false
					}
					pos, ok := old.graph.Position(action.Label)
					return ok && old.keys[pos] != nil && old.keys[pos].confirmed[name]
				},
				Changed: func(i int, repo, name string) bool {
					action := &actions[i]
					pos, ok := old.graph.Position(action.Label)
					if !ok || runner.Excerpts == nil || !canReuse(*action) {
						return true
					}
					key := old.keys[pos]
					return key == nil || key.environment == nil || !edits.Record(i, action, key.inputs, repo, name)
				}})
		}
		a.comparisons, a.changed = next.definitions.Begin(ctx, s, runner.Excerpts, edits, a.changed)
	}
	return graph, a, nil
}

func (runner Runner) publishKeys(ctx context.Context, s *source.Snapshot, actions []plan.Action) {
	if a := runner.keys; a != nil && ctx.Err() == nil {
		a.next.held = s.Holding()
		if a.next.held != nil {
			if len(a.next.batch.Order()) == 0 || a.expanded.Load() {
				a.next.batch = batch{}
				if a.previous != nil && a.previous.graph == a.next.graph {
					a.next.batch.group = a.previous.batch.group.Next()
				}
				a.next.collect(actions)
			}
			runner.Staging.last.Store(ctx, a.next)
		}
	}
}

// previousKey resolves an edge by label even when target selection has
// moved its position. A direct source change always requires staging.
func (a *attemptKeys) previousKey(pos int, action plan.Action) *stagedKey {
	if a.previous == nil || a.changed[pos] || a.failed[pos] != nil {
		return nil
	}
	i, ok := a.previous.graph.Position(action.Label)
	if !ok {
		return nil
	}
	return a.previous.keys[i]
}

func (a *attemptKeys) added() {
	if len(a.next.batch.Order()) > 0 {
		a.expanded.Store(true)
	}
}

func canReuse(action plan.Action) bool {
	if action.Fresh || action.IsTest() || action.Beside != nil || action.InPlace() || action.Declared.GetFetch() != nil {
		return false
	}
	// A shared command is defined by the plan and its tools. Asset resolution
	// and host unpacking still need the ordinary staging path.
	fetch := action.Declared.GetSharedFetch()
	return fetch == nil || (len(fetch.GetDownloads()) == 0 && len(action.Declared.GetCommand().GetArguments()) > 0)
}

// The worker that attempted edge replay may already have selected and
// verified these outputs. Keep that decision scoped to this attempt.
type selectedOutputs struct {
	edges      []schedule.Handed
	matching   *stagedKey
	replayMiss bool
}

func (runner Runner) selectOutputs(ctx context.Context, tree source.Tree, action plan.Action, handed []schedule.Handed) (selectedOutputs, error) {
	a := runner.keys
	var selected selectedOutputs
	if a != nil {
		if prior, ok := a.selected.LoadAndDelete(action.Label); ok {
			selected = prior.(selectedOutputs)
			// Equal producers supplied no edges to the replay worker.
			// Keep its miss and select the inputs now that we have them.
			if !selected.replayMiss || selected.matching != nil {
				return selected, nil
			}
		}
	}
	edges, err := runner.generated(ctx, tree, action, handed)
	selected.edges = edges
	if err == nil && a != nil && a.previous != nil && canReuse(action) {
		pos, _ := a.next.graph.Position(action.Label)
		old := a.previousKey(pos, action)
		if old != nil && old.environment != nil && schedule.MatchOutputs(ctx, old.reads, edges, a.comparisons.Transaction) {
			selected.matching = old
		}
	}
	return selected, err
}

// A retained definition needs the same inputs and tools. Replaying the
// entire outcome additionally requires the exact successful cache entry.
// Other hits still run reporting, export and checkout processing.
func (runner Runner) reuse(ctx context.Context, s *source.Snapshot, p *tools.Provisioner, action plan.Action, selected selectedOutputs) (*stagedKey, execution.Result, bool, error) {
	a := runner.keys
	if a == nil || !canReuse(action) {
		return nil, execution.Result{}, false, nil
	}
	pos, _ := a.next.graph.Position(action.Label)
	key := new(stagedKey)
	a.next.keys[pos] = key
	if err := a.failed[pos]; err != nil {
		return key, execution.Result{}, false, err
	}
	old := selected.matching
	if old == nil {
		return key, execution.Result{}, false, nil
	}
	id, err := stage.EnvironmentID(ctx, s, action, p)
	if err != nil || id != old.environment {
		return key, execution.Result{}, false, err
	}
	if !selected.replayMiss && old.replayable && len(action.Needs) > 0 && runner.Packaged == nil {
		if replay, done := runner.acceptOutputs(ctx, pos, old); replay != nil {
			return replay, done, true, nil
		}
	}
	definition := old.definition
	result, hit := runner.Answers.ReuseRecording(ctx, &definition)
	if hit {
		key.confirmed = old.confirmed
		key.environment, key.definition, key.inputs, key.reads = old.environment, definition, old.inputs, old.reads
	}
	return key, result, hit, nil
}
