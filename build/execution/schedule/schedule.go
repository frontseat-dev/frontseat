package schedule

import (
	"context"
	"runtime"
	"sync"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/dice"
)

// Outcome is how an action ended, as far as what needs it is concerned.
type Outcome int

const (
	// Unreached is an action the run was over before reaching.
	Unreached Outcome = iota
	// Passed is an action that ran, or was answered, and passed.
	Passed
	// Failed is an action that ran and did not pass.
	Failed
	// Errored is an action that could not be run.
	Errored
	// Skipped is an action that was not run, because one it needs did
	// not pass.
	Skipped
)

// Ending is how an action ended and what it left, each thing by where it
// sits in the workspace.
type Ending struct {
	Outcome Outcome
	Left    map[string]execution.Held
	// Err explains an execution error; an unsuccessful tool exit has an outcome
	// but need not have a transport or staging error.
	Err error
}

// Handed is what one action left for an action that needs it.
type Handed struct {
	// Unchanged means the producer returned the previous attempt's values.
	Unchanged bool
	// From is the action that left it.
	From model.Label
	// Left is what it left, each thing by where it sits in the workspace.
	Left map[string]execution.Held
	// Placed is whether what it left is handed elsewhere than it was
	// left, or in part: an artifact put into another directory, the files
	// of a generated source a binding accepts.
	Placed bool
}

// Runner runs the actions of a run and hears of the ones that are not
// run.
type Runner interface {
	// Run runs an action with what the actions it needs left, each
	// apart, in the order it needs them, and says how it ended and what
	// it left.
	Run(ctx context.Context, action plan.Action, handed []Handed) Ending
	// Skip is told of an action that is not run because one it needs did
	// not pass: which one, and how that one ended.
	Skip(action plan.Action, need model.Label, ended Outcome)
}

// All runs actions, and returns when each has ended or the context is
// done. An action runs when everything it needs has passed, with what
// those left; actions that do not need each other run at the same time,
// atOnce of them at most. An action that needs one that did not pass is
// not run, and the runner is told which stopped it; so, in turn, is
// whatever needs that one.
//
// The actions hold everything any of them needs: what plan.Of returns.
func All(ctx context.Context, actions []plan.Action, atOnce int, runner Runner) error {
	graph, err := Compile(actions, nil)
	if err != nil {
		return err
	}
	graph.All(ctx, actions, atOnce, runner)
	return nil
}

// Graph holds only immutable scheduling information, never run results.
type Graph struct {
	*dice.Topology[model.Label]
}

// GroupedClosure validates shared requirements in the action graph.
type GroupedClosure[G comparable] = dice.GroupedClosure[model.Label, G]

// Revalidate checks retained actions against the current build and cache.
func Revalidate[G comparable, V any, S ~[]V](c GroupedClosure[G], direct map[int]bool, missing []int, group func(int) G, check func(int) (bool, error), pin func(int, func(int) int) (S, []int)) ([]int, S, []int, error) {
	return dice.Revalidate(c, direct, missing, group, check, pin)
}

// Compile reuses the topology only if every action and ordered edge agrees.
// The current attempt supplies all other properties, including Whole.
func Compile(actions []plan.Action, previous *Graph) (*Graph, error) {
	if previous != nil && previous.matches(actions) {
		return previous, nil
	}
	graph, err := plan.Dependencies(actions, nil)
	if err != nil {
		return nil, err
	}
	return &Graph{Topology: graph}, nil
}

func (g *Graph) matches(actions []plan.Action) bool {
	if len(actions) != len(g.Order()) {
		return false
	}
	for i := range actions {
		if pos, ok := g.Position(actions[i].Label); !ok || pos != i || len(actions[i].Needs) != len(g.Needs(i)) {
			return false
		}
		for k, j := range g.Needs(i) {
			if actions[i].Needs[k] != actions[j].Label {
				return false
			}
		}
	}
	return true
}

