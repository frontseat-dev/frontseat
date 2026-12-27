package evaluate

import (
	"context"
	"slices"
	"sync"

	"github.com/frontseat-dev/frontseat/build/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
)

// retainedResult is what an engine keeps: an evaluation, and the actions
// of the plan last made of it.
type retainedResult struct {
	checked    *plan.CheckedActions
	selection  *plan.Selection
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
}

// trackedSource is a source that records what is read through it.
type trackedSource struct {
	Source
	mu        sync.Mutex
	recorders map[string]*pluginhost.Recorder
	digests   map[string][]pluginhost.Read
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
	r := &trackedReads{repositories: slices.Clone(o.Source.Repositories()), byRepository: map[string][]pluginhost.Read{}}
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

// A new evaluation starts without checked definitions. A failed target
// selection leaves the previous selection and order untouched.
func (r *retainedResult) choose(targets, only []string) ([]plan.Action, []plan.Action, error) {
	if r.checked == nil {
		checked, err := plan.NewCheckedActions(r.evaluation.Actions)
		if err != nil {
			return nil, nil, err
		}
		r.checked = checked
	}
	return r.checked.Of(r.evaluation.Entities, targets, only)
}
