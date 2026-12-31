package dice

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Behavioral cases from Buck2 903bfd7a61, dice/dice_tests/src and
// dice/dice_core/src/tests. The coverage table lives in docs/build-execution.md.
// Depth zero is an injected input. A higher key reads its immediate predecessor.
type layer struct{ input, depth int }

func (k layer) Compute(c *Computations[*inputs]) (int, error) {
	if k.depth == 0 {
		panic("computed an injected leaf")
	}
	c.Input.builds++
	k.depth--
	return Compute(c, k)
}
func (layer) Equal(a, b int) bool { return a == b }

func inject(t *testing.T, e *Engine[*inputs], values ...int) *Transaction[*inputs] {
	t.Helper()
	u := e.Updater(new(inputs))
	for i, value := range values {
		ChangedTo(u, layer{i, 0}, value)
	}
	return commitSnapshot(t, u)
}

func expectValue[K Key[*inputs, int]](t *testing.T, tx *Transaction[*inputs], key K, want int) {
	t.Helper()
	got, err := Compute(tx, key)
	if err != nil || got != want {
		t.Fatalf("key %v returned %d, %v, want %d", key, got, err, want)
	}
}

type encodedFile string

const (
	utf8Encoding = iota
	asciiEncoding
)

func (encodedFile) Equal(a, b string) bool { return a == b }

func (f encodedFile) Compute(c *Computations[*inputs]) (string, error) {
	encoding, err := Compute(c, layer{0, 0})
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(string(f))
	if encoding == asciiEncoding {
		return strings.ReplaceAll(string(data), ":-)", "smile"), err
	}
	return string(data), err
}

