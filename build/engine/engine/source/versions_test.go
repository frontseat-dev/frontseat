package source_test

import (
	"context"
	"errors"
	"github.com/frontseat-dev/frontseat/testsupport/testbudget"
	"strings"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/build/engine/engine/source"
	"github.com/frontseat-dev/frontseat/testsupport/commits"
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

// answering is a version control that answers at once, as one whose
// answer is kept would.
type answering struct{}

func (answering) Tracked(context.Context, string) ([]string, error) { return []string{"a"}, nil }
func (answering) Ignored(context.Context, string) ([]string, error) { return nil, nil }
func (answering) Staged(context.Context, string) (map[string][]byte, []string, string, []string, error) {
	return nil, nil, "", nil, nil
}

// BenchmarkAskingVersionControlAgain is what a run of a repository of a
// thousand files, whose .git is as it was, costs to be told what its
// version control said before: how its .git is, read once a run, and
// what it listed, against what is kept. Taking the snapshot is not
// measured.
func BenchmarkAskingVersionControlAgain(b *testing.B) {
	root := thousandFiles(b)
	index := make([]byte, 64<<10)
	testfiles.Tree(b, root, map[string]string{".git/HEAD": "ref: refs/heads/main\n", ".git/index": string(index), ".git/refs/heads/main": "1111\n", ".git/refs/tags/v1": "2222\n", ".git/info/exclude": "out/\n"})
	keeper := &source.Keeper{Versions: answering{}}
	tree := source.Tree{Root: root, Paths: map[string]string{"": "."}}
	ctx := context.Background()
	b.ReportAllocs()
	for b.Loop() {
		b.StopTimer()
		snapshot, err := keeper.TakeUnwatched(ctx, tree)
		if err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
		if _, err := snapshot.Ignored(ctx, ""); err != nil {
			b.Fatal(err)
		}
		if _, err := snapshot.Tracked(ctx, "", "module000/file0.go"); err != nil {
			b.Fatal(err)
		}
	}
}

// Measured 2026-11-30 on an Apple M-series laptop, three runs of
// `go test -run '^$' -bench BenchmarkAskingVersionControlAgain
// -benchtime 200x -count 3 ./engine/source/`: 169 to 172 µs and 100
// allocations, a .git of a 64 KiB index read and the listing of a
// thousand files hashed. The time allowed is ten times that, the
// allocations a tenth more.
func TestBudgetOfAskingVersionControlAgain(t *testing.T) {
	testbudget.Hold(t, testbudget.Budget{Time: 1700 * time.Microsecond, Allocs: 110}, BenchmarkAskingVersionControlAgain)
}

// A repository that keeps its refs in a reftable (git 2.45 and later,
// extensions.refStorage) changes a ref by writing a table and the list
// of its tables, and leaves HEAD, the index and .git/refs alone: what
// its version control said is asked again once a tag is made or its
// branch moves to a commit that leaves the index alone. The control is
// the same repository with nothing changed, which is not asked again.
func TestWhatAReftableRepositorysVersionControlSaidIsAskedAgainWhenARefMoves(t *testing.T) {
	root := reftable(t)
	var fails error
	asked := 0
	keeper := &source.Keeper{Versions: failing{fails: &fails, asked: &asked}}
	tree := source.Tree{Root: root, Paths: map[string]string{"": "."}}
	ask := func() {
		t.Helper()
		snapshot, err := keeper.Take(t.Context(), tree)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := snapshot.Tracked(t.Context(), "", "a.txt"); err != nil {
			t.Fatal(err)
		}
	}
	ask()
	ask()
	if asked != 1 {
		t.Fatalf("the control: a repository with nothing changed was asked %d times, want once", asked)
	}
	for name, change := range map[string][]string{
		"a tag made":       {"tag", "v1"},
		"its branch moved": {"update-ref", "refs/heads/main", commits.Git(t, root, "commit-tree", "HEAD^{tree}", "-p", "HEAD", "-m", "second")},
	} {
		before := asked
		commits.Git(t, root, change...)
		ask()
		if asked != before+1 {
			t.Errorf("%s: what version control said was asked again %d times, want once", name, asked-before)
		}
	}
}
