package git_test

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/common/vcs"
	"github.com/frontseat-dev/frontseat/common/vcs/git"
)

// checkoutOf is a repository with a commit on main that holds a.txt and
// lib/b.txt, tagged v1 (annotated) and v0 (light).
func checkoutOf(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run(t, dir, "init", "--quiet", "--initial-branch", "main")
	write(t, dir, "a.txt", "a\n")
	write(t, dir, "lib/b.txt", "b\n")
	run(t, dir, "add", "--all")
	run(t, dir, "commit", "--quiet", "-m", "first")
	run(t, dir, "tag", "v0")
	run(t, dir, "tag", "-a", "-m", "one", "v1")
	return dir
}

// staged is what a repository's version control is staged as, made
// beneath a cache of its own.
func staged(t *testing.T, dir string) vcs.Staged {
	t.Helper()
	made, err := (git.System{}).Staged(t.Context(), dir, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return made
}

// packed are the objects a staged pack holds, by name.
func packed(t *testing.T, made vcs.Staged) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	for _, file := range made.PackFiles {
		if !strings.HasSuffix(file, ".idx") {
			continue
		}
		index, err := os.Open(filepath.Join(made.Pack, file))
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("git", "show-index")
		cmd.Stdin = index
		listed, err := cmd.Output()
		index.Close()
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(strings.TrimSpace(string(listed)), "\n") {
			if fields := strings.Fields(line); len(fields) > 1 {
				out[fields[1]] = true
			}
		}
	}
	return out
}

// blobOf is the name git gives a file's content.
func blobOf(t *testing.T, dir, content string) string {
	t.Helper()
	cmd := exec.Command("git", "hash-object", "--stdin")
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(content)
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(out))
}

