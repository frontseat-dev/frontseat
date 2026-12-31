package dice

import "testing"

func TestForkCopiesOnlyTheEditedBucket(t *testing.T) {
	base := New[int, int](func(a, b int) bool { return a == b })
	for k := range 1024 {
		base.ensureNode(k)
	}
	other := base.fork(nil)
	for i, g := range []*Graph[int, int]{base, other} {
		before := g.nodes
		g.writable(1).value = i + 1
		copied := 0
		for bucket, old := range before.buckets {
			if g.nodes.buckets[bucket] != old {
				copied++
			}
		}
		if copied != 1 || g.nodeCount() != 1024 {
			t.Fatalf("writer %d copied %d buckets and holds %d nodes", i, copied, g.nodeCount())
		}
	}
	if base.node(1).value != 1 || other.node(1).value != 2 || base.node(2) != other.node(2) {
		t.Fatal("edits must be private and untouched nodes shared")
	}
}
