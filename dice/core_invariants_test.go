// Adapted from Buck2 903bfd7a61, dice_core/src/{tests,invariants}.rs.
// Copyright (c) Meta Platforms, Inc. and affiliates. See compare/LICENSE-MIT.
package dice

import (
	"fmt"
	"maps"
	"slices"
	"testing"
)

// Like Buck2's StateExt, every successful mutation checks the resulting
// state before a later operation can hide a broken intermediate state.
type checkedCore struct {
	*coreState[int]
	t *testing.T
}

func newCheckedCore(t *testing.T) *checkedCore {
	return &checkedCore{newCoreState[int](), t}
}

func (s *checkedCore) check() {
	s.t.Helper()
	if err := checkCore(s.coreState); err != nil {
		s.t.Fatal(err)
	}
}

func (s *checkedCore) commit(b int, changes ...coreChange[int]) coreVersion {
	s.t.Helper()
	v := s.coreState.commit(b, changes...)
	s.check()
	return v
}

func (s *checkedCore) write(c *coreCert[int]) []int {
	s.t.Helper()
	branches := s.coreState.write(c)
	s.check()
	return branches
}

func (s *checkedCore) fork(from coreVersion) int {
	s.t.Helper()
	b := s.coreState.fork(from)
	s.check()
	return b
}

func (s *checkedCore) take() coreVersion {
	s.t.Helper()
	v := s.coreState.take()
	s.check()
	return v
}

// Check the branch tree before resolving inherited claims. The low-level
// state has explicit children and reverse edges, unlike resident views.
func checkCore(s *coreState[int]) error {
	for b, br := range s.branches {
		if br.first == 0 || br.first > br.head {
			return fmt.Errorf("invalid version range on branch %d", b)
		}
		if b != 0 {
			p := br.parent
			if p.branch < 0 || p.branch >= b {
				return fmt.Errorf("invalid parent %v for branch %d", p, b)
			}
			parent := s.branches[p.branch]
			if p.seq < parent.first || p.seq > parent.head || !slices.Contains(parent.children, b) {
				return fmt.Errorf("invalid fork point %v for branch %d", p, b)
			}
		} else if br.parent.seq != 0 {
			return fmt.Errorf("root has parent %v", br.parent)
		}
		for _, child := range br.children {
			if child <= b || child >= len(s.branches) || s.branches[child].parent.branch != b {
				return fmt.Errorf("invalid child %d of branch %d", child, b)
			}
		}
		if err := checkBranchSlots(s, b, br); err != nil {
			return err
		}
	}
	// A take can leave a computed key without a claim, but it keeps
	// every assertion history. An asserted role always has evidence.
	for k := range s.asserted {
		if s.computed[k] || !slices.ContainsFunc(s.branches, func(br *coreBranch[int]) bool { return len(br.assertions[k]) > 0 }) {
			return fmt.Errorf("inconsistent asserted role for key %d", k)
		}
	}
	for k, order := range s.slots {
		for i, b := range order {
			if b < 0 || b >= len(s.branches) || slices.Contains(order[:i], b) {
				return fmt.Errorf("invalid slot order %v for key %d", order, k)
			}
			br := s.branches[b]
			if br.claims[k] == nil && len(br.dirties[k]) == 0 {
				return fmt.Errorf("empty slot for key %d on branch %d", k, b)
			}
		}
	}
	for b := range s.branches {
		if err := checkAttachments(s, b); err != nil {
			return err
		}
	}
	return nil
}

func checkBranchSlots(s *coreState[int], b int, br *coreBranch[int]) error {
	for k, entries := range br.assertions {
		if !s.asserted[k] || s.computed[k] || !orderedHistory(br, entries) {
			return fmt.Errorf("invalid assertions %v for %d on branch %d", entries, k, b)
		}
	}
	for k, entries := range br.dirties {
		if s.asserted[k] || !s.computed[k] || !slices.Contains(s.slotOrder(k), b) || !orderedHistory(br, entries) {
			return fmt.Errorf("invalid dirties %v for %d on branch %d", entries, k, b)
		}
	}
	closed := make(map[int]bool)
	for k, c := range br.claims {
		if s.asserted[k] || !s.computed[k] || !slices.Contains(s.slotOrder(k), b) || c == nil || c.cert == nil || c.cert.key != k {
			return fmt.Errorf("invalid claim for %d on branch %d", k, b)
		}
		// Buck2's Revision is nonzero by construction. In Go a zero
		// premise could otherwise look supported by a missing key.
		if c.cert.revision == 0 || slices.ContainsFunc(c.cert.deps, func(d corePremise[int]) bool { return d.revision == 0 }) {
			return fmt.Errorf("zero certificate revision for %d on branch %d", k, b)
		}
		w := c.window
		if w.from < br.first || w.from > br.head || w.until != 0 && (w.until < w.from || w.until > br.head) {
			return fmt.Errorf("invalid window %v for %d on branch %d", w, k, b)
		}
		if w.until > w.from {
			closed[k] = true
		}
	}
	if !maps.Equal(closed, br.closed) {
		return fmt.Errorf("closed index on branch %d is %v, want %v", b, br.closed, closed)
	}
	return nil
}

