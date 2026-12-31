// Adapted from Buck2 903bfd7a61, dice_core crate, fork.rs.
// Copyright (c) Meta Platforms, Inc. and affiliates. See compare/LICENSE-MIT.
package dice

// fork inherits the parent's world at from. Claims closed since that point
// need a support check: a premise's slot may now hold a different trace.
func (s *coreState[K]) fork(from coreVersion) int {
	parent := s.branches[from.branch]
	if from.seq < parent.first || from.seq > parent.head {
		panic("dice: fork point is not a version of the parent branch")
	}
	id := len(s.branches)
	child := newCoreBranch[K](1)
	child.parent = from
	s.branches = append(s.branches, child)
	parent.children = append(parent.children, id)

	candidates := make(map[K]bool, len(parent.closed))
	for k := range parent.closed {
		candidates[k] = true
	}
	for _, users := range parent.rdeps {
		for _, k := range users {
			candidates[k] = true
		}
	}
	closed := make(map[K]*coreCert[K])
	for k := range candidates {
		claim, owner := s.nearest(k, from)
		if claim == nil || !claim.window.contains(owner.seq) {
			continue
		}
		if owner.branch == from.branch && claim.window.until != 0 {
			closed[k] = claim.cert
		} else {
			s.registerEdges(id, claim.cert)
		}
	}
	// Resolve support from the leaves upward. A cycle cannot prove its
	// own validity, so anything left over gets a shadow on the child.
	pending := make(map[K]int)
	waiters := make(map[K][]K)
	var ready []K
candidate:
	for k, c := range closed {
		if s.epsilon(k, from) != c.epsilon {
			continue
		}
		waits := 0
		for _, p := range c.deps {
			if s.validAt(p.key, from) != p.revision {
				continue candidate
			}
			if closed[p.key] != nil {
				waits++
				waiters[p.key] = append(waiters[p.key], k)
			}
		}
		if waits == 0 {
			ready = append(ready, k)
		} else {
			pending[k] = waits
		}
	}
	for len(ready) > 0 {
		k := ready[len(ready)-1]
		ready = ready[:len(ready)-1]
		s.registerEdges(id, closed[k])
		delete(closed, k)
		for _, user := range waiters[k] {
			if pending[user] > 0 {
				pending[user]--
				if pending[user] == 0 {
					ready = append(ready, user)
				}
			}
		}
	}
	for k, c := range closed {
		s.setClaim(k, id, &coreClaim[K]{cert: c, window: coreWindow{child.first, child.first}})
	}
	return id
}
