package dice

import (
	"reflect"
	"testing"
)

// Adapted from Buck2 903bfd7a617b, dice/dice_tests/src/invalidation_tracking.rs
// under the MIT license in compare/LICENSE-MIT. Use concrete key equality
// instead of formatting type names and values into strings.
type invalidationInput struct{}

// ComputeJoin requires a homogeneous key type. Distinguish the two
// normal key kinds in the key itself so no extra edge enters the path.
type normalRead struct {
	index    int
	injected bool
}

func normalInjected(i int) normalRead { return normalRead{i, true} }
func normalChanged(i int) normalRead  { return normalRead{i, false} }

type highInjected int
type highChanged int
type invalidationTop int
type versionTop int

func (highInjected) Compute(*Computations[invalidationInput]) (int, error) { panic("missing input") }
func (k normalRead) Compute(c *Computations[invalidationInput]) (int, error) {
	if k.injected {
		panic("missing input")
	}
	return Compute(c, normalInjected(k.index))
}
func (k highChanged) Compute(c *Computations[invalidationInput]) (int, error) {
	return Compute(c, highInjected(k))
}
func (highInjected) Equal(int, int) bool                                    { return false }
func (normalRead) Equal(int, int) bool                                      { return false }
func (highChanged) Equal(int, int) bool                                     { return false }
func (highInjected) InvalidationSourcePriority() InvalidationSourcePriority { return InvalidationHigh }
func (highChanged) InvalidationSourcePriority() InvalidationSourcePriority  { return InvalidationHigh }
func (invalidationTop) Equal(InvalidationPaths, InvalidationPaths) bool     { return false }
func (versionTop) Equal(InvalidationPaths, InvalidationPaths) bool          { return false }

func (k invalidationTop) Compute(c *Computations[invalidationInput]) (InvalidationPaths, error) {
	switch k {
	case 0:
	case 1:
		Compute(c, highInjected(0))
		Compute(c, normalInjected(1))
	case 2:
		Compute(c, highChanged(1))
		Compute(c, normalChanged(0))
	case 3:
		Compute(c, highChanged(0))
		ComputeJoin(c, []normalRead{normalInjected(1), normalChanged(1)})
	default:
		Compute(c, k-1)
	}
	return c.InvalidationPaths(), nil
}

func (k versionTop) Compute(c *Computations[invalidationInput]) (InvalidationPaths, error) {
	Compute(c, highChanged(k))
	return c.InvalidationPaths(), nil
}

func invalidated(version uint64, keys ...any) InvalidationPath {
	p := InvalidationPath{State: Invalidated}
	for _, key := range keys {
		p.Entries = append(p.Entries, InvalidationPathEntry{Key: key, Version: version})
	}
	return p
}

func checkInvalidations(t *testing.T, got InvalidationPaths, normal, high InvalidationPath) {
	t.Helper()
	want := InvalidationPaths{Normal: normal, High: high}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %#v, want %#v", got, want)
	}
}

func trackedSnapshot(t *testing.T, u *TransactionUpdater[invalidationInput]) *Transaction[invalidationInput] {
	t.Helper()
	tx, err := u.Commit(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tx.Close)
	return tx
}

func TestBuck2ComputeTracksInvalidations(t *testing.T) {
	e := NewTrackedEngine[invalidationInput]()
	for i := range 10 {
		u := e.Updater(invalidationInput{})
		ChangedTo(u, normalInjected(i), i)
		ChangedTo(u, highInjected(i), i)
		trackedSnapshot(t, u).Close()
		u = e.Updater(invalidationInput{})
		Changed(u, normalChanged(i))
		Changed(u, highChanged(i))
		trackedSnapshot(t, u).Close()
	}
	tx := trackedSnapshot(t, e.Updater(invalidationInput{}))
	read := func(k invalidationTop) InvalidationPaths {
		t.Helper()
		got, err := ComputeMany(tx, []invalidationTop{k}, 2)
		if err != nil {
			t.Fatal(err)
		}
		return got[0]
	}
	clean := InvalidationPath{State: InvalidationClean}
	checkInvalidations(t, read(0), clean, clean)
	checkInvalidations(t, read(1), invalidated(4, normalInjected(1)), invalidated(2, highInjected(0)))
	checkInvalidations(t, read(2), invalidated(5, highChanged(1)), invalidated(5, highChanged(1)))
	checkInvalidations(t, read(3), invalidated(5, normalChanged(1)), invalidated(3, highChanged(0)))
	checkInvalidations(t, read(7),
		invalidated(5, normalChanged(1), invalidationTop(3), invalidationTop(4), invalidationTop(5), invalidationTop(6)),
		invalidated(3, highChanged(0), invalidationTop(3), invalidationTop(4), invalidationTop(5), invalidationTop(6)))
}

