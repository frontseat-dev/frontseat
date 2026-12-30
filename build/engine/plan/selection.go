package plan

import (
	"context"
	"sync"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/common/record"
	"github.com/frontseat-dev/frontseat/dice"
)

// CheckedActions belongs to one immutable evaluation. Only its owner
// can select the original actions. Requests receive their own copies and
// an opaque Selection for filtering and staging.
type CheckedActions struct {
	actions []Action
	graph   *dice.Topology[model.Label]
	inputs  *DefinitionInputs
}

// DefinitionInputs identifies the checked set without retaining its
// action payloads. The path index is needed only after a localized edit.
type DefinitionInputs struct {
	once  sync.Once
	index *InputIndex
}

func NewCheckedActions(actions []Action) (*CheckedActions, error) {
	graph, err := checkedGraph(actions)
	if err != nil {
		return nil, err
	}
	return &CheckedActions{actions: actions, graph: graph, inputs: new(DefinitionInputs)}, nil
}

func (c *CheckedActions) Of(entities []record.Located, targets, only []string) ([]Action, []Action, error) {
	asked, err := Pointed(c.actions, entities, targets, only)
	if err != nil {
		return nil, nil, err
	}
	return selected(c.graph, c.actions, asked), asked, nil
}

// Each target selection needs its own filtered order.
func (c *CheckedActions) Selection() *Selection {
	return &Selection{actions: c.actions, inputs: c.inputs}
}

func (s *Selection) Inputs() *DefinitionInputs { return s.inputs }

// Readers translates positions in the declaration set to this run's
// schedule. Test filtering and target selection can change both order
// and membership without changing the definitions. A projection can
// defer the decision for a matched path by returning false.
func (s *Selection) Readers(files Changes, position func(model.Label) (int, bool), checks ReaderChecks) map[int]bool {
	d := s.inputs
	d.once.Do(func() { d.index = IndexInputs(s.actions) })
	return d.index.readers(declarations{roots: s.actions}, files, func(i int) (int, bool) {
		return position(s.actions[i].Label)
	}, checks)
}

// Versions and Latest keep publication of a selection's derived values
// in the same order as the requests admitted by evaluation.
type Versions = dice.Versions
type Latest[T any] = dice.Latest[T]

// RootInputs indexes the same declarations in the same order for both
// file selection and dependency traversal. The caller owns the actions.
type RootInputs struct {
	graph *dice.Topology[model.Label]
	index *InputIndex
	once  sync.Once
	batch func() ProjectionBatch
}

func IndexRoots(roots, prerequisites []Action) (*RootInputs, error) {
	graph, err := Dependencies(roots, prerequisites)
	if err != nil {
		return nil, err
	}
	return &RootInputs{graph: graph, index: indexInputs(declarations{roots, prerequisites})}, nil
}

// ProjectionCheck holds evidence from staging. All roots of one selection
// share a comparison, so a plugin sees a changed file only once.
type ProjectionCheck interface {
	NewComparison() func() ProjectionBatch
}

type ProjectionChecks map[model.Label]ProjectionCheck

// ProjectionBatch collects only the paths the reader index matched.
// Record returns false for full inputs, which invalidate the root directly.
type ProjectionBatch interface {
	Record(int, *Action, ProjectionCheck, string, string) bool
	Resolve(context.Context, InputSource, map[int]bool) map[int]bool
}

func (in *RootInputs) Affected(ctx context.Context, src InputSource, files Changes, roots, prerequisites []Action, checks ProjectionChecks) []Action {
	var batch ProjectionBatch
	direct := in.index.readers(declarations{roots, prerequisites}, files, nil, ReaderChecks{
		Changed: func(i int, repo, name string) bool {
			if i >= len(roots) {
				return true
			}
			check := checks[roots[i].Label]
			if check == nil {
				return true
			}
			if batch == nil {
				in.once.Do(func() { in.batch = check.NewComparison() })
				batch = in.batch()
			}
			return !batch.Record(i, &roots[i], check, repo, name)
		},
	})
	if batch != nil {
		direct = batch.Resolve(ctx, src, direct)
	}
	var again []Action
	for _, i := range in.graph.AffectedRoots(direct, len(roots)) {
		again = append(again, roots[i])
	}
	return again
}
