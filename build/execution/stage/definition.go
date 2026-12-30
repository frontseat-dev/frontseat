package stage

import (
	"context"
	"crypto/sha256"
	"errors"
	"maps"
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

// Check retains the staged excerpts, never the source snapshot or runner.
func (inputs Inputs) Check(excerpts plan.Excerpter) plan.ProjectionCheck {
	if len(inputs) == 0 || excerpts == nil {
		return nil
	}
	return &projectionCheck{inputs, excerpts}
}

type projectionCheck struct {
	inputs   Inputs
	excerpts plan.Excerpter
}

// All evaluations of a plan share the daemon's excerpter and one DICE
// graph. The factory retains neither the first root nor any snapshot.
func (c *projectionCheck) NewComparison() func() plan.ProjectionBatch {
	excerpts := c.excerpts
	graph := new(Definitions)
	return func() plan.ProjectionBatch {
		return &evaluationBatch{graph: graph, excerpts: excerpts}
	}
}

type evaluationBatch struct {
	graph    *Definitions
	excerpts plan.Excerpter
	edits    Edits
}

func (b *evaluationBatch) Record(i int, a *plan.Action, check plan.ProjectionCheck, repo, name string) bool {
	c, ok := check.(*projectionCheck)
	return ok && b.edits.Record(i, a, c.inputs, repo, name)
}

func (b *evaluationBatch) Resolve(ctx context.Context, src plan.InputSource, direct map[int]bool) map[int]bool {
	snapshot, ok := src.(*source.Snapshot)
	if !ok {
		if direct == nil {
			direct = make(map[int]bool)
		}
		for i := range b.edits {
			direct[i] = true
		}
		return direct
	}
	comparison, changed := b.graph.Begin(ctx, snapshot, b.excerpts, b.edits, direct)
	comparison.Close()
	return changed
}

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
// Staging resolved provider copies. Workspace paths may also have aliases.
func (e *Edits) Record(i int, a *plan.Action, inputs Inputs, repo, name string) bool {
	want, ok := inputs[name]
	if !ok || repo != a.Repository {
		return false
	}
	if len(a.WorkspaceFiles) > 0 {
		files := plan.Changes{repo: {name}}
		if files.Reads(plan.Action{Repository: repo, WorkspaceFiles: a.WorkspaceFiles}) {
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

// Definitions belongs to one checked selection. Only the last input comparison's
// dependency closure survives. The live transaction owns the snapshot
// and plugin callbacks.
type Definitions struct {
	once   sync.Once
	engine *dice.Engine[*batch]
}

// Comparisons owns the input and output queries for a single execution
// attempt. Input projections are computed before scheduling starts.
type Comparisons struct {
	ctx   context.Context
	graph *Definitions
	once  sync.Once
	tx    *dice.Transaction[*batch]
	roots []actionDefinitionKey
}

// Transaction starts a revision lazily if only producer outputs changed.
func (a *Comparisons) Transaction() *dice.Transaction[*batch] {
	a.open(nil, nil)
	return a.tx
}

func (a *Comparisons) open(input *batch, supply func(*dice.TransactionUpdater[*batch])) {
	a.once.Do(func() {
		g := a.graph
		if input == nil {
			// Output-only attempts have no input roots to retain. Closing
			// one on the selection's engine would evict its verified inputs.
			g = new(Definitions)
		}
		g.once.Do(func() { g.engine = dice.NewEngine[*batch]() })
		u := g.engine.Updater(input)
		if supply != nil {
			supply(u)
		}
		tx, err := u.Commit(a.ctx)
		if err == nil {
			a.tx = tx
		}
	})
}

// Close releases the attempt's output comparisons after all workers join.
// Preserve the staged inputs and projections reached by this selection.
func (a *Comparisons) Close() {
	a.once.Do(func() {}) // Closing an unused attempt must not open a transaction.
	if a.tx != nil {
		dice.CloseRetaining(a.tx, a.roots...)
	}
}

type batch struct {
	observations *source.ValidationBatch
	snapshot     *source.Snapshot
	excerpts     plan.Excerpter
	files        map[inputKey]map[string]struct{}
}

// Begin compares each action with its staged values. Group only
// surviving readers, so full edits never trigger speculative plugin work.
func (g *Definitions) Begin(ctx context.Context, s *source.Snapshot, excerpts plan.Excerpter, e Edits, changed map[int]bool) (*Comparisons, map[int]bool) {
	a := &Comparisons{ctx: ctx, graph: g}
	if len(e) == 0 {
		return a, changed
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
		return a, changed
	}
	c.observations = s.ValidationBatch(ctx)
	defer c.observations.Close()
	a.open(c, func(u *dice.TransactionUpdater[*batch]) {
		for k := range c.files {
			// A plugin can fail or its batch membership can change even
			// when its files match. Recheck it once per attempt.
			dice.Changed(u, k)
		}
		for i, d := range e {
			if !changed[i] {
				d.want = maps.Clone(d.want)
				dice.ChangedTo(u, stagedKey(i), d)
				a.roots = append(a.roots, actionDefinitionKey(i))
			}
		}
	})
	var matches []bool
	if a.tx != nil {
		if values, err := dice.ComputeMany(a.tx, a.roots, 1); err == nil {
			matches = values
		}
	}
	for i, root := range a.roots {
		if i < len(matches) && matches[i] {
			continue
		}
		if changed == nil {
			changed = make(map[int]bool)
		}
		changed[int(root)] = true
	}
	return a, changed
}

// One batch per repository and plugin, shared by all its readers.
type inputKey struct{ repository, plugin string }

func (inputKey) Equal(a, b Inputs) bool { return maps.Equal(a, b) }

func (k inputKey) Compute(ctx *dice.Computations[*batch]) (Inputs, error) {
	e := ctx.Input
	names := slices.Sorted(maps.Keys(e.files[k]))
	files := make([]plan.Whole, 0, len(names))
	runs := make([]bool, 0, len(names))
	for _, name := range names {
		hash, size, executable, found, err := e.observations.File(ctx.Context, k.repository, name)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err == nil && found && size <= plan.ExcerptedAtMost {
			files = append(files, plan.Whole{Path: name, Hash: hash, Size: size})
			runs = append(runs, executable)
		}
	}
	if len(files) == 0 || ctx.Err() != nil {
		return nil, ctx.Err()
	}
	parts, err := cut(ctx.Context, e.snapshot, e.excerpts, k.repository, k.plugin, files)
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

type projectionKey string
type projection struct {
	value     inputValue
	available bool
}

func (k projectionKey) Project(values Inputs, _ *batch) projection {
	value, ok := values[string(k)]
	return projection{value, ok}
}
func (projectionKey) Equal(a, b projection) bool { return a == b }

type stagedKey int

func (stagedKey) Compute(*dice.Computations[*batch]) (definition, error) {
	return definition{}, errors.New("missing staged definition")
}
func (stagedKey) Equal(a, b definition) bool { return a.input == b.input && maps.Equal(a.want, b.want) }

type actionDefinitionKey int

func (k actionDefinitionKey) Compute(c *dice.Computations[*batch]) (bool, error) {
	d, err := dice.Compute(c, stagedKey(k))
	if err != nil {
		return false, err
	}
	base, err := dice.ComputeOpaque(c, d.input)
	if err != nil {
		return false, err
	}
	for name, want := range d.want {
		got, err := dice.Projection(c, base, projectionKey(name))
		if err != nil || !got.available || got.value != want {
			return false, err
		}
	}
	return true, nil
}
func (actionDefinitionKey) Equal(a, b bool) bool { return a == b }
