package schedule

import (
	"maps"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/dice"
)

type History = dice.Snapshot[model.Label, Ending]

type equalOutput func(int, map[string]execution.Held)

func successful(end Ending) bool { return end.Outcome == Passed && end.Err == nil }

func sameOutputs(a, b Ending) bool { return maps.Equal(a.Left, b.Left) }

func (a *attempt) compute(i int) Ending {
	ctx := a.ctx
	if a.tasks != nil {
		ctx = a.tasks[i]
	}
	if err := ctx.Err(); err != nil {
		return Ending{Outcome: Errored, Err: err}
	}
	handed, err := a.handed(i)
	if err != nil {
		return Ending{Outcome: Errored, Err: err}
	}
	if err := ctx.Err(); err != nil {
		return Ending{Outcome: Errored, Err: err}
	}
	return a.runner.Run(ctx, a.actions[i], handed)
}

func (a *attempt) handed(i int) ([]Handed, error) {
	var handed []Handed
	for _, j := range a.Needs(i) {
		if err := a.ctx.Err(); err != nil {
			return nil, err
		}
		end := a.Value(j)
		if len(end.Left) > 0 {
			if handed == nil {
				handed = make([]Handed, 0, len(a.Needs(i)))
			}
			handed = append(handed, Handed{From: a.actions[j].Label, Left: end.Left, Unchanged: a.Unchanged(j)})
		}
	}
	return handed, nil
}
