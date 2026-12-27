package source

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	"github.com/frontseat-dev/frontseat/internal/testing/testfiles"
)

func TestAllReusesOnlyCompleteListings(t *testing.T) {
	tree, _ := one(t)
	testfiles.Tree(t, tree.Root, map[string]string{"lib/plain": "a", "other/sub/.config/input": "b"})
	if err := os.Symlink("plain", filepath.Join(tree.Root, "lib", "alias")); err != nil {
		t.Fatal(err)
	}
	k := new(Keeper)
	run := take(t, k, tree)
	selectAll := func(s *Snapshot, dir string, want ...string) {
		t.Helper()
		files, err := s.Within(t.Context(), "", dir, []string{pattern.All("**")})
		if err != nil || !slices.Equal(files, want) {
			t.Fatalf("%s: %q %v, want %q", dir, files, err, want)
		}
	}
	selectAll(run, "lib", "lib/alias", "lib/plain")
	selectAll(run, "other", "other/sub/.config/input")
	if extra := run.repositories[""].listings[pattern.All("lib")]; extra == nil || len(extra.names) != 0 {
		t.Error("complete directory was listed again or request was forgotten")
	}
	held := run.Holding()
	if !take(t, k, tree).Holds(t.Context(), held) {
		t.Fatal("identical tree failed validation")
	}
	watch := run.Looks()
	testfiles.Tree(t, tree.Root, map[string]string{"lib/.new/input": "c"})
	fresh := take(t, k, tree)
	if fresh.Holds(t.Context(), held) {
		t.Fatal("new hidden file did not invalidate the listing")
	}
	selectAll(fresh, "lib", "lib/.new/input", "lib/alias", "lib/plain")
	now, err := watch.lookAt(t.Context(), watch.clock())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := now.files["lib/.new/input"]; !ok {
		t.Fatal("new hidden file was not watched")
	}
}

func TestAllAfterAWriteAndAnEmptyHiddenDirectory(t *testing.T) {
	tree, _ := one(t)
	testfiles.Tree(t, tree.Root, map[string]string{"lib/plain": "a"})
	k := new(Keeper)
	run := take(t, k, tree)
	files := func(want ...string) {
		t.Helper()
		got, err := run.Glob(t.Context(), "", []string{pattern.All("lib/**")})
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("got %q %v, want %q", got, err, want)
		}
	}
	files("lib/plain")
	held := run.Holding()
	if err := os.Mkdir(filepath.Join(tree.Root, "lib", ".new"), 0700); err != nil {
		t.Fatal(err)
	}
	if !take(t, k, tree).Holds(t.Context(), held) {
		t.Error("empty hidden directory changed file selection")
	}
	if err := run.Apply("", Change{Path: "lib/.new/input", Kind: Create, Content: []byte("new")}); err != nil {
		t.Fatal(err)
	}
	files("lib/.new/input", "lib/plain")
	from, ok, err := run.Digest(t.Context(), "", "lib/.new/input")
	if err != nil || !ok {
		t.Fatal(ok, err)
	}
	if err := run.Apply("", Change{Path: "lib/.new/input", Kind: Delete, From: from}); err != nil {
		t.Fatal(err)
	}
	files("lib/plain")
}

func TestUnchangedListingSharesRevisionButNotReadHistory(t *testing.T) {
	tree, file := one(t)
	k := &Keeper{now: later}
	first := take(t, k, tree)
	unread := first.holding()
	if _, found, err := first.Digest(t.Context(), "", "file"); err != nil || !found {
		t.Fatal(found, err)
	}
	read := first.holding()
	check := func(s *Snapshot, h *Holding, want ...string) {
		t.Helper()
		got, ok := s.InputChanges(t.Context(), h)
		if !ok || !slices.Equal(got[""], want) {
			t.Fatal(got, ok, want)
		}
	}
	next := take(t, k, tree)
	check(next, unread)
	check(next, read)
	carried := next.holding()
	for _, h := range []*Holding{unread, read, carried} {
		if h.repositories[""].listed.revision != next.repositories[""].revision || next.repositories[""].revision == nil {
			t.Fatal("identical listings did not share a revision")
		}
	}
	if err := os.WriteFile(file, []byte("changed"), 0644); err != nil {
		t.Fatal(err)
	}
	edited := take(t, k, tree)
	check(edited, read, "file")
	if edited.holding().repositories[""].listed.revision != read.repositories[""].listed.revision {
		t.Fatal("a settled edit did not advance the verified listing")
	}
	check(edited, read, "file")
	if edited.holding().repositories[""].listed.revision == next.repositories[""].revision {
		t.Fatal("edit inherited old revision")
	}
	// The graph has advanced. Comparing the original snapshot forces a
	// fresh check, which fails because the file on disk has changed.
	if _, ok := first.InputChanges(t.Context(), read); ok {
		t.Fatal("reused an obsolete snapshot after the graph advanced")
	}
	if err := os.WriteFile(file, []byte("as it is"), 0644); err != nil {
		t.Fatal(err)
	}
	restored := take(t, k, tree)
	check(restored, unread, "file")
	check(restored, carried)
	check(restored, read)
}

func TestHiddenListingDigestBelongsToOneListing(t *testing.T) {
	tree, _ := one(t)
	k := &Keeper{now: later}
	testfiles.Tree(t, tree.Root, map[string]string{".hidden/input": "old"})
	s := take(t, k, tree)
	hash := func() heldListing {
		t.Helper()
		o, err := s.listAt(t.Context(), s.repositories[""], ".hidden")
		if err != nil {
			t.Fatal(err)
		}
		return o.evidence()
	}
	a, b := hash(), hash()
	if a.links == nil || a.links != b.links {
		t.Fatal("rehashed the same watched listing")
	}
	if err := s.Apply("", Change{Kind: Create, Path: ".hidden/added", Content: []byte("new")}); err != nil {
		t.Fatal(err)
	}
	if a.holds(hash()) {
		t.Fatal("digest survived a write")
	}
}