func TestBuck2ComputeTracksInvalidationsOverVersions(t *testing.T) {
	e := NewTrackedEngine[invalidationInput]()
	for i, want := range []InvalidationPath{
		invalidated(2, highInjected(0), highChanged(0)),
		invalidated(3, highInjected(0), highChanged(0)),
		invalidated(4, highChanged(0)),
	} {
		u := e.Updater(invalidationInput{})
		if i < 2 {
			ChangedTo(u, highInjected(0), i)
		} else {
			Changed(u, highChanged(0))
		}
		trackedSnapshot(t, u).Close()
		tx := trackedSnapshot(t, e.Updater(invalidationInput{}))
		got, err := Compute(tx, versionTop(0))
		if err != nil {
			t.Fatal(err)
		}
		checkInvalidations(t, got, want, want)
	}
}

type ignoredKey int

func (ignoredKey) InvalidationSourcePriority() InvalidationSourcePriority { return InvalidationIgnored }
func (ignoredKey) Equal(a, b int) bool                                    { return a == b }
func (ignoredKey) Compute(*Computations[invalidationInput]) (int, error)  { panic("missing input") }

type tiedReads struct{}

func (tiedReads) Equal(InvalidationPaths, InvalidationPaths) bool { return false }
func (tiedReads) Compute(c *Computations[invalidationInput]) (InvalidationPaths, error) {
	Compute(c, ignoredKey(0))
	ComputeJoin(c, []normalRead{normalInjected(1), normalInjected(0)})
	return c.InvalidationPaths(), nil
}

func TestInvalidationPathsRespectSnapshotAndPriority(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		e := NewEngine[invalidationInput]()
		if enabled {
			e = NewTrackedEngine[invalidationInput]()
		}
		u := e.Updater(invalidationInput{})
		ChangedTo(u, normalInjected(0), 0)
		ChangedTo(u, normalInjected(1), 1)
		before := trackedSnapshot(t, u)
		u = e.Updater(invalidationInput{})
		ChangedTo(u, ignoredKey(0), 2)
		middle := trackedSnapshot(t, u)
		u = e.Updater(invalidationInput{})
		ChangedTo(u, ignoredKey(0), 2)
		trackedSnapshot(t, u).Close()
		u = e.Updater(invalidationInput{})
		ChangedTo(u, normalInjected(0), 5)
		latest := trackedSnapshot(t, u)
		if err := Retain(t.Context(), e, normalInjected(0)); err != nil {
			t.Fatal(err)
		}
		got, err := ComputeContext(t.Context(), latest, tiedReads{})
		if err != nil {
			t.Fatal(err)
		}
		prior, err := ComputeMany(middle, []tiedReads{{}}, 2)
		if err != nil {
			t.Fatal(err)
		}
		if enabled {
			clean := InvalidationPath{State: InvalidationClean}
			checkInvalidations(t, got, invalidated(4, normalInjected(0)), clean)
			checkInvalidations(t, prior[0], invalidated(2, normalInjected(1)), clean)
			if len(e.graph.invalidations.sources) != 1 || len(before.graph.invalidations.sources) != 2 {
				t.Fatal("prune must affect only the current engine")
			}
		} else {
			checkInvalidations(t, got, InvalidationPath{}, InvalidationPath{})
			checkInvalidations(t, prior[0], InvalidationPath{}, InvalidationPath{})
		}
	}
}

