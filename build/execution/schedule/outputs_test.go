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

func TestOutputObservationsSurviveShortCircuit(t *testing.T) {
	edge := func(path, hash string) Handed {
		return Handed{Left: map[string]execution.Held{path: {Digest: execution.Digest{Hash: hash}}}}
	}
	baseline := []Handed{edge("first", "a"), edge("second", "b")}
	reads := NewOutputReads(baseline)
	for _, step := range []struct {
		path, hash string
		present    bool
	}{{"second", "changed", true}, {"renamed", "b", false}} {
		if reads.Matches(t.Context(), []Handed{edge("first", "different"), edge(step.path, step.hash)}) {
			t.Fatal("accepted a changed first edge")
		}
		// The first mismatch stops consumption. The second observation must
		// already be in the graph, even without another producer lookup.
		tx, err := reads.engine.Updater(outputRevision{}).Commit(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		got, err := dice.Compute(tx, outputPath{1, "second"})
		tx.Close()
		if err != nil || got.present != step.present || got.present && got.held.Digest.Hash != step.hash {
			t.Fatalf("second observation = %+v, %v", got, err)
		}
		if !reads.Matches(t.Context(), baseline) {
			t.Fatal("restored output failed to match")
		}
	}
}

func BenchmarkOutputReadsSelectedPaths(b *testing.B) {
	files := map[string]execution.Held{}
	for i := range 19 {
		files[fmt.Sprint(i)] = execution.Held{Digest: execution.Digest{Hash: fmt.Sprint(i)}}
	}
	edges := []Handed{{Left: files}}
	reads := NewOutputReads(edges)
	b.ReportAllocs()
	for b.Loop() {
		if !reads.Matches(b.Context(), edges) {
			b.Fatal("equal outputs rejected")
		}
	}
}

func TestOutputEdgesRequireIdenticalPlacementAndMetadata(t *testing.T) {
	edge := func() Handed {
		return Handed{From: model.Label{Name: "compile"}, Left: map[string]execution.Held{"lib": {Digest: execution.Digest{Hash: "a", Size: 1}}}}
	}
	old := []Handed{edge()}
	if !NewOutputReads(old).Matches(t.Context(), []Handed{edge()}) {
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
			if NewOutputReads(old).Matches(t.Context(), next) || NewOutputReads(next).Matches(t.Context(), old) {
				t.Fatal("changed output matched")
			}
		})
	}
}

func TestOutputRevisionsFollowEachSelectedPath(t *testing.T) {
	edges := func(a, b string) []Handed {
		return []Handed{{From: model.Label{Name: "compile"}, Left: map[string]execution.Held{
			"a": {Digest: execution.Digest{Hash: a}},
			"b": {Digest: execution.Digest{Hash: b}},
		}}}
	}
	reads := NewOutputReads(edges("1", "2"))
	if reads.engine != nil {
		t.Fatal("cold action allocated a graph")
	}
	for _, step := range []struct {
		a, b  string
		match bool
	}{
		{"1", "2", true}, {"3", "2", false}, {"1", "4", false}, {"1", "2", true},
	} {
		before := reads.engine
		if reads.Matches(t.Context(), edges(step.a, step.b)) != step.match || reads.engine == nil || before != nil && reads.engine != before {
			t.Fatalf("wrong revision for %+v", step)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if reads.Matches(ctx, edges("1", "2")) || !reads.Matches(t.Context(), edges("1", "2")) {
		t.Fatal("cancelled comparison affected reuse")
	}
	for i := range 12 {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			t.Parallel()
			a := fmt.Sprint(i % 2)
			if reads.Matches(t.Context(), edges(a, "2")) != (a == "1") {
				t.Fatal("another comparison supplied this result")
			}
		})
	}
}

func BenchmarkOutputReadsMixedJoin(b *testing.B) {
	edges := make([]Handed, 512)
	for i := range edges {
		name := fmt.Sprint(i)
		edges[i] = Handed{From: model.Label{Name: name}, Left: map[string]execution.Held{"out": {Digest: execution.Digest{Hash: name}}}}
	}
	reads := NewOutputReads(edges)
	current := slices.Clone(edges)
	for i := range current {
		current[i].Replayed = i != 0
	}
	b.ReportAllocs()
	for b.Loop() {
		if !reads.Matches(b.Context(), current) {
			b.Fatal("equal outputs rejected")
		}
	}
}
