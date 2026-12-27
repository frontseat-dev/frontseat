package schedule

import (
	"context"
	"fmt"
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
	replayed bool
	Outcome  Outcome
	Left     map[string]execution.Held
	// Err explains an execution error; an unsuccessful tool exit has an outcome
	// but need not have a transport or staging error.
	Err error
}

// Handed is what one action left for an action that needs it.
type Handed struct {
	// Replayed proves the producer returned the previous attempt's values.
	Replayed bool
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
	for i := range actions {
		if pos, _ := graph.Position(actions[i].Label); pos != i {
			return nil, fmt.Errorf("duplicate scheduled action %v", actions[i].Label)
		}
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
	// When unchanged is true every producer replayed its prior outputs.
	// In that case handed is omitted, even if producers left files.
	ReplayEdge(ctx context.Context, consumer int, needs []int, handed []Handed, unchanged bool) (map[string]execution.Held, bool)
}

type attempt struct {
	replay edgeReplayer
	*Graph
	ctx     context.Context
	actions []plan.Action
	tasks   []context.Context
	runner  Runner
	ends    []Ending

	// A worker owns its action until it publishes its ending under mu.
	// Only ready consumers can read that ending outside the lock.
	mu                  sync.Mutex
	workers             sync.WaitGroup
	ready, whole, skips []int
	free, large         int
	complete            []bool
	cursor              []int
}

// All runs the actions used to compile g, with fresh state for each attempt.
func (g *Graph) All(ctx context.Context, actions []plan.Action, atOnce int, runner Runner) {
	g.Run(ctx, actions, atOnce, runner, nil, nil)
}

// Run reports a validated, dependency-closed set of successes directly.
// Only the remainder needs dispatch. Each attempt owns its spans and results.
func (g *Graph) Run(ctx context.Context, actions []plan.Action, atOnce int, runner Runner, verified []int, replay func(context.Context, int) map[string]execution.Held) {
	n := len(actions)
	a := &attempt{Graph: g, ctx: ctx, actions: actions, tasks: g.traceTasks(ctx, actions), runner: runner,
		ends: make([]Ending, n), complete: make([]bool, n), cursor: make([]int, n),
		free: atOnce, large: min(atOnce, runtime.GOMAXPROCS(0))}
	a.replay, _ = runner.(edgeReplayer)
	for _, i := range verified {
		if ctx.Err() != nil {
			break
		}
		task := ctx
		if a.tasks != nil {
			task = a.tasks[i]
		}
		a.ends[i] = Ending{Outcome: Passed, Left: replay(task, i), replayed: true}
		a.complete[i] = true
		if a.tasks != nil {
			endTask(task, a.ends[i])
		}
	}
	for i := range actions {
		if a.complete[i] {
			a.cursor[i] = len(g.Needs(i))
			continue
		}
		if len(g.Needs(i)) == 0 {
			a.enqueue(i)
		} else if len(verified) > 0 {
			a.advance(i, nil)
		}
	}
	a.mu.Lock()
	a.dispatch()
	a.mu.Unlock()
	a.workers.Wait()
	if a.tasks != nil {
		for i := range actions {
			if !a.complete[i] {
				endTask(a.tasks[i], Ending{})
			}
		}
	}
}

func (a *attempt) enqueue(i int) {
	if a.actions[i].Whole {
		a.whole = append(a.whole, i)
	} else {
		a.ready = append(a.ready, i)
	}
}

// take reserves both permits together so large trees never tie up
// workers waiting for a memory slot.
func (a *attempt) take() (int, bool) {
	if a.free == 0 || a.ctx.Err() != nil {
		return 0, false
	}
	queue := &a.ready
	if len(a.skips) > 0 {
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
		a.run(i)
		a.mu.Lock()
		if a.actions[i].Whole && !a.blocked(i) {
			a.large++
		}
		pending = a.publish(i, pending)
		// Keep this worker's permit while walking the chain. Give other
		// workers any ordinary work before checking edges outside mu.
		for len(pending) > 0 && a.ctx.Err() == nil {
			j := pending[len(pending)-1]
			pending = pending[:len(pending)-1]
			a.dispatch()
			a.mu.Unlock()
			hit := a.replayEdge(j)
			a.mu.Lock()
			if hit {
				pending = a.publish(j, pending)
			} else {
				a.enqueue(j)
			}
		}
		a.free++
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
func (a *attempt) publish(i int, pending []int) []int {
	a.complete[i] = true
	for _, j := range a.Users(i) {
		a.advance(j, &pending)
	}
	return pending
}

func (a *attempt) replayEdge(i int) bool {
	ctx := a.ctx
	if a.tasks != nil {
		ctx = a.tasks[i]
	}
	unchanged := a.DependenciesMatch(i, func(j int) bool { return a.ends[j].replayed })
	var handed []Handed
	if !unchanged {
		handed = a.handed(i)
	}
	if ctx.Err() != nil {
		return false
	}
	left, ok := a.replay.ReplayEdge(ctx, i, a.Needs(i), handed, unchanged)
	if ok {
		a.ends[i] = Ending{Outcome: Passed, Left: left, replayed: true}
		if a.tasks != nil {
			endTask(ctx, a.ends[i])
		}
	}
	return ok
}

// A cursor past the end marks a consumer released by an earlier failure.
// Its remaining prerequisites may still be running.
func (a *attempt) blocked(i int) bool { return a.cursor[i] > len(a.Needs(i)) }

// advance runs under mu. Check each dependency once in declared order,
// even when completions arrive out of order.
func (a *attempt) advance(i int, pending *[]int) {
	for a.cursor[i] < len(a.Needs(i)) {
		j := a.Needs(i)[a.cursor[i]]
		if !a.complete[j] {
			return
		}
		if a.ends[j].Outcome != Passed {
			a.cursor[i] = len(a.Needs(i)) + 1
			a.skips = append(a.skips, i)
			return
		}
		a.cursor[i]++
		if a.cursor[i] == len(a.Needs(i)) {
			if pending != nil && a.replay != nil && a.replay.Candidate(i) {
				*pending = append(*pending, i)
			} else {
				a.enqueue(i)
			}
		}
	}
}

func (a *attempt) run(i int) {
	ctx := a.ctx
	if a.tasks != nil {
		ctx = a.tasks[i]
		defer func() { endTask(ctx, a.ends[i]) }()
	}
	if ctx.Err() != nil {
		return
	}
	if a.blocked(i) {
		for _, j := range a.Needs(i) {
			end := a.ends[j]
			if end.Outcome == Unreached || ctx.Err() != nil {
				return
			}
			if end.Outcome != Passed {
				a.ends[i].Outcome = Skipped
				a.runner.Skip(a.actions[i], a.actions[j].Label, end.Outcome)
				return
			}
		}
		return
	}
	handed := a.handed(i)
	if ctx.Err() == nil {
		a.ends[i] = a.runner.Run(ctx, a.actions[i], handed)
	}
}

func (a *attempt) handed(i int) []Handed {
	var handed []Handed
	for _, j := range a.Needs(i) {
		end := a.ends[j]
		if len(end.Left) > 0 {
			if handed == nil {
				handed = make([]Handed, 0, len(a.Needs(i)))
			}
			handed = append(handed, Handed{From: a.actions[j].Label, Left: end.Left, Replayed: end.replayed})
		}
	}
	return handed
}
