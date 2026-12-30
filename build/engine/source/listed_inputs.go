package source

import (
	"context"
	"crypto/sha256"
	"maps"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/frontseat-dev/frontseat/dice"
)

// A revision identifies identical sorted names and file metadata.
// Links are checked separately because only watched scans record them.
type listingRevision struct {
	names  []string
	device uint64
}

// Called under Snapshot.mu before any writes.
func (t *taken) listingRevision() *listingRevision {
	if t.revision == nil {
		t.revision = &listingRevision{names: t.names, device: t.device}
	}
	return t.revision
}

// A holding owns its baseline and the sparse differences from it.
// Only the build snapshot can supply the current file values.
type listedInputs struct {
	// The revision shares the snapshot's immutable sorted names. In that order
	// each name consumes one entry from either files or unread.
	revision  *listingRevision
	unread    []looked
	links     *[sha256.Size]byte
	gate      chan struct{}
	files     []listedInput
	different []int
	latest    map[int]checkedInput
}

type listedInput struct {
	name string
	as   looked
	want held
}

type checkedInput struct {
	as      looked
	value   held
	differs bool
}

func inputsOf(t *taken) *listedInputs {
	prior := t.prior
	next := 0
	in := &listedInputs{gate: make(chan struct{}, 1), files: make([]listedInput, 0, max(len(prior), len(t.held)))}
	in.links = digestOfLinks(t.links)
	recheck := false
	for _, name := range t.names {
		as := t.listed[name]
		k, ok := t.held[name]
		// Merge two sorted listings. The current snapshot's reads win.
		for next < len(prior) && prior[next].name < name {
			next++
		}
		if !ok && next < len(prior) && prior[next].name == name {
			f := prior[next]
			if checked, ok := t.rechecked[next]; ok && checked.as == as {
				f.as, f.want = as, checked.value
			}
			if f.as == as {
				in.files = append(in.files, f)
				continue
			}
		}
		if ok && k.looked == as {
			// Keep the digest the reader used. As on a DICE recheck,
			// unlooked forces comparison by content until metadata is safe.
			if !k.settled || t.verify(as) {
				as = unlooked
				recheck = true
			}
			in.files = append(in.files, listedInput{name: name, as: as, want: k.held})
			continue
		}
		if in.unread == nil {
			in.unread = make([]looked, 0, max(1, len(t.names)-cap(in.files)))
		}
		in.unread = append(in.unread, as)
	}
	// A shared revision would let another phase's metadata comparison
	// bypass this holding's outstanding content checks.
	if recheck {
		in.revision = &listingRevision{names: t.names}
	} else {
		in.revision = t.listingRevision()
	}
	return in
}

type listedKey struct{ repository, name string }

func (k listedKey) Compute(c *dice.Computations[*Snapshot]) (held, error) {
	value, found, err := c.Input.recheck(c.Context, k.repository, k.name)
	if err == nil && !found {
		err = &Changed{Repository: k.repository, Path: k.name}
	}
	return value, err
}

func (listedKey) Equal(a, b held) bool { return a == b }

// A validation scope binds one snapshot and build lifetime. Each phase
// opens its own transaction lazily, with the same input and base context.
type validationScope struct {
	ctx    context.Context
	once   sync.Once
	engine *dice.Engine[*Snapshot]
}

type validationReader struct {
	snapshot *Snapshot
	scope    atomic.Pointer[validationScope]
	once     sync.Once
	tx       *dice.Transaction[*Snapshot]
	err      error
}

type validationKey struct{}

func (s *Snapshot) validation(ctx context.Context) *validationReader {
	v, _ := ctx.Value(validationKey{}).(*validationReader)
	if v == nil || v.snapshot != s {
		return nil
	}
	return v
}

func (s *Snapshot) reader(ctx context.Context, parent *validationReader) *validationReader {
	v := &validationReader{snapshot: s}
	if parent != nil {
		v.scope.Store(parent.scope.Load())
	} else {
		v.scope.Store(&validationScope{ctx: ctx})
	}
	return v
}

