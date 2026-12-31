package dice

import (
	"sync"
	"testing"
)

type residentReader struct{ started, release chan struct{} }

func (k residentReader) Compute(c *Computations[*inputs]) (*int, error) {
	if k.started != nil {
		close(k.started)
		select {
		case <-k.release:
		case <-c.Done():
			return nil, c.Err()
		}
	}
	v, err := Compute(c, layer{})
	return &v, err
}

func (residentReader) Equal(a, b *int) bool { return *a == *b }

// Buck2 903bfd7a61 core/graph/tests.rs,
// dependency_validated_keeps_its_revision_when_superseded.
// Restore the leaf so the old reader must validate the original certificate.
// A second root holds the batch open between validation and publication.
func TestBuck2SupersededValidationKeepsRevision(t *testing.T) {
	e := NewEngine[*inputs]()
	root := residentReader{}
	key := query[*inputs, *int, residentReader]{root}
	first := inject(t, e, 100)
	original, err := Compute(first, root)
	if err != nil || *original != 100 {
		t.Fatal(original, err)
	}
	cert := first.graph.core.claimAt(key, first.graph.core.tip()).cert
	inject(t, e, 200)
	old := inject(t, e, 100)
	at := old.graph.core.tip()
	if old.graph.core.candidateAt(key, at) != cert {
		t.Fatal("old reader did not start with the original candidate")
	}
	gate := residentReader{make(chan struct{}), make(chan struct{})}
	release := sync.OnceFunc(func() { close(gate.release) })
	defer release()
	done := make(chan error, 1)
	var values []*int
	go func() {
		var failure error
		values, failure = ComputeMany(old, []residentReader{root, gate}, 1)
		done <- failure
	}()
	select {
	case <-gate.started:
	case err := <-done:
		t.Fatal("batch finished before validation barrier", err)
	}
	head := inject(t, e, 200)
	state := head.graph.core
	if state.candidateAt(key, state.tip()) != cert {
		t.Fatal("head did not inherit the pending candidate")
	}
	current, err := Compute(head, root)
	revision := state.validAt(key, state.tip())
	if err != nil || *current != 200 || revision == 0 || revision == cert.revision {
		t.Fatal("head did not supersede the candidate", current, revision, err)
	}
	release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if values[0] != original || old.graph.core.claimAt(key, old.graph.core.tip()).cert != cert {
		t.Fatal("racing validation lost its original instance or certificate")
	}
	state = head.graph.core
	if state.validAt(key, state.tip()) != revision || state.validAt(key, at) != 0 {
		t.Fatal("racing validation replaced the head or installed an older claim in its history")
	}
}

// A committed value is reusable exactly while the core has a matching
// revision. An explicit edit closes the claim, preserving the old reader.
func TestResidentCoreOwnsValidity(t *testing.T) {
	e := NewEngine[*inputs]()
	old := inject(t, e, 1)
	root := layer{0, 2}
	key := query[*inputs, int, layer]{root}
	expectValue(t, old, root, 1)
	rev := old.graph.node(key).changed
	check := func(tx *Transaction[*inputs], want uint64) {
		t.Helper()
		core := tx.graph.core
		if got := core.validAt(key, core.tip()); got != want {
			t.Fatalf("core resolved %d, want %d", got, want)
		}
	}
	check(old, rev)
	original := old.graph.core.claimAt(key, old.graph.core.tip()).cert
	middle := layer{0, 1}
	edited := dirtyLayer(t, e, middle)
	check(edited, 0)
	check(old, rev)
	state := edited.graph.core
	if state.candidateAt(key, state.tip()) == nil || state.candidateAt(query[*inputs, int, layer]{middle}, state.tip()) != nil {
		t.Fatal("only the consumer should have a candidate")
	}
	expectValue(t, edited, root, 1)
	check(edited, rev)
	if state.claimAt(key, state.tip()).cert != original {
		t.Fatal("revalidation rebuilt an unchanged certificate")
	}
	if edited.input.builds != 1 {
		t.Fatal("equal middle value did not cut off the consumer")
	}
	next := inject(t, e, 2)
	check(next, 0)
	expectValue(t, next, root, 2)
	check(next, next.graph.node(key).changed)
	check(old, rev)
	CloseRetaining(next, layer{})
	if len(e.graph.core.pinned(key)) != 0 {
		t.Fatal("pruned root still pinned")
	}
}

func TestResidentCoreFailedBatchPublishesNoClaims(t *testing.T) {
	e := NewEngine[*inputs]()
	tx := commitSnapshot(t, e.Updater(&inputs{files: map[file]string{"present": "ok"}}))
	if _, err := ComputeMany(tx, []file{"present", "missing"}, 1); err == nil {
		t.Fatal("missing input succeeded")
	}
	if len(tx.graph.core.branches[0].claims) != 0 {
		t.Fatal("failed computation published a claim")
	}
	if v, err := Compute(tx, file("present")); err != nil || v != "ok" {
		t.Fatal(v, err)
	}
	if len(tx.graph.core.branches[0].claims) != 1 {
		t.Fatal("successful retry did not publish")
	}
}

func TestResidentForceBeforeFirstRead(t *testing.T) {
	txs := liveVersions(t, 2)
	old := txs[0]
	key := constant(19)
	id := query[*inputs, int, constant]{key}
	u := old.engine.Updater(old.input)
	Changed(u, key)
	head := commitSnapshot(t, u)
	if head.graph.core.epsilon(id, head.graph.core.tip()) == 0 {
		t.Fatal("force before first read did not reach the resident core")
	}
	txs[1].Close()
	expectValue(t, old, key, 19)
	e := head.engine
	head.Close()
	if e.graph.core.epsilon(id, e.graph.core.tip()) != 0 {
		t.Fatal("idle head kept a key that was never read")
	}
}

