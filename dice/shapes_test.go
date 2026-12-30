package dice

import (
	"fmt"
	"testing"
	"time"
)

// These workloads follow the public DICE benchmark in Buck2 at 903bfd7,
// dice_examples/bin/shapes_bench.rs. Both use joins for wide layers.
type shape struct {
	name                        string
	width, depth, fanIn, inputs int
	cutoff                      bool
}

var shapes = []shape{
	{"chain", 1, 500, 1, 1, false},
	{"chain-cutoff", 1, 500, 1, 1, true},
	{"wide", 1000, 1, 1, 1, false},
	{"wide-cutoff", 1000, 1, 1, 1, true},
	{"layered", 64, 8, 4, 1, false},
	{"sweep", 500, 1, 1, 500, false},
}

type shapeKey struct{ level, index int }

func (shapeKey) Equal(a, b uint64) bool { return a == b }

func (k shapeKey) Compute(c *Computations[shape]) (uint64, error) {
	s := c.Input
	switch k.level {
	case -1:
		return 0, fmt.Errorf("missing injected input %d", k.index)
	case 0:
		_, err := Compute(c, shapeKey{-1, 0})
		return 0, err
	case 1:
		input := shapeKey{-1, k.index % s.inputs}
		if s.cutoff {
			input = shapeKey{0, 0}
		}
		v, err := Compute(c, input)
		if s.width == 1 && !s.cutoff {
			v++
		}
		return v + uint64(k.index), err
	}
	if s.width == 1 {
		v, err := Compute(c, shapeKey{k.level - 1, 0})
		if !s.cutoff {
			v++
		}
		return v, err
	}
	n := s.fanIn
	if k.level > s.depth {
		n = s.width
	}
	keys := make([]shapeKey, n)
	for i := range keys {
		keys[i] = shapeKey{k.level - 1, (k.index*n + i) % s.width}
	}
	values, err := ComputeJoin(c, keys)
	if err != nil {
		return 0, err
	}
	var total uint64
	for _, v := range values {
		total += v
	}
	return total, nil
}

func (s shape) update(e *Engine[shape], v uint64) *TransactionUpdater[shape] {
	u := e.Updater(s)
	for i := range s.inputs {
		ChangedTo(u, shapeKey{-1, i}, v)
	}
	return u
}

func (s shape) check(t testing.TB, tx *Transaction[shape], input uint64, limit int) {
	root := shapeKey{s.depth, 0}
	if s.width > 1 {
		root.level++
	}
	results, err := ComputeMany(tx, []shapeKey{root}, limit)
	if err != nil {
		t.Fatal(err)
	}
	got := results[0]
	if s.cutoff {
		input = 0
	}
	want := uint64(s.width)*input + uint64(s.width*(s.width-1)/2)
	if s.width == 1 && !s.cutoff {
		want += uint64(s.depth)
	}
	for level := 1; level < s.depth; level++ {
		want *= uint64(s.fanIn)
	}
	if got != want {
		t.Fatalf("%s: got %d, want %d", s.name, got, want)
	}
}

func TestShapesMatchExpectedValues(t *testing.T) {
	for _, s := range shapes {
		e := NewEngine[shape]()
		for _, value := range []uint64{0, 1, 1, 2, 0} {
			tx, err := s.update(e, value).Commit(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			s.check(t, tx, value, 4)
			tx.Close()
		}
	}
}

func BenchmarkShapes(b *testing.B) {
	for _, limit := range []int{1, 4} {
		b.Run(fmt.Sprintf("workers=%d", limit), func(b *testing.B) { benchmarkShapes(b, limit) })
	}
}
func benchmarkShapes(b *testing.B, limit int) {
	for _, s := range shapes {
		if !s.cutoff && s.inputs == 1 {
			b.Run(s.name+"/cold", func(b *testing.B) {
				var elapsed time.Duration
				for b.Loop() {
					tx, err := s.update(NewEngine[shape](), 0).Commit(b.Context())
					if err != nil {
						b.Fatal(err)
					}
					start := time.Now()
					s.check(b, tx, 0, limit)
					elapsed += time.Since(start)
					tx.Close()
				}
				b.ReportMetric(float64(elapsed.Nanoseconds())/float64(b.N), "ns/compute")
			})
		}
		if s.fanIn > 1 {
			continue
		}
		b.Run(s.name+"/update", func(b *testing.B) {
			e, tx := s.prime(b, limit)
			tx.Close()
			var commit, compute time.Duration
			var value uint64
			for b.Loop() {
				value++
				u := s.update(e, value)
				start := time.Now()
				tx, err := u.Commit(b.Context())
				mid := time.Now()
				if err != nil {
					b.Fatal(err)
				}
				s.check(b, tx, value, limit)
				compute += time.Since(mid)
				tx.Close()
				commit += mid.Sub(start)
			}
			b.ReportMetric(float64(commit.Nanoseconds())/float64(b.N), "ns/commit")
			b.ReportMetric(float64(compute.Nanoseconds())/float64(b.N), "ns/compute")
		})
	}
}

func (s shape) prime(b *testing.B, limit int) (*Engine[shape], *Transaction[shape]) {
	b.Helper()
	e := NewEngine[shape]()
	tx, err := s.update(e, 0).Commit(b.Context())
	if err != nil {
		b.Fatal(err)
	}
	s.check(b, tx, 0, limit)
	return e, tx
}

func TestRestorationComparesOneRevisionOnceAcrossReaders(t *testing.T) {
	s := shape{name: "wide", width: 1000, depth: 1, fanIn: 1, inputs: 1}
	e := NewEngine[shape]()
	commit := func(value uint64) *Transaction[shape] {
		t.Helper()
		tx, err := s.update(e, value).Commit(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return tx
	}
	tx := commit(0)
	s.check(t, tx, 0, 4)
	tx.Close()
	commit(1).Close()
	comparisons := 0
	equal := e.graph.equal
	e.graph.equal = func(k dependency[shape], a, b any) bool {
		comparisons++
		return equal(k, a, b)
	}
	commit(2).Close()
	if comparisons != 1 {
		t.Fatalf("compared the same historical input %d times", comparisons)
	}
	tx = commit(0)
	CloseRetaining(tx, shapeKey{-1, 0})
	comparisons = 0
	commit(3).Close()
	commit(4).Close()
	if comparisons != 0 {
		t.Fatalf("searched history after pruning all readers")
	}
}
