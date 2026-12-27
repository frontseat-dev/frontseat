package run

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/frontseat-dev/frontseat/build/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/source"
	"github.com/frontseat-dev/frontseat/build/execution"
)

// An action that generates source in place (Action.changes) is given the
// files of its root to write, and the worker keeps what it changed of
// them (execution.Result.Changes): every path it wrote, made, linked or
// removed, a file it wrote with the bytes it held already among them.
// Those are its result, which is held to the checkout as the checkout is
// now (inPlace): a file written that holds those bytes and that mode, a
// link that leads there, and a path removed that is not there, are in
// step; anything else is a change that puts the checkout in step, which
// a run asked to fix writes, over the file as the build read it. A path
// the repository's version control ignores and does not track is a
// byproduct, by the repository's own word: neither compared nor written.
// So a result kept from another tree is held to this one: what the
// action did not touch of the checkout is not among its changes, what it
// read is in what it was seen to read, and what it wrote without reading
// is held to what it wrote, as a run of it now would leave it.

// inPlace returns the changes that put the checkout in step with what an
// action that generates source in place changed. A change the action
// may not make fails it, naming the path: one outside its project or its
// patterns, in what version control or the host keeps, in a directory it
// changes nothing of (plan.Action.Unchangeable), through a link of the
// checkout, or a link that leads out of its project.
func (runner Runner) inPlace(ctx context.Context, snapshot *source.Snapshot, action plan.Action, done execution.Result) ([]source.Change, error) {
	if done.Observation == nil {
		return nil, fmt.Errorf("%s generates source in place and was answered with no record of what it touched", action.Label)
	}
	repository := snapshot.Paths[action.Repository]
	checkout := filepath.Join(snapshot.Root, filepath.FromSlash(repository))
	written := map[string]execution.Change{}
	var removed []string
	for _, change := range done.Changes {
		// What it left in the host's own place of its root, its home and
		// what it was handed of other repositories, is its scratch, and
		// no change of the source.
		if top, _, _ := strings.Cut(change.Path, "/"); top == ".frontseat" {
			continue
		}
		if why := mayNotChange(action, checkout, change); why != "" {
			return nil, fmt.Errorf("%s changed %s, %s", action.Label, path.Join(action.Repository, change.Path), why)
		}
		if change.Effect == execution.PathRemoved {
			removed = append(removed, change.Path)
			continue
		}
		written[change.Path] = change
	}
	// What a path removed held in the checkout, and what a file or a
	// link put in a directory's place replaced there, is gone but what is
	// written there again: each file beneath it that the action may
	// change. What its patterns leave out was none of its to remove, and
	// stays.
	gone := map[string]bool{}
	for _, at := range append(removed, slices.Sorted(maps.Keys(written))...) {
		there := filepath.Join(checkout, filepath.FromSlash(at))
		info, err := os.Lstat(there)
		if _, replaced := written[at]; replaced && (err != nil || !info.IsDir()) {
			continue
		}
		var beneath []string
		if err == nil && info.IsDir() {
			if beneath, err = snapshot.Within(ctx, action.Repository, at, []string{"**"}); err != nil {
				return nil, err
			}
		} else {
			beneath = []string{at}
		}
		for _, file := range beneath {
			if _, again := written[file]; again || file != at && mayNotChange(action, checkout, execution.Change{Path: file, Effect: execution.PathRemoved}) != "" {
				continue
			}
			gone[file] = true
		}
	}
	paths := slices.Sorted(maps.Keys(written))
	paths = append(paths, slices.Sorted(maps.Keys(gone))...)
	// What the repository ignores and does not track is a byproduct, and
	// so is what its ignore file for builds names, which is none of a
	// run's.
	byproduct := map[string]bool{}
	if runner.Checkout != nil {
		ignored, err := runner.Checkout.IgnoredOf(ctx, checkout, paths)
		if err != nil {
			return nil, err
		}
		for _, each := range ignored {
			byproduct[each] = true
		}
	}
	var changes []source.Change
	for _, at := range slices.Sorted(maps.Keys(gone)) {
		if byproduct[at] || snapshot.Ignores(action.Repository, at) {
			continue
		}
		there := filepath.Join(checkout, filepath.FromSlash(at))
		info, err := os.Lstat(there)
		switch {
		case errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR):
			// Not there: in step, whatever was there before.
			continue
		case err != nil:
			return nil, err
		case info.IsDir():
			// An empty directory is nothing a checkout keeps.
			continue
		case info.Mode()&fs.ModeSymlink != 0:
			// A link is removed as a link, never for what it leads to.
			to, err := os.Readlink(there)
			if err != nil {
				return nil, err
			}
			changes = append(changes, source.Change{Path: at, Kind: source.Delete, From: source.LinkFrom(to)})
			continue
		}
		was, _, _, err := snapshot.File(there)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			// Not there: in step, whatever was there before.
		case err != nil:
			return nil, err
		default:
			changes = append(changes, source.Change{Path: at, Kind: source.Delete, From: was})
		}
	}
	for _, at := range slices.Sorted(maps.Keys(written)) {
		if byproduct[at] || snapshot.Ignores(action.Repository, at) {
			continue
		}
		change := written[at]
		there := filepath.Join(checkout, filepath.FromSlash(at))
		if change.Effect == execution.LinkMade {
			to, err := os.Readlink(there)
			if err == nil && to == change.Target {
				continue
			}
			from, err := linkFrom(snapshot, there)
			if err != nil {
				return nil, err
			}
			changes = append(changes, source.Change{Path: at, Kind: source.Link, Target: change.Target, From: from})
			continue
		}
		// What is in its place is gone first (above): a directory, or a
		// file where a directory is written.
		was, _, executable, err := "", int64(0), false, error(nil)
		info, statErr := os.Lstat(there)
		absent := errors.Is(statErr, fs.ErrNotExist) || errors.Is(statErr, syscall.ENOTDIR) || statErr == nil && info.IsDir() || gone[path.Dir(at)]
		if !absent {
			was, _, executable, err = snapshot.File(there)
			absent = errors.Is(err, fs.ErrNotExist)
		}
		switch {
		case err == nil && was == change.File.Digest.Hash && executable == change.File.Executable:
			continue
		case err != nil && !absent:
			return nil, err
		}
		// The worker's bytes are brought only where they are written.
		content, err := runner.Answers.Bring(ctx, execution.Held{Digest: change.File.Digest})
		if err != nil {
			return nil, err
		}
		if absent {
			changes = append(changes, source.Change{Path: at, Kind: source.Create, Content: content, Executable: change.File.Executable})
			continue
		}
		changes = append(changes, source.Change{Path: at, Kind: source.Replace, Content: content, Executable: change.File.Executable, From: was})
	}
	return changes, nil
}