// Buck2 core/graph/tests.rs checks both the stale certificate and its
// revision after a force, then the revisions of restored injections.
func TestBuck2ResidentRevisions(t *testing.T) {
	e := NewEngine[*inputs]()
	parent := layer{0, 1}
	id := query[*inputs, int, layer]{parent}
	leaf := query[*inputs, int, layer]{layer{}}
	in := new(inputs)
	set := func(value int) *Transaction[*inputs] {
		u := e.Updater(in)
		if err := ChangedTo(u, layer{}, value); err != nil {
			t.Fatal(err)
		}
		return commitSnapshot(t, u)
	}
	first := set(42)
	expectValue(t, first, parent, 42)
	rev := first.graph.node(id).changed
	initial := first.graph.node(leaf).changed
	u := e.Updater(in)
	if err := Changed(u, parent); err != nil {
		t.Fatal(err)
	}
	forced := commitSnapshot(t, u)
	s := forced.graph.core
	stale := s.rawCandidate(id, s.tip())
	if stale == nil || stale.revision != rev || stale.epsilon == s.epsilon(id, s.tip()) {
		t.Fatal("missing stale revision before recomputation")
	}
	expectValue(t, forced, parent, 42)
	if forced.input.builds != 2 || s.validAt(id, s.tip()) != rev {
		t.Fatal("equal result did not reattach")
	}
	other := set(43)
	expectValue(t, other, parent, 43)
	if other.graph.node(id).changed == rev || other.graph.node(leaf).changed == initial {
		t.Fatal("distinct value reused old revision")
	}
	restored := set(42)
	if restored.graph.node(leaf).changed != initial {
		t.Fatal("restored input lost original revision")
	}
	expectValue(t, restored, parent, 42)
	expectValue(t, other, parent, 43)
	expectValue(t, first, parent, 42)
}

// Buck2 core/versions.rs, core/internals.rs and updater.rs. Only a commit
// changes the version. Views of one version release their epoch together.
func TestBuck2VersionLifetime(t *testing.T) {
	e, in := NewTrackedEngine[*inputs](), new(inputs)
	u := e.Updater(in)
	for _, k := range []constant{1, 2} {
		if err := Changed(u, k); err != nil {
			t.Fatal(err)
		}
	}
	if e.graph.invalidations.version != 1 {
		t.Fatal("staging an edit advanced the version")
	}
	first := commitSnapshot(t, u)
	second := commitSnapshot(t, e.Updater(in))
	if first.snapshot != second.snapshot || first.epoch != second.epoch || first.views != 2 || second.graph.invalidations.version != 2 {
		t.Fatal("readers did not share the committed version")
	}
	oldEpoch := first.epoch
	first.Close()
	if second.views != 1 || e.active != second.snapshot {
		t.Fatal("first close dropped both views")
	}
	second.Close()
	if e.active != nil || e.readers != 0 {
		t.Fatal("last reader left an active view")
	}
	next := commitSnapshot(t, e.Updater(in))
	if next.epoch == oldEpoch || next.graph.invalidations.version != 2 {
		t.Fatal("reopened view needs a fresh epoch at the same version")
	}
	key := constant(1)
	id := query[*inputs, int, constant]{key}
	expectValue(t, next, key, 1)
	before := next.graph.node(id).changed
	e.Updater(in).Clear()
	after := commitSnapshot(t, e.Updater(in))
	expectValue(t, after, key, 1)
	if after.graph.node(id).changed <= before || after.graph.invalidations.version != 3 {
		t.Fatal("clear reused an old revision")
	}
}

// Buck2 core/graph/tests.rs publishes two computations with the same
// premises. The first instance wins even for a key with no equality.
func TestBuck2RepeatedCertificate(t *testing.T) {
	for _, dep := range []bool{false, true} {
		g := newGraph(func(_ string, a, b *int) bool { panic("unexpected equality") })
		write := func(k string, v int, reads ...edge[string, *int]) *result[string, *int] {
			r := &result[string, *int]{changed: g.revision + 1, value: &v, deps: reads}
			if n := g.node(k); n != nil {
				(&worker[string, *int]{revision: &revision[string, *int]{graph: g}}).adoptCertificate(k, n, r)
			}
			(&revision[string, *int]{graph: g, pending: map[string]*result[string, *int]{k: r}}).commit()
			return r
		}
		var reads []edge[string, *int]
		if dep {
			reads = append(reads, write("leaf", 100).edge("leaf"), write("leaf2", 200).edge("leaf2"))
		}
		first := write("root", 1, reads...)
		if dep {
			w := worker[string, *int]{revision: &revision[string, *int]{graph: g}}
			parallel := &result[string, *int]{deps: reads, joins: []joinSpan{{0, 2}}}
			if w.adoptCertificate("root", g.node("root"), parallel) {
				t.Fatal("adopted a serial certificate for a parallel trace")
			}
		}
		second := write("root", 2, reads...)
		if second.value != first.value || second.changed != first.changed || g.node("root").value != first.value {
			t.Fatal("duplicate publication replaced the first result")
		}
		g.invalidate([]string{"root"}, nil)
		third := write("root", 3, reads...)
		if third.changed == first.changed || *third.value != 3 {
			t.Fatal("force reused the old certificate")
		}
	}
}