// legacy/demo.rs, demo. The file is external and the encoding is injected.
func TestBuck2ExplicitFileChangeAndInjectedEncoding(t *testing.T) {
	e := NewEngine[*inputs]()
	file := encodedFile(filepath.Join(t.TempDir(), "message"))
	write := func(value string) {
		t.Helper()
		if err := os.WriteFile(string(file), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	read := func(want string) {
		t.Helper()
		tx := inject(t, e)
		defer tx.Close()
		if got, err := Compute(tx, file); err != nil || got != want {
			t.Fatalf("read %q, %v, want %q", got, err, want)
		}
	}
	inject(t, e, utf8Encoding).Close()
	write(":-)")
	read(":-)")
	write("hello :-)")
	read(":-)")
	u := e.Updater(new(inputs))
	Changed(u, file)
	commitSnapshot(t, u).Close()
	read("hello :-)")
	inject(t, e, asciiEncoding).Close()
	read("hello smile")
}

// multiversion.rs, test_a_multiversion_bug. All commits precede all reads.
func TestBuck2OutOfOrderVersions(t *testing.T) {
	e := NewEngine[*inputs]()
	a, b, c := inject(t, e, 1), inject(t, e, 2), inject(t, e, 1)
	mid, top := layer{0, 1}, layer{0, 2}
	expectValue(t, a, mid, 1)
	expectValue(t, c, mid, 1)
	expectValue(t, b, mid, 2)
	expectValue(t, b, top, 2)
	expectValue(t, a, top, 1)
	expectValue(t, c, top, 1)
}

type selectedLeaf struct{}

func (selectedLeaf) Equal(a, b int) bool { return a == b }
func (selectedLeaf) Compute(c *Computations[*inputs]) (int, error) {
	index, err := Compute(c, layer{})
	if err != nil {
		return 0, err
	}
	return Compute(c, layer{index, 0})
}

// general.rs, test_dice_recompute_doesnt_reuse_wrong_deps.
func TestBuck2EqualAnswersFromDifferentProviders(t *testing.T) {
	e := NewEngine[*inputs]()
	a := inject(t, e, 1, 100, 200)
	b := inject(t, e, 1, 300, 200)
	c := inject(t, e, 2, 400, 100)
	expectValue(t, a, selectedLeaf{}, 100)
	expectValue(t, c, selectedLeaf{}, 100)
	expectValue(t, b, selectedLeaf{}, 300)
}

type sumLayers struct{ first, limit int }

func (sumLayers) Equal(a, b int) bool { return a == b }
func (k sumLayers) Compute(c *Computations[*inputs]) (int, error) {
	total := 0
	for i := k.first; i < k.limit; i++ {
		v, err := Compute(c, layer{i, 1})
		if err != nil {
			return 0, err
		}
		total += v
	}
	return total, nil
}

// linear_recompute.rs, test_linear_recompute_tracks_deps.
func TestBuck2LinearReadRetainsEveryDependency(t *testing.T) {
	e := NewEngine[*inputs]()
	values := make([]int, 100)
	for i := range values {
		values[i] = i
	}
	root := sumLayers{0, len(values)}
	before := inject(t, e, values...)
	expectValue(t, before, root, 4950)
	u := e.Updater(new(inputs))
	ChangedTo(u, layer{50, 0}, 0)
	after := commitSnapshot(t, u)
	expectValue(t, after, root, 4900)
	if after.input.builds != 1 {
		t.Fatalf("recomputed %d intermediate keys, want one", after.input.builds)
	}
	expectValue(t, before, root, 4950)
}

func expectDirty[I any, K Key[I, int]](t *testing.T, tx *Transaction[I], k K, want bool) {
	t.Helper()
	key := query[I, int, K]{k}
	n := tx.graph.node(key)
	if n == nil || tx.graph.current(key, n) == want {
		t.Fatalf("expected resident key %v with dirty=%v", k, want)
	}
}

// commit.rs, a_change_closes_its_transitive_dependents_only.
func TestBuck2ChangeClosesOnlyTransitiveConsumers(t *testing.T) {
	e := NewEngine[*inputs]()
	before := inject(t, e, 1, 1)
	chain, independent := layer{0, 3}, layer{1, 1}
	expectValue(t, before, chain, 1)
	expectValue(t, before, independent, 1)
	after := inject(t, e, 2)
	for depth := 1; depth <= 3; depth++ {
		k := layer{0, depth}
		expectDirty(t, before, k, false)
		expectDirty(t, after, k, true)
	}
	expectDirty(t, after, independent, false)
	expectValue(t, after, chain, 2)
	expectValue(t, before, chain, 1)
}

func TestBuck2BatchedChangesOverlap(t *testing.T) {
	e := NewEngine[*inputs]()
	before := inject(t, e, 1, 2, 3)
	left, right, both, other := sumLayers{0, 1}, sumLayers{1, 2}, sumLayers{0, 2}, sumLayers{2, 3}
	for k, v := range map[sumLayers]int{left: 1, right: 2, both: 3, other: 3} {
		expectValue(t, before, k, v)
	}
	after := inject(t, e, 4, 5)
	for _, k := range []sumLayers{left, right, both} {
		expectDirty(t, after, k, true)
	}
	expectDirty(t, after, other, false)
	expectValue(t, after, both, 9)
	expectValue(t, after, left, 4)
	expectValue(t, after, right, 5)
	expectValue(t, after, other, 3)
	if after.input.builds != 2 {
		t.Fatalf("shared intermediates computed %d times", after.input.builds)
	}
}

// general.rs, dropped_dep_does_not_leave_stale_rdep_edge.
type optionalRight struct{}

func (optionalRight) Equal(a, b int) bool { return a == b }
func (optionalRight) Compute(c *Computations[*inputs]) (int, error) {
	enabled, err := Compute(c, layer{})
	if err != nil {
		return 0, err
	}
	left, err := Compute(c, layer{1, 0})
	if err != nil || enabled == 0 {
		return left, err
	}
	right, err := Compute(c, layer{2, 0})
	return left + right, err
}

func TestBuck2DroppedDependencyLeavesNoReverseEdge(t *testing.T) {
	e := NewEngine[*inputs]()
	key := optionalRight{}
	before := inject(t, e, 1, 1, 10)
	expectValue(t, before, key, 11)
	dropped := inject(t, e, 0)
	expectDirty(t, dropped, key, true)
	expectValue(t, dropped, key, 1)
	u := e.Updater(new(inputs))
	ChangedTo(u, layer{2, 0}, 999)
	after := commitSnapshot(t, u)
	// Check before requesting the value. Redundant validation can still
	// return the right answer and never enter the key's Compute method.
	expectDirty(t, after, key, false)
	expectValue(t, after, key, 1)
	expectValue(t, inject(t, e, 1), key, 1000)
}

// compute_borrows.rs. Keep the pointers returned by both joins alive
// across another read from the same computations context.
type borrowedLeaf uint32

func (k borrowedLeaf) Compute(*Computations[*inputs]) (*uint32, error) {
	v := uint32(k)
	return &v, nil
}
func (borrowedLeaf) Equal(a, b *uint32) bool { return *a == *b }

type borrowedRow uint32

func (i borrowedRow) Compute(c *Computations[*inputs]) ([]*uint32, error) {
	base := borrowedLeaf(100 * i)
	return ComputeJoin(c, []borrowedLeaf{base + 1, base + 2})
}
func (borrowedRow) Equal(a, b []*uint32) bool {
	return slices.EqualFunc(a, b, borrowedLeaf(0).Equal)
}

type borrowedSum struct{}

func (borrowedSum) Equal(a, b uint32) bool { return a == b }
func (borrowedSum) Compute(c *Computations[*inputs]) (uint32, error) {
	refs, err := ComputeJoin(c, []borrowedLeaf{1, 2, 3})
	if err != nil {
		return 0, err
	}
	nested, err := ComputeJoin(c, []borrowedRow{1, 2})
	if err != nil {
		return 0, err
	}
	last, err := Compute(c, borrowedLeaf(1000))
	if err != nil {
		return 0, err
	}
	sum := *last
	for _, ref := range refs {
		sum += *ref
	}
	for _, row := range nested {
		for _, ref := range row {
			sum += *ref
		}
	}
	return sum, nil
}

func TestBuck2ComputeResultsOutliveContextBorrows(t *testing.T) {
	tx := commitSnapshot(t, NewEngine[*inputs]().Updater(new(inputs)))
	got, err := ComputeMany(tx, []borrowedSum{{}}, 4)
	const want = 1 + 2 + 3 + 101 + 102 + 201 + 202 + 1000
	if err != nil || len(got) != 1 || got[0] != want {
		t.Fatalf("sum got %v, %v want %d", got, err, want)
	}
}

type property int

const (
	config property = iota
	field
	consumer
)

type settings struct {
	x, y string
	ran  []property
}

func (property) Equal(a, b [2]string) bool { return a == b }
func (k property) Compute(c *Computations[*settings]) ([2]string, error) {
	defer func() { c.Input.ran = append(c.Input.ran, k) }()
	if k == config {
		return [2]string{c.Input.x, c.Input.y}, nil
	}
	v, err := readField(c)
	if err != nil {
		return [2]string{}, err
	}
	return [2]string{"<" + v[0] + ">", ""}, nil
}

type firstField struct{}

func (firstField) Project(v [2]string, in *settings) [2]string {
	in.ran = append(in.ran, field)
	return [2]string{v[0], ""}
}
func (firstField) Equal(a, b [2]string) bool { return a == b }

func readField(c reader[*settings]) ([2]string, error) {
	base, err := ComputeOpaque(c, config)
	if err != nil {
		return [2]string{}, err
	}
	return Projection(c, base, firstField{})
}

func changedSettings(t *testing.T, e *Engine[*settings], in *settings) *Transaction[*settings] {
	t.Helper()
	u := e.Updater(in)
	Changed(u, config)
	tx, err := u.Commit(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return tx
}

// projection/smoke.rs and legacy/projection.rs. Track completion order.
func TestBuck2PropertyProjection(t *testing.T) {
	e := NewEngine[*settings]()
	check := func(x, y string, projectFirst bool, want ...property) {
		t.Helper()
		in := &settings{x: x, y: y}
		tx := changedSettings(t, e, in)
		defer tx.Close()
		read := func(k property, expected string) {
			t.Helper()
			var v [2]string
			var err error
			if k == field {
				v, err = readField(tx)
			} else {
				v, err = Compute(tx, k)
			}
			if err != nil || v != [2]string{expected, ""} {
				t.Fatalf("property %d got %v, %v", k, v, err)
			}
		}
		if projectFirst {
			read(field, x)
		}
		read(consumer, "<"+x+">")
		read(field, x)
		read(field, x)
		if !slices.Equal(in.ran, want) {
			t.Fatalf("settings %q/%q ran %v want %v", x, y, in.ran, want)
		}
	}
	check("X", "", false, config, field, consumer)
	check("X", "", false, config)
	check("X", "Y", false, config, field)
	check("X", "Z", true, config, field)
	check("Q", "Z", true, config, field, consumer)
}

// projection/concurrent.rs requests the same property twice, reacquires
// the base and requests it again, all within one transaction.
func TestBuck2ProjectionReuseAfterReacquiringBase(t *testing.T) {
	in := &settings{x: "X", y: "Y"}
	tx, err := NewEngine[*settings]().Updater(in).Commit(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Close()
	for _, requests := range []int{2, 1} {
		base, err := ComputeOpaque(tx, config)
		if err != nil {
			t.Fatal(err)
		}
		for range requests {
			v, err := Projection(tx, base, firstField{})
			if err != nil || v != [2]string{"X", ""} {
				t.Fatalf("projection got %v, %v", v, err)
			}
			if !slices.Equal(in.ran, []property{config, field}) {
				t.Fatalf("repeated projection ran %v", in.ran)
			}
		}
	}
}

// projection_sync_and_then_recompute_incremental_reuses_key. An injected
// edit leaves the selected field unchanged. Read the field before its user.
func TestBuck2ProjectionBeforeConsumerAfterInjection(t *testing.T) {
	e := NewEngine[*settings]()
	for _, y := range []string{"1", "9999"} {
		in := new(settings)
		u := e.Updater(in)
		base := [2]string{"1", y}
		ChangedTo(u, config, base)
		tx, err := u.Commit(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Close()
		want := []property{field, consumer}
		if y == "9999" {
			if v, err := readField(tx); err != nil || v != [2]string{"1", ""} {
				t.Fatalf("projection got %v, %v", v, err)
			}
			want = []property{field}
		}
		if v, err := Compute(tx, consumer); err != nil || v != [2]string{"<1>", ""} {
			t.Fatalf("consumer got %v, %v", v, err)
		}
		if !slices.Equal(in.ran, want) {
			t.Fatalf("base %v ran %v want %v", base, in.ran, want)
		}
	}
}

// commit.rs, asserting_the_current_revision_mints_no_version and
// a_commit_with_no_effective_change_returns_the_head. Compare the graph
// revision, which is independent of the daemon's request order.
func TestBuck2UnchangedAssertionsPreserveRevision(t *testing.T) {
	e := NewEngine[*inputs]()
	first := inject(t, e, 1, 2)
	rev := first.graph.revision
	for _, tx := range []*Transaction[*inputs]{inject(t, e, 1), inject(t, e, 1, 2), inject(t, e)} {
		if tx.graph.revision != rev {
			t.Fatalf("unchanged assertions advanced revision %d to %d", rev, tx.graph.revision)
		}
	}
	edited := inject(t, e, 2)
	restored := inject(t, e, 1)
	if edited.graph.revision != rev+1 || restored.graph.revision != rev+2 {
		t.Fatal("a genuine edit failed to advance the revision")
	}
}

// multiversion.rs, injected_key_returning_to_earlier_value_revalidates_dependents.
func TestBuck2RestorationSkipsAnUnobservedEdit(t *testing.T) {
	for _, last := range []int{1, 3} {
		e := NewEngine[*inputs]()
		key := layer{0, 1}
		first := inject(t, e, 1)
		expectValue(t, first, key, 1)
		first.Close()
		inject(t, e, 2).Close()
		current := inject(t, e, last)
		expectValue(t, current, key, last)
		if (current.input.builds == 0) != (last == 1) {
			t.Fatalf("1 → 2 → %d recomputed %d times", last, current.input.builds)
		}
	}
}
