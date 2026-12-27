package dice

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
)

func TestParallelRootsShareDependencies(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := New[int, int](func(a, b int) bool { return a == b })
		var calls, started atomic.Int32
		ready := make(chan struct{})
		compute := func(ctx context.Context, k int, read Read[int, int]) (int, error) {
			if k == 0 {
				calls.Add(1)
				return 10, nil
			}
			if started.Add(1) == 2 {
				close(ready)
			}
			<-ready
			v, err := read(0)
			return v + k, err
		}
		values, err := g.EvaluateParallel(t.Context(), nil, []int{2, 1, 2}, 2, compute)
		if err != nil || !slices.Equal(values, []int{12, 11, 12}) || calls.Load() != 1 || started.Load() != 2 {
			t.Fatal(values, err, calls.Load(), started.Load())
		}
	})
}

func TestParallelCycleAbortsAndRetries(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := New[int, int](func(a, b int) bool { return a == b })
		var started atomic.Int32
		ready := make(chan struct{})
		_, err := g.EvaluateParallel(t.Context(), nil, []int{1, 2}, 2, func(ctx context.Context, k int, read Read[int, int]) (int, error) {
			if started.Add(1) == 2 {
				close(ready)
			}
			<-ready
			return read(3 - k)
		})
		if !errors.Is(err, ErrCycle) || len(g.nodes) != 0 {
			t.Fatal(err, g.nodes)
		}
		values, err := g.EvaluateParallel(t.Context(), nil, []int{1, 2}, 2, func(ctx context.Context, k int, read Read[int, int]) (int, error) {
			if k == 1 {
				return read(2)
			}
			return 5, nil
		})
		if err != nil || !slices.Equal(values, []int{5, 5}) {
			t.Fatal(values, err)
		}
	})
}
