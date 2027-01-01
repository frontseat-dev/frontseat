package schedule

import (
	"context"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	"github.com/frontseat-dev/frontseat/dice"
)

// A setup key describes a shared prerequisite of an action. SetupKey
// runs under the dispatcher lock and must only inspect the declaration.
// Prepare resolves the prerequisite outside the lock. Its value and all
// installation dependencies belong to the provisioner's DICE transaction.
type setupRunner interface {
	SetupKey(plan.Action) string
	Prepare(context.Context, plan.Action) error
	SetupFailed(context.Context, plan.Action, error)
}

type preparation struct {
	dice.Prerequisite[model.Label, Ending]
	key     string
	started bool
}

// Declare setup before starting producers. An edge replay may satisfy
// the entire action without setup, so defer those requests until a miss.
func (a *attempt) declareSetup() {
	if a.setup == nil {
		return
	}
	for i := range a.actions {
		if a.Complete(i) || a.replay != nil && len(a.Needs(i)) > 0 && a.replay.Candidate(i) && !a.allSeeded(i) {
			continue
		}
		a.requireSetup(i)
	}
}

func (a *attempt) allSeeded(i int) bool {
	for _, j := range a.Needs(i) {
		if !a.Complete(j) {
			return false
		}
	}
	return true
}

func (a *attempt) requireSetup(i int) bool {
	if a.setup == nil {
		return false
	}
	key := a.setup.SetupKey(a.actions[i])
	if key == "" {
		return false
	}
	if a.groups == nil {
		a.groups = make(map[string]*preparation)
	}
	group := a.groups[key]
	if group == nil {
		group = &preparation{key: key}
		a.groups[key] = group
		a.ahead = append(a.ahead, group)
		group.OnNeeded(func() { a.preparations = append(a.preparations, group) })
	}
	return a.Require(i, &group.Prerequisite)
}

func (a *attempt) dispatchSetup() {
	for a.free > 0 && len(a.skips) == 0 && len(a.setupFailures) == 0 && a.ctx.Err() == nil {
		// Reserve the last permit for a producer or its required setup.
		// A promoted request may still be in the look-ahead queue.
		queue := &a.preparations
		if len(*queue) == 0 {
			if a.free == 1 || len(a.ahead) == 0 {
				return
			}
			queue = &a.ahead
		}
		group := (*queue)[0]
		*queue = (*queue)[1:]
		if group.started {
			continue
		}
		group.started = true
		group.OnNeeded(nil)
		key := group.key
		first, ok := group.Consumer()
		if !ok {
			delete(a.groups, key)
			continue
		}
		parent := a.ctx
		if a.tasks != nil {
			parent = a.tasks[first]
		}
		ctx, cancel := context.WithCancel(parent)
		group.OnUnused(func() { delete(a.groups, key); cancel() })
		a.free--
		a.workers.Go(func() {
			defer cancel()
			err := a.setup.Prepare(ctx, a.actions[first])
			a.mu.Lock()
			group.Publish(err, a.readyAction)
			a.free++
			a.dispatch()
			a.mu.Unlock()
		})
	}
}
