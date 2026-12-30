package dice

import "maps"

// GroupedClosure shares a validation across declarations with identical
// requirements. It retains the first member of each group
// in dependency order. Each validation owns its answers.
type GroupedClosure[K, G comparable] struct {
	closure         Closure[K]
	representatives []int
}

// Retain records a closed selection and the first accepted member of
// each group in one pass. For a new group, first equals i.
func (c *GroupedClosure[K, G]) Retain(g *Topology[K], group func(int) G, accept func(i, first int) bool) {
	firsts := make(map[G]int)
	var reps []int
	closure := g.Retain(func(i int) bool {
		id := group(i)
		first, seen := firsts[id]
		if !seen {
			first = i
		}
		if !accept(i, first) {
			return false
		}
		if !seen {
			firsts[id] = i
			reps = append(reps, i)
		}
		return true
	})
	*c = GroupedClosure[K, G]{closure: closure, representatives: reps}
}

func (c GroupedClosure[K, G]) Order() []int    { return c.closure.Order() }
func (c GroupedClosure[K, G]) Index(i int) int { return c.closure.Index(i) }

// Validate checks a group only once, at its first surviving member. A
// negative answer removes the group and its consumers. Errors abort the
// attempt without returning a partial selection.
func (c GroupedClosure[K, G]) Validate(direct map[int]bool, group func(int) G, check func(int) (bool, error)) ([]int, []int, error) {
	order, intact := c.closure.Unaffected(direct, c.representatives)
	if len(order) == 0 {
		return nil, nil, nil
	}
	// With all representatives present, no per-node work is needed until
	// a check fails. Preserve the checks already made if that happens.
	var reps []int
	known := make(map[G]bool)
	if intact {
		for j, i := range c.representatives {
			ok, err := check(i)
			if err != nil {
				return nil, nil, err
			}
			if !ok {
				reps = append(reps, c.representatives[:j]...)
				for _, k := range reps {
					known[group(k)] = true
				}
				known[group(i)] = false
				break
			}
		}
		if len(known) == 0 {
			return order, c.representatives, nil
		}
	}
	blocked := make(map[int]bool)
	kept := order
	for j, i := range order {
		accept := len(blocked) == 0 || c.closure.graph.DependenciesMatch(i, func(k int) bool { return !blocked[k] })
		if accept {
			id := group(i)
			ok, seen := known[id]
			if !seen {
				var err error
				ok, err = check(i)
				if err != nil {
					return nil, nil, err
				}
				known[id] = ok
			}
			accept = ok
			if ok && !seen {
				reps = append(reps, i)
				// Every retained requirement has passed. The remaining
				// members use those same requirements.
				if len(reps) == len(c.representatives) {
					return order, reps, nil
				}
			}
		}
		if !accept {
			if len(blocked) == 0 {
				kept = make([]int, j, len(order))
				copy(kept, order[:j])
			}
			blocked[i] = true
		} else if len(blocked) > 0 {
			kept = append(kept, i)
		}
	}
	return kept, reps, nil
}

// Prune removes invalid answers and their consumers from a validated order.
// Missing positions index the attempt's answers, not the retained closure.
// The caller owns answers, which are compacted in place. Order stays immutable.
func Prune[K, G comparable, V any](c GroupedClosure[K, G], order []int, answers []V, missing []int) ([]int, []V) {
	if len(missing) == 0 {
		return order, answers
	}
	direct := make(map[int]bool, len(missing))
	for _, offset := range missing {
		direct[order[offset]] = true
	}
	if len(direct) == len(order) {
		clear(answers)
		return nil, nil
	}
	removed, _ := c.closure.exclude(direct)
	kept := make([]int, 0, len(order)-len(direct))
	for j, i := range order {
		if !removed.contains(c.Index(i)) {
			answers[len(kept)] = answers[j]
			kept = append(kept, i)
		}
	}
	clear(answers[len(kept):])
	return kept, answers[:len(kept)]
}

// Revalidate selects a dependency-closed set from one immutable snapshot.
// Missing offsets refer to retained answers. Pin obtains the current values
// together and reports late losses relative to that smaller selection.
// Witnesses prove group checks even if the corresponding answer was lost.
func Revalidate[K, G comparable, V any, S ~[]V](c GroupedClosure[K, G], direct map[int]bool, missing []int, group func(int) G, check func(int) (bool, error), pin func(int, func(int) int) (S, []int)) ([]int, S, []int, error) {
	if len(missing) > 0 {
		changed := make(map[int]bool, len(missing)+len(direct))
		maps.Copy(changed, direct)
		for _, offset := range missing {
			changed[c.Order()[offset]] = true
		}
		direct = changed
	}
	order, witnesses, err := c.Validate(direct, group, check)
	if err != nil || len(order) == 0 {
		return nil, nil, nil, err
	}
	var position func(int) int
	if len(order) != len(c.Order()) {
		position = func(j int) int { return c.Index(order[j]) }
	}
	answers, lost := pin(len(order), position)
	if len(answers) != len(order) {
		return nil, nil, nil, nil
	}
	kept, hits := Prune(c, order, answers, lost)
	if len(kept) == 0 {
		return nil, nil, nil, nil
	}
	return kept, hits, witnesses, nil
}
