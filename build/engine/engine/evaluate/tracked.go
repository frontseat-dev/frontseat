package evaluate

import (
	"context"
	"errors"
	"slices"
	"sync"

	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/engine/source"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
)

// retainedResult is what an engine keeps: an evaluation, and the actions
// of the plan last made of it.
type retainedResult struct {
	evaluation Evaluation
	actions    []plan.Action
	// publishes are the actions of the evaluation that publish, found
	// once: few workspaces publish, and no build should look again.
	publishes []plan.Action
}

// trackedReads is what an evaluation read of each repository beside what
// its plugins' kept answers read: by it the evaluation is held to a later
// source.
type trackedReads struct {
	repositories []string
	byRepository map[string][]pluginhost.Read
	// versions are what each repository's version control was asked and
	// said: which file it tracks, and what it ignores.
	versions map[string]*versionsRead
}

// versionsRead is what a repository's version control said to an
// evaluation: of each file asked whether it is tracked, and what it
// ignores, or that it cannot tell (unversioned).
type versionsRead struct {
	tracked     map[string]bool
	ignored     []string
	askedIgnore bool
	unversioned bool
}

func (r *trackedReads) same(ctx context.Context, src Source) (bool, error) {
	if r == nil || !slices.Equal(r.repositories, src.Repositories()) {
		return false, nil
	}
	for _, name := range r.repositories {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		same, err := pluginhost.Same(ctx, repositoryView{source: src, repository: name}, r.byRepository[name])
		if err != nil || !same {
			return false, err
		}
		if said := r.versions[name]; said != nil {
			if same, err := said.same(ctx, src, name); err != nil || !same {
				return false, err
			}
		}
	}
	return true, nil
}

// same says whether a repository's version control says now what it
// said: each file asked of is tracked or not as it was, and it ignores
// what it ignored.
func (v *versionsRead) same(ctx context.Context, src Source, repository string) (bool, error) {
	versioned, ok := src.(tracked)
	told, tells := src.(ignoring)
	if !ok || !tells {
		return false, nil
	}
	// Whether the repository is versioned at all first: one that has
	// become a checkout, or is one no longer, is given otherwise whatever
	// else it says.
	ignored, err := told.Ignored(ctx, repository)
	switch {
	case errors.Is(err, source.ErrUnversioned):
		return v.unversioned, nil
	case err != nil:
		return false, err
	case v.unversioned:
		return false, nil
	case v.askedIgnore && !slices.Equal(ignored, v.ignored):
		return false, nil
	}
	for file, was := range v.tracked {
		is, err := versioned.Tracked(ctx, repository, file)
		if err != nil || is != was {
			return false, err
		}
	}
	return true, nil
}

// trackedSource is a source that records what is read through it.
type trackedSource struct {
	Source
	mu        sync.Mutex
	recorders map[string]*pluginhost.Recorder
	digests   map[string][]pluginhost.Read
	versions  map[string]*versionsRead
}

// said is what a repository's version control said through it so far,
// made where nothing was; its lock is held.
func (o *trackedSource) said(repository string) *versionsRead {
	if o.versions == nil {
		o.versions = map[string]*versionsRead{}
	}
	if o.versions[repository] == nil {
		o.versions[repository] = &versionsRead{tracked: map[string]bool{}}
	}
	return o.versions[repository]
}

// Tracked is the source's, where it tells, recorded.
func (o *trackedSource) Tracked(ctx context.Context, repository, file string) (bool, error) {
	versioned, ok := o.Source.(tracked)
	if !ok {
		return false, source.ErrUnversioned
	}
	is, err := versioned.Tracked(ctx, repository, file)
	o.mu.Lock()
	defer o.mu.Unlock()
	switch {
	case errors.Is(err, source.ErrUnversioned):
		o.said(repository).unversioned = true
	case err == nil:
		o.said(repository).tracked[file] = is
	}
	return is, err
}

// Ignored is the source's, where it tells, recorded.
func (o *trackedSource) Ignored(ctx context.Context, repository string) ([]string, error) {
	told, ok := o.Source.(ignoring)
	if !ok {
		return nil, source.ErrUnversioned
	}
	ignored, err := told.Ignored(ctx, repository)
	o.mu.Lock()
	defer o.mu.Unlock()
	switch {
	case errors.Is(err, source.ErrUnversioned):
		o.said(repository).unversioned, o.said(repository).askedIgnore = true, true
	case err == nil:
		o.said(repository).ignored, o.said(repository).askedIgnore = slices.Clone(ignored), true
	}
	return ignored, err
}

func (o *trackedSource) recorder(name string) *pluginhost.Recorder {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.recorders[name] == nil {
		o.recorders[name] = &pluginhost.Recorder{Source: repositoryView{source: o.Source, repository: name}}
	}
	return o.recorders[name]
}
func (o *trackedSource) Read(ctx context.Context, repository, path string) ([]byte, bool, error) {
	return o.recorder(repository).Read(ctx, path)
}
func (o *trackedSource) Within(ctx context.Context, repository, directory string, patterns []string) ([]string, error) {
	return o.recorder(repository).Glob(ctx, directory, patterns)
}
func (o *trackedSource) Digest(ctx context.Context, repository, path string) (string, bool, error) {
	digest, found, err := o.Source.Digest(ctx, repository, path)
	if err == nil {
		o.mu.Lock()
		defer o.mu.Unlock()
		if o.digests == nil {
			o.digests = map[string][]pluginhost.Read{}
		}
		if !found {
			digest = ""
		}
		o.digests[repository] = append(o.digests[repository], pluginhost.Read{Import: "read", Argument: path, Found: found, Digest: digest})
	}
	return digest, found, err
}
func (o *trackedSource) reads() *trackedReads {
	o.mu.Lock()
	defer o.mu.Unlock()
	r := &trackedReads{repositories: slices.Clone(o.Source.Repositories()), byRepository: map[string][]pluginhost.Read{}, versions: o.versions}
	for _, name := range r.repositories {
		all := slices.Clone(o.digests[name])
		if recorder := o.recorders[name]; recorder != nil {
			all = append(all, recorder.Reads()...)
		}
		seen := map[pluginhost.Read]bool{}
		for _, read := range all {
			if !seen[read] {
				r.byRepository[name] = append(r.byRepository[name], read)
				seen[read] = true
			}
		}
	}
	return r
}
