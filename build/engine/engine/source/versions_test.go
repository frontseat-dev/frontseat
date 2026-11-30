package source_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/source"
	"github.com/frontseat-dev/frontseat/testsupport/testfiles"
)

// failing is a version control that fails as it is told, until told
// not to, and counts how often it was asked.
type failing struct {
	fails *error
	asked *int
}

func (f failing) Tracked(context.Context, string) ([]string, error) {
	*f.asked++
	if *f.fails != nil {
		return nil, *f.fails
	}
	return []string{"a.txt"}, nil
}
func (f failing) Ignored(context.Context, string) ([]string, error) { return nil, *f.fails }
func (failing) Staged(context.Context, string) (map[string][]byte, []string, string, []string, error) {
	return nil, nil, "", nil, nil
}

// notRepository is how a version control says a directory is none of
// its repositories.
type notRepository struct{}

func (notRepository) Error() string     { return "no repository" }
func (notRepository) Unversioned() bool { return true }

// What version control fails to say fails the run, naming the
// repository and the system's reason, as git refuses a repository of
// another owner (safe.directory) or a corrupt index; and it is asked
// again, nothing having been kept of the failure. Only a repository that
// holds no .git, or that its version control says is none, is
// unversioned. The control is the same repository once version control
// answers: what it said is kept, and not asked again of the same .git.
func TestWhatVersionControlFailsToSayFailsTheRunAndIsAskedAgain(t *testing.T) {
	root := t.TempDir()
	testfiles.Tree(t, root, map[string]string{"a.txt": "a\n", ".git/HEAD": "ref: refs/heads/main\n", ".git/index": "DIRC"})
	var fails error = errors.New("fatal: detected dubious ownership in repository at '" + root + "'")
	asked := 0
	keeper := &source.Keeper{Versions: failing{fails: &fails, asked: &asked}}
	tree := source.Tree{Root: root, Paths: map[string]string{"": "."}}
	snapshot, err := keeper.Take(t.Context(), tree)
	if err != nil {
		t.Fatal(err)
	}
	for _, reason := range []string{"dubious ownership", "index file corrupt"} {
		fails = errors.New("fatal: " + reason)
		_, err := snapshot.Tracked(t.Context(), "", "a.txt")
		if err == nil || errors.Is(err, source.ErrUnversioned) || !strings.Contains(err.Error(), reason) || !strings.Contains(err.Error(), `repository ""`) {
			t.Errorf("%s is told as %v, want the run failed, naming the repository and why", reason, err)
		}
	}
	fails = nil
	if tracked, err := snapshot.Tracked(t.Context(), "", "a.txt"); err != nil || !tracked {
		t.Errorf("asked again once it answers: %v, %v; want a.txt tracked", tracked, err)
	}
	before := asked
	again, err := keeper.Take(t.Context(), tree)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := again.Tracked(t.Context(), "", "a.txt"); err != nil || asked != before {
		t.Errorf("the control: a run of the same .git asked version control again (%d times, %v)", asked-before, err)
	}
	fails = notRepository{}
	testfiles.Tree(t, root, map[string]string{".git/index": "DIRC, written again"})
	other, err := keeper.Take(t.Context(), tree)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := other.Tracked(t.Context(), "", "a.txt"); !errors.Is(err, source.ErrUnversioned) {
		t.Errorf("a repository version control says is none is told as %v, want unversioned", err)
	}
}
