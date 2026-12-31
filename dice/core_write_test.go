// Adapted from Buck2 903bfd7a61 dice/dice_core/src/tests/{write,cascade}.rs.
// Copyright (c) Meta Platforms, Inc. and affiliates. See compare/LICENSE-MIT.
package dice

import (
	"slices"
	"testing"
)

func requireInstall(t *testing.T, s *checkedCore, c *coreCert[int], branches ...int) {
	t.Helper()
	if got := s.write(c); !slices.Equal(got, branches) {
		t.Fatalf("key %d revision %d installed on %v, want %v", c.key, c.revision, got, branches)
	}
}

func corePair(t *testing.T) (*checkedCore, *coreCert[int]) {
	t.Helper()
	s := newCheckedCore(t)
	s.commit(0, coreChange[int]{0, 1})
	c := certFor(1, 1, corePremise[int]{0, 1})
	requireInstall(t, s, c, 0)
	return s, c
}

// write::an_install_replaces_a_claim_only_if_it_reaches_further
func TestBuck2CoreWriteRequiresFurtherReach(t *testing.T) {
	s := newCheckedCore(t)
	over := func(r uint64) *coreCert[int] { return certFor(1, r, corePremise[int]{0, r}) }
	a := s.commit(0, coreChange[int]{0, 1})
	b := s.commit(0, coreChange[int]{0, 2})
	c := s.commit(0, coreChange[int]{0, 3})
	requireInstall(t, s, over(2), 0)
	if s.validAt(1, b) != 2 {
		t.Fatal("closed interval missing")
	}
	requireInstall(t, s, over(1))
	if s.validAt(1, b) != 2 || s.validAt(1, a) != 0 {
		t.Fatal("shorter interval replaced the claim")
	}
	requireInstall(t, s, over(3), 0)
	if s.validAt(1, c) != 3 || s.validAt(1, b) != 0 {
		t.Fatal("open interval did not replace the closed claim")
	}
}

// write::an_attached_key_is_not_replaced_by_a_write
func TestBuck2CoreWriteKeepsAttachedClaim(t *testing.T) {
	s, _ := corePair(t)
	requireInstall(t, s, certFor(1, 2, corePremise[int]{0, 1}))
	if s.validAt(1, s.head(0)) != 1 {
		t.Fatal("attached key replaced")
	}
}

// write::a_write_over_a_closed_premise_does_not_reattach_the_chain
func TestBuck2CoreWriteOverClosedPremise(t *testing.T) {
	s := newCheckedCore(t)
	requireInstall(t, s, certFor(3, 1), 0)
	requireInstall(t, s, certFor(2, 1, corePremise[int]{3, 1}), 0)
	requireInstall(t, s, certFor(1, 1, corePremise[int]{2, 1}), 0)
	v2 := s.commit(0, coreChange[int]{3, 0})
	next := certFor(3, 2)
	next.epsilon = s.epsilon(3, v2)
	requireInstall(t, s, next, 0)
	requireInstall(t, s, certFor(1, 2, corePremise[int]{2, 1}))
	if s.validAt(1, v2) != 0 || len(s.branches[0].rdeps[2]) != 0 {
		t.Fatal("reattached over a closed premise")
	}
	v3 := s.commit(0, coreChange[int]{3, 0})
	if s.validAt(1, v3) != 0 || s.validAt(2, v3) != 0 {
		t.Fatal("dirty leaf revived a closed chain")
	}
}

// write::a_write_at_the_head_displaces_a_closed_claim_over_an_older_version
func TestBuck2CoreHeadWriteDisplacesOlderClaim(t *testing.T) {
	s, old := corePair(t)
	before := s.head(0)
	head := s.commit(0, coreChange[int]{0, 2})
	next := certFor(1, 2, corePremise[int]{0, 2})
	requireInstall(t, s, next, 0)
	if s.validAt(1, before) != 0 || s.candidateAt(1, before) != next {
		t.Fatal("earlier version should see only the head candidate")
	}
	requireInstall(t, s, old)
	if s.validAt(1, before) != 0 || s.validAt(1, head) != 2 {
		t.Fatal("old write displaced the head")
	}
}

// Return the parent with its claim closed and the earlier fork point
// where a child can still inherit that claim.
func closedParent(t *testing.T) (*checkedCore, *coreCert[int], coreVersion) {
	t.Helper()
	s, c := corePair(t)
	fork := s.head(0)
	s.commit(0, coreChange[int]{0, 2})
	return s, c, fork
}

// Restoring the parent's input lets a write establish a later window
// for the original trace.
func restoredParent(t *testing.T) (*checkedCore, *coreCert[int], int) {
	t.Helper()
	s, c, fork := closedParent(t)
	child := s.fork(fork)
	s.commit(0, coreChange[int]{0, 1})
	return s, c, child
}

