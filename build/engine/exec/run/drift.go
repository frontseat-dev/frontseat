package run

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/engine/source"
	"github.com/frontseat-dev/frontseat/build/engine/exec"
)

// Checkout is what the checkout's version control says of the files a
// repository keeps, which a build reads to know whether the checkout
// keeps a copy of what is generated, file by file. It is asked of what
// is generated alone, and decides no action's key.
type Checkout interface {
	// Tracked returns the files of the repository at directory, beneath
	// one of its directories, that its index tracks, each by its path
	// relative to the repository; versioned is false where the repository
	// keeps no index, and then nothing is tracked.
	Tracked(ctx context.Context, directory, beneath string) (tracked []Tracked, versioned bool, err error)
	// LeftOut returns those of paths, relative to the repository at
	// directory, that a sparse checkout's rules leave out of its working
	// tree; none where it is not sparse.
	LeftOut(ctx context.Context, directory string, paths []string) ([]string, error)
	// IgnoredOf returns those of paths, relative to the repository at
	// directory, that its version control's ignore rules leave out and
	// its index does not track; none where it keeps no index.
	IgnoredOf(ctx context.Context, directory string, paths []string) ([]string, error)
}

// Tracked is a file a repository's index tracks.
type Tracked struct {
	// Path is the file, relative to the repository.
	Path string
	// Skipped says the checkout leaves it out of its working tree on
	// purpose (skip-worktree).
	Skipped bool
	// Unmerged says a merge left it in conflict.
	Unmerged bool
}

