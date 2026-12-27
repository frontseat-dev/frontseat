package evaluate

import (
	"context"
	"maps"
	"slices"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	"github.com/frontseat-dev/frontseat/dice"
)

type evaluationChanges struct {
	again []plan.Action
	files plan.Changes
	full  bool
}

// affected follows the same input selections as staging, including files
// handed across repositories and the producers an evaluation needs.
func (k *keptPlanning) affected(ctx context.Context, src Source) evaluationChanges {
	if k.held == nil {
		return evaluationChanges{again: k.ran, full: true}
	}
	s, ok := src.(plan.InputSource)
	if !ok {
		if u, ok := src.(Unchanging); ok && u.Holds(ctx, k.held) {
			return evaluationChanges{}
		}
		return evaluationChanges{again: k.ran, full: true}
	}
	files, ok := plan.Since(ctx, s, k.held)
	if !ok {
		return evaluationChanges{again: k.ran, full: true}
	}
	if len(files) == 0 {
		return evaluationChanges{}
	}
	if k.inputs == nil {
		k.inputs = indexEvaluations(k.needed, k.ran)
	}
	if k.inputs == nil {
		return evaluationChanges{again: k.ran, full: true}
	}
	again := k.inputs.affected(files, k.needed, k.ran)
	return evaluationChanges{again: again, files: files}
}

// Evaluation roots are separate from their prerequisites. Retain reverse
// edges so a localized edit only visits consumers of affected definitions.
type evaluationInputs struct {
	needed, ran *plan.InputIndex
	graph       *dice.Topology[model.Label]
}

func indexEvaluations(needed, ran []plan.Action) *evaluationInputs {
	graph, err := plan.Dependencies(ran, needed)
	if err != nil {
		return nil
	}
	return &evaluationInputs{graph: graph, needed: plan.IndexInputs(needed), ran: plan.IndexInputs(ran)}
}

func (in *evaluationInputs) affected(files plan.Changes, needed, ran []plan.Action) []plan.Action {
	direct := in.ran.Readers(ran, files)
	for i := range in.needed.Readers(needed, files) {
		if direct == nil {
			direct = map[int]bool{}
		}
		direct[len(ran)+i] = true
	}
	var again []plan.Action
	for _, i := range slices.Sorted(maps.Keys(in.graph.Affected(direct))) {
		if i >= len(ran) {
			break
		}
		again = append(again, ran[i])
	}
	return again
}
