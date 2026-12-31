// Adapted from Buck2 903bfd7a61 dice/dice_core/src/tests/fork.rs.
// Copyright (c) Meta Platforms, Inc. and affiliates. See compare/LICENSE-MIT.
package dice

import (
	"slices"
	"testing"
)

// The parent closes both claims. Re-establishing only the middle key
// after the leaf returns leaves the older top claim without its premise.
func closedChain(t *testing.T) (*checkedCore, *coreCert[int], *coreCert[int]) {
	t.Helper()
	s, mid := corePair(t)
	top := certFor(2, 1, corePremise[int]{1, 1})
	requireInstall(t, s, top, 0)
	s.commit(0, coreChange[int]{0, 2})
	return s, mid, top
}

// fork::an_unsupported_closed_claim_is_shadowed_at_the_child
func TestBuck2CoreForkShadowsUnsupportedClaim(t *testing.T) {
	s, mid, top := closedChain(t)
	old := coreVersion{0, 2}
	head := s.commit(0, coreChange[int]{0, 1})
	requireInstall(t, s, mid, 0)
	if s.validAt(1, head) != 1 || s.validAt(1, old) != 0 || s.validAt(2, old) != 1 {
		t.Fatal("expected the middle and top claims in disjoint intervals")
	}
	child := s.fork(old)
	at := s.head(child)
	if s.validAt(2, at) != 0 || s.candidateAt(2, at) != top || s.validAt(1, at) != 0 || len(s.branches[child].rdeps[1]) != 0 {
		t.Fatal("unsupported claim should be a candidate without edges")
	}
	requireInstall(t, s, mid, child)
	requireInstall(t, s, top, 0, child)
	if s.validAt(2, at) != 1 || s.validAt(2, head) != 1 {
		t.Fatal("chain not restored on both branches")
	}
}

// fork::a_closed_claim_not_covering_the_fork_seq_is_not_a_candidate
func TestBuck2CoreForkFiltersByWindow(t *testing.T) {
	s := newCheckedCore(t)
	first := s.head(0)
	requireInstall(t, s, certFor(0, 1), 0)
	second := s.commit(0, coreChange[int]{0, 0})
	c := certFor(0, 1)
	c.epsilon = s.epsilon(0, second)
	requireInstall(t, s, c, 0)
	s.commit(0, coreChange[int]{0, 0})
	if s.validAt(0, second) != 1 {
		t.Fatal("missing closed interval")
	}
	before, at := s.fork(first), s.fork(second)
	if s.validAt(0, s.head(before)) != 0 || s.validAt(0, s.head(at)) != 1 {
		t.Fatal("fork inherited the wrong side of a dirty")
	}
}

// fork::forking_from_a_version_beyond_the_head_panics
func TestBuck2CoreForkRejectsFutureVersion(t *testing.T) {
	s := newCheckedCore(t)
	mustCorePanic(t, func() { s.fork(coreVersion{0, 2}) })
	if len(s.branches) != 1 {
		t.Fatal("rejected fork created a branch")
	}
	s.fork(s.head(0))
}

// fork::a_closed_claim_whose_premise_holds_another_revision_is_not_inherited
func TestBuck2CoreForkChecksPremiseRevision(t *testing.T) {
	s, _, top := closedChain(t)
	requireInstall(t, s, certFor(1, 2), 0)
	at := coreVersion{0, 2}
	if s.validAt(1, at) != 2 {
		t.Fatal("premise-free write should cover earlier versions")
	}
	child := s.fork(at)
	v := s.head(child)
	if s.validAt(2, v) != 0 || s.candidateAt(2, v) != top || len(s.branches[child].rdeps[1]) != 0 {
		t.Fatal("a different premise revision failed to shadow the old claim")
	}
}

// fork::a_grandchild_below_a_shadow_follows_the_child
func TestBuck2CoreGrandchildFollowsShadow(t *testing.T) {
	s, mid, top := closedChain(t)
	s.commit(0, coreChange[int]{0, 1})
	requireInstall(t, s, mid, 0)
	child := s.fork(coreVersion{0, 2})
	grandchild := s.fork(s.head(child))
	v := s.head(grandchild)
	if s.validAt(2, v) != 0 || s.validAt(1, v) != 0 || len(s.branches[grandchild].rdeps[1]) != 0 {
		t.Fatal("grandchild bypassed the shadow")
	}
	requireInstall(t, s, mid, child)
	if s.validAt(1, v) != 1 {
		t.Fatal("grandchild did not inherit middle key")
	}
	requireInstall(t, s, top, 0, child)
	if s.validAt(2, v) != 1 || !slices.Equal(s.branches[grandchild].rdeps[1], []int{2}) {
		t.Fatal("grandchild did not inherit the top and its edge")
	}
}
