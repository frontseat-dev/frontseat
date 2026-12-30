package evaluate

import (
	"context"

	"github.com/frontseat-dev/frontseat/build/engine/plan"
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
		inputs, err := plan.IndexRoots(k.ran, k.needed)
		if err != nil {
			return evaluationChanges{again: k.ran, full: true}
		}
		k.inputs = inputs
	}
	again := k.inputs.Affected(ctx, s, files, k.ran, k.needed, k.projections)
	return evaluationChanges{again: again, files: files}
}
