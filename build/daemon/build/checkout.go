package build

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/frontseat-dev/frontseat/build/engine/engine/source"
	runexec "github.com/frontseat-dev/frontseat/build/engine/exec/run"
	"github.com/frontseat-dev/frontseat/common/vcs"
)

// checkout is what a build reads of its checkout's version control:
// which files of a generated directory the index tracks, and which a
// sparse checkout leaves out, to know whether the checkout keeps a copy
// of what is generated (runexec.Checkout). Each repository's index is
// read once a build, looked at before, and what the build's verdicts
// read of it is kept (indexed): the entries of each region it judged. A
// wait for what the build read to change is answered where those
// entries change (git add, git rm), and not where the index file is
// only written again with them (git status refreshing it).
type checkout struct {
	index vcs.Index
	clock func() time.Time

	mu       sync.Mutex
	indexed  map[string]*indexed
	ordering []string
}

// indexed is what a build read of one repository's index: the file and
// how it looked before it was read, every entry, and the regions the
// build's verdicts asked of it.
type indexed struct {
	file    string
	looks   *source.Looks
	listed  []vcs.Tracked
	regions []string
	// rules is how the file a sparse checkout's rules are kept in looked,
	// before the build read the index: what a verdict reads of what is left
	// out (LeftOut) is held to it whole.
	rules *source.Looks
}

var _ runexec.Checkout = (*checkout)(nil)

// Tracked asks the index of the repository at directory which files
// beneath one of its directories it tracks. A repository with no
// version control of its own (no .git where it is) tracks nothing.
func (c *checkout) Tracked(ctx context.Context, directory, beneath string) ([]runexec.Tracked, bool, error) {
	if _, err := os.Lstat(filepath.Join(directory, ".git")); errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	} else if err != nil {
		return nil, false, err
	}
	read, err := c.read(ctx, directory)
	if err != nil {
		return nil, false, err
	}
	c.mu.Lock()
	if !slices.Contains(read.regions, beneath) {
		read.regions = append(read.regions, beneath)
	}
	c.mu.Unlock()
	var out []runexec.Tracked
	for _, each := range within(read.listed, []string{beneath}) {
		out = append(out, runexec.Tracked{Path: each.Path, Skipped: each.Skipped, Unmerged: each.Unmerged})
	}
	return out, true, nil
}

// within are the entries beneath any of regions, "" or "." being the
// whole repository.
func within(listed []vcs.Tracked, regions []string) []vcs.Tracked {
	var out []vcs.Tracked
	for _, each := range listed {
		if slices.ContainsFunc(regions, func(region string) bool {
			return region == "" || region == "." || strings.HasPrefix(each.Path, region+"/")
		}) {
			out = append(out, each)
		}
	}
	return out
}

// entries is what is held of the entries of regions: each path with what
// the index says of it.
func entries(listed []vcs.Tracked, regions []string) string {
	// Each entry once, in order, however the regions were listed.
	held := map[string]vcs.Tracked{}
	for _, each := range within(listed, regions) {
		held[each.Path] = each
	}
	sum := sha256.New()
	for _, path := range slices.Sorted(maps.Keys(held)) {
		each := held[path]
		fmt.Fprintf(sum, "%s\x00%t\x00%t\n", each.Path, each.Skipped, each.Unmerged)
	}
	return hex.EncodeToString(sum.Sum(nil))
}

// LeftOut asks which of paths a sparse checkout's rules leave out.
func (c *checkout) LeftOut(ctx context.Context, directory string, paths []string) ([]string, error) {
	if _, err := os.Lstat(filepath.Join(directory, ".git")); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return c.index.LeftOut(ctx, directory, paths)
}

// IgnoredOf asks which of paths the repository's ignore rules leave out of
// version control and its index does not track. A repository with no
// version control of its own ignores nothing.
func (c *checkout) IgnoredOf(ctx context.Context, directory string, paths []string) ([]string, error) {
	if _, err := os.Lstat(filepath.Join(directory, ".git")); errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return c.index.IgnoredOf(ctx, directory, paths)
}