// laidOut is a checkout of a staged .git: the files of HEAD, as written,
// and the .git it was staged as, in a directory of its own.
func laidOut(t *testing.T, from string, made vcs.Staged) string {
	t.Helper()
	dir := t.TempDir()
	for _, directory := range made.Directories {
		if err := os.MkdirAll(filepath.Join(dir, ".git", directory), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, content := range made.Written {
		write(t, filepath.Join(dir, ".git"), name, string(content))
	}
	for _, file := range made.PackFiles {
		content, err := os.ReadFile(filepath.Join(made.Pack, file))
		if err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(dir, ".git", "objects", "pack"), file, string(content))
	}
	for _, name := range []string{"a.txt", "lib/b.txt"} {
		content, err := os.ReadFile(filepath.Join(from, name))
		if err != nil {
			t.Fatal(err)
		}
		write(t, dir, name, string(content))
	}
	return dir
}

// What an action given the whole of a repository is given of its version
// control is the objects HEAD and its tags reach, as one pack: never a
// stash, though it holds an untracked .env stashed with -u; never
// another branch, nor an object nothing reaches. The control is HEAD's
// own files and its annotated tag, which are there.
func TestOnlyWhatHEADAndTheTagsReachIsStaged(t *testing.T) {
	dir := checkoutOf(t)
	run(t, dir, "checkout", "--quiet", "-b", "other")
	write(t, dir, "other.txt", "another branch's\n")
	run(t, dir, "add", "other.txt")
	run(t, dir, "commit", "--quiet", "-m", "other")
	run(t, dir, "checkout", "--quiet", "main")
	write(t, dir, ".env", "SECRET=stashed\n")
	run(t, dir, "stash", "push", "--quiet", "-u")
	write(t, dir, "loose.txt", "nothing reaches it\n")
	loose := run(t, dir, "hash-object", "-w", "loose.txt")
	if err := os.Remove(filepath.Join(dir, "loose.txt")); err != nil {
		t.Fatal(err)
	}
	made := staged(t, dir)
	objects := packed(t, made)
	for what, object := range map[string]string{
		"the stashed .env": blobOf(t, dir, "SECRET=stashed\n"),
		"another branch's": blobOf(t, dir, "another branch's\n"),
		"a loose object":   loose,
	} {
		if objects[object] {
			t.Errorf("%s (%s) is staged", what, object)
		}
	}
	for what, object := range map[string]string{
		"HEAD":       run(t, dir, "rev-parse", "HEAD"),
		"a.txt":      blobOf(t, dir, "a\n"),
		"the tag v1": run(t, dir, "rev-parse", "v1"),
		"lib's tree": run(t, dir, "rev-parse", "HEAD:lib"),
	} {
		if !objects[object] {
			t.Errorf("the control: %s (%s) is not staged", what, object)
		}
	}
	refs := string(made.Written["packed-refs"])
	if strings.Contains(refs, "other") || strings.Contains(refs, "stash") || !strings.Contains(refs, "refs/heads/main") || !strings.Contains(refs, "refs/tags/v1") {
		t.Errorf("the refs staged are %q, want main and the tags alone", refs)
	}
	if config := string(made.Written["config"]); strings.Contains(config, "remote") || !strings.Contains(config, "[core]") {
		t.Errorf("the config staged is %q, want [core] alone", config)
	}
}

// The pack and the index staged are the same bytes each time they are
// made, of the same repository and of another clone of it.
func TestWhatIsStagedIsTheSameBytesEachTime(t *testing.T) {
	dir := checkoutOf(t)
	clone := t.TempDir()
	run(t, clone, "clone", "--quiet", "--no-local", dir, ".")
	run(t, clone, "checkout", "--quiet", "main")
	read := func(made vcs.Staged) (pack, index []byte) {
		for _, file := range made.PackFiles {
			if strings.HasSuffix(file, ".pack") {
				pack, _ = os.ReadFile(filepath.Join(made.Pack, file))
			}
		}
		return pack, made.Written["index"]
	}
	firstPack, firstIndex := read(staged(t, dir))
	for name, again := range map[string]string{"again": dir, "of a clone": clone} {
		pack, index := read(staged(t, again))
		if len(firstPack) == 0 || !bytes.Equal(pack, firstPack) {
			t.Errorf("%s: the pack is %d bytes otherwise than %d", name, len(pack), len(firstPack))
		}
		if len(firstIndex) == 0 || !bytes.Equal(index, firstIndex) {
			t.Errorf("%s: the index is otherwise", name)
		}
	}
}

// A reference clone, whose objects are its reference's, is staged as a
// whole repository; one whose objects are gone, as a partial clone's
// that was never fetched, is refused, saying so.
func TestAReferenceCloneIsStagedWholeAndAMissingObjectIsRefused(t *testing.T) {
	dir := checkoutOf(t)
	clone := t.TempDir()
	run(t, clone, "clone", "--quiet", "--reference", dir, "file://"+filepath.ToSlash(dir), ".")
	made := staged(t, clone)
	if !packed(t, made)[blobOf(t, dir, "a\n")] {
		t.Errorf("a reference clone's pack lacks what its reference holds")
	}
	if err := os.Remove(filepath.Join(clone, ".git", "objects", "info", "alternates")); err != nil {
		t.Fatal(err)
	}
	if _, err := (git.System{}).Staged(t.Context(), clone, t.TempDir()); err == nil || !strings.Contains(err.Error(), "missing") || !strings.Contains(err.Error(), clone) {
		t.Errorf("a repository missing an object HEAD reaches was staged: %v", err)
	}
}

// The index staged is made of HEAD's tree and says nothing of when or
// how large each file was: the action's git compares each by content,
// and says the checkout is clean where its files are HEAD's, and dirty
// where a tracked file differs.
func TestTheStagedIndexIsCleanWhereTheFilesAreHEADs(t *testing.T) {
	dir := checkoutOf(t)
	laid := laidOut(t, dir, staged(t, dir))
	if said := run(t, laid, "status", "--porcelain"); said != "" {
		t.Errorf("git status of HEAD's files says %q, want nothing", said)
	}
	if said := run(t, laid, "describe", "--dirty", "--tags"); said != "v1" {
		t.Errorf("git describe --dirty says %q, want v1", said)
	}
	write(t, laid, "a.txt", "changed\n")
	if said := run(t, laid, "describe", "--dirty", "--tags"); said != "v1-dirty" {
		t.Errorf("the control: git describe --dirty of a changed file says %q, want v1-dirty", said)
	}
}

// What git cannot say fails, naming the repository and git's reason: a
// corrupt index. Only a directory that holds no .git is no repository.
func TestAGitFailureIsSaidAndOnlyNoRepositoryIsUnversioned(t *testing.T) {
	dir := checkoutOf(t)
	write(t, dir, ".git/index", "not an index")
	_, err := (git.System{}).Tracked(t.Context(), dir)
	var none vcs.NotRepository
	if err == nil || errors.As(err, &none) || !strings.Contains(err.Error(), dir) || !strings.Contains(err.Error(), "index") {
		t.Errorf("a corrupt index is told as %v, want git's reason, naming the repository", err)
	}
	if _, err := (git.System{}).Tracked(t.Context(), t.TempDir()); !errors.As(err, &none) {
		t.Errorf("the control: a directory of no .git is told as %v, want no repository", err)
	}
}
