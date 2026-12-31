package evaluate

import (
	"context"
	"errors"
	"path"
	"path/filepath"
	"slices"

	"github.com/frontseat-dev/frontseat/build/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/dice"
)

// One retained evaluation owns the engine. Roots advance independently:
// partial and complete plans can refer to different source snapshots.
type pluginSession struct {
	metadata metadataIndex
	engine   *dice.Engine[*pluginRevision]
	seeded   [rootCount]bool
}

type pluginRoot int

const (
	targetRoot pluginRoot = iota
	wholeRoot
	analysisRoot
	rootCount
)

// Keep only dependencies reachable from roots that are still in use.
func (s *pluginSession) retain(ctx context.Context) error {
	var roots []pluginRoot
	for root, live := range s.seeded {
		if live {
			roots = append(roots, pluginRoot(root))
		}
	}
	return dice.Retain(ctx, s.engine, roots...)
}

// Drop only the replaced plan. A failed selection never gets here.
func (s *pluginSession) drop(ctx context.Context, root pluginRoot) error {
	if !s.seeded[root] {
		return ctx.Err()
	}
	s.seeded[root] = false
	if err := s.retain(ctx); err != nil {
		s.seeded[root] = true
		return err
	}
	return nil
}

// Each generated source view has its own scope.
type observationKey struct {
	root                                pluginRoot
	op, repository, directory, argument string
	index                               int
}

type pluginCall struct {
	root       pluginRoot
	repository string
	scope      int
	reads      []pluginhost.Read
}

func (c pluginCall) key(in pluginhost.Read) observationKey {
	return observationKey{root: c.root, repository: c.repository, index: c.scope, op: in.Import, directory: in.Directory, argument: in.Argument}
}

type pluginGraph struct {
	outputs  evaluationOutputs
	root     pluginRoot
	aliases  map[observationKey][]observationKey
	session  *pluginSession
	requests int
	// The calls own immutable read slices until seeding. Index their
	// entries directly and release the index before replacing any reads.
	observed map[observationKey]*pluginhost.Read
	calls    []pluginCall
}

var errReplyChanged = errors.New("plugin result requires reevaluation")

// Only the transaction owns the source view and pending read replacements.
// The initial transaction uses the exact observations of the original calls.
type pluginRevision struct {
	baseline evaluationOutputs
	metadata metadataIndex
	calls    []pluginCall
	requests int
	seed     map[observationKey]*pluginhost.Read
	view     func(int) Source
	ask      func(int) ([]pluginhost.Read, error)
	updates  map[int][]pluginhost.Read
}

type pluginContext = dice.Computations[*pluginRevision]

func (k observationKey) Compute(ctx *pluginContext) (pluginhost.Read, error) {
	r := ctx.Input
	if r.seed != nil {
		if read := r.seed[k]; read != nil {
			return *read, nil
		}
		return pluginhost.Read{}, errReplyChanged
	}
	return pluginhost.Observe(ctx.Context, repositoryView{metadata: r.metadata, source: r.view(k.index), repository: k.repository}, pluginhost.Read{Import: k.op, Directory: k.directory, Argument: k.argument})
}

func (observationKey) Equal(a, b pluginhost.Read) bool { return a == b }

// A call produces proof that its original reply still holds. A changed
// reply aborts the transaction so ordinary evaluation can rebuild the plan.
type callKey struct {
	root  pluginRoot
	index int
}
type validated struct{}

func (k callKey) Compute(ctx *pluginContext) (validated, error) {
	r := ctx.Input
	call := r.calls[k.index]
	inputs := call.reads
	if r.seed == nil {
		var err error
		inputs, err = r.ask(k.index)
		if err != nil {
			return validated{}, err
		}
	}
	if err := call.link(inputs, ctx); err != nil {
		return validated{}, err
	}
	if r.seed == nil {
		if r.updates == nil {
			r.updates = make(map[int][]pluginhost.Read)
		}
		r.updates[k.index] = inputs
	}
	return validated{}, nil
}

func (callKey) Equal(validated, validated) bool { return true }

