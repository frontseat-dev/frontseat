package git_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/common/vcs"
	"github.com/frontseat-dev/frontseat/common/vcs/git"
)

// tracked is what the index says of the files beneath a directory, each
// as "path" and, where it holds, "skipped" or "unmerged".
func tracked(t *testing.T, dir, beneath string) string {
	t.Helper()
	listed, err := (git.System{}).Tracked(context.Background(), dir, beneath)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, each := range listed {
		said := each.Path
		if each.Skipped {
			said += " skipped"
		}
		if each.Unmerged {
			said += " unmerged"
		}
		out = append(out, said)
	}
	return strings.Join(out, "|")
}

// The index tracks a file whether or not the working tree holds it, and
// says of one the checkout leaves out on purpose that it does
// (skip-worktree); a file removed with git rm is tracked no longer. A
// directory is read as it is written, never as a pattern.
func TestTheIndexSaysWhichFilesBeneathADirectoryItTracks(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	run(t, dir, "init", "--quiet")
	for _, file := range []string{"gen/a.go", "gen/b.go", "gen/c.go", "gen*/d.go", "other/e.go"} {
		write(t, dir, file, "package gen\n")
	}
	run(t, dir, "add", "--all")
	run(t, dir, "commit", "--quiet", "-m", "generated")
	if got := tracked(t, dir, "gen"); got != "gen/a.go|gen/b.go|gen/c.go" {
		t.Errorf("tracked beneath gen: %q", got)
	}
	if err := os.Remove(filepath.Join(dir, "gen/a.go")); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "update-index", "--skip-worktree", "gen/b.go")
	run(t, dir, "rm", "--quiet", "gen/c.go")
	if got := tracked(t, dir, "gen"); got != "gen/a.go|gen/b.go skipped" {
		t.Errorf("tracked beneath gen, one deleted, one skipped and one removed: %q", got)
	}
	if got := tracked(t, dir, ""); got != "gen*/d.go|gen/a.go|gen/b.go skipped|other/e.go" {
		t.Errorf("tracked of the whole repository: %q", got)
	}
}

// A file a merge left in conflict is tracked once, unmerged, whatever
// sides the index holds of it.
func TestAFileAMergeLeftInConflictIsTrackedOnceUnmerged(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	run(t, dir, "init", "--quiet", "--initial-branch=main")
	write(t, dir, "gen/a.go", "package gen\n")
	run(t, dir, "add", "--all")
	run(t, dir, "commit", "--quiet", "-m", "first")
	run(t, dir, "checkout", "--quiet", "-b", "other")
	write(t, dir, "gen/a.go", "package gen // other\n")
	run(t, dir, "commit", "--quiet", "-am", "other")
	run(t, dir, "checkout", "--quiet", "main")
	write(t, dir, "gen/a.go", "package gen // main\n")
	run(t, dir, "commit", "--quiet", "-am", "main")
	cmd := []string{"-c", "user.name=test", "-c", "user.email=test@example.com", "merge", "--quiet", "other"}
	if out, err := command(dir, cmd...); err == nil {
		t.Fatalf("the merge did not conflict: %s", out)
	}
	if got := tracked(t, dir, "gen"); got != "gen/a.go unmerged" {
		t.Errorf("tracked beneath gen after a conflict: %q", got)
	}
}

// A sparse checkout's rules leave paths out, as git reads them; a
// checkout that is not sparse leaves none out.
func TestASparseCheckoutsRulesSayWhatIsLeftOut(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	run(t, dir, "init", "--quiet")
	for _, file := range []string{"api/gen/a.go", "web/gen/b.ts", "top.txt"} {
		write(t, dir, file, "x\n")
	}
	run(t, dir, "add", "--all")
	run(t, dir, "commit", "--quiet", "-m", "all")
	paths := []string{"api/gen/a.go", "api/gen/new.go", "web/gen/b.ts", "web/gen/new.ts"}
	var system vcs.Index = git.System{}
	if out, err := system.LeftOut(context.Background(), dir, paths); err != nil || len(out) != 0 {
		t.Errorf("a checkout that is not sparse leaves out %v, %v", out, err)
	}
	run(t, dir, "sparse-checkout", "set", "--cone", "api")
	out, err := system.LeftOut(context.Background(), dir, paths)
	if err != nil || strings.Join(out, "|") != "web/gen/b.ts|web/gen/new.ts" {
		t.Errorf("a sparse checkout of api leaves out %v, %v", out, err)
	}
	index, err := system.IndexFile(context.Background(), dir)
	if err != nil || filepath.Base(index) != "index" || !filepath.IsAbs(index) {
		t.Errorf("the index is at %q, %v", index, err)
	}
	rules, err := system.SparseFile(context.Background(), dir)
	if err != nil || filepath.Base(rules) != "sparse-checkout" || !filepath.IsAbs(rules) {
		t.Errorf("the sparse rules are at %q, %v", rules, err)
	}
}

// command runs git in a directory and says what it printed, and how it
// ended.
func command(dir string, args ...string) (string, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestCopyRevisionKeepsTheSparseSelectionAndSupportsLinkedWorktrees(t *testing.T) {
	dir := t.TempDir()
	run(t, dir, "init", "--quiet")
	for _, file := range []string{"api/a", "web/b"} {
		write(t, dir, file, "x\n")
	}
	run(t, dir, "add", "--all")
	run(t, dir, "commit", "--quiet", "-m", "all")
	linked := filepath.Join(t.TempDir(), "work")
	run(t, dir, "worktree", "add", "--detach", linked, "HEAD")
	for _, source := range []string{dir, linked} {
		run(t, source, "sparse-checkout", "set", "--cone", "api")
		dest := filepath.Join(t.TempDir(), "copy")
		if _, err := (git.System{}).CopyRevision(t.Context(), source, dest, ""); err != nil {
			t.Error(err)
			continue
		}
		if _, err := os.Stat(filepath.Join(dest, "api/a")); err != nil {
			t.Error(err)
		}
		if _, err := os.Stat(filepath.Join(dest, "web/b")); !os.IsNotExist(err) {
			t.Error("expanded sparse checkout")
		}
	}
}