// WithValidation shares listed reads across retained baselines of one build.
// Each phase closes only its reader. Unchanged builds never allocate a graph.
func (s *Snapshot) WithValidation(ctx context.Context) (context.Context, func()) {
	v := s.reader(ctx, s.validation(ctx))
	return context.WithValue(ctx, validationKey{}, v), v.close
}

// ValidationBatch shares trusted reads with the enclosing build. Other
// listed files can be shared only within this comparison.
type ValidationBatch struct {
	local, trusted *validationReader
}

func (s *Snapshot) ValidationBatch(ctx context.Context) *ValidationBatch {
	v := &ValidationBatch{local: s.reader(ctx, nil)}
	if parent := s.validation(ctx); parent != nil {
		v.trusted = s.reader(ctx, parent)
	}
	return v
}

func (v *ValidationBatch) Close() {
	v.local.close()
	if v.trusted != nil {
		v.trusted.close()
	}
}

func (v *validationReader) close() {
	v.scope.Store(nil)
	v.once.Do(func() {})
	if v.tx != nil {
		v.tx.Close()
	}
}

func (v *validationReader) status() error {
	scope := v.scope.Load()
	if scope == nil {
		return dice.ErrClosed
	}
	return scope.ctx.Err()
}

func (v *validationReader) read(ctx context.Context, key listedKey) (held, error) {
	v.once.Do(func() {
		if scope := v.scope.Load(); scope != nil {
			scope.once.Do(func() { scope.engine = dice.NewEngine[*Snapshot]() })
			v.tx, v.err = scope.engine.Updater(v.snapshot).Commit(scope.ctx)
		}
	})
	if v.err != nil {
		return held{}, v.err
	}
	if v.tx == nil {
		return held{}, dice.ErrClosed
	}
	return dice.ComputeContext(ctx, v.tx, key)
}

// ValidationDigest checks a retained plugin observation against the same
// listed file as InputChanges. Never use a listing to infer absence or
// bypass resolution of noncanonical paths. Ordinary Digest remains live.
func (s *Snapshot) ValidationDigest(ctx context.Context, repository, name string) (string, bool, error) {
	value, found, err := s.validationValue(ctx, repository, name, nil)
	return value.hash, found, err
}

// File returns the identity used by an action's input projection.
func (v *ValidationBatch) File(ctx context.Context, repository, name string) (hash string, size int64, executable, found bool, err error) {
	value, found, err := v.local.snapshot.validationValue(ctx, repository, name, v)
	return value.hash, value.size, value.executable, found, err
}

func (s *Snapshot) validationValue(ctx context.Context, repository, name string, comparison *ValidationBatch) (held, bool, error) {
	shared := s.validation(ctx)
	if comparison != nil {
		if err := comparison.local.status(); err != nil {
			return held{}, false, err
		}
		shared = comparison.trusted
	}
	if shared != nil {
		if err := shared.status(); err != nil {
			return held{}, false, err
		}
	}
	var batch *validationReader
	s.mu.Lock()
	if t := s.repositories[repository]; t != nil && s.reusableLocked() {
		if as, listed := t.listed[name]; listed {
			if shared != nil && !t.verify(as) {
				batch = shared
			} else if comparison != nil {
				batch = comparison.local
			}
		}
	}
	s.mu.Unlock()
	if batch != nil {
		value, err := batch.read(ctx, listedKey{repository, name})
		if err != nil {
			return held{}, false, err
		}
		s.mu.Lock()
		reuse := s.reusableLocked()
		s.mu.Unlock()
		if reuse {
			return value, true, nil
		}
	}
	return s.recheck(ctx, repository, name)
}

func (s *Snapshot) listedValues(ctx context.Context, keys []listedKey, share bool) ([]held, error) {
	v := s.validation(ctx)
	// Unknown filesystems and nested devices require fresh content checks.
	if !share || v == nil {
		tx, err := dice.NewEngine[*Snapshot]().Updater(s).Commit(ctx)
		if err != nil {
			return nil, err
		}
		defer tx.Close()
		return dice.ComputeMany(tx, keys, 1)
	}
	// A phase can be cancelled independently of the build.
	values := make([]held, len(keys))
	for i, key := range keys {
		value, err := v.read(ctx, key)
		if err != nil {
			return nil, err
		}
		values[i] = value
	}
	return values, nil
}