func requireRehomedChild(t *testing.T, s *checkedCore, child int, original *coreCert[int]) {
	t.Helper()
	br := s.branches[child]
	local := br.claims[1]
	if local == nil || local.window != (coreWindow{from: br.first}) || local.cert != original {
		t.Fatal("child did not retain an open copy of the original certificate")
	}
	if s.validAt(1, s.head(child)) != 1 || !slices.Equal(br.rdeps[0], []int{1}) {
		t.Fatal("child lost the original revision or its reverse dependency")
	}
}

// cascade::a_different_certificate_for_the_same_revision_rehomes_the_child
func TestBuck2CoreSameRevisionRehomesChild(t *testing.T) {
	s, original, fork := closedParent(t)
	s.commit(0, coreChange[int]{5, 1})
	child := s.fork(fork)
	head := s.commit(0, coreChange[int]{0, 1})
	changed := certFor(1, 1, corePremise[int]{0, 1}, corePremise[int]{5, 1})
	requireInstall(t, s, changed, 0)
	if c := s.claimAt(1, head); c == nil || c.cert != changed || !slices.Equal(s.branches[0].rdeps[5], []int{1}) {
		t.Fatal("parent did not adopt its additional dependency")
	}
	requireRehomedChild(t, s, child, original)
	if !slices.Equal(original.deps, []corePremise[int]{{0, 1}}) || len(s.branches[child].rdeps[5]) != 0 {
		t.Fatal("parent's additional dependency leaked into the child")
	}
}

// cascade::replacing_a_claim_the_child_inherits_rehomes_it
func TestBuck2CoreReplacementRehomesChild(t *testing.T) {
	s, original, fork := closedParent(t)
	child := s.fork(fork)
	if s.branches[child].claims[1] != nil || s.validAt(1, s.head(child)) != 1 {
		t.Fatal("expected the child to inherit the original claim")
	}
	requireInstall(t, s, certFor(1, 2, corePremise[int]{0, 2}), 0)
	if s.validAt(1, s.head(0)) != 2 {
		t.Fatal("parent lost the replacement revision")
	}
	requireRehomedChild(t, s, child, original)
	unrelated := s.commit(child, coreChange[int]{9, 0})
	if s.validAt(1, unrelated) != 1 || !slices.Contains(s.pinned(1), original) {
		t.Fatal("unrelated edit dropped the child's original revision")
	}
	edited := s.commit(child, coreChange[int]{0, 3})
	if s.validAt(1, edited) != 0 || s.validAt(1, unrelated) != 1 {
		t.Fatal("child dependency edit did not close the local claim at the edit")
	}
}

// cascade::reissuing_a_certificate_with_a_later_window_rehomes_the_child
func TestBuck2CoreReissuedClaimRehomesChild(t *testing.T) {
	s, c, child := restoredParent(t)
	requireInstall(t, s, c, 0)
	if s.validAt(1, s.head(0)) != 1 || s.validAt(1, s.branches[child].parent) != 0 || s.validAt(1, s.head(child)) != 1 {
		t.Fatal("reissue did not separate the parent and child intervals")
	}
	requireRehomedChild(t, s, child, c)
}

// cascade::an_equal_certificate_from_another_allocation_is_the_same_certificate
func TestBuck2CoreEqualTraceAcrossAllocations(t *testing.T) {
	s, c, child := restoredParent(t)
	copy := certFor(1, 1, corePremise[int]{0, 1})
	if c == copy || !sameTrace(c, copy) {
		t.Fatal("distinct allocations of the same trace must compare equal")
	}
	requireInstall(t, s, copy, 0)
	if s.validAt(1, s.head(0)) != 1 || s.validAt(1, s.head(child)) != 1 {
		t.Fatal("lost the restored value")
	}
	local := s.branches[child].claims[1]
	if local == nil || !sameTrace(local.cert, copy) {
		t.Fatal("child did not retain an equivalent trace")
	}
}

// cascade::partial_cover_at_the_child_shadows_then_installs_on_the_childs_turn
func TestBuck2CorePartialChildCover(t *testing.T) {
	s := newCheckedCore(t)
	at := s.commit(0, coreChange[int]{0, 1})
	child := s.fork(at)
	first := s.head(child)
	edited := s.commit(child, coreChange[int]{0, 2})
	requireInstall(t, s, certFor(1, 1, corePremise[int]{0, 1}), 0, child)
	if s.validAt(1, at) != 1 || s.validAt(1, first) != 1 || s.validAt(1, edited) != 0 || len(s.branches[child].rdeps[0]) != 0 {
		t.Fatal("child should have only its closed first interval")
	}
}