// drift compares what a producer generated with the copies the checkout
// keeps of it: each file the worker produced within the declared
// patterns against the file at its place in the checkout, and each file
// the checkout holds within them against what was produced. A copy that
// differs, one that is missing and one the generator no longer produces
// are each a change that puts the checkout in step. The worker's bytes
// are brought only where a copy is to be written; a copy that is the
// same is known so by its digest.
//
// Whether the checkout keeps a copy is read of its version control, file
// by file (Checkout): a region keeps one where the index tracks a file of
// it or the working tree holds one, or where its owner says it does
// (plan.KeptAlways); one its owner says it does not keep is not
// compared. Of a region kept, a file the working tree holds is compared,
// whatever the index says of it; one it lacks that the index tracks is
// missing, unless the checkout leaves it out on purpose (skip-worktree);
// and one it lacks that the index does not track is missing, unless a
// sparse checkout's rules leave it out. What is left out is neither
// compared nor written, and is said (unwritten).
func (runner Runner) drift(ctx context.Context, snapshot *source.Snapshot, action plan.Action, left map[string]exec.Held) (changes []source.Change, unwritten []string, err error) {
	repository := snapshot.Paths[action.Repository]
	checkout := filepath.Join(snapshot.Root, filepath.FromSlash(repository))
	// What is brought to be compared is its own to delete: a directory
	// made here, for one claim of this action, which nothing else names.
	// It is gone however this ends.
	var made []string
	defer func() {
		for _, dir := range made {
			_ = os.RemoveAll(dir)
		}
	}()
	for _, claim := range action.GeneratedSources {
		if claim.Producer != action.Label || claim.Repository != action.Repository || claim.Kept == plan.KeptNever {
			continue
		}
		committed, err := snapshot.Within(ctx, action.Repository, claim.Directory, claim.Patterns)
		if err != nil {
			return nil, nil, err
		}
		tracked := map[string]Tracked{}
		if runner.Checkout != nil {
			listed, _, err := runner.Checkout.Tracked(ctx, checkout, claim.Directory)
			if err != nil {
				return nil, nil, err
			}
			for _, each := range listed {
				// What the repository's ignore file names is none of the
				// run's, as the listing above holds it, whatever the index
				// tracks there.
				if claim.Covers(claim.Repository, each.Path) && !snapshot.Ignores(action.Repository, each.Path) {
					tracked[each.Path] = each
				}
			}
		}
		if len(committed) == 0 && len(tracked) == 0 && claim.Kept != plan.KeptAlways {
			continue
		}
		at := path.Join(repository, action.ProjectRoot, strings.TrimSuffix(claim.Output, "/"))
		held, there := left[at]
		if !there || !held.Directory {
			return nil, nil, fmt.Errorf("%s left no directory at %s, which it says it generates", action.Label, claim.Output)
		}
		produced, err := runner.Answers.List(ctx, held)
		if err != nil {
			return nil, nil, err
		}
		var brought string
		bring := func(file string) ([]byte, error) {
			if brought == "" {
				if err := os.MkdirAll(runner.Kept, 0o755); err != nil {
					return nil, err
				}
				dir, err := os.MkdirTemp(runner.Kept, "drift-")
				if err != nil {
					return nil, err
				}
				made = append(made, dir)
				brought = filepath.Join(dir, "produced")
				if err := runner.Answers.Materialize(ctx, held, brought); err != nil {
					return nil, err
				}
			}
			return os.ReadFile(filepath.Join(brought, filepath.FromSlash(file)))
		}
		seen := map[string]bool{}
		// What the working tree lacks and the index does not track, by
		// what the worker left of it, is missing unless a sparse
		// checkout's rules leave it out.
		type missing struct {
			file       string
			executable bool
		}
		untracked := map[string]missing{}
		for _, file := range slices.Sorted(maps.Keys(produced)) {
			each := produced[file]
			if each.Directory || !claim.AllowsOutput(file) {
				continue
			}
			target := path.Join(claim.Directory, file)
			seen[target] = true
			was, _, executable, err := snapshot.File(filepath.Join(checkout, filepath.FromSlash(target)))
			index, isTracked := tracked[target]
			switch {
			case err == nil && was == each.Digest.Hash && executable == each.Executable:
				continue
			case err == nil:
				content, err := bring(file)
				if err != nil {
					return nil, nil, err
				}
				changes = append(changes, source.Change{Path: target, Kind: source.Replace, Content: content, Executable: each.Executable, From: was})
			case isTracked && index.Skipped:
				// The checkout leaves it out on purpose.
				unwritten = append(unwritten, target)
			case isTracked:
				content, err := bring(file)
				if err != nil {
					return nil, nil, err
				}
				changes = append(changes, source.Change{Path: target, Kind: source.Create, Content: content, Executable: each.Executable})
			default:
				untracked[target] = missing{file: file, executable: each.Executable}
			}
		}
		if len(untracked) > 0 {
			var outside []string
			if runner.Checkout != nil {
				if outside, err = runner.Checkout.LeftOut(ctx, checkout, slices.Sorted(maps.Keys(untracked))); err != nil {
					return nil, nil, err
				}
			}
			for _, target := range slices.Sorted(maps.Keys(untracked)) {
				if slices.Contains(outside, target) {
					unwritten = append(unwritten, target)
					continue
				}
				content, err := bring(untracked[target].file)
				if err != nil {
					return nil, nil, err
				}
				changes = append(changes, source.Change{Path: target, Kind: source.Create, Content: content, Executable: untracked[target].executable})
			}
		}
		// What the checkout holds within the patterns and the generator
		// did not produce is stale, and goes. It is the producer's to
		// delete because the claim is its own: beneath its project, or,
		// outside it, where the Component there says in its catalog file
		// that the producer's Component generates it (evaluation refuses
		// any other claim before anything runs).
		for _, file := range committed {
			if seen[file] {
				continue
			}
			was, _, _, err := snapshot.File(filepath.Join(checkout, filepath.FromSlash(file)))
			if err != nil {
				return nil, nil, err
			}
			changes = append(changes, source.Change{Path: file, Kind: source.Delete, From: was})
		}
	}
	sort.Slice(changes, func(i, j int) bool { return changes[i].Path < changes[j].Path })
	sort.Strings(unwritten)
	return changes, unwritten, nil
}
