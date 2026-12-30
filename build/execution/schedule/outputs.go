package schedule

import (
	"context"

	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/dice"
)

// OutputReads holds one consumer's immutable selection. The execution
// attempt owns the transaction, so a retained consumer owns no graph.
type OutputReads struct {
	edges []Handed
}

// NewOutputReads retains the immutable output selections of one consumer.
func NewOutputReads(edges []Handed) *OutputReads {
	if len(edges) == 0 {
		return nil
	}
	return &OutputReads{edges: edges}
}

// A comparison is keyed by both immutable values. Producers finish after
// the build transaction starts, so no observation can replace a value in
// that snapshot. Identical comparisons share work even across consumers.
type outputPath[I any] struct {
	path      string
	want, got execution.Held
	present   bool
}

func (k outputPath[I]) Compute(*dice.Computations[I]) (bool, error) {
	return k.present && k.got == k.want, nil
}
func (outputPath[I]) Equal(a, b bool) bool { return a == b }

// Select every observed value, including absence, before evaluating
// the batch. Only the scheduler can attest a producer replayed its answer.
func observations[I any](r *OutputReads, current []Handed) ([]outputPath[I], bool) {
	if r == nil {
		return nil, len(current) == 0
	}
	if len(current) != len(r.edges) {
		return nil, false
	}
	var paths []outputPath[I]
	for i, old := range r.edges {
		now := current[i]
		if old.From != now.From || old.Placed != now.Placed || len(old.Left) != len(now.Left) {
			return nil, false
		}
		if now.Unchanged {
			continue
		}
		if paths == nil && len(old.Left) > 0 {
			paths = make([]outputPath[I], 0, len(old.Left))
		}
		for path, want := range old.Left {
			got, present := now.Left[path]
			paths = append(paths, outputPath[I]{path, want, got, present})
		}
	}
	return paths, true
}

// MatchOutputs uses the same transaction as staging, independent of its input type.
func MatchOutputs[I any](ctx context.Context, r *OutputReads, current []Handed, transaction func() *dice.Transaction[I]) bool {
	if ctx.Err() != nil {
		return false
	}
	paths, ok := observations[I](r, current)
	if !ok || len(paths) == 0 {
		return ok
	}
	tx := transaction()
	if tx == nil {
		return false
	}
	matches, err := dice.ComputeMany(tx, paths, 1)
	if err != nil || ctx.Err() != nil {
		return false
	}
	for _, same := range matches {
		if !same {
			return false
		}
	}
	return true
}