// Buck2 dice_core/src/state.rs take() keeps both untracked input histories
// and assertions. dice/src/core/graph.rs update() reapplies dirtied_at
// to a recomputed key, even when it had no claim before the clear.
func TestClearPreservesInvalidationSourcesAndAdvancesVersion(t *testing.T) {
	e := NewTrackedEngine[invalidationInput]()
	u := e.Updater(invalidationInput{})
	ChangedTo(u, highInjected(0), 1)
	ChangedTo(u, highInjected(1), 2)
	trackedSnapshot(t, u).Close()
	u = e.Updater(invalidationInput{})
	Changed(u, highChanged(0))
	trackedSnapshot(t, u).Close()
	u = e.Updater(invalidationInput{})
	u.Clear()
	tx := trackedSnapshot(t, u)
	check := func(tx *Transaction[invalidationInput], k versionTop, want InvalidationPath) {
		t.Helper()
		got, err := Compute(tx, k)
		if err != nil {
			t.Fatal(err)
		}
		checkInvalidations(t, got, want, want)
	}
	check(tx, 1, invalidated(2, highInjected(1), highChanged(1)))
	check(tx, 0, invalidated(3, highChanged(0)))
	u = e.Updater(invalidationInput{})
	ChangedTo(u, highInjected(0), 3)
	check(trackedSnapshot(t, u), 0, invalidated(5, highInjected(0), highChanged(0)))
}

func TestInvalidationPathsAcrossConcurrentReads(t *testing.T) {
	e := NewTrackedEngine[invalidationInput]()
	done := make(chan error, 16)
	for i := range cap(done) {
		u := e.Updater(invalidationInput{})
		ChangedTo(u, highInjected(0), i)
		tx := trackedSnapshot(t, u)
		go func() {
			got, err := ComputeContext(t.Context(), tx, versionTop(0))
			if err == nil {
				want := invalidated(uint64(i+2), highInjected(0), highChanged(0))
				if !reflect.DeepEqual(got, InvalidationPaths{Normal: want, High: want}) {
					t.Errorf("commit %d paths %#v, want %#v", i, got, want)
				}
			}
			done <- err
		}()
	}
	for range cap(done) {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
}

// Buck2 value.rs::test_invalidation_paths and deps.rs::recording_deps_tracker_tracks_invalidations.
type pathSequence struct{}

func (pathSequence) Equal([3]InvalidationPaths, [3]InvalidationPaths) bool { return false }
func (pathSequence) Compute(c *Computations[invalidationInput]) ([3]InvalidationPaths, error) {
	var out [3]InvalidationPaths
	Compute(c, normalInjected(0))
	out[0] = c.InvalidationPaths()
	Compute(c, highInjected(1))
	out[1] = c.InvalidationPaths()
	ComputeJoin(c, []normalRead{normalInjected(2), normalInjected(0)})
	out[2] = c.InvalidationPaths()
	return out, nil
}

func TestBuck2InvalidationSequence(t *testing.T) {
	e := NewTrackedEngine[invalidationInput]()
	for i := range 3 {
		u := e.Updater(invalidationInput{})
		if i == 1 {
			ChangedTo(u, highInjected(i), i)
		} else {
			ChangedTo(u, normalInjected(i), i)
		}
		trackedSnapshot(t, u).Close()
	}
	tx := trackedSnapshot(t, e.Updater(invalidationInput{}))
	v, err := ComputeMany(tx, []pathSequence{{}}, 2)
	if err != nil {
		t.Fatal(err)
	}
	high := invalidated(3, highInjected(1))
	checkInvalidations(t, v[0][0], invalidated(2, normalInjected(0)), InvalidationPath{State: InvalidationClean})
	checkInvalidations(t, v[0][1], high, high)
	checkInvalidations(t, v[0][2], invalidated(4, normalInjected(2)), high)
}
