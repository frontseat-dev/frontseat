package pluginhost

import (
	"fmt"
	"slices"

	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
)

// ResolveInputs expands named input sets after applying the shared cycle checks.
func ResolveInputs(inputs []*pluginv1.Input, sets map[string][]*pluginv1.Input) ([]*pluginv1.Input, error) {
	return resolve(inputs, sets, nil)
}

// GeneratedInputs retains the selections that explicitly accept generated
// source. Their union is intersected with the final resolved input patterns;
// sibling snapshot-only selections never widen it.
func GeneratedInputs(inputs []*pluginv1.Input, sets map[string]*pluginv1.InputSet) ([]pattern.Selection, error) {
	raw := make(map[string][]*pluginv1.Input, len(sets))
	for name, set := range sets {
		raw[name] = set.GetInputs()
	}
	if _, err := ResolveInputs(inputs, raw); err != nil {
		return nil, err
	}
	var selections []pattern.Selection
	var visit func([]*pluginv1.Input, pattern.Selection) error
	visit = func(inputs []*pluginv1.Input, enclosing pattern.Selection) error {
		for _, input := range inputs {
			name := input.GetInputSet()
			if name == "" {
				continue
			}
			set := sets[name]
			scopes, err := within(set, raw, enclosing)
			if err != nil {
				return err
			}
			if set.GetAcceptsGenerated() {
				selections = append(selections, scopes)
			} else if err := visit(set.GetInputs(), scopes); err != nil {
				return err
			}
		}
		return nil
	}
	err := visit(inputs, nil)
	return selections, err
}

// within is what a set selects, within the selections that enclose it.
func within(set *pluginv1.InputSet, raw map[string][]*pluginv1.Input, enclosing pattern.Selection) (pattern.Selection, error) {
	resolved, err := ResolveInputs(set.GetInputs(), raw)
	if err != nil {
		return nil, err
	}
	patterns, _ := SplitInputs(resolved)
	return append(slices.Clone(enclosing), patterns), nil
}

// resolve replaces input-set selections with their contents, preserving the
// kinds of every other input. Source patterns never become references.
func resolve(inputs []*pluginv1.Input, sets map[string][]*pluginv1.Input, within []string) ([]*pluginv1.Input, error) {
	var out []*pluginv1.Input
	for _, input := range inputs {
		_, isSet := input.GetKind().(*pluginv1.Input_InputSet)
		if !isSet {
			out = append(out, input)
			continue
		}
		name := input.GetInputSet()
		set, declared := sets[name]
		if !declared {
			return nil, fmt.Errorf("it reads the input set %q, which its project does not declare", name)
		}
		if slices.Contains(within, name) {
			return nil, fmt.Errorf("the input set %q reads itself", name)
		}
		resolved, err := resolve(set, sets, append(within, name))
		if err != nil {
			return nil, err
		}
		out = append(out, resolved...)
	}
	return out, nil
}

// Dependencies are the dependency selections in an action's one input list.
func Dependencies(inputs []*pluginv1.Input) []*pluginv1.DependencyInput {
	var dependencies []*pluginv1.DependencyInput
	for _, input := range inputs {
		if dependency := input.GetDependency(); dependency != nil {
			dependencies = append(dependencies, dependency)
		}
	}
	return dependencies
}

// Takings is how an action's inputs take the files they select: each
// selection, within the sets that enclose it, and what of it a set says
// it takes as the file's excerpt (InputSet.excerpted), where a set does.
// It is nothing where no set the inputs read excerpts, so that what
// takes nothing as an excerpt costs nothing more. The inputs are ones
// that resolve over the sets (ResolveInputs, given the sets' inputs as
// raw), which refuses sets that read each other.
func Takings(inputs []*pluginv1.Input, sets map[string]*pluginv1.InputSet, raw map[string][]*pluginv1.Input) ([]pattern.Taking, error) {
	// Whether a set, or one it reads, excerpts: asked no deeper than
	// there are sets, so that it ends whatever the sets are.
	var excerpts func(name string, depth int) bool
	excerpts = func(name string, depth int) bool {
		set := sets[name]
		if len(set.GetExcerpted())+len(set.GetPlaceholders()) > 0 {
			return true
		}
		for _, input := range set.GetInputs() {
			if nested := input.GetInputSet(); nested != "" && depth < len(sets) && excerpts(nested, depth+1) {
				return true
			}
		}
		return false
	}
	some := false
	for _, input := range inputs {
		if name := input.GetInputSet(); name != "" && excerpts(name, 0) {
			some = true
		}
	}
	if !some {
		return nil, nil
	}
	var takings []pattern.Taking
	var visit func([]*pluginv1.Input, pattern.Selection) error
	visit = func(inputs []*pluginv1.Input, enclosing pattern.Selection) error {
		var bare []*pluginv1.Input
		for _, input := range inputs {
			name := input.GetInputSet()
			if name == "" {
				bare = append(bare, input)
				continue
			}
			set := sets[name]
			scopes, err := within(set, raw, enclosing)
			if err != nil {
				return err
			}
			switch {
			case len(set.GetExcerpted())+len(set.GetPlaceholders()) > 0:
				takings = append(takings, pattern.Taking{Within: scopes, Excerpted: set.GetExcerpted(), Placeholders: set.GetPlaceholders()})
			case excerpts(name, 0):
				if err := visit(set.GetInputs(), scopes); err != nil {
					return err
				}
			default:
				takings = append(takings, pattern.Taking{Within: scopes})
			}
		}
		if patterns, _ := SplitInputs(bare); len(patterns) > 0 {
			takings = append(takings, pattern.Taking{Within: append(slices.Clone(enclosing), patterns)})
		}
		return nil
	}
	err := visit(inputs, nil)
	return takings, err
}
