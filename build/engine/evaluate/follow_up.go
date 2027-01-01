package evaluate

import (
	"slices"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
)

type selectionFilter func(needed, asked []plan.Action) ([]plan.Action, error)

// Check before validating a retained plan. Validation itself could run an
// evaluation whose consumer is absent from this request. A caller's filter
// can capture arbitrary rule choices, so its previous result cannot attest
// to a new selection.
func (k *keptPlanning) matches(mode planningMode, targets, only []string) bool {
	return !k.conditional || (!k.filtered && mode.filter == nil && k.kind == mode.kind &&
		slices.Equal(k.targets, targets) && slices.Equal(k.only, only))
}

// Activate after ordinary planning and provider expansion settle. A result
// can introduce another consumer, so run the regular bounded loop again.
func (p *planner) activate() (bool, error) {
	if p.active == nil {
		return false, nil
	}
	var selected map[model.Label]bool
	again := false
	for _, evaluation := range p.out.Evaluations {
		names := evaluation.Declared.GetEvaluate().GetWhenSelected()
		if len(names) == 0 || p.active[evaluation.Label] {
			continue
		}
		if selected == nil {
			closure, err := p.consumers()
			if err != nil || len(closure) == 0 {
				return false, err
			}
			selected = make(map[model.Label]bool, len(closure))
			for _, action := range closure {
				selected[action.Label] = true
			}
		}
		consumer := evaluation.Label
		for _, name := range names {
			consumer.Name = name
			if selected[consumer] {
				p.active[evaluation.Label] = true
				again = true
				break
			}
		}
	}
	return again, nil
}

func (p *planner) consumers() ([]plan.Action, error) {
	e := p.out
	switch p.mode.kind {
	case projectProgram:
		selected, err := e.program(p.targets[0])
		return selected.Needed, err
	case projectPlan, projectUntested, projectGenerating:
	default:
		return nil, nil
	}
	if p.mode.selects {
		if err := e.ReachesUnplanned(p.targets); err != nil {
			return nil, err
		}
	}
	needed, asked, err := plan.Of(e.Actions, e.Entities, p.targets, p.only)
	if err != nil {
		return nil, err
	}
	switch p.mode.kind {
	case projectUntested:
		needed, _, err = plan.Untested(needed, asked)
		if err == nil && len(p.only) == 0 {
			needed, err = plan.Verifying(e.Actions, needed)
		}
	case projectGenerating:
		// Generating returns the plan and lets its caller diagnose an
		// unplanned target before it reports a lack of generators.
		if e.PointsAtUnplanned(p.targets) != nil {
			return nil, nil
		}
		needed, _, err = plan.Generators(needed, asked, p.targets)
		if _, none := err.(*plan.NoGenerators); none {
			return nil, nil
		}
	case projectPlan:
		if p.mode.filter != nil {
			return p.mode.filter(needed, asked)
		}
	}
	return needed, err
}