// read is what a repository's index tracks, read once a build, its file
// looked at before: what the first producer of the build asks is what
// every other is judged by, and a change to the index after is the next
// build's.
func (c *checkout) read(ctx context.Context, directory string) (*indexed, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if read, done := c.indexed[directory]; done {
		return read, nil
	}
	file, err := c.index.IndexFile(ctx, directory)
	if err != nil {
		return nil, err
	}
	sparse, err := c.index.SparseFile(ctx, directory)
	if err != nil {
		return nil, err
	}
	rules, err := look(ctx, c.clock(), sparse)
	if err != nil {
		return nil, err
	}
	looks, err := look(ctx, c.clock(), file)
	if err != nil {
		return nil, err
	}
	listed, err := c.index.Tracked(ctx, directory, "")
	if err != nil {
		return nil, err
	}
	if c.indexed == nil {
		c.indexed = map[string]*indexed{}
	}
	read := &indexed{file: file, looks: looks, listed: listed, rules: rules}
	c.indexed[directory] = read
	c.ordering = append(c.ordering, directory)
	return read, nil
}

// look looks at an index file and reads it through the look, so that
// what a wait holds it to is the file as it was when git read it, or
// before.
func look(ctx context.Context, at time.Time, file string) (*source.Looks, error) {
	looks, err := source.Beside(ctx, at, file)
	if err != nil {
		return nil, err
	}
	if _, err := looks.Read(file, func(r io.Reader) error {
		_, err := io.Copy(io.Discard, r)
		return err
	}); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	return looks, nil
}

// prefetch reads the index of each repository at directories, before the
// build runs anything, so that it is read once, as the build began.
func (c *checkout) prefetch(ctx context.Context, directories []string) error {
	for _, directory := range directories {
		if _, err := os.Lstat(filepath.Join(directory, ".git")); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if _, err := c.read(ctx, directory); err != nil {
			return err
		}
	}
	return nil
}

// Await returns once what the build's verdicts read of an index differs
// from what the index holds now: the entries of a region it judged,
// added, removed or marked otherwise; or once the rules of what a sparse
// checkout leaves out change. Where only the index's file was written
// again, with the same entries, it looks at it again and goes on
// waiting. It names the file. One whose index cannot be read again is
// answered as changed. A build that read no index waits until ctx ends.
// It returns once every look it made has stopped.
func (c *checkout) Await(ctx context.Context, every time.Duration) ([]string, error) {
	c.mu.Lock()
	var held []*indexed
	var directories []string
	for _, directory := range c.ordering {
		if read := c.indexed[directory]; len(read.regions) > 0 {
			held = append(held, read)
			directories = append(directories, directory)
		}
	}
	c.mu.Unlock()
	if len(held) == 0 {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	parent := ctx
	ctx, cancel := context.WithCancel(ctx)
	answers := make(chan []string, 2*len(held))
	var going sync.WaitGroup
	for i, read := range held {
		c.mu.Lock()
		regions := slices.Clone(read.regions)
		c.mu.Unlock()
		// Each wait looks by a copy of its own of how the files looked.
		looks, rules := read.looks.With(), read.rules.With()
		going.Go(func() {
			if changed := c.awaitEntries(ctx, every, directories[i], read, regions, looks); changed != nil {
				answers <- changed
			}
		})
		going.Go(func() {
			if _, err := rules.Await(ctx, every); err == nil || ctx.Err() == nil {
				answers <- []string{read.file}
			}
		})
	}
	var changed []string
	select {
	case changed = <-answers:
	case <-ctx.Done():
	}
	cancel()
	going.Wait()
	if changed == nil {
		return nil, parent.Err()
	}
	return changed, nil
}

// awaitEntries waits on one repository's index, by a look of its own:
// it answers the index's file once the entries of regions differ from
// what the build read, or once the index cannot be read again; nil where
// ctx ended first.
func (c *checkout) awaitEntries(ctx context.Context, every time.Duration, directory string, read *indexed, regions []string, looks *source.Looks) []string {
	was := entries(read.listed, regions)
	for {
		if _, err := looks.Await(ctx, every); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return []string{read.file}
		}
		// The look is taken again before the index is read, so that a
		// write after shows.
		again, err := look(ctx, c.clock(), read.file)
		if err != nil {
			return c.unanswered(ctx, read)
		}
		var listed []vcs.Tracked
		for _, region := range regions {
			some, err := c.index.Tracked(ctx, directory, region)
			if err != nil {
				return c.unanswered(ctx, read)
			}
			listed = append(listed, some...)
		}
		if entries(listed, regions) != was {
			return []string{read.file}
		}
		looks = again
	}
}

// unanswered is what a wait says of an index it could not read again:
// changed, as a file that could not be looked at is, but where ctx ended.
func (c *checkout) unanswered(ctx context.Context, read *indexed) []string {
	if ctx.Err() != nil {
		return nil
	}
	return []string{read.file}
}