func orderedHistory(br *coreBranch[int], entries []coreEntry) bool {
	for i, e := range entries {
		if e.revision == 0 || e.seq < br.first || e.seq > br.head || i > 0 && e.seq <= entries[i-1].seq {
			return false
		}
	}
	return len(entries) > 0
}

func checkAttachments(s *coreState[int], b int) error {
	v, br := s.head(b), s.branches[b]
	type edge struct{ dep, user int }
	want, got := make(map[edge]bool), make(map[edge]bool)
	for dep, users := range br.rdeps {
		for _, k := range users {
			got[edge{dep, k}] = true
		}
	}
	for k := range s.computed {
		c := s.attached(k, b)
		if c == nil {
			continue
		}
		if c.cert.epsilon != s.epsilon(k, v) {
			return fmt.Errorf("wrong token for %d at %v", k, v)
		}
		local := br.claims[k] == c
		if h := br.dirties[k]; local && len(h) > 0 && h[len(h)-1].seq > c.window.from {
			return fmt.Errorf("key %d spans a dirty at %v", k, v)
		}
		for _, d := range c.cert.deps {
			if s.validAt(d.key, v) != d.revision {
				return fmt.Errorf("unsupported premise %v of %d at %v", d, k, v)
			}
			if local {
				h, p := br.assertions[d.key], br.claims[d.key]
				if len(h) > 0 && h[len(h)-1].seq > c.window.from || p != nil && p.window.from > c.window.from {
					return fmt.Errorf("key %d predates premise %d at %v", k, d.key, v)
				}
			}
			want[edge{d.key, k}] = true
		}
	}
	if !maps.Equal(want, got) {
		return fmt.Errorf("reverse edges %v, want %v at %v", got, want, v)
	}
	return nil
}

// Each mutation starts from a valid graph with an inherited claim.
// The extra edge uses a key outside the generated oracle's domain.
func TestCoreInvariantViolations(t *testing.T) {
	for name, corrupt := range map[string]func(*coreState[int]){
		"extra edge":     func(s *coreState[int]) { s.branches[1].rdeps[99] = []int{1} },
		"missing edge":   func(s *coreState[int]) { delete(s.branches[1].rdeps, 0) },
		"duplicate slot": func(s *coreState[int]) { s.slots[1] = []int{0, 0} },
		"bad fork point": func(s *coreState[int]) { s.branches[1].parent.seq++ },
		"wrong child":    func(s *coreState[int]) { s.branches[1].children = []int{0} },
		"stale closed":   func(s *coreState[int]) { s.branches[0].closed[1] = true },
		"wrong role":     func(s *coreState[int]) { s.asserted[1] = true },
		"bad token":      func(s *coreState[int]) { s.branches[0].claims[1].cert.epsilon++ },
		"early window":   func(s *coreState[int]) { s.branches[0].claims[1].window.from-- },
		"wrong revision": func(s *coreState[int]) { s.branches[0].claims[1].cert.deps[0].revision++ },
		"duplicate history entry": func(s *coreState[int]) {
			h := s.branches[0].assertions[0]
			s.branches[0].assertions[0] = append(h, h[0])
		},
		"missing dirty slot": func(s *coreState[int]) { delete(s.slots, 7) },
		"zero claim":         func(s *coreState[int]) { s.branches[0].claims[1].cert.revision = 0 },
		"zero dirty":         func(s *coreState[int]) { s.branches[1].dirties[7][0].revision = 0 },
		"zero assertion":     func(s *coreState[int]) { s.branches[1].assertions[8][0].revision = 0 },
		"empty history":      func(s *coreState[int]) { s.branches[1].assertions[8] = nil },
		"stray assertion":    func(s *coreState[int]) { s.asserted[99] = true },
		"conflicting roles after take": func(s *coreState[int]) {
			s.take()
			s.asserted[1] = true
		},
		"unknown matches zero premise": func(s *coreState[int]) {
			// Keep the reverse edges exact so only the premise is invalid.
			c := s.branches[0].claims[1].cert
			c.deps = append(c.deps, corePremise[int]{99, 0})
			for _, br := range s.branches {
				br.rdeps[99] = []int{1}
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := corePair(t)
			child := s.fork(s.head(0))
			s.commit(child, coreChange[int]{7, 0}, coreChange[int]{8, 1})
			corrupt(s.coreState)
			if err := checkCore(s.coreState); err == nil {
				t.Fatal("corruption went undetected")
			}
		})
	}
}
