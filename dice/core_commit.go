// Copyright (c) Meta Platforms, Inc. and affiliates.
// Adapted from Buck2 903bfd7a61 dice/dice_core/src/{commit,ids,state}.rs
// under the MIT license in compare/LICENSE-MIT.

package dice

import (
	"slices"
	"sync/atomic"
)

// A certificate can be presented to another state. Noninitial tokens
// must therefore be unique across states as well as across branches.
var nextEpsilon atomic.Uint64

// A nonzero revision asserts an input. Zero dirties a computed key.
type coreChange[K comparable] struct {
	key      K
	revision uint64
}

func (s *coreState[K]) commit(b int, changes ...coreChange[K]) coreVersion {
	return s.commitWith(b, changes, nil)
}

// Resident snapshots retain closed candidates and their indexed reads.
// They supply that index to the same closure walk used by historical branches.
type visitUsers[K comparable] func(K, func(K))

func (s *coreState[K]) commitWith(b int, changes []coreChange[K], users visitUsers[K]) coreVersion {
	head := s.head(b)
	branch := s.branches[b]
	// Check the whole commit before writing any history.
	seen := make(map[K]bool, len(changes))
	for _, change := range changes {
		k := change.key
		if seen[k] {
			panic("dice: key appears twice in one commit")
		}
		seen[k] = true
		asserted, computed := s.asserted[k], s.computed[k]
		if s.resident {
			// An edit that changes roles has already retired the old
			// binding. Only local entries can conflict with the new role.
			asserted = len(branch.assertions[k]) != 0
			computed = branch.claims[k] != nil || len(branch.dirties[k]) != 0
		}
		if change.revision == 0 && asserted {
			panic("dice: asserted key cannot be dirtied")
		}
		if change.revision != 0 && computed {
			panic("dice: key asserted after being certified or dirtied")
		}
	}
	next := head.seq + 1
	queue := make([]K, 0, len(changes))
	for _, change := range changes {
		k := change.key
		if change.revision == 0 {
			if !s.resident {
				s.ensureSlot(k, b)
				s.computed[k] = true
			}
			epsilon := nextEpsilon.Add(1)
			if epsilon == 0 {
				panic("dice: epsilon overflow")
			}
			if s.resident {
				branch.dirties[k] = nil
			}
			branch.dirties[k] = append(branch.dirties[k], coreEntry{next, epsilon})
		} else {
			if s.validAt(k, head) == change.revision {
				delete(seen, k)
				continue
			}
			if s.resident {
				branch.assertions[k] = nil
			} else {
				s.asserted[k] = true
			}
			branch.assertions[k] = append(branch.assertions[k], coreEntry{next, change.revision})
		}
		queue = append(queue, k)
	}
	if len(queue) == 0 {
		return head
	}

	return s.closeKeys(b, queue, seen, users)
}

func (s *coreState[K]) closeKeys(b int, queue []K, seen map[K]bool, users visitUsers[K]) coreVersion {
	branch := s.branches[b]
	next := branch.head + 1
	// Close on discovery. A local closed claim is no longer attached,
	// even while the branch head still names the preceding version.
	// That makes the claim itself the visited marker for resident reads.
	affected := make(map[K]bool)
	closeClaim := func(k K) bool {
		c := s.attached(k, b)
		if c == nil {
			return false
		}
		from := branch.first
		if branch.claims[k] != nil {
			from = c.window.from
		}
		s.setClaim(k, b, &coreClaim[K]{c.cert, coreWindow{from, next}})
		if users == nil {
			// Historical branches also maintain exact reverse edges.
			seen[k] = true
			for _, dep := range c.cert.deps {
				if !seen[dep.key] {
					affected[dep.key] = true
				}
			}
		}
		return true
	}
	// Seeds include asserted inputs, which have no claim of their own.
	for _, k := range queue {
		closeClaim(k)
	}
	enqueue := func(user K) {
		if closeClaim(user) {
			queue = append(queue, user)
		}
	}
	for i := 0; i < len(queue); i++ {
		k := queue[i]
		if users != nil {
			users(k, enqueue)
			continue
		}
		for _, user := range branch.rdeps[k] {
			enqueue(user)
		}
		delete(branch.rdeps, k)
	}
	// Each untouched premise loses only the edges to closed dependents.
	for k := range affected {
		users := slices.DeleteFunc(branch.rdeps[k], func(user K) bool { return seen[user] })
		if len(users) == 0 {
			delete(branch.rdeps, k)
		} else {
			branch.rdeps[k] = users
		}
	}
	branch.head = next
	return s.head(b)
}

// take forgets answers on all branches. Key roles and both kinds of
// input history survive, even if no claim remains for a computed key.
func (s *coreState[K]) take() coreVersion {
	for _, branch := range s.branches {
		clear(branch.claims)
		clear(branch.closed)
		clear(branch.rdeps)
		branch.head++
	}
	for k, order := range s.slots {
		order = slices.DeleteFunc(order, func(b int) bool { return len(s.branches[b].dirties[k]) == 0 })
		if len(order) == 0 || len(order) == 1 && order[0] == 0 {
			delete(s.slots, k)
		} else {
			s.slots[k] = order
		}
	}
	return s.head(0)
}

// Count each owning claim, including closed copies on child branches.
func (s *coreState[K]) pinned(k K) []*coreCert[K] {
	var pins []*coreCert[K]
	for _, b := range s.slotOrder(k) {
		if c := s.branches[b].claims[k]; c != nil && c.cert != nil {
			pins = append(pins, c.cert)
		}
	}
	return pins
}
