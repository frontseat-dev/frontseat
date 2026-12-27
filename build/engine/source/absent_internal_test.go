package source

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestMissingPathsAreRecheckedAndWatchedInOrder(t *testing.T) {
	tree, _ := one(t)
	k := new(Keeper)
	before := take(t, k, tree)
	names := []string{".hidden/first", ".hidden/middle", ".hidden/last"}
	for _, name := range names {
		if _, found, err := before.Digest(t.Context(), "", name); err != nil || found {
			t.Fatal(name, found, err)
		}
	}
	held := before.Holding()
	same := take(t, k, tree)
	if !same.Holds(t.Context(), held) || !same.CoversLookups(held) {
		t.Fatal("missing inputs were not retained")
	}
	if err := os.Mkdir(filepath.Join(tree.Root, ".hidden"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tree.Root, names[2]), []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if !same.Holds(t.Context(), held) {
		t.Fatal("earlier observation lost within snapshot")
	}
	next := take(t, k, tree)
	if next.Holds(t.Context(), held) {
		t.Fatal("new hidden input was missed")
	}
	if !next.knows(next.repositories[""], names[0]).absent || next.knows(next.repositories[""], names[1]).absent {
		t.Fatal("recorded paths beyond first mismatch")
	}
	value, found, err := next.Read(t.Context(), "", names[2])
	if err != nil || !found || string(value) != "new" {
		t.Fatal(string(value), found, err)
	}
}

func BenchmarkMissingInputs(b *testing.B) {
	root := b.TempDir()
	tree := Tree{Root: root, Paths: map[string]string{"": "."}}
	k := new(Keeper)
	take := func() *Snapshot {
		s, err := k.Take(b.Context(), tree)
		if err != nil {
			b.Fatal(err)
		}
		return s
	}
	first := take()
	for i := range 4000 {
		if _, found, err := first.Digest(b.Context(), "", fmt.Sprintf("m%04d/optional", i)); found || err != nil {
			b.Fatal(found, err)
		}
	}
	held := first.Holding()
	for b.Loop() {
		s := take()
		if !s.Holds(b.Context(), held) {
			b.Fatal("missing inputs changed")
		}
	}
}

func TestMissingBatchCannotHideALinkWrittenAfterTheProbe(t *testing.T) {
	tree, _ := one(t)
	if err := os.Mkdir(filepath.Join(tree.Root, ".hidden"), 0700); err != nil {
		t.Fatal(err)
	}
	s := take(t, new(Keeper), tree)
	repo := s.repositories[""]
	names := []string{".hidden/link", ".hidden/directory"}
	misses := repo.probeMissing(t.Context(), names)
	if !misses[0] || !misses[1] {
		t.Fatal(misses)
	}
	if err := s.Apply("", Change{Path: names[0], Kind: Link, Target: "../file"}); err != nil {
		t.Fatal(err)
	}
	if s.keep(repo, names[0], knew{}, nil) {
		t.Fatal("stale miss published after link creation")
	}
	if err := os.Mkdir(filepath.Join(tree.Root, names[1]), 0700); err != nil {
		t.Fatal(err)
	}
	if hits := repo.probeMissing(t.Context(), names); hits[0] || hits[1] {
		t.Fatal(hits)
	}
	if data, ok, err := s.Read(t.Context(), "", names[0]); err != nil || !ok || string(data) != "as it is" {
		t.Fatal(string(data), ok, err)
	}
}