// changes compares the scan with the last successfully checked revision.
// The snapshot lock never spans a filesystem read.
func (in *listedInputs) changes(s *Snapshot, t *taken) ([]int, []string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.reusableLocked() || !sameLinks(in.links, digestOfLinks(t.links)) {
		return nil, nil, false
	}
	// An earlier phase already proved the listing. Each holding still
	// supplies its own reads and evaluates any outstanding DICE changes.
	share := t.trusted && t.device == in.revision.device
	if share && t.revision == in.revision {
		t.prior, t.rechecked = in.files, in.latest
		return nil, nil, true
	}
	if !slices.Equal(in.revision.names, t.names) {
		return nil, nil, false
	}
	var changed []int
	var edits []string
	next, unread := 0, 0
	for _, name := range t.names {
		as := t.listed[name]
		if next == len(in.files) || in.files[next].name != name {
			// No prior content to compare. Always report a metadata
			// change relative to the original plan, even on repeat visits.
			if in.unread[unread] != as {
				edits = append(edits, name)
			}
			unread++
			continue
		}
		before := in.files[next].as
		if checked, ok := in.latest[next]; ok {
			before = checked.as
		}
		if t.verify(as) || before != as {
			changed = append(changed, next)
		}
		next++
	}
	if share && t.revision == nil && len(changed) == 0 && len(edits) == 0 {
		t.revision = in.revision
	}
	t.prior, t.rechecked = in.files, in.latest
	return changed, edits, true
}

func (in *listedInputs) matches(ctx context.Context, s *Snapshot, repository string, t *taken) ([]string, bool) {
	select {
	case in.gate <- struct{}{}:
		defer func() { <-in.gate }()
	case <-ctx.Done():
		return nil, false
	}
	changed, edits, ok := in.changes(s, t)
	if !ok || ctx.Err() != nil {
		return nil, false
	}
	if len(changed) == 0 && len(in.latest) == 0 {
		return edits, true
	}
	var values []held
	if len(changed) > 0 {
		keys := make([]listedKey, len(changed))
		share := true
		s.mu.Lock()
		for j, i := range changed {
			name := in.files[i].name
			keys[j] = listedKey{repository, name}
			if t.verify(t.listed[name]) {
				share = false
			}
		}
		s.mu.Unlock()
		var err error
		values, err = s.listedValues(ctx, keys, share)
		if err != nil || ctx.Err() != nil {
			return nil, false
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.reusableLocked() {
		return nil, false
	}
	// Snapshots borrow the previous revision for the sorted merge.
	// Only the sparse set of rechecked inputs changes between revisions.
	if len(changed) > 0 {
		if in.latest == nil {
			in.latest = make(map[int]checkedInput)
		} else {
			in.latest = maps.Clone(in.latest)
		}
	}
	refresh := false
	exact := len(edits) == 0
	for j, i := range changed {
		f := &in.files[i]
		k, ok := t.held[f.name]
		check := checkedInput{as: unlooked, differs: values[j] != f.want}
		if ok && k.held == values[j] && k.settled && !t.verify(k.looked) {
			check.as, check.value = k.looked, k.held
		}
		if check.as != t.listed[f.name] {
			exact = false
		}
		if check.differs != in.latest[i].differs {
			refresh = true
		}
		in.latest[i] = check
	}
	if len(changed) > 0 {
		// The old revision can still be in use by another snapshot.
		// Unread edits and reads requiring another content check cannot
		// certify this scan.
		if exact {
			in.revision = t.listingRevision()
		} else {
			in.revision = &listingRevision{names: in.revision.names}
		}
	}
	if refresh {
		in.different = in.different[:0]
		for i, check := range in.latest {
			if check.differs {
				in.different = append(in.different, i)
			}
		}
		slices.Sort(in.different)
	}
	for _, i := range in.different {
		edits = append(edits, in.files[i].name)
	}
	return edits, true
}
