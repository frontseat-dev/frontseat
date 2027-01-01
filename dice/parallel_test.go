package dice

import (
	"context"
	"errors"
	"runtime"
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
		if !errors.Is(err, ErrCycle) || g.nodeCount() != 0 {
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

func TestParallelExitDrainsBeforeReturning(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := New[int, int](func(a, b int) bool { return a == b })
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		started, drained, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
		release := make(chan struct{})
		var err error
		var returned bool
		go func() {
			defer close(done)
			_, err = g.EvaluateParallel(ctx, nil, []int{1, 2}, 2, func(ctx context.Context, k int, _ Read[int, int]) (int, error) {
				if k == 1 {
					<-started
					runtime.Goexit()
				}
				close(started)
				<-ctx.Done()
				close(drained)
				<-release
				return 0, ctx.Err()
			})
			returned = true
		}()
		synctest.Wait()
		select {
		case <-drained:
		default:
			t.Error("sibling was not cancelled and drained")
			cancel()
		}
		select {
		case <-done:
			t.Error("batch released the graph before sibling cleanup")
		default:
		}
		close(release)
		<-done
		if returned && !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		if g.nodeCount() != 0 {
			t.Fatal("published incomplete batch")
		}
	})
}

func parallelTestWorker(t *testing.T) *worker[int, int] {
	ctx, cancel := context.WithCancelCause(t.Context())
	g := New[int, int](func(a, b int) bool { return a == b })
	r := &revision[int, int]{graph: g, ctx: ctx, cancel: cancel, pending: make(map[int]*result[int, int])}
	return &worker[int, int]{revision: r, limit: 2, pool: &pool[int, int]{active: make(map[int]*flight[int, int])}}
}

func TestJoinedValidationSignalsExit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := parallelTestWorker(t)
		defer w.cancel(nil)
		w.compute = func(context.Context, int, *reads[int, int]) (int, error) { runtime.Goexit(); return 0, nil }
		done := make(chan error, 1)
		go func() { _, _, err := w.checkJoin([]edge[int, int]{{key: 1}, {key: 2}}, nil); done <- err }()
		synctest.Wait()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) || len(w.pool.active) != 0 || w.children != nil {
				t.Fatal(err, "abandoned validation retained workers")
			}
		default:
			t.Fatal("validation did not report termination")
		}
	})
}

func TestParallelExitBeforeFlight(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := parallelTestWorker(t)
		defer w.cancel(nil)
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = w.run(2, func(_ *worker[int, int], i int) error {
				if i == 0 {
					runtime.Goexit()
				}
				<-w.ctx.Done()
				return w.ctx.Err()
			})
		}()
		synctest.Wait()
		if w.ctx.Err() == nil {
			t.Error("worker exited before owning a key and stranded its sibling")
			w.cancel(nil)
		}
		<-done
	})
}

func TestValidationObserverExitDrainsJoin(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := parallelTestWorker(t)
		defer w.cancel(nil)
		g := w.graph
		if _, err := g.Evaluate(w.ctx, nil, []int{1}, func(context.Context, int, Read[int, int]) (int, error) { return 1, nil }); err != nil {
			t.Fatal(err)
		}
		g.core.closeKeys(0, []int{1}, nil, g.visitConsumers)
		n := g.node(1)
		n.deps = []edge[int, int]{{key: 2}, {key: 3}}
		n.joins = []joinSpan{{0, 2}}
		n.last = 2
		w.lookup = func(_ *worker[int, int], k int) (*result[int, int], error) {
			if k == 2 {
				return &result[int, int]{changed: 10}, nil
			}
			<-w.ctx.Done()
			return nil, w.ctx.Err()
		}
		a := &activity{options: &Options{Event: func(e Event) {
			if e.Kind == CheckDepsFinished {
				runtime.Goexit()
			}
		}}}
		done := make(chan struct{})
		go func() { defer close(done); _, _ = w.resolveWith(1, n, a) }()
		synctest.Wait()
		if w.ctx.Err() == nil || len(w.children) != 0 {
			t.Error("observer left validation branches running")
			w.cancel(nil)
		}
		<-done
	})
}