// linkFrom is what a link written at a path of the checkout is written
// over: nothing, a link by where it leads, or a file by its hash.
func linkFrom(snapshot *source.Snapshot, there string) (string, error) {
	info, err := os.Lstat(there)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return "", nil
	case err != nil:
		return "", err
	case info.Mode()&fs.ModeSymlink != 0:
		to, err := os.Readlink(there)
		if err != nil {
			return "", err
		}
		return source.LinkFrom(to), nil
	}
	was, _, _, err := snapshot.File(there)
	return was, err
}

// mayNotChange says why an action that generates source in place may not
// have changed a path, of the checkout at checkout; nothing where it may.
// Its path is relative to the action's root, at the top of which its own
// repository is.
func mayNotChange(action plan.Action, checkout string, change execution.Change) string {
	at := change.Path
	if at == "" || path.Clean(at) != at || path.IsAbs(at) || !filepath.IsLocal(filepath.FromSlash(at)) {
		return "which is no path of its repository written plainly"
	}
	project := path.Clean(action.ProjectRoot)
	if project != "." && !strings.HasPrefix(at, project+"/") {
		return "which is not beneath its project " + path.Join(action.Repository, project)
	}
	if parts := strings.Split(at, "/"); slices.Contains(parts, ".frontseat") || slices.Contains(parts, ".git") {
		return "which is in what version control or the host keeps, and no action's to change"
	}
	if !action.Changes(at) {
		return "which none of the patterns it changes selects"
	}
	for _, unchangeable := range action.Unchangeable {
		if at == unchangeable || strings.HasPrefix(at, unchangeable+"/") || strings.HasPrefix(unchangeable, at+"/") {
			return "which is in " + path.Join(action.Repository, unchangeable) + ", a generated directory or another Component's, which it changes nothing of"
		}
	}
	// Each directory on the way is one of the checkout, never a link
	// that would have the change land elsewhere.
	for above := path.Dir(at); above != "."; above = path.Dir(above) {
		info, err := os.Lstat(filepath.Join(checkout, filepath.FromSlash(above)))
		if err == nil && info.Mode()&fs.ModeSymlink != 0 {
			return "through " + above + ", which is a link of the checkout"
		}
	}
	// A file written where the checkout has a link would be written
	// through it, to wherever it leads.
	if info, err := os.Lstat(filepath.Join(checkout, filepath.FromSlash(at))); err == nil && info.Mode()&fs.ModeSymlink != 0 && change.Effect == execution.FileWritten {
		return "where the checkout has a link, which a file is not written through"
	}
	if change.Effect == execution.LinkMade {
		target := change.Target
		led := path.Clean(path.Join(path.Dir(at), target))
		if target == "" || path.IsAbs(target) || !filepath.IsLocal(filepath.FromSlash(led)) || project != "." && led != project && !strings.HasPrefix(led, project+"/") {
			return "a link that leads out of its project, to " + target
		}
	}
	return ""
}
