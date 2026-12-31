// Adapted from Buck2 903bfd7a61, dice_core/src/tests/resolution.rs.
// Copyright (c) Meta Platforms, Inc. and affiliates. See compare/LICENSE-MIT.
package dice

import (
	"slices"
	"testing"
)

func certFor(key int, rev uint64, deps ...corePremise[int]) *coreCert[int] {
	return &coreCert[int]{key: key, revision: rev, deps: deps}
}

func mustCorePanic(t *testing.T, f func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Fatal("expected invalid core operation to panic")
		}
	}()
	f()
}

// candidate_falls_back_to_a_claim_on_another_branch
func TestBuck2CoreCandidateOnAnotherBranch(t *testing.T) {
	s := newCheckedCore(t)
	root := s.commit(0, coreChange[int]{0, 1})
	child := s.fork(root)
	v := s.commit(child, coreChange[int]{0, 2})
	c := certFor(1, 5, corePremise[int]{0, 2})
	if got := s.write(c); !slices.Equal(got, []int{child}) {
		t.Fatalf("installed on %v", got)
	}
	if s.validAt(1, v) != 5 || s.validAt(1, root) != 0 || s.candidateAt(1, root) != c {
		t.Fatal("the other branch's certificate must be a candidate only")
	}
	dirty := s.commit(0, coreChange[int]{1, 0})
	if s.candidateAt(1, dirty) != nil {
		t.Fatal("a candidate survived its own invalidation")
	}
}

// resolve.rs offers the first occupied slot, even if a lower branch ID
// subsequently installs a claim. Only lookup filters its epsilon.
func TestBuck2CoreCandidateFollowsSlotOrder(t *testing.T) {
	s := newCheckedCore(t)
	root := s.commit(0, coreChange[int]{0, 1})
	a, b := s.fork(root), s.fork(root)
	s.commit(a, coreChange[int]{0, 2})
	s.commit(b, coreChange[int]{0, 3})
	first := certFor(1, 1, corePremise[int]{0, 3})
	second := certFor(1, 2, corePremise[int]{0, 2})
	requireInstall(t, s, first, b)
	requireInstall(t, s, second, a)
	if s.candidateAt(1, root) != first || !slices.Equal(s.pinned(1), []*coreCert[int]{first, second}) {
		t.Fatal("later claim on a lower branch displaced the first candidate")
	}

	// A dirty allocates a slot before a claim is written. A take removes
	// the now-vacant slots but retains this one and its epsilon.
	dirty := s.commit(b, coreChange[int]{2, 0})
	root = s.take()
	second = certFor(2, 2, corePremise[int]{0, 2})
	requireInstall(t, s, second, a)
	changed := certFor(2, 3, corePremise[int]{0, 3})
	changed.epsilon = s.epsilon(2, dirty)
	requireInstall(t, s, changed, b)
	if s.rawCandidate(2, root) != changed || s.candidateAt(2, root) != nil || !slices.Equal(s.pinned(2), []*coreCert[int]{changed, second}) {
		t.Fatal("lookup skipped a mismatched first candidate")
	}
}
