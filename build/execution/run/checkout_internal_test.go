package run

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/source"
	"github.com/frontseat-dev/frontseat/build/engine/source/sourcetest"
	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/cache"
)

// indexed is a checkout whose version control tracks files, each as it
// says it, and whose sparse rules leave some out.
type indexed struct {
	tracked []Tracked
	leftOut []string
	ignored []string
	asked   []string
}

func (i *indexed) Tracked(_ context.Context, _, beneath string) ([]Tracked, bool, error) {
	i.asked = append(i.asked, beneath)
	return i.tracked, true, nil
}

func (i *indexed) LeftOut(_ context.Context, _ string, paths []string) ([]string, error) {
	var out []string
	for _, each := range paths {
		if slices.Contains(i.leftOut, each) {
			out = append(out, each)
		}
	}
	return out, nil
}

func (i *indexed) IgnoredOf(_ context.Context, _ string, paths []string) ([]string, error) {
	var out []string
	for _, each := range paths {
		if slices.Contains(i.ignored, each) {
			out = append(out, each)
		}
	}
	return out, nil
}

// generated is what a producer of api/gen generated: a.pb.go and
// b.pb.go, each "produced\n", which bringing writes.
func generated(t *testing.T, checkout map[string]string, index Checkout, kept plan.Kept) ([]source.Change, []string) {
	t.Helper()
	producer := model.Label{Path: "api", Plugin: "buf", Name: "generate"}
	sum := sha256.Sum256([]byte("produced\n"))
	digest := execution.Digest{Hash: hex.EncodeToString(sum[:]), Size: 9}
	grid := &bringing{files: map[string]execution.Held{"a.pb.go": {Digest: digest}, "b.pb.go": {Digest: digest}}}
	runner := Runner{Answers: &cache.Remembering{Executor: grid}, Kept: t.TempDir(), Checkout: index}
	action := plan.Action{
		Label: producer, ProjectRoot: "api",
		GeneratedSources: []plan.GeneratedSource{{ProjectRoot: "api", Directory: "api/gen", Output: "out/", Producer: producer, Patterns: []string{"*.pb.go"}, Kept: kept}},
	}
	left := map[string]execution.Held{"api/out": {Directory: true, Digest: execution.Digest{Hash: "tree", Size: 1}}}
	changes, unwritten, err := runner.drift(t.Context(), sourcetest.Taken(t, checkout), action, left)
	if err != nil {
		t.Fatal(err)
	}
	return changes, unwritten
}

// said is each change as a word and a path: "create api/gen/a.pb.go".
func said(changes []source.Change) []string {
	words := map[source.Kind]string{source.Create: "create", source.Replace: "replace", source.Delete: "delete"}
	var out []string
	for _, change := range changes {
		out = append(out, words[change.Kind]+" "+change.Path)
	}
	return out
}

// A region the index tracks is kept by the checkout, though the working
// tree lost every file of it (rm -r): each is missing, and a run asked
// to fix writes it. The control is the region no longer tracked (git rm
// -r), a decision the repository recorded: worker-only, nothing asked.
func TestARegionTheIndexTracksIsKeptThoughTheWorkingTreeLostIt(t *testing.T) {
	hand := map[string]string{"api/buf.yaml": "version: v2\n"}
	index := &indexed{tracked: []Tracked{{Path: "api/gen/a.pb.go"}, {Path: "api/gen/b.pb.go"}}}
	changes, _ := generated(t, hand, index, plan.KeptAsTracked)
	if got := said(changes); !slices.Equal(got, []string{"create api/gen/a.pb.go", "create api/gen/b.pb.go"}) {
		t.Errorf("a tracked region deleted by hand: %v; want each file written", got)
	}
	if !slices.Equal(index.asked, []string{"api/gen"}) {
		t.Errorf("the index was asked of %v; want the region alone", index.asked)
	}
	removed, _ := generated(t, hand, &indexed{}, plan.KeptAsTracked)
	if len(removed) != 0 {
		t.Errorf("a region the index no longer tracks: %v; want nothing asked", said(removed))
	}
}

