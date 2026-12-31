// Adapted from Buck2 903bfd7a61, dice_core crate, write.rs.
// Copyright (c) Meta Platforms, Inc. and affiliates. See compare/LICENSE-MIT.
package dice

import "slices"

func sameTrace[K comparable](a, b *coreCert[K]) bool {
	return a == b || a.key == b.key && a.revision == b.revision && a.epsilon == b.epsilon && slices.Equal(a.deps, b.deps)
}

// write visits ancestors first. Only branches that receive a local claim
// are in the result. A child that inherits by edges alone is omitted.
func (s *coreState[K]) write(c *coreCert[K]) []int {
	if s.asserted[c.key] {
		panic("dice: a key cannot be both asserted and certified")
	}
	var installed []int
	for b, branch := range s.branches {
		if s.attached(c.key, b) != nil {
			continue
		}
		cover := s.cover(b, c)
		if len(cover) == 0 {
			continue
		}
		window := cover[len(cover)-1]
		// An open window reaches further than every closed window. An
		// existing open claim was already skipped by attached.
		if old := branch.claims[c.key]; old != nil && window.until != 0 && old.window.until >= window.until {
			continue
		}
		s.installClaim(b, &coreClaim[K]{cert: c, window: window})
		installed = append(installed, b)
	}
	return installed
}

func (s *coreState[K]) installClaim(b int, next *coreClaim[K]) {
	type cascade struct {
		child               int
		previous, candidate *coreCert[K]
	}
	k := next.cert.key
	// Decide all obligations against the pre-installation state. Installing
	// a shadow on one sibling may affect candidate selection on another.
	var pending []cascade
	for _, child := range s.branches[b].children {
		branch := s.branches[child]
		if branch.claims[k] != nil {
			continue
		}
		at := branch.parent
		covered := next.window.contains(at.seq)
		if old := s.claimAt(k, at); old != nil {
			if !covered || !sameTrace(old.cert, next.cert) {
				pending = append(pending, cascade{child: child, previous: old.cert})
			}
		} else if covered {
			pending = append(pending, cascade{child: child, candidate: s.rawCandidate(k, at)})
		}
	}
	for _, p := range pending {
		if p.previous != nil {
			// The old trace already owns reverse edges on this child.
			s.setClaim(k, p.child, &coreClaim[K]{cert: p.previous, window: coreWindow{from: s.branches[p.child].first}})
		} else {
			s.fillOrShadow(p.child, next.cert, p.candidate)
		}
	}
	if next.window.until == 0 {
		s.registerEdges(b, next.cert)
	}
	s.setClaim(k, b, next)
}

// A fully supported trace needs only reverse edges on an inheriting branch.
// Otherwise block inheritance until write considers that branch's own cover.
func (s *coreState[K]) fillOrShadow(child int, c, candidate *coreCert[K]) {
	branch := s.branches[child]
	cover := s.cover(child, c)
	if len(cover) != 1 || cover[0] != (coreWindow{from: branch.first}) {
		if candidate == nil {
			candidate = c
		}
		s.setClaim(c.key, child, &coreClaim[K]{cert: candidate, window: coreWindow{branch.first, branch.first}})
		return
	}
	s.registerEdges(child, c)
	for _, grandchild := range branch.children {
		if s.branches[grandchild].claims[c.key] == nil {
			s.fillOrShadow(grandchild, c, candidate)
		}
	}
}
