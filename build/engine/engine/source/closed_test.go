package source_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/source"
)

// What is closed, a repository's version control and the host's own
// place (pattern.Closed), is neither listed, read nor written, however
// it is reached: by a spelling a file system that ignores case takes for
// it, through a link that leads into it, by ".." after such a link, or as
// a gitfile, a worktree's or a submodule's ".git" that is a file. A file beside, and a link to one,
// are the controls.
func TestNothingClosedIsListedReadOrWrittenHoweverItIsReached(t *testing.T) {
	tree := repository(t)
	for name, content := range map[string]string{
		".git/config":            "[core]",
		".git/hooks/sample":      "hook",
		".frontseat/home/.npmrc": "token",
		"sub/.git":               "gitdir: /elsewhere/.git/worktrees/sub",
		"sub/real.txt":           "real",
	} {
		write(t, filepath.Join(tree.Root, filepath.FromSlash(name)), content)
	}
	for link, to := range map[string]string{
		"leak":       ".git/config",
		"lnk/.npmrc": "../.frontseat/home/.npmrc",
		"ok":         "sub/real.txt",
		".d/lnk":     "../.git/hooks",
	} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(tree.Root, link)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(to, filepath.Join(tree.Root, filepath.FromSlash(link))); err != nil {
			t.Fatal(err)
		}
	}
	run := taken(t, tree)
	listed, err := run.Glob(context.Background(), "", []string{"**"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"inside", "ok", "sub/real.txt"}; !slices.Equal(listed, want) {
		t.Errorf("** lists %q, want %q", listed, want)
	}
	for _, name := range []string{".git/config", ".GIT/config", ".Git/config", ".FRONTSEAT/home/.npmrc", "leak", "lnk/.npmrc", "sub/.git", ".d/lnk/sample", ".d/lnk/../config"} {
		if content, found, err := run.Read(context.Background(), "", name); found || err != nil {
			t.Errorf("%s was read by name: %q %v", name, content, err)
		}
		if hash, found, err := run.Digest(context.Background(), "", name); found || err != nil {
			t.Errorf("%s was digested by name: %q %v", name, hash, err)
		}
	}
	if content, found, err := run.Read(context.Background(), "", "ok"); !found || err != nil || string(content) != "real" {
		t.Errorf("the link to a file beside is not read: %q %v %v", content, found, err)
	}
	for _, name := range []string{".git/hooks/post-checkout", ".GIT/hooks/post-checkout", ".frontseat/home/.profile", ".Frontseat/home/.profile"} {
		if err := run.Apply("", source.Change{Path: name, Kind: source.Create, Content: []byte("x")}); err == nil {
			t.Errorf("%s was written", name)
		}
	}
	if _, err := os.Stat(filepath.Join(tree.Root, ".git", "hooks", "post-checkout")); !os.IsNotExist(err) {
		t.Errorf("a hook was written into version control: %v", err)
	}
	if err := run.Apply("", source.Change{Path: ".yarn/patches/new.patch", Kind: source.Create, Content: []byte("x")}); err != nil {
		t.Errorf("a file beneath a dot directory beside was not written: %v", err)
	}
}
