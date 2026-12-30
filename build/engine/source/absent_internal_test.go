package source

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

func TestNamedEditsRequireUnchangedListings(t *testing.T) {
	tree, _ := one(t)
	k := &Keeper{now: later}
	ctx := t.Context()
	dir := filepath.Join(tree.Root, ".settings")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	const name = ".settings/optional"
	at := filepath.Join(tree.Root, name)
	if err := os.WriteFile(at, []byte("initial"), 0644); err != nil {
		t.Fatal(err)
	}
	first := take(t, k, tree)
	if _, found, err := first.Digest(ctx, "", name); err != nil || !found {
		t.Fatal(found, err)
	}
	read := first.Holding()
	if _, err := first.Within(ctx, "", ".", []string{".settings/**"}); err != nil {
		t.Fatal(err)
	}
	listed := first.Holding()
	if err := os.Remove(at); err != nil {
		t.Fatal(err)
	}
	next := take(t, k, tree)
	if changes, ok := next.InputChanges(ctx, read); !ok || !slices.Equal(changes[""], []string{name}) {
		t.Fatal(changes, ok)
	}
	if _, ok := next.InputChanges(ctx, listed); ok {
		t.Fatal("removal changed a glob and requires full validation")
	}
}

func TestMissingChildrenAreCheckedAfterTheDirectoryScan(t *testing.T) {
	for _, kind := range []string{"directory", "escaping link"} {
		t.Run(kind, func(t *testing.T) {
			tree, _ := one(t)
			parent := filepath.Join(tree.Root, "module")
			if err := os.Mkdir(parent, 0755); err != nil {
				t.Fatal(err)
			}
			k := new(Keeper)
			first := take(t, k, tree)
			// Every worker gets siblings, including the one checking b.
			names := []string{"module/a", "module/b", "module/c"}
			for i := range 3 * runtime.GOMAXPROCS(0) {
				names = append(names, fmt.Sprintf("module/z%d", i))
			}
			for _, name := range names {
				if _, found, err := first.Digest(t.Context(), "", name); err != nil || found {
					t.Fatal(name, found, err)
				}
			}
			held := first.Holding()
			if !take(t, k, tree).Holds(t.Context(), held) {
				t.Fatal("unchanged missing children rejected")
			}
			next := take(t, k, tree)
			at := filepath.Join(parent, "b")
			if kind == "directory" {
				if err := os.Mkdir(at, 0755); err != nil {
					t.Fatal(err)
				}
			} else if err := os.Symlink(t.TempDir(), at); err != nil {
				t.Fatal(err)
			}
			if next.Holds(t.Context(), held) {
				t.Fatal("accepted a stale miss")
			}
			if !next.repositories[""].absent["module/a"] {
				t.Fatal("lost a miss before the failed lookup")
			}
			if _, _, err := next.Digest(t.Context(), "", "module/b"); err == nil {
				t.Fatal("lookup error hidden")
			}
			if next.repositories[""].absent["module/c"] {
				t.Fatal("published a miss past the failed lookup")
			}
		})
	}
}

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
