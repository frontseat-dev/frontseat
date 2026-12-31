// Copyright (c) Meta Platforms, Inc. and affiliates.
// Adapted from Buck2 903bfd7a61 dice/dice/src/deps.rs under the MIT
// license in compare/LICENSE-MIT.

package dice

import (
	"slices"
	"testing"
)

// Key 1 always gives a valid answer. Only its second read can be temporary.
type recordedKey int

func (recordedKey) Equal(a, b int) bool { return a == b }
func (recordedKey) Valid(v int) bool    { return v != -1 }
func (k recordedKey) Compute(c *Computations[bool]) (int, error) {
	switch k {
	case 1:
		if _, err := Compute(c, recordedKey(2)); err != nil {
			return 0, err
		}
		_, err := Compute(c, recordedKey(3))
		return 1, err
	case 3:
		if c.Input {
			return -1, nil
		}
	}
	return int(k), nil
}

func TestBuck2RecordedDependencies(t *testing.T) {
	for _, temporary := range []bool{false, true} {
		e := NewEngine[bool]()
		tx, err := e.Updater(temporary).Commit(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Close()
		if got, err := Compute(tx, recordedKey(1)); got != 1 || err != nil {
			t.Fatal(got, err)
		}
		id := func(k recordedKey) dependency[bool] { return query[bool, int, recordedKey]{k} }
		n := tx.graph.node(id(1))
		if n == nil || len(n.deps) != 2 || n.deps[0].key != id(2) || n.deps[1].key != id(3) {
			t.Fatal("expected both recorded reads, including any temporary dependency")
		}
		tx.Close()
		for k := recordedKey(1); k <= 3; k++ {
			kept := e.graph.node(id(k)) != nil
			if kept != (!temporary || k == 2) {
				t.Fatalf("temporary=%v, key %d retained=%v", temporary, k, kept)
			}
		}
	}
}

type dependencyPaths struct{}

func (dependencyPaths) Equal(a, b [2]InvalidationPaths) bool { return false }
func (dependencyPaths) Compute(c *Computations[invalidationInput]) ([2]InvalidationPaths, error) {
	var paths [2]InvalidationPaths
	if _, err := Compute(c, normalInjected(101)); err != nil {
		return paths, err
	}
	paths[0] = c.InvalidationPaths()
	_, err := ComputeJoin(c, []highInjected{102, 103})
	paths[1] = c.InvalidationPaths()
	return paths, err
}

func TestBuck2DependencyInvalidations(t *testing.T) {
	e := NewTrackedEngine[invalidationInput]()
	for version := 2; version <= 8; version++ {
		u := e.Updater(invalidationInput{})
		switch version {
		case 5:
			ChangedTo(u, highInjected(103), version)
		case 6:
			ChangedTo(u, highInjected(102), version)
		default:
			ChangedTo(u, normalInjected(101), version)
		}
		trackedSnapshot(t, u).Close()
	}
	tx := trackedSnapshot(t, e.Updater(invalidationInput{}))
	got, err := ComputeMany(tx, []dependencyPaths{{}}, 2)
	if err != nil {
		t.Fatal(err)
	}
	normal := invalidated(8, normalInjected(101))
	checkInvalidations(t, got[0][0], normal, InvalidationPath{State: InvalidationClean})
	checkInvalidations(t, got[0][1], normal, invalidated(6, highInjected(102)))
}

// Each negative key represents a serial branch. A join links the enclosing
// series to its parallel branches. Positive keys are the Rust fixture leaves.
type seriesKey int

func (seriesKey) Equal(a, b int) bool { return a == b }
func (k seriesKey) Compute(c *Computations[struct{}]) (int, error) {
	series := func(start, end seriesKey) error {
		for i := start; i <= end; i++ {
			if _, err := Compute(c, i); err != nil {
				return err
			}
		}
		return nil
	}
	switch k {
	case 0:
		if _, err := ComputeJoin(c, []seriesKey{-1, -2}); err != nil {
			return 0, err
		}
		if err := series(91, 93); err != nil {
			return 0, err
		}
		if _, err := ComputeJoin(c, []seriesKey{32, 33, 34, 35, 36}); err != nil {
			return 0, err
		}
		return 0, series(94, 95)
	case -1:
		return 0, series(11, 19)
	case -2:
		if err := series(21, 21); err != nil {
			return 0, err
		}
		_, err := ComputeJoin(c, []seriesKey{-3, -4})
		return 0, err
	case -3:
		return 0, series(22, 23)
	case -4:
		return 0, series(24, 25)
	}
	return int(k), nil
}

func TestBuck2SeriesParallelRecording(t *testing.T) {
	for _, limit := range []int{1, 5} {
		tx, err := NewEngine[struct{}]().Updater(struct{}{}).Commit(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Close()
		if _, err := ComputeMany(tx, []seriesKey{0}, limit); err != nil {
			t.Fatal(err)
		}
		check := func(k seriesKey, want []seriesKey, joins ...joinSpan) {
			t.Helper()
			n := tx.graph.node(query[struct{}, int, seriesKey]{k})
			if n == nil {
				t.Fatalf("missing series %d", k)
			}
			var keys []seriesKey
			for _, d := range n.deps {
				keys = append(keys, keyOf(d.key).(seriesKey))
			}
			if !slices.Equal(keys, want) || !slices.Equal(n.joins, joins) {
				t.Fatalf("series %d recorded %v with joins %v, want %v with joins %v", k, keys, n.joins, want, joins)
			}
		}
		check(0, []seriesKey{-1, -2, 91, 92, 93, 32, 33, 34, 35, 36, 94, 95}, joinSpan{0, 2}, joinSpan{5, 10})
		check(-1, []seriesKey{11, 12, 13, 14, 15, 16, 17, 18, 19})
		check(-2, []seriesKey{21, -3, -4}, joinSpan{1, 3})
		check(-3, []seriesKey{22, 23})
		check(-4, []seriesKey{24, 25})
	}
}
