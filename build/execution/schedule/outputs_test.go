package schedule

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/dice"
)

func transaction(t testing.TB) func() *dice.Transaction[struct{}] {
	t.Helper()
	tx, err := dice.NewEngine[struct{}]().Updater(struct{}{}).Commit(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(tx.Close)
	return func() *dice.Transaction[struct{}] { return tx }
}

func TestOutputObservationsSurviveShortCircuit(t *testing.T) {
	tx := transaction(t)
	edge := func(path, hash string) Handed {
		return Handed{Left: map[string]execution.Held{path: {Digest: execution.Digest{Hash: hash}}}}
	}
	baseline := []Handed{edge("first", "a"), edge("second", "b")}
	reads := NewOutputReads(baseline)
	for _, step := range []struct {
		path, hash string
		present    bool
	}{{"second", "changed", true}, {"renamed", "b", false}} {
		current := []Handed{edge("first", "different"), edge(step.path, step.hash)}
		if MatchOutputs(t.Context(), reads, current, tx) {
			t.Fatal("accepted a changed first edge")
		}
		paths, ok := observations[struct{}](reads, current)
		if !ok || len(paths) != 2 {
			t.Fatal(paths)
		}
		got := paths[1]
		if got.path != "second" || got.present != step.present || got.present && got.got.Digest.Hash != step.hash {
			t.Fatal(got)
		}
		if !MatchOutputs(t.Context(), reads, baseline, tx) {
			t.Fatal("restored output failed to match")
		}
	}
}

func BenchmarkOutputReadsSelectedPaths(b *testing.B) {
	tx := transaction(b)
	files := map[string]execution.Held{}
	for i := range 19 {
		files[fmt.Sprint(i)] = execution.Held{Digest: execution.Digest{Hash: fmt.Sprint(i)}}
	}
	edges := []Handed{{Left: files}}
	reads := NewOutputReads(edges)
	b.ReportAllocs()
	for b.Loop() {
		if !MatchOutputs(b.Context(), reads, edges, tx) {
			b.Fatal("equal outputs rejected")
		}
	}
}

func TestOutputEdgesRequireIdenticalPlacementAndMetadata(t *testing.T) {
	tx := transaction(t)
	edge := func() Handed {
		return Handed{From: model.Label{Name: "compile"}, Left: map[string]execution.Held{"lib": {Digest: execution.Digest{Hash: "a", Size: 1}}}}
	}
	old := []Handed{edge()}
	if !MatchOutputs(t.Context(), NewOutputReads(old), []Handed{edge()}, tx) {
		t.Fatal("identical values differed")
	}
	for _, change := range []string{"producer", "placed", "path", "hash", "size", "executable", "directory", "absent"} {
		t.Run(change, func(t *testing.T) {
			e := edge()
			h := e.Left["lib"]
			delete(e.Left, "lib")
			path := "lib"
			switch change {
			case "producer":
				e.From.Name = "other"
			case "placed":
				e.Placed = true
			case "path":
				path = "elsewhere"
			case "hash":
				h.Digest.Hash = "b"
			case "size":
				h.Digest.Size++
			case "executable":
				h.Executable = true
			case "directory":
				h.Directory = true
			}
			if change != "absent" {
				e.Left[path] = h
			}
			next := []Handed{e}
			if MatchOutputs(t.Context(), NewOutputReads(old), next, tx) || MatchOutputs(t.Context(), NewOutputReads(next), old, tx) {
				t.Fatal("changed output matched")
			}
		})
	}
}

func TestOutputRevisionsFollowEachSelectedPath(t *testing.T) {
	tx := transaction(t)
	edges := func(a, b string) []Handed {
		return []Handed{{From: model.Label{Name: "compile"}, Left: map[string]execution.Held{
			"a": {Digest: execution.Digest{Hash: a}},
			"b": {Digest: execution.Digest{Hash: b}},
		}}}
	}
	reads := NewOutputReads(edges("1", "2"))
	for _, step := range []struct {
		a, b  string
		match bool
	}{
		{"1", "2", true}, {"3", "2", false}, {"1", "4", false}, {"1", "2", true},
	} {
		if MatchOutputs(t.Context(), reads, edges(step.a, step.b), tx) != step.match {
			t.Fatalf("wrong revision for %+v", step)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if MatchOutputs(ctx, reads, edges("1", "2"), tx) || !MatchOutputs(t.Context(), reads, edges("1", "2"), tx) {
		t.Fatal("cancelled comparison affected reuse")
	}
	for i := range 12 {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			t.Parallel()
			a := fmt.Sprint(i % 2)
			if MatchOutputs(t.Context(), reads, edges(a, "2"), tx) != (a == "1") {
				t.Fatal("another comparison supplied this result")
			}
		})
	}
}

func BenchmarkOutputReadsMixedJoin(b *testing.B) {
	tx := transaction(b)
	edges := make([]Handed, 512)
	for i := range edges {
		name := fmt.Sprint(i)
		edges[i] = Handed{From: model.Label{Name: name}, Left: map[string]execution.Held{"out": {Digest: execution.Digest{Hash: name}}}}
	}
	reads := NewOutputReads(edges)
	current := slices.Clone(edges)
	for i := range current {
		current[i].Unchanged = i != 0
	}
	b.ReportAllocs()
	for b.Loop() {
		if !MatchOutputs(b.Context(), reads, current, tx) {
			b.Fatal("equal outputs rejected")
		}
	}
}