// A runner with retained evidence can resolve a consumer
// once its last producer passes, without taking a queue slot.
// A miss must leave ordinary execution untouched.
type edgeReplayer interface {
	Candidate(i int) bool // under mu, only inspect immutable evidence
	// When unchanged is true every producer returned identical outputs.
	// In that case handed is omitted, even if producers left files.
	ReplayEdge(ctx context.Context, consumer int, needs []int, handed []Handed, unchanged bool) (map[string]execution.Held, bool)
}

type attempt struct {
	setup               setupRunner
	groups              map[string]*preparation
	preparations, ahead []*preparation
	history             *History
	equal               equalOutput
	replay              edgeReplayer
	*dice.Evaluation[model.Label, Ending]
	ctx     context.Context
	actions []plan.Action
	tasks   []context.Context
	runner  Runner

	// A worker owns its action until it publishes its ending under mu.
	// Only ready consumers can read that ending outside the lock.
	mu                                 sync.Mutex
	workers                            sync.WaitGroup
	ready, whole, skips, setupFailures []int
	free, large                        int
}

// All runs the actions used to compile g, with fresh state for each attempt.
func (g *Graph) All(ctx context.Context, actions []plan.Action, atOnce int, runner Runner) {
	g.Run(ctx, actions, atOnce, runner, nil, nil)
}

// Run reports a validated, dependency-closed set of successes directly.
// Only the remainder needs dispatch. Each attempt owns its spans and results.
func (g *Graph) Run(ctx context.Context, actions []plan.Action, atOnce int, runner Runner, verified []int, replay func(context.Context, int, int) map[string]execution.Held) {
	g.RunRetained(ctx, actions, atOnce, runner, verified, replay, nil, nil)
}

// RunRetained advances the exact snapshot supplied by the build. The
// callback receives canonical outputs before consumers can observe them.
func (g *Graph) RunRetained(ctx context.Context, actions []plan.Action, atOnce int, runner Runner, verified []int, replay func(context.Context, int, int) map[string]execution.Held, previous *History, equal equalOutput) *History {
	a := &attempt{history: previous, equal: equal, ctx: ctx, actions: actions, tasks: g.traceTasks(ctx, actions), runner: runner,
		Evaluation: dice.NewEvaluation(g.Topology, successful),
		free:       atOnce, large: min(atOnce, runtime.GOMAXPROCS(0))}
	a.replay, _ = runner.(edgeReplayer)
	a.setup, _ = runner.(setupRunner)
	for offset, i := range verified {
		if ctx.Err() != nil {
			break
		}
		task := ctx
		if a.tasks != nil {
			task = a.tasks[i]
		}
		end := Ending{Outcome: Passed, Left: replay(task, i, offset)}
		a.Seed(i, end)
		if a.tasks != nil {
			endTask(task, end)
		}
	}
	a.declareSetup()
	a.Start(a.readyAction)
	a.mu.Lock()
	a.dispatch()
	a.mu.Unlock()
	a.workers.Wait()
	if a.tasks != nil {
		for i := range actions {
			if !a.Complete(i) {
				endTask(a.tasks[i], Ending{})
			}
		}
	}
	return a.Snapshot()
}

func (a *attempt) readyAction(i int) {
	if a.PrerequisiteError(i) != nil {
		a.setupFailures = append(a.setupFailures, i)
	} else if a.actions[i].Whole {
		a.whole = append(a.whole, i)
	} else {
		a.ready = append(a.ready, i)
	}
}

// take reserves both permits together so large trees never tie up
// workers waiting for a memory slot.
func (a *attempt) take() (int, bool) {
	if a.free == 0 {
		return 0, false
	}
	queue := &a.ready
	// Cancellation stops execution but must still report setup attempts
	// already returned by the provisioner.
	if len(a.setupFailures) > 0 {
		queue = &a.setupFailures
	} else if a.ctx.Err() != nil {
		return 0, false
	} else if len(a.skips) > 0 {
		queue = &a.skips
	} else if a.large > 0 && len(a.whole) > 0 {
		queue = &a.whole
		a.large--
	}
	if len(*queue) == 0 {
		return 0, false
	}
	i := (*queue)[0]
	*queue = (*queue)[1:]
	a.free--
	return i, true
}

