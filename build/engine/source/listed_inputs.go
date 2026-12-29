package source

import (
	"context"
	"crypto/sha256"
	"maps"
	"slices"

	"github.com/frontseat-dev/frontseat/dice"
)

// A revision identifies identical sorted names and file metadata.
// Links are checked separately because only watched scans record them.
type listingRevision struct {
	names []string
}

// Called under Snapshot.mu before any writes.
func (t *taken) listingRevision() *listingRevision {
	if t.revision == nil {
		t.revision = &listingRevision{names: t.names}
	}
	return t.revision
}

// File indices are stable for the lifetime of the plan. A membership or
// link change requires fresh planning. Only files whose metadata changed
// need graph nodes. The repository node depends on all such files.
type listedInputs struct {
	// The revision shares the snapshot's immutable sorted names. In that order
	// each name consumes one entry from either files or unread.
	revision *listingRevision
	unread   []looked
	links    *[sha256.Size]byte
	gate     chan struct{}
	files    []listedInput
	graph    *dice.Graph[int, bool]
	tracked  []int
	latest   map[int]checkedInput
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
	in.revision, in.links = t.listingRevision(), digestOfLinks(t.links)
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
			in.files = append(in.files, listedInput{name: name, as: as, want: k.held})
			continue
		}
		if in.unread == nil {
			in.unread = make([]looked, 0, max(1, len(t.names)-cap(in.files)))
		}
		in.unread = append(in.unread, as)
	}
	return in
}

const repositoryNode = -1

// changes compares the scan with the last successfully checked revision.
// The snapshot lock never spans a filesystem read.
func (in *listedInputs) changes(s *Snapshot, t *taken) ([]int, []string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.wrote || !sameLinks(in.links, digestOfLinks(t.links)) {
		return nil, nil, false
	}
	// An earlier phase already proved the listing. Each holding still
	// supplies its own reads and evaluates any outstanding DICE changes.
	if t.revision == in.revision {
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
	if t.revision == nil && len(changed) == 0 && len(edits) == 0 {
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
	if in.graph == nil {
		if len(changed) == 0 {
			return edits, true
		}
		in.graph = dice.New[int, bool](func(a, b bool) bool { return a == b })
	}
	tracked := in.tracked
	for _, i := range changed {
		if _, exists := in.latest[i]; !exists {
			tracked = append(tracked, i)
		}
	}
	if len(tracked) != len(in.tracked) {
		changed = append(changed, repositoryNode)
	}
	answers, err := in.graph.Evaluate(ctx, changed, []int{repositoryNode}, func(_ context.Context, i int, read dice.Read[int, bool]) (bool, error) {
		if i != repositoryNode {
			value, found, err := s.askContext(ctx, repository, in.files[i].name, nil)
			return found && value == in.files[i].want, err
		}
		// Check every changed leaf, even after a mismatch, so the
		// published metadata and all edges describe the same revision.
		all := true
		for _, index := range tracked {
			same, err := read(index)
			if err != nil {
				return false, err
			}
			all = all && same
		}
		return all, nil
	})
	if err != nil {
		return nil, false
	}
	in.tracked = tracked
	s.mu.Lock()
	defer s.mu.Unlock()
	// Snapshots borrow the previous revision for the sorted merge.
	// Only the sparse set of rechecked inputs changes between revisions.
	if len(changed) > 0 {
		if in.latest == nil {
			in.latest = make(map[int]checkedInput)
		} else {
			in.latest = maps.Clone(in.latest)
		}
	}
	exact := len(edits) == 0 && !s.wrote
	for _, i := range changed {
		if i == repositoryNode {
			continue
		}
		f := &in.files[i]
		k, ok := t.held[f.name]
		check := checkedInput{as: unlooked, differs: !ok || k.held != f.want}
		if ok && k.settled && !s.wrote {
			check.as, check.value = k.looked, k.held
		}
		if check.as != t.listed[f.name] {
			exact = false
		}
		in.latest[i] = check
	}
	if len(changed) > 0 {
		// The old revision can still be in use by another snapshot.
		// Unread edits and unsettled reads cannot certify this scan.
		if exact {
			in.revision = t.listingRevision()
		} else {
			in.revision = &listingRevision{names: in.revision.names}
		}
	}
	if s.wrote {
		return nil, false
	}
	if answers[0] {
		return edits, true
	}
	var files []string
	for _, i := range tracked {
		if in.latest[i].differs {
			files = append(files, in.files[i].name)
		}
	}
	return append(edits, files...), len(files) > 0
}
