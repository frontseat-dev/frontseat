package dice

import (
	"context"
	"testing"
)

// The claim, certificate and one premise fit in a single allocation.
// Reinstall at a fixed key so the measurement excludes map growth.
func TestResidentCertificateAllocation(t *testing.T) {
	g := New[int, int](func(a, b int) bool { return a == b })
	g.core.commitWith(0, []coreChange[int]{{key: 1, revision: 1}}, g.visitConsumers)
	v := result[int, int]{changed: 2, deps: []edge[int, int]{{key: 1, changed: 1}}}
	for count := 0; count <= 1; count++ {
		v.deps = v.deps[:count]
		allocs := testing.AllocsPerRun(100, func() { g.certify(2, &v, false) })
		c := g.core.claimAt(2, g.core.tip())
		if c == nil || c.cert.revision != 2 || len(c.cert.deps) != count {
			t.Fatalf("wrong certificate for %d dependencies", count)
		}
		if allocs > 1 {
			t.Errorf("%d dependencies allocated %g objects", count, allocs)
		}
	}
}

func TestPendingResultAllocation(t *testing.T) {
	w := worker[int, int]{revision: &revision[int, int]{ctx: context.Background(), number: 1, graph: New[int, int](func(a, b int) bool { return a == b }),
		compute: func(_ context.Context, k int, _ *reads[int, int]) (int, error) { return k, nil },
	}}
	var v *result[int, int]
	allocs := testing.AllocsPerRun(100, func() { v, _ = w.resolve(3, nil) })
	if v == nil || v.value != 3 || allocs > 1 {
		t.Fatalf("got %v with %g allocations", v, allocs)
	}
}

func TestKeyWithoutValidityHookDoesNotAllocateForValidity(t *testing.T) {
	k := shapeKey{1, 2}
	if allocs := testing.AllocsPerRun(100, func() {
		if !validValue(k, uint64(5)) {
			t.Fatal("unexpected transient")
		}
	}); allocs != 0 {
		t.Fatalf("validity check allocated %g objects", allocs)
	}
}
