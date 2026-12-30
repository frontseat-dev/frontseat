package dice

import (
	"errors"
	"testing"
)

type inputs struct {
	files  map[file]string
	builds int
}

type file string

func (k file) Compute(c *Computations[*inputs]) (string, error) {
	s, ok := c.Input.files[k]
	if !ok {
		return "", errors.New("missing file")
	}
	return s, nil
}
func (file) Equal(a, b string) bool { return a == b }

type length struct{}

func (length) Compute(c *Computations[*inputs]) (int, error) {
	path, err := Compute(c, file("selector"))
	if err != nil {
		return 0, err
	}
	s, err := Compute(c, file(path))
	return len(s), err
}
func (length) Equal(a, b int) bool { return a == b }

type compile struct{}

func (compile) Compute(c *Computations[*inputs]) (bool, error) {
	c.Input.builds++
	n, err := Compute(c, length{})
	return n > 1, err
}
func (compile) Equal(a, b bool) bool { return a == b }

func TestTypedTransactionReplacesReadsAndCutsOffEqualValues(t *testing.T) {
	engine := NewEngine[*inputs]()
	in := &inputs{files: map[file]string{"selector": "a", "a": "a", "b": "b"}}
	check := func(changed file, want bool, builds int) {
		t.Helper()
		u := engine.Updater(in)
		Changed(u, changed)
		tx, err := u.Commit(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Close()
		got, err := Compute(tx, compile{})
		if err != nil || got != want || in.builds != builds {
			t.Fatal(got, err, in.builds)
		}
	}
	check("selector", false, 1)
	in.files["selector"] = "b"
	check("selector", false, 1)
	delete(in.files, "a")
	check("a", false, 1)
	delete(in.files, "b")
	u := engine.Updater(in)
	Changed(u, file("b"))
	tx, err := u.Commit(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Compute(tx, compile{}); err == nil {
		t.Fatal("missing dependency succeeded")
	}
	tx.Close()
	in.files["b"] = "bb"
	tx, err = engine.Updater(in).Commit(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	got, err := Compute(tx, compile{})
	if err != nil || !got || in.builds != 2 {
		t.Fatal(got, err, in.builds)
	}
}

func TestChangedToSuppliesTheValueAndPreservesOlderTransactions(t *testing.T) {
	e := NewEngine[*inputs]()
	in := &inputs{files: map[file]string{"selector": "missing"}}
	u := e.Updater(in)
	ChangedTo(u, file("missing"), "ab")
	tx, err := u.Commit(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if v, err := Compute(tx, compile{}); err != nil || !v {
		t.Fatal(v, err)
	}
	if v, err := Compute(tx, length{}); err != nil || v != 2 {
		t.Fatal(v, err)
	}
	u = e.Updater(in)
	ChangedTo(u, file("missing"), "ab")
	next, err := u.Commit(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if v, err := Compute(tx, length{}); err != nil || v != 2 {
		t.Fatal(err)
	}
	if _, err := Compute(next, compile{}); err != nil || in.builds != 1 {
		t.Fatal(err, in.builds)
	}
	u = e.Updater(in)
	Changed(u, file("missing"))
	next, err = u.Commit(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Compute(next, compile{}); err == nil {
		t.Fatal("invalidated value still available")
	}
}

func TestRetainPreservesLiveTransactions(t *testing.T) {
	e := NewEngine[*inputs]()
	u := e.Updater(&inputs{})
	ChangedTo(u, file("x"), "supplied")
	tx, err := u.Commit(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if got, err := Compute(tx, file("x")); err != nil || got != "supplied" {
		t.Fatal(got, err)
	}
	if err := Retain(t.Context(), e, file("other")); err != nil {
		t.Fatal(err)
	}
	if v, err := Compute(tx, file("x")); err != nil || v != "supplied" {
		t.Fatalf("old transaction returned %v", err)
	}
}

func TestRetainMultipleRoots(t *testing.T) {
	e := NewEngine[*inputs]()
	u := e.Updater(&inputs{})
	for _, k := range []file{"analysis", "build", "query"} {
		ChangedTo(u, k, string(k))
	}
	if _, err := u.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := Retain(t.Context(), e, file("analysis"), file("query")); err != nil {
		t.Fatal(err)
	}
	tx, err := e.Updater(&inputs{}).Commit(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []file{"analysis", "query"} {
		if got, err := Compute(tx, k); err != nil || got != string(k) {
			t.Fatal(k, got, err)
		}
	}
	if _, err := Compute(tx, file("build")); err == nil {
		t.Fatal("retired build root survived")
	}
}

func TestEqualInjectedInputKeepsConsumersClean(t *testing.T) {
	e := NewEngine[*inputs]()
	in := &inputs{files: map[file]string{"selector": "x"}}
	commit := func(text string) *Transaction[*inputs] {
		t.Helper()
		u := e.Updater(in)
		Changed(u, file("x"))
		ChangedTo(u, file("x"), text)
		tx, err := u.Commit(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return tx
	}
	tx := commit("ab")
	if ok, err := Compute(tx, compile{}); err != nil || !ok {
		t.Fatal(ok, err)
	}
	revision := e.graph.revision
	next := commit("ab")
	if e.graph.revision != revision {
		t.Fatal("identical observation advanced graph revision")
	}
	for _, n := range e.graph.nodes {
		if n.dirty {
			t.Fatal("identical observation dirtied a consumer")
		}
	}
	if ok, err := Compute(tx, compile{}); err != nil || !ok {
		t.Fatal(err)
	}
	if ok, err := Compute(next, compile{}); err != nil || !ok || in.builds != 1 {
		t.Fatal(ok, err, in.builds)
	}
	if ok, err := Compute(commit("a"), compile{}); err != nil || ok || in.builds != 2 {
		t.Fatal(ok, err, in.builds)
	}
}

func TestSupplyingEqualComputedValueDetachesOldDependencies(t *testing.T) {
	check := func(tx *Transaction[*inputs], err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		if n, err := Compute(tx, length{}); err != nil || n != 3 {
			t.Fatal(n, err)
		}
	}
	e := NewEngine[*inputs]()
	in := &inputs{files: map[file]string{"selector": "x", "x": "abc"}}
	tx, err := e.Updater(in).Commit(t.Context())
	check(tx, err)
	original := tx
	u := e.Updater(in)
	ChangedTo(u, length{}, 3)
	tx, err = u.Commit(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	tx.Close()
	original.Close()
	delete(in.files, "x")
	u = e.Updater(in)
	Changed(u, file("x"))
	tx, err = u.Commit(t.Context())
	check(tx, err)
}

func TestOnlyLatestTransactionCanTrimItsGraphOnClose(t *testing.T) {
	e := NewEngine[*inputs]()
	open := func(names ...file) *Transaction[*inputs] {
		t.Helper()
		u := e.Updater(&inputs{})
		for _, k := range names {
			ChangedTo(u, k, string(k))
		}
		tx, err := u.Commit(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return tx
	}
	older := open("old")
	newer := open("new", "discard")
	CloseRetaining(older, file("old"))
	CloseRetaining(newer, file("new"))
	CloseRetaining(older, file("discard"))
	next := open()
	defer next.Close()
	if v, err := Compute(next, file("new")); err != nil || v != "new" {
		t.Fatal(v, err)
	}
	for _, k := range []file{"old", "discard"} {
		if _, err := Compute(next, k); err == nil {
			t.Fatalf("kept %s", k)
		}
	}
}

// As in Buck2's injected_values_refind_their_revisions, returning to an
// asserted value restores the revision seen by a retained consumer.
func TestRestoredInputSkipsConsumerThatMissedTheEdit(t *testing.T) {
	e := NewEngine[*inputs]()
	in := &inputs{}
	set := func(size int) *Transaction[*inputs] {
		t.Helper()
		u := e.Updater(in)
		ChangedTo(u, length{}, size)
		return commitSnapshot(t, u)
	}
	check := func(tx *Transaction[*inputs], want bool, calls int) {
		t.Helper()
		got, err := Compute(tx, compile{})
		if err != nil || got != want || in.builds != calls {
			t.Fatalf("got %v, %v, builds %d, want %v, %d", got, err, in.builds, want, calls)
		}
	}
	a := set(1)
	check(a, false, 1)
	b := set(2)
	c := set(3)
	restored := set(1)
	check(restored, false, 1)
	check(b, true, 2)
	check(c, true, 3)
	check(a, false, 3)
	check(restored, false, 3)
	check(set(4), true, 4)
}

type joinedFiles int

func (joinedFiles) Compute(c *Computations[*inputs]) (string, error) {
	c.Input.builds++
	values, err := ComputeJoin(c, []file{"x", "y"})
	if err != nil {
		return "", err
	}
	return values[0] + values[1], nil
}
func (joinedFiles) Equal(a, b string) bool { return a == b }

func TestRestorationRespectsEachParallelReadersRevision(t *testing.T) {
	e := NewEngine[*inputs]()
	in := &inputs{files: map[file]string{"x": "a", "y": "!"}}
	tx, err := e.Updater(in).Commit(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Compute(tx, file("x")); err != nil {
		t.Fatal(err)
	}
	tx.Close()
	set := func(value string) {
		t.Helper()
		u := e.Updater(in)
		ChangedTo(u, file("x"), value)
		tx, err = u.Commit(t.Context())
		if err != nil {
			t.Fatal(err)
		}
	}
	read := func(reader joinedFiles, want string, calls int) {
		t.Helper()
		values, err := ComputeMany(tx, []joinedFiles{reader}, 2)
		if err != nil || len(values) != 1 || values[0] != want || in.builds != calls {
			t.Fatalf("reader %d got %v, %v, calls %d, want %s, %d", reader, values, err, in.builds, want, calls)
		}
	}
	set("a")
	read(1, "a!", 1)
	tx.Close()
	set("b")
	read(2, "b!", 2)
	tx.Close()
	set("a")
	read(1, "a!", 2)
	read(2, "a!", 3)
	CloseRetaining(tx, file("x"))
	set("b")
	read(1, "b!", 4)
	tx.Close()
}