func (root pluginRoot) Compute(ctx *pluginContext) (validated, error) {
	r := ctx.Input
	if r.seed == nil {
		return validated{}, errReplyChanged
	}
	for label, value := range r.baseline {
		if len(value) == 0 {
			return validated{}, errReplyChanged
		}
		if _, err := dice.Compute(ctx, evaluationKey{root: root, label: label}); err != nil {
			return validated{}, err
		}
	}
	// Structural changes can invalidate the calls themselves. Record them first.
	for _, group := range r.calls[r.requests:] {
		if err := group.link(group.reads, ctx); err != nil {
			return validated{}, err
		}
	}
	for i, call := range r.calls[:r.requests] {
		if len(call.reads) > 0 {
			if _, err := dice.Compute(ctx, callKey{root, i}); err != nil {
				return validated{}, err
			}
		}
	}
	return validated{}, nil
}
func (pluginRoot) Equal(validated, validated) bool { return true }

// Check consistency immediately, even when an unchanged snapshot lets us
// defer constructing the dependency edges until the first relevant edit.
func (s *pluginSession) record(root pluginRoot, calls []pluginCall, structural *trackedReads) *pluginGraph {
	// Structural observations are direct dependencies of the root. Keep
	// them alongside plugin reads for indexing and source invalidation.
	requests := len(calls)
	if structural != nil {
		for _, repo := range structural.repositories {
			if reads := structural.byRepository[repo]; len(reads) > 0 {
				calls = append(calls, pluginCall{repository: repo, reads: reads})
			}
		}
	}
	p := &pluginGraph{root: root, session: s, calls: calls, requests: requests, observed: make(map[observationKey]*pluginhost.Read)}
	for i := range calls {
		calls[i].root = root
		call := calls[i]
		for j, in := range call.reads {
			key := call.key(in)
			if prior, ok := p.observed[key]; ok {
				if *prior != in {
					return &pluginGraph{}
				}
				continue
			}
			p.observed[key] = &call.reads[j]
			p.indexAlias(key, nil)
		}
	}
	if len(p.observed) == 0 {
		return nil
	}
	return p
}

// Seed with exactly the bytes observed by the original calls. Reading
// again could associate an old reply with newer source.
func (p *pluginGraph) seed(ctx context.Context) error {
	s := p.session
	if s.engine == nil {
		s.engine = dice.NewEngine[*pluginRevision]()
	}
	u := s.engine.Updater(&pluginRevision{calls: p.calls, requests: p.requests, seed: p.observed, baseline: p.outputs})
	for label, value := range p.outputs {
		dice.ChangedTo(u, evaluationKey{root: p.root, label: label}, value)
	}
	tx, err := u.Commit(ctx)
	if err != nil {
		return err
	}
	_, err = dice.Compute(tx, p.root)
	tx.Close()
	if err != nil {
		// Remove committed observations from the failed seed.
		_ = s.retain(context.WithoutCancel(ctx))
		return err
	}
	s.seeded[p.root] = true
	p.observed = nil
	return nil
}

func (c pluginCall) link(inputs []pluginhost.Read, ctx *pluginContext) error {
	for _, in := range inputs {
		actual, err := dice.Compute(ctx, c.key(in))
		if err != nil {
			return err
		}
		if actual != in {
			return errReplyChanged
		}
	}
	return nil
}

// Index alternate spellings and guarded views while recording unique
// reads. Replayed calls can share aliases, so deduplicate on reindexing.
func (p *pluginGraph) indexAlias(original observationKey, seen map[observationKey]bool) {
	if original.op != "read" {
		return
	}
	key := p.fileKey(original.repository, path.Clean(filepath.ToSlash(original.argument)))
	if key == original {
		return
	}
	if seen != nil {
		if seen[original] {
			return
		}
		seen[original] = true
	}
	if p.aliases == nil {
		p.aliases = make(map[observationKey][]observationKey)
	}
	p.aliases[key] = append(p.aliases[key], original)
}

