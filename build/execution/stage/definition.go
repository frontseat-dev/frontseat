package stage

import (
	"context"
	"crypto/sha256"
	"maps"
	"path/filepath"
	"slices"
	"sync"

	"github.com/frontseat-dev/frontseat/build/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/source"
	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/dice"
)

// Inputs records just the projections that were actually staged. Full
// files, placeholders and files written by the action have no entry.
type Inputs map[string]inputValue

type inputValue struct {
	digest     [sha256.Size]byte
	executable bool
}

func valueOf(w execution.Written) inputValue {
	return inputValue{sha256.Sum256(w.Content), w.Executable}
}

// Edits holds the previous values of just the projections touched by this
// comparison. A full input invalidates the action without consulting DICE.
type Edits map[int]definition

type definition struct {
	input inputKey
	want  Inputs
}

// Record reports whether the decision for a changed path can be deferred.
// Another copy supplied by a project or the workspace may need all bytes.
func (e *Edits) Record(i int, a *plan.Action, inputs Inputs, repo, name string) bool {
	want, ok := inputs[name]
	if !ok || repo != a.Repository {
		return false
	}
	if len(a.Handed) > 0 || len(a.WorkspaceFiles) > 0 {
		files := plan.Changes{repo: {name}}
		if files.Reads(plan.Action{Repository: repo, Handed: a.Handed, WorkspaceFiles: a.WorkspaceFiles}) {
			return false
		}
	}
	if *e == nil {
		*e = make(Edits)
	}
	d := (*e)[i]
	if d.want == nil {
		d = definition{input: inputKey{repo, a.Label.Plugin}, want: make(Inputs)}
		(*e)[i] = d
	}
	d.want[name] = want
	return true
}

// Definitions belongs to one checked selection. Only the last comparison's
// dependency closure survives. Snapshots and plugin calls stay outside it.
type Definitions struct {
	mu     sync.Mutex
	engine *dice.Engine[*comparison]
}

type comparison struct {
	edits    Edits
	observed map[inputKey]Inputs
}

type batch struct {
	snapshot *source.Snapshot
	excerpts plan.Excerpter
	files    map[inputKey]map[string]struct{}
}

// Invalidate compares each action with its staged values. Group only
// surviving readers, so full edits never trigger speculative plugin work.
func (g *Definitions) Invalidate(ctx context.Context, s *source.Snapshot, excerpts plan.Excerpter, e Edits, changed map[int]bool) map[int]bool {
	if len(e) == 0 {
		return changed
	}
	c := &batch{snapshot: s, excerpts: excerpts, files: make(map[inputKey]map[string]struct{})}
	for i, d := range e {
		if changed[i] {
			continue
		}
		names := c.files[d.input]
		if names == nil {
			names = make(map[string]struct{})
			c.files[d.input] = names
		}
		for name := range d.want {
			names[name] = struct{}{}
		}
	}
	if len(c.files) == 0 {
		return changed
	}
	current := &comparison{edits: e, observed: make(map[inputKey]Inputs, len(c.files))}
	for k := range c.files {
		values, err := c.read(ctx, k)
		if err != nil {
			break // Commit will reject the cancelled context.
		}
		current.observed[k] = values
	}

	// Serialize only the in-memory revision. Overlapping builds can arrive
	// in either order, so each supplies both sides of every comparison.
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.engine == nil {
		g.engine = dice.NewEngine[*comparison]()
	}
	u := g.engine.Updater(current)
	for k, names := range c.files {
		for name := range names {
			dice.Changed(u, projectionKey{k, name})
		}
	}
	roots := make([]actionDefinitionKey, 0, len(e))
	for i := range e {
		if !changed[i] {
			dice.Changed(u, stagedKey(i))
			roots = append(roots, actionDefinitionKey(i))
		}
	}
	tx, err := u.Commit(ctx)
	var matches []bool
	if err == nil {
		// Plugin I/O is already complete. Batch the small in-memory
		// comparisons on one worker and publish their results together.
		matches, err = dice.ComputeMany(tx, roots, 1)
		tx.Close()
		// Even a cancelled comparison must release obsolete paths.
		_ = dice.Retain(context.WithoutCancel(ctx), g.engine, roots...)
	}
	for i, root := range roots {
		if err == nil && matches[i] {
			continue
		}
		if changed == nil {
			changed = make(map[int]bool)
		}
		changed[int(root)] = true
	}
	return changed
}

// One batch per repository and plugin, shared by all its readers.
type inputKey struct{ repository, plugin string }

func (e *batch) read(ctx context.Context, k inputKey) (Inputs, error) {
	dir := filepath.Join(e.snapshot.Root, filepath.FromSlash(e.snapshot.Paths[k.repository]))
	names := slices.Sorted(maps.Keys(e.files[k]))
	files := make([]plan.Whole, 0, len(names))
	runs := make([]bool, 0, len(names))
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		file, executable, err := excerptFile(e.snapshot, dir, name)
		if err != nil || file.Size > plan.ExcerptedAtMost {
			continue
		}
		files = append(files, file)
		runs = append(runs, executable)
	}
	if len(files) == 0 || ctx.Err() != nil {
		return nil, ctx.Err()
	}
	parts, err := cut(ctx, e.snapshot, e.excerpts, k.repository, k.plugin, files)
	if err != nil {
		// Ordinary staging owns diagnostics and retries.
		return nil, ctx.Err()
	}
	values := make(Inputs, len(files))
	for i, file := range files {
		values[file.Path] = valueOf(execution.Written{Content: parts[i], Executable: runs[i]})
	}
	return values, nil
}

type projectionKey struct {
	input inputKey
	name  string
}
type projection struct {
	value     inputValue
	available bool
}

func (k projectionKey) Compute(c *dice.Computations[*comparison]) (projection, error) {
	v, ok := c.Input.observed[k.input][k.name]
	return projection{v, ok}, nil
}
func (projectionKey) Equal(a, b projection) bool { return a == b }

type stagedKey int

func (k stagedKey) Compute(c *dice.Computations[*comparison]) (definition, error) {
	d := c.Input.edits[int(k)]
	d.want = maps.Clone(d.want)
	return d, nil
}
func (stagedKey) Equal(a, b definition) bool { return a.input == b.input && maps.Equal(a.want, b.want) }

type actionDefinitionKey int

func (k actionDefinitionKey) Compute(c *dice.Computations[*comparison]) (bool, error) {
	d, err := dice.Compute(c, stagedKey(k))
	if err != nil {
		return false, err
	}
	for name, want := range d.want {
		got, err := dice.Compute(c, projectionKey{d.input, name})
		if err != nil || !got.available || got.value != want {
			return false, err
		}
	}
	return true, nil
}
func (actionDefinitionKey) Equal(a, b bool) bool { return a == b }
