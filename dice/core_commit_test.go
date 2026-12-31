// Copyright (c) Meta Platforms, Inc. and affiliates.
// Adapted from Buck2 903bfd7a61 dice/dice_core/src/tests/{commit,retention}.rs
// under the MIT license in compare/LICENSE-MIT.

package dice

import (
	"slices"
	"testing"
)

func TestBuck2CoreSeqsArePerBranch(t *testing.T) {
	s := newCheckedCore(t)
	s.commit(0, coreChange[int]{0, 1})
	root := s.commit(0, coreChange[int]{0, 2})
	child := s.fork(root)
	if root != (coreVersion{0, 3}) || s.head(child) != (coreVersion{child, 1}) {
		t.Fatal("fork inherited the parent's sequence")
	}
	if got := s.commit(child, coreChange[int]{0, 3}); got != (coreVersion{child, 2}) || s.head(0) != root {
		t.Fatalf("child commit advanced child to %v and root to %v", got, s.head(0))
	}
}

// EpsilonToken::mint in ids.rs is process-wide. A certificate from
// another state cannot justify a result simply because both were dirtied.
func TestBuck2CoreDirtyCertificatesCannotCrossStates(t *testing.T) {
	a, b := newCheckedCore(t), newCheckedCore(t)
	va := a.commit(0, coreChange[int]{1, 0})
	vb := b.commit(0, coreChange[int]{1, 0})
	c := certFor(1, 1)
	c.epsilon = a.epsilon(1, va)
	requireInstall(t, a, c, 0)
	requireInstall(t, b, c)
	if b.validAt(1, vb) != 0 {
		t.Fatal("certificate escaped its untracked input history")
	}
}

func TestBuck2CoreAssertingCertifiedKeyPanics(t *testing.T) {
	s := newCheckedCore(t)
	requireInstall(t, s, certFor(0, 1), 0)
	s.commit(0, coreChange[int]{1, 1})
	mustCorePanic(t, func() { s.commit(0, coreChange[int]{0, 1}) })
}

func TestBuck2CoreCertifyingAssertedKeyPanics(t *testing.T) {
	s := newCheckedCore(t)
	s.commit(0, coreChange[int]{0, 1})
	requireInstall(t, s, certFor(1, 1), 0)
	mustCorePanic(t, func() { s.write(certFor(0, 1)) })
}

func TestBuck2CoreCertifiedBeforeTakeCannotBeAsserted(t *testing.T) {
	s, _ := corePair(t)
	s.take()
	s.commit(0, coreChange[int]{2, 1})
	mustCorePanic(t, func() { s.commit(0, coreChange[int]{1, 1}) })
}

func TestBuck2CorePinnedCertificatesPerClaim(t *testing.T) {
	s, c := corePair(t)
	child := s.fork(s.head(0))
	s.commit(child, coreChange[int]{0, 2})
	if got := s.pinned(1); !slices.Equal(got, []*coreCert[int]{c, c}) {
		t.Fatalf("pins %v, want two claims sharing %p", got, c)
	}
}

func TestBuck2CoreTakeForgetsClaimsButKeepsHistories(t *testing.T) {
	s, _ := corePair(t)
	before := s.head(0)
	dirty := s.commit(0, coreChange[int]{1, 0})
	eps := s.epsilon(1, dirty)
	taken := s.take()
	if taken != (coreVersion{0, 4}) || s.head(0) != taken || s.validAt(0, taken) != 1 {
		t.Fatal("take must preserve the assertion and advance the head")
	}
	if s.validAt(1, taken) != 0 || s.validAt(1, before) != 0 || s.candidateAt(1, taken) != nil ||
		len(s.pinned(1)) != 0 || len(s.branches[0].rdeps[0]) != 0 {
		t.Fatal("take left claims or edges behind")
	}
	if eps == 0 || s.epsilon(1, taken) != eps || s.epsilon(1, before) != 0 {
		t.Fatal("take lost the untracked input history")
	}
	c := certFor(1, 1, corePremise[int]{0, 1})
	c.epsilon = eps
	if !slices.Equal(s.write(c), []int{0}) || s.validAt(1, taken) != 1 || s.validAt(1, before) != 0 {
		t.Fatal("a new certificate must cover only the matching history")
	}
}

func TestBuck2CoreCommitDrainsOnlyClosedEdges(t *testing.T) {
	for _, inherited := range []bool{false, true} {
		for _, reverse := range []bool{false, true} {
			s := newCheckedCore(t)
			s.commit(0, coreChange[int]{0, 1}, coreChange[int]{1, 1})
			for _, k := range []int{2, 3, 5} {
				requireInstall(t, s, certFor(k, 1, corePremise[int]{0, 1}), 0)
			}
			requireInstall(t, s, certFor(4, 1, corePremise[int]{1, 1}, corePremise[int]{2, 1}, corePremise[int]{3, 1}), 0)
			b := 0
			if inherited {
				b = s.fork(s.head(0))
			}
			changes := []coreChange[int]{{0, 1}, {2, 0}, {1, 2}, {3, 0}, {4, 0}}
			if reverse {
				slices.Reverse(changes)
			}
			before := s.head(b)
			after := s.commit(b, changes...)
			if after.seq != before.seq+1 || s.validAt(0, after) != 1 || s.validAt(1, after) != 2 || s.validAt(5, after) != 1 {
				t.Fatal("batch changed an unrelated answer or advanced more than once")
			}
			for _, k := range []int{2, 3, 4} {
				if s.validAt(k, before) != 1 || s.validAt(k, after) != 0 ||
					s.epsilon(k, before) != 0 || s.epsilon(k, after) == 0 || len(s.branches[b].rdeps[k]) != 0 {
					t.Fatalf("key %d was not closed exactly at the commit", k)
				}
				if inherited && (s.validAt(k, s.head(0)) != 1 || s.epsilon(k, s.head(0)) != 0) {
					t.Fatal("child changed the parent's answers")
				}
			}
			if !slices.Equal(s.branches[b].rdeps[0], []int{5}) || len(s.branches[b].rdeps[1]) != 0 {
				t.Fatal("incorrect reverse edges after overlapping changes")
			}
			if inherited && !slices.Equal(s.branches[0].rdeps[0], []int{2, 3, 5}) {
				t.Fatal("child drained parent edges")
			}
		}
	}
}
