package pluginhost

import (
	"context"
	"slices"
	"testing"
)

type computedFiles struct{ Source }

func (computedFiles) Compute(_ context.Context, _ *Plugin, key string) (SharedValue, error) {
	if key == "empty" {
		return SharedValue{}, nil
	}
	return SharedValue{Reads: []Read{{Import: "read", Argument: "lock"}}}, nil
}

func TestComputationInheritsOnlyDistinctReads(t *testing.T) {
	s := callState{source: computedFiles{}, inImport: 1, plugin: &Plugin{}}
	if _, err := s.compute(t.Context(), "empty"); err != nil || len(s.inherited) != 0 {
		t.Fatalf("empty computation retained data: %v", err)
	}
	for _, key := range []string{"one", "two", "one"} {
		if _, err := s.compute(t.Context(), key); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Equal(s.reads, []Read{{Import: "read", Argument: "lock"}}) {
		t.Fatalf("inherited %v", s.reads)
	}
	s.inImport++
	if _, err := s.compute(t.Context(), "one"); err == nil {
		t.Fatal("nested computation accepted")
	}
	s.inImport--
	s.plugin = nil
	if _, err := s.compute(t.Context(), "one"); err == nil {
		t.Fatal("computation outside Analyze or Plan accepted")
	}
}
