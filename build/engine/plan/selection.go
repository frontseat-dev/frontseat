package plan

import (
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
	return d.index.readers(s.actions, files, func(i int) (int, bool) {
		return position(s.actions[i].Label)
	}, checks)
}
