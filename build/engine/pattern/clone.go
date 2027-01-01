package pattern

import "slices"

// CloneSelections gives a caller its own nested pattern scopes.
func CloneSelections(selections []Selection) []Selection {
	out := slices.Clone(selections)
	for i, selection := range out {
		out[i] = slices.Clone(selection)
		for j, scope := range out[i] {
			out[i][j] = slices.Clone(scope)
		}
	}
	return out
}

type groupCopy struct {
	scopes   Selection
	patterns []string
}

func (c *groupCopy) strings(src []string) []string {
	if len(src) == 0 {
		return slices.Clone(src)
	}
	dst := c.patterns[:len(src):len(src)]
	c.patterns = c.patterns[len(src):]
	copy(dst, src)
	return dst
}

func (c *groupCopy) selection(src Selection) Selection {
	if len(src) == 0 {
		return slices.Clone(src)
	}
	dst := c.scopes[:len(src):len(src)]
	c.scopes = c.scopes[len(src):]
	for i, s := range src {
		dst[i] = c.strings(s)
	}
	return dst
}

// CloneGroups gives each group its own storage. Limit the capacity of
// every subslice so appending to one never overwrites its neighbour.
func CloneGroups(groups []Group) []Group {
	out := slices.Clone(groups)
	for i := range out {
		g := &out[i]
		n, m := 0, len(g.Patterns)
		count := func(sel Selection) {
			n += len(sel)
			for _, s := range sel {
				m += len(s)
			}
		}
		for _, sel := range g.Generated {
			count(sel)
		}
		for _, t := range g.Takings {
			count(t.Within)
			m += len(t.Excerpted) + len(t.Placeholders)
		}
		c := groupCopy{make(Selection, n), make([]string, m)}
		g.Patterns = c.strings(g.Patterns)
		g.Generated = slices.Clone(g.Generated)
		for j, sel := range g.Generated {
			g.Generated[j] = c.selection(sel)
		}
		g.Takings = slices.Clone(g.Takings)
		for j, t := range g.Takings {
			g.Takings[j] = Taking{Within: c.selection(t.Within), Excerpted: c.strings(t.Excerpted), Placeholders: c.strings(t.Placeholders)}
		}
	}
	return out
}