func (p *pluginGraph) indexAliases() {
	p.aliases = nil
	seen := make(map[observationKey]bool)
	for _, call := range p.calls {
		for _, in := range call.reads {
			p.indexAlias(call.key(in), seen)
		}
	}
}

// A localized delta changes named reads, including missing files. Listing
// changes require full validation. Before seeding we can check the original reads
// directly. After seeding DICE owns the current edges and any pending
// invalidations from earlier attempts.
func (p *pluginGraph) readsAny(files plan.Changes) bool {
	for repo, names := range files {
		for _, name := range names {
			key := p.fileKey(repo, name)
			if _, ok := p.observed[key]; ok || len(p.aliases[key]) > 0 {
				return true
			}
		}
	}
	return false
}

func (p *pluginGraph) fileKey(repo, name string) observationKey {
	return observationKey{root: p.root, op: "read", repository: repo, argument: name}
}

// ask returns new observations only after confirming semantic equality.
// The caller publishes new answer handles only after the graph succeeds.
func (p *pluginGraph) validate(ctx context.Context, files plan.Changes, full bool, outputs evaluationOutputs, view func(int) Source, ask func(int) ([]pluginhost.Read, error)) (bool, error) {
	if p == nil {
		return true, ctx.Err()
	}
	if p.session == nil {
		return false, ctx.Err()
	}
	if p.observed != nil {
		if len(outputs) == 0 && !full && (len(files) == 0 || !p.readsAny(files)) {
			return true, ctx.Err()
		}
		if err := p.seed(ctx); err != nil {
			return false, err
		}
	}
	revision := &pluginRevision{metadata: p.session.metadata, calls: p.calls, view: view, ask: ask}
	u := p.session.engine.Updater(revision)
	for label, value := range outputs {
		dice.ChangedTo(u, evaluationKey{root: p.root, label: label}, value)
	}
	// Calls can share reads, and one edit can be reported more than once.
	// Submit each observation once, preserving distinct guarded views.
	seen := make(map[observationKey]bool)
	invalidate := func(key observationKey) {
		if !seen[key] {
			seen[key] = true
			dice.Changed(u, key)
		}
	}
	if full {
		for _, call := range p.calls {
			for _, in := range call.reads {
				invalidate(call.key(in))
			}
		}
	} else {
		for repo, names := range files {
			for _, name := range names {
				key := p.fileKey(repo, name)
				invalidate(key)
				for _, alias := range p.aliases[key] {
					invalidate(alias)
				}
			}
		}
	}
	tx, err := u.Commit(ctx)
	if err != nil {
		return false, err
	}
	_, err = dice.Compute(tx, p.root)
	tx.Close()
	if err != nil && len(outputs) != 0 {
		// Supplied values commit before the root runs. A failed attempt
		// must leave the old plan ready for a revert with no grid work.
		// Preserve the request version even when the caller cancelled.
		restore := p.session.engine.Updater(nil)
		for label := range outputs {
			dice.ChangedTo(restore, evaluationKey{root: p.root, label: label}, p.outputs[label])
		}
		prior, restoreErr := restore.Commit(context.WithoutCancel(ctx))
		if restoreErr != nil {
			return false, restoreErr
		}
		prior.Close()
	}
	if errors.Is(err, errReplyChanged) || errors.Is(err, dice.ErrMissingInjectedValue) {
		return false, ctx.Err()
	}
	if err != nil {
		return false, err
	}
	if len(revision.updates) == 0 {
		return true, nil
	}
	// Publish a replacement slice so a previous snapshot keeps its observations.
	calls := slices.Clone(p.calls)
	changed := false
	for i, inputs := range revision.updates {
		call := &calls[i]
		if !slices.EqualFunc(inputs, call.reads, func(a, b pluginhost.Read) bool { return call.key(a) == call.key(b) }) {
			changed = true
		}
		call.reads = slices.Clone(inputs)
	}
	p.calls = calls
	if changed {
		p.indexAliases()
		if err := p.session.retain(ctx); err != nil {
			p.session = nil
			return false, err
		}
	}
	return true, nil
}