// A file the checkout leaves out on purpose is neither compared nor
// written, and is said: one the index marks skip-worktree, and one a
// sparse checkout's rules leave out. The controls: a skip-worktree file
// that is there all the same is compared, and stale, fails; and a file
// no rule leaves out, of a region the checkout keeps, is written.
func TestAFileTheCheckoutLeavesOutOnPurposeIsNeitherComparedNorWritten(t *testing.T) {
	index := &indexed{tracked: []Tracked{{Path: "api/gen/a.pb.go", Skipped: true}, {Path: "api/gen/b.pb.go"}}}
	changes, unwritten := generated(t, map[string]string{"api/gen/b.pb.go": "produced\n"}, index, plan.KeptAsTracked)
	if len(changes) != 0 || !slices.Equal(unwritten, []string{"api/gen/a.pb.go"}) {
		t.Errorf("a skip-worktree file left out: %v, unwritten %v; want nothing written, and it said", said(changes), unwritten)
	}
	stale, _ := generated(t, map[string]string{"api/gen/a.pb.go": "stale\n", "api/gen/b.pb.go": "produced\n"}, index, plan.KeptAsTracked)
	if got := said(stale); !slices.Equal(got, []string{"replace api/gen/a.pb.go"}) {
		t.Errorf("a skip-worktree file there and stale: %v; want it compared", got)
	}

	sparse := &indexed{tracked: []Tracked{{Path: "api/gen/b.pb.go"}}, leftOut: []string{"api/gen/a.pb.go"}}
	changes, unwritten = generated(t, map[string]string{"api/gen/b.pb.go": "produced\n"}, sparse, plan.KeptAsTracked)
	if len(changes) != 0 || !slices.Equal(unwritten, []string{"api/gen/a.pb.go"}) {
		t.Errorf("a produced file a sparse checkout leaves out: %v, unwritten %v; want nothing written, and it said", said(changes), unwritten)
	}
	whole := &indexed{tracked: []Tracked{{Path: "api/gen/b.pb.go"}}}
	changes, unwritten = generated(t, map[string]string{"api/gen/b.pb.go": "produced\n"}, whole, plan.KeptAsTracked)
	if got := said(changes); !slices.Equal(got, []string{"create api/gen/a.pb.go"}) || len(unwritten) != 0 {
		t.Errorf("a produced file no rule leaves out: %v, unwritten %v; want it written", got, unwritten)
	}
}

// A file a merge left in conflict is compared as any file the working
// tree holds: what is written is the working tree's, never the index's.
func TestAFileInConflictIsComparedAsTheWorkingTreeHoldsIt(t *testing.T) {
	index := &indexed{tracked: []Tracked{{Path: "api/gen/a.pb.go", Unmerged: true}, {Path: "api/gen/b.pb.go"}}}
	changes, _ := generated(t, map[string]string{"api/gen/a.pb.go": "<<<<<<< ours\n", "api/gen/b.pb.go": "produced\n"}, index, plan.KeptAsTracked)
	if got := said(changes); !slices.Equal(got, []string{"replace api/gen/a.pb.go"}) {
		t.Errorf("a file in conflict: %v; want it compared and replaced", got)
	}
}

// What the region's owner says overrides what version control says:
// checked-in true compares a region nothing tracks or holds (the first
// copy), and checked-in false compares none of one the working tree
// holds. The controls are each said of nothing.
func TestWhatTheOwnerSaysOfACopyOverridesVersionControl(t *testing.T) {
	first, _ := generated(t, map[string]string{"api/buf.yaml": "version: v2\n"}, &indexed{}, plan.KeptAlways)
	if got := said(first); !slices.Equal(got, []string{"create api/gen/a.pb.go", "create api/gen/b.pb.go"}) {
		t.Errorf("checked-in true of an empty region: %v; want each file written", got)
	}
	stale := map[string]string{"api/gen/a.pb.go": "stale\n"}
	if never, _ := generated(t, stale, &indexed{}, plan.KeptNever); len(never) != 0 {
		t.Errorf("checked-in false of a stale copy: %v; want nothing compared", said(never))
	}
	if held, _ := generated(t, stale, &indexed{}, plan.KeptAsTracked); !slices.Equal(said(held), []string{"replace api/gen/a.pb.go", "create api/gen/b.pb.go"}) {
		t.Errorf("a stale copy, nothing said: %v; want it held", said(held))
	}
}

// A region the repository's ignore file names is none of the run's,
// whatever the index tracks there: nothing is asked of it, as nothing was
// before the index was read. The control is the same region not ignored.
func TestARegionTheRepositoryIgnoresIsNoneOfTheRunsWhateverTheIndexTracks(t *testing.T) {
	index := &indexed{tracked: []Tracked{{Path: "api/gen/a.pb.go"}, {Path: "api/gen/b.pb.go"}}}
	ignored, _ := generated(t, map[string]string{".frontseatignore": "api/gen/\n", "api/gen/a.pb.go": "stale\n"}, index, plan.KeptAsTracked)
	if len(ignored) != 0 {
		t.Errorf("an ignored region: %v; want nothing asked", said(ignored))
	}
	held, _ := generated(t, map[string]string{"api/gen/a.pb.go": "stale\n"}, index, plan.KeptAsTracked)
	if got := said(held); !slices.Equal(got, []string{"replace api/gen/a.pb.go", "create api/gen/b.pb.go"}) {
		t.Errorf("the same region not ignored: %v", got)
	}
}