func (a *attempt) dispatch() {
	a.dispatchSetup()
	for {
		i, ok := a.take()
		if !ok {
			return
		}
		a.workers.Go(func() { a.work(i) })
	}
}

func (a *attempt) work(i int) {
	var pending []int
	for {
		end := a.run(i)
		a.mu.Lock()
		if _, blocked := a.BlockedBy(i); a.actions[i].Whole && !blocked && a.PrerequisiteError(i) == nil {
			a.large++
		}
		pending = a.publish(i, end, pending)
		// Keep this worker's permit while walking the chain. Give other
		// workers any ordinary work before checking edges outside mu.
		for len(pending) > 0 && a.ctx.Err() == nil {
			j := pending[len(pending)-1]
			pending = pending[:len(pending)-1]
			a.dispatch()
			a.mu.Unlock()
			replayed, hit := a.replayEdge(j)
			a.mu.Lock()
			if hit {
				pending = a.publish(j, a.Replay(j, replayed), pending)
			} else if !a.requireSetup(j) {
				a.readyAction(j)
			}
		}
		a.free++
		a.dispatchSetup()
		next, ok := a.take()
		if ok {
			a.dispatch()
		}
		a.mu.Unlock()
		if !ok {
			return
		}
		i = next
	}
}

// publish advances consumers under mu. The worker owns every newly
// ready candidate until it publishes a hit or enqueues a miss.
func (a *attempt) publish(i int, end dice.Resolution[Ending], pending []int) []int {
	a.Publish(i, end, func(j int) {
		if _, blocked := a.BlockedBy(j); blocked {
			a.skips = append(a.skips, j)
		} else if a.replay != nil && a.replay.Candidate(j) {
			pending = append(pending, j)
		} else {
			a.readyAction(j)
		}
	})
	return pending
}

func (a *attempt) replayEdge(i int) (Ending, bool) {
	ctx := a.ctx
	if a.tasks != nil {
		ctx = a.tasks[i]
	}
	unchanged := a.DependenciesUnchanged(i)
	var handed []Handed
	if !unchanged {
		var err error
		handed, err = a.handed(i)
		if err != nil {
			return Ending{}, false
		}
	}
	if ctx.Err() != nil {
		return Ending{}, false
	}
	left, ok := a.replay.ReplayEdge(ctx, i, a.Needs(i), handed, unchanged)
	if !ok {
		return Ending{}, false
	}
	end := Ending{Outcome: Passed, Left: left}
	if a.tasks != nil {
		endTask(ctx, end)
	}
	return end, true
}

func (a *attempt) run(i int) (result dice.Resolution[Ending]) {
	var end Ending
	ctx := a.ctx
	if a.tasks != nil {
		ctx = a.tasks[i]
		defer func() { endTask(ctx, result.Value()) }()
	}
	if _, blocked := a.BlockedBy(i); !blocked {
		if err := a.PrerequisiteError(i); err != nil {
			a.setup.SetupFailed(ctx, a.actions[i], err)
			return a.Result(i, Ending{Outcome: Errored, Err: err})
		}
	}
	if ctx.Err() != nil {
		return a.Result(i, end)
	}
	if j, blocked := a.BlockedBy(i); blocked {
		outcome := a.Value(j).Outcome
		if outcome != Unreached {
			end.Outcome = Skipped
			a.runner.Skip(a.actions[i], a.actions[j].Label, outcome)
		}
		return a.Result(i, end)
	}
	result = a.Resolve(i, a.history, a.compute, sameOutputs)
	if result.Unchanged() && a.equal != nil {
		a.equal(i, result.Value().Left)
	}
	return result
}
