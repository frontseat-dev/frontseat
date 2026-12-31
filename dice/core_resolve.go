// Adapted from Buck2 903bfd7a61, dice_core/src/{state,slot,resolve}.rs.
// Copyright (c) Meta Platforms, Inc. and affiliates. See compare/LICENSE-MIT.
package dice

import (
	"slices"
	"sort"
)

// Sequences are branch-local. Zero denotes an absent parent, unknown
// revision, open interval end or the initial untracked input (epsilon).
type coreVersion struct {
	branch int
	seq    uint64
}

type coreWindow struct{ from, until uint64 }

func (w coreWindow) contains(seq uint64) bool {
	return w.from != 0 && seq >= w.from && (w.until == 0 || seq < w.until)
}

type corePremise[K comparable] struct {
	key      K
	revision uint64
}

// A certificate records one computation. Its immutable premises may
// support different windows on different branches.
type coreCert[K comparable] struct {
	key      K
	revision uint64
	deps     []corePremise[K]
	epsilon  uint64
}

type coreClaim[K comparable] struct {
	cert   *coreCert[K]
	window coreWindow
}

type coreEntry struct{ seq, revision uint64 }

type coreBranch[K comparable] struct {
	parent              coreVersion
	children            []int
	first, head         uint64
	claims              map[K]*coreClaim[K]
	assertions, dirties map[K][]coreEntry
	rdeps               map[K][]K
	closed              map[K]bool
	retired             map[K]bool // a resident key was removed or rebound on this branch
}

type coreState[K comparable] struct {
	branches           []*coreBranch[K]
	asserted, computed map[K]bool
	slots              map[K][]int
	resident           bool // only the current tip can be written
	unobserved         bool // an explicit force may have no resident value
}

func newCoreState[K comparable]() *coreState[K] {
	return &coreState[K]{branches: []*coreBranch[K]{newCoreBranch[K](1)}, asserted: make(map[K]bool), computed: make(map[K]bool)}
}

func newCoreBranch[K comparable](first uint64) *coreBranch[K] {
	return &coreBranch[K]{first: first, head: first, claims: make(map[K]*coreClaim[K]), assertions: make(map[K][]coreEntry), dirties: make(map[K][]coreEntry), rdeps: make(map[K][]K), closed: make(map[K]bool)}
}

func (s *coreState[K]) head(b int) coreVersion { return coreVersion{b, s.branches[b].head} }

// Buck2 considers slots in creation order. A dirty or a claim creates
// the slot, whichever happens first. Root-only keys need no index.
func (s *coreState[K]) ensureSlot(k K, b int) {
	order := s.slots[k]
	if len(order) == 0 {
		if b == 0 {
			return
		}
		if s.slots == nil {
			s.slots = make(map[K][]int)
		}
		root := s.branches[0]
		if root.claims[k] != nil || len(root.dirties[k]) != 0 {
			order = []int{0}
		}
	}
	if !slices.Contains(order, b) {
		s.slots[k] = append(order, b)
	}
}

func (s *coreState[K]) slotOrder(k K) []int {
	if order := s.slots[k]; len(order) > 0 {
		return order
	}
	return []int{0}
}

func (s *coreState[K]) setClaim(k K, b int, c *coreClaim[K]) {
	br := s.branches[b]
	if c == nil {
		delete(br.claims, k)
	} else {
		br.claims[k] = c
	}
	if s.resident {
		return
	}
	if c != nil {
		s.ensureSlot(k, b)
		s.computed[k] = true
	}
	if c != nil && c.window.from < c.window.until {
		br.closed[k] = true
	} else {
		delete(br.closed, k)
	}
}

func (s *coreState[K]) registerEdges(b int, c *coreCert[K]) {
	edges := s.branches[b].rdeps
	if edges == nil {
		return
	} // A resident branch indexes reads alongside its values.
	for _, d := range c.deps {
		edges[d.key] = append(edges[d.key], c.key)
	}
}

func (s *coreState[K]) historyAt(k K, v coreVersion, dirty bool) uint64 {
	for v.seq != 0 {
		br := s.branches[v.branch]
		h := br.assertions
		if dirty {
			h = br.dirties
		}
		entries := h[k]
		i := sort.Search(len(entries), func(i int) bool { return entries[i].seq > v.seq })
		if i > 0 {
			return entries[i-1].revision
		}
		if br.retired[k] {
			break
		}
		v = br.parent
	}
	return 0
}

func (s *coreState[K]) epsilon(k K, v coreVersion) uint64 { return s.historyAt(k, v, true) }

// Stop at the nearest claim even when its window is empty. Such a
// shadow prevents a newly installed ancestor from changing a child.
func (s *coreState[K]) nearest(k K, v coreVersion) (*coreClaim[K], coreVersion) {
	for v.seq != 0 {
		br := s.branches[v.branch]
		if c := br.claims[k]; c != nil {
			return c, v
		}
		if br.retired[k] {
			break
		}
		v = br.parent
	}
	return nil, coreVersion{branch: -1}
}

func (s *coreState[K]) resolveClaim(k K, v coreVersion) (*coreClaim[K], int) {
	c, owner := s.nearest(k, v)
	return c, owner.branch
}

func (s *coreState[K]) claimAt(k K, v coreVersion) *coreClaim[K] {
	c, owner := s.nearest(k, v)
	if c != nil && c.window.contains(owner.seq) {
		return c
	}
	return nil
}

func (s *coreState[K]) validAt(k K, v coreVersion) uint64 {
	if s.asserted[k] {
		return s.historyAt(k, v, false)
	}
	if c, owner := s.nearest(k, v); c != nil {
		if c.window.contains(owner.seq) {
			return c.cert.revision
		}
		return 0
	}
	if s.resident {
		return s.historyAt(k, v, false)
	}
	return 0
}

func (s *coreState[K]) rawCandidate(k K, v coreVersion) *coreCert[K] {
	if s.asserted[k] {
		return nil
	}
	c, owner := s.nearest(k, v)
	if c != nil && c.window.contains(owner.seq) {
		return nil
	}
	if c == nil && !s.resident {
		for _, b := range s.slotOrder(k) {
			if c = s.branches[b].claims[k]; c != nil {
				break
			}
		}
	}
	if c != nil {
		return c.cert
	}
	return nil
}

func (s *coreState[K]) candidateAt(k K, v coreVersion) *coreCert[K] {
	c := s.rawCandidate(k, v)
	if c != nil && c.epsilon == s.epsilon(k, v) {
		return c
	}
	return nil
}

func (s *coreState[K]) attached(k K, b int) *coreClaim[K] {
	c, owner := s.nearest(k, s.head(b))
	if c == nil || !c.window.contains(owner.seq) || (owner.branch == b && c.window.until != 0) {
		return nil
	}
	return c
}

func (s *coreState[K]) localWindow(k K, b int) coreWindow {
	br := s.branches[b]
	if c := br.claims[k]; c != nil {
		return c.window
	}
	if s.claimAt(k, br.parent) != nil {
		return coreWindow{from: br.first}
	}
	return coreWindow{br.first, br.first}
}
