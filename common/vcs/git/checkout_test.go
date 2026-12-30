package git_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/common/vcs"
	"github.com/frontseat-dev/frontseat/common/vcs/git"
)

func TestCheckoutUsesTheRecordedCommitAfterTheBranchMoves(t *testing.T) {
	t.Parallel()
	url, first, _ := remote(t)
	from := vcs.Source{Remote: url, Roots: []string{"hello"}}
	system := git.System{}
	dir := filepath.Join(t.TempDir(), "checkout")
	if err := system.CloneAt(t.Context(), dir, from, first); err != nil {
		t.Fatal(err)
	}
	if got := run(t, dir, "rev-parse", "HEAD"); got != first {
		t.Fatal(got)
	}
	if got := run(t, dir, "branch", "--show-current"); got != "" {
		t.Fatal(got)
	}
	for _, name := range []string{"hello/later.txt", "greet/greet.go"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	write(t, dir, "hello/main.go", "local")
	if err := system.CloneAt(t.Context(), dir, from, first); err == nil {
		t.Fatal("reused an existing checkout")
	}
	if got, err := os.ReadFile(filepath.Join(dir, "hello/main.go")); err != nil || string(got) != "local" {
		t.Fatal("lost local work")
	}
}

func TestCheckoutRequiresAnAvailableCommit(t *testing.T) {
	t.Parallel()
	url, first, _ := remote(t)
	repo := strings.TrimPrefix(url, "file://")
	run(t, repo, "tag", "-a", "old", first, "-m", "old")
	dir := filepath.Join(t.TempDir(), "checkout")
	for _, bad := range []string{"main", strings.Repeat("c", 40), run(t, repo, "rev-parse", "refs/tags/old")} {
		if err := (git.System{}).CloneAt(t.Context(), dir, vcs.Source{Remote: url}, bad); err == nil {
			t.Fatal("accepted", bad)
		}
		if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("left partial checkout", err)
		}
	}
	if err := (git.System{}).CloneAt(t.Context(), dir, vcs.Source{Remote: url}, first); err != nil {
		t.Fatal(err)
	}
}

func TestCheckoutRequiresAnAbsoluteOrCredentialFreeRemote(t *testing.T) {
	system := git.System{}
	for _, remote := range []string{"https://example.org/app.git", "file:///tmp/app", t.TempDir()} {
		if err := system.CheckoutRemote(remote); err != nil {
			t.Fatal(err)
		}
	}
	for _, remote := range []string{"../app", "https://token@example.org/app.git", "https://example.org/app.git?token=x", "file://user:token@host/tmp"} {
		if err := system.CheckoutRemote(remote); err == nil || strings.Contains(err.Error(), "token") {
			t.Fatal("accepted or repeated a secret")
		}
	}
}

func TestCheckoutBoundsAnnotatedTagsBeforeReadingThem(t *testing.T) {
	url, _, _ := remote(t)
	repo := strings.TrimPrefix(url, "file://")
	write(t, repo, "large", strings.Repeat("x", 1<<20))
	run(t, repo, "tag", "-a", "large", "-F", "large")
	run(t, repo, "tag", "-a", "small", "-m", "ordinary tag")
	system := git.System{}
	if _, _, err := system.ResolveCheckout(t.Context(), repo, "app", "small"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := system.ResolveCheckout(t.Context(), repo, "app", "large"); err == nil {
		t.Fatal("accepted an oversized annotated tag")
	}
}

func TestCheckoutReadsNoAncestorReferences(t *testing.T) {
	url, _, _ := remote(t)
	repo := strings.TrimPrefix(url, "file://")
	s := git.System{}
	if _, _, err := s.ResolveCheckout(t.Context(), repo, "app", "main"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ResolveCheckout(t.Context(), filepath.Join(repo, "hello"), "app", "main"); err == nil {
		t.Fatal("looked up an ancestor branch")
	}
}
