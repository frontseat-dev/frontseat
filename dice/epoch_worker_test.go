// Adapted from Buck2 903bfd7a61, epoch/{worker/tests,task/tests,task/projections,cache}.rs.
// Copyright (c) Meta Platforms, Inc. and affiliates. See compare/LICENSE-MIT.
package dice

import (
	"context"
	"errors"
	"runtime"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"weak"
)

type epochConsumer struct {
	neverEqual bool
	calls      *int
}

func (k epochConsumer) Equal(a, b *int) bool { return !k.neverEqual && *a == *b }
func (k epochConsumer) Compute(c *Computations[*inputs]) (*int, error) {
	*k.calls++
	_, err := Compute(c, layer{0, 1})
	return new(int), err
}

// An equal recomputation refreshes its edge to Middle while retaining the
// instance and revision. Even a never-equal consumer can skip the next run.
func TestEpochWorkerReuse(t *testing.T) {
	for _, never := range []bool{false, true} {
		e := NewEngine[*inputs]()
		k := epochConsumer{never, new(int)}
		key := query[*inputs, *int, epochConsumer]{k}
		var original *int
		var revision uint64
		for round := range 4 {
			u := e.Updater(new(inputs))
			if round == 0 || round == 1 && !never {
				ChangedTo(u, layer{0, 0}, 10*(round+1))
			} else {
				Changed(u, layer{0, 1})
			}
			tx := commitSnapshot(t, u)
			got, err := ComputeContext(t.Context(), tx, k)
			if err != nil || got == nil {
				t.Fatal(got, err)
			}
			n := tx.graph.node(key)
			if round == 0 {
				original, revision = got, n.changed
			}
			want := 1
			if round > 0 && !never {
				want = 2
			}
			if got != original || n.changed != revision || *k.calls != want || tx.input.builds != 1 {
				t.Fatalf("never equal %t round %d: got %p revision %d calls %d middle %d, want %p revision %d calls %d middle 1", never, round, got, n.changed, *k.calls, tx.input.builds, original, revision, want)
			}
			tx.Close()
		}
	}
}

type epochSeries struct{}

func (epochSeries) Equal(a, b int) bool { return a == b }
func (epochSeries) Compute(c *Computations[*inputs]) (int, error) {
	first, err := Compute(c, layer{0, 1})
	if err != nil || first != 0 {
		return first, err
	}
	return Compute(c, layer{1, 1})
}

func TestEpochWorkerSeriesStopsAtChange(t *testing.T) {
	e := NewEngine[*inputs]()
	tx := inject(t, e, 0, 9)
	expectValue(t, tx, epochSeries{}, 9)
	if tx.input.builds != 2 {
		t.Fatal(tx.input.builds)
	}
	tx.Close()
	next := inject(t, e, 1, 10)
	expectValue(t, next, epochSeries{}, 1)
	if next.input.builds != 1 {
		t.Fatalf("validated %d providers after the first changed", next.input.builds)
	}
}

type epochProjection struct{}

func (epochProjection) Equal(a, b int) bool { return a == b }
func (epochProjection) Project(v int, in *blockingInput) int {
	in.calls.Add(1)
	return v + 1
}

type epochReader int

func (epochReader) Equal(a, b int) bool { return a == b }
func (epochReader) Compute(c *Computations[*blockingInput]) (int, error) {
	v, err := ComputeOpaque(c, blockingKey(1))
	if err != nil {
		return 0, err
	}
	return Projection(c, v, epochProjection{})
}

func TestEpochWorkerProjectionWaiters(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		in := &blockingInput{release: make(chan struct{})}
		type part = projected[*blockingInput, int, int, blockingKey, epochProjection]
		projection := part{blockingKey(1), epochProjection{}}
		key := query[*blockingInput, int, part]{projection}
		computed := make(chan struct{})
		e := NewEngineWithOptions[*blockingInput](Options{Event: func(event Event) {
			if event.Kind == ComputeFinished && event.Key == projection {
				close(computed)
				<-in.release
			}
		}})
		u := e.Updater(in)
		ChangedTo(u, blockingKey(1), 41)
		tx, err := u.Commit(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Close()
		results := make(chan int, 5)
		for i := range cap(results) {
			if i == 1 {
				// The first reader computed its value. Later readers still
				// have to wait for the worker to publish it.
				<-computed
				if tx.graph.node(key) != nil || in.calls.Load() != 1 {
					t.Error("projection visible before publication")
				}
			}
			go func() {
				v, err := ComputeContext(t.Context(), tx, epochReader(i))
				if err != nil {
					t.Error(err)
				}
				results <- v
			}()
		}
		synctest.Wait()
		r := tx.requests[key]
		if r == nil || r.value != nil || r.waiters != 5 || len(results) != 0 {
			t.Error("expected five pending projection readers")
		}
		close(in.release)
		if r != nil {
			<-r.done
			tx.graph.publish.Lock()
			if got := tx.graph.node(key); got == nil || got.value != (box[int]{42}) {
				t.Error("completion did not publish the projection")
			}
			tx.graph.publish.Unlock()
		}
		for range cap(results) {
			if got := <-results; got != 42 {
				t.Errorf("projection returned %d", got)
			}
		}
		if v, err := ComputeContext(t.Context(), tx, projection); v != 42 || err != nil || in.calls.Load() != 1 {
			t.Fatalf("read projection %d, %v after %d runs", v, err, in.calls.Load())
		}
	})
}

type epochPoll string

func (epochPoll) Equal(a, b int) bool { return a == b }
func (mode epochPoll) Compute(c *Computations[*blockingInput]) (int, error) {
	in := c.Input
	n := int(in.calls.Add(1))
	if n == 1 {
		var done <-chan struct{}
		if mode != "context" && mode != "ignore context" {
			done = c.Done()
		}
		if mode != "async" {
			<-in.release
		}
		switch mode {
		case "context":
			if c.Err() == nil {
				return 0, errors.New("context still active")
			}
		case "observer":
			select {
			case <-done:
			default:
				return 0, errors.New("observer still active")
			}
		case "async":
			<-done
		}
		in.started <- n
	}
	// Return a successful value even after cancellation to test publication.
	return n, nil
}

func TestEpochWorkerCancelledResult(t *testing.T) {
	for _, mode := range []epochPoll{"context", "observer", "async", "ignore context", "ignore observer"} {
		t.Run(string(mode), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				tx, in := blockingTransaction(t)
				defer tx.Close()
				ctx, cancel := context.WithCancel(t.Context())
				done := make(chan error, 1)
				go func() { _, err := ComputeContext(ctx, tx, mode); done <- err }()
				synctest.Wait()
				r := tx.requests[query[*blockingInput, int, epochPoll]{mode}]
				if r == nil {
					t.Fatal("worker did not start")
				}
				cancel()
				if err := <-done; !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
				synctest.Wait()
				select {
				case <-r.done:
					if mode != "async" {
						t.Error("terminated before releasing the worker")
					}
				default:
					if mode == "async" {
						t.Error("cancellation did not wake the worker")
					}
				}
				close(in.release)
				<-r.done
				if len(in.started) != 1 || !errors.Is(r.err, context.Canceled) || tx.graph.nodeCount() != 0 {
					t.Fatalf("abandoned work returned %v with %d cached nodes", r.err, tx.graph.nodeCount())
				}
				for range 2 {
					if v, err := ComputeContext(t.Context(), tx, mode); v != 2 || err != nil {
						t.Fatal(v, err)
					}
				}
			})
		})
	}
}

// A value produced before cleanup finishes cannot be released to its callers.
type epochFinish struct{}

func (epochFinish) Equal(a, b int) bool { return a == b }
func (epochFinish) Compute(c *Computations[*blockingInput]) (int, error) {
	in := c.Input
	defer func() { in.started <- 1; <-in.release }()
	return int(in.calls.Add(1)), nil
}

func TestEpochWorkerCompletion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var spawned atomic.Int32
		e := NewEngineWithOptions[*blockingInput](Options{Spawn: func(run func()) {
			spawned.Add(1)
			go run()
		}})
		in := &blockingInput{started: make(chan int, 1), release: make(chan struct{})}
		tx, err := e.Updater(in).Commit(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Close()
		results := make(chan int, 2)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		read := func() {
			v, err := ComputeContext(ctx, tx, epochFinish{})
			if err != nil {
				t.Error(err)
			}
			results <- v
		}
		go read()
		<-in.started
		r := tx.requests[query[*blockingInput, int, epochFinish]{epochFinish{}}]
		worker := weak.Make(r.owner)
		go read()
		synctest.Wait()
		// A termination observer never takes a reader's place. Cancelling
		// it must leave both readers live and allow another reader to join.
		observer, stop := context.WithCancel(t.Context())
		left := make(chan struct{})
		go func() {
			defer close(left)
			select {
			case <-r.done:
				t.Error("reported completion during cleanup")
			case <-observer.Done():
			}
		}()
		synctest.Wait()
		stop()
		<-left
		if r.owner == nil || r.owner.ctx.Err() != nil || r.waiters != 2 || len(results) != 0 || r.value != nil {
			t.Error("lost a reader or published during cleanup")
		}
		go read()
		synctest.Wait()
		if r.waiters != 3 {
			t.Error("a new reader could not join")
		}
		close(in.release)
		for range 3 {
			if got := <-results; got != 1 {
				t.Error(got)
			}
		}
		<-r.done
		revision := tx.graph.revision
		// Cancel the completed worker and its readers, then request its
		// key again. A finished generation needs no replacement worker.
		r.cancel()
		cancel()
		if r.owner != nil || r.waiters != 0 || r.err != nil || r.value == nil || len(tx.requests) != 0 {
			t.Error("retained completed worker")
		}
		// Keep the task and its cached answer live. As with the Rust
		// reference-count check, neither may retain the worker's state.
		synctest.Wait()
		runtime.GC()
		runtime.GC()
		if worker.Value() != nil {
			t.Error("completed task retained the worker")
		}
		runtime.KeepAlive(r)
		if v, err := ComputeContext(t.Context(), tx, epochFinish{}); err != nil || v != 1 || in.calls.Load() != 1 {
			t.Fatalf("after late cancellation got %d, %v, %d runs", v, err, in.calls.Load())
		}
		if spawned.Load() != 1 || tx.graph.revision != revision {
			t.Fatalf("finished work was restarted or republished: spawns %d, revision %d, want 1 and %d", spawned.Load(), tx.graph.revision, revision)
		}
	})
}

type delayedCancellation struct {
	id   int
	hold chan struct{}
}

func (delayedCancellation) Equal(a, b int) bool { return a == b }
func (k delayedCancellation) Compute(c *Computations[*blockingInput]) (int, error) {
	c.Input.started <- k.id
	<-c.Done()
	<-k.hold
	return 0, c.Err()
}

func TestEpochCacheDrain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tx, in := blockingTransaction(t)
		e := tx.engine
		s := tx.snapshot
		done := make(chan error, 4)
		close(in.release)
		for i := range 2 {
			if _, err := ComputeContext(t.Context(), tx, blockingKey(10+i)); err != nil {
				t.Fatal(err)
			}
			<-in.started
		}
		in.release = make(chan struct{})
		for i := range 2 {
			ctx, cancel := context.WithCancel(t.Context())
			go func() { _, err := ComputeContext(ctx, tx, blockingKey(i)); done <- err }()
			<-in.started
			cancel()
			if err := <-done; !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
		}
		synctest.Wait()
		if s.graph.nodeCount() != 2 || len(s.requests) != 0 {
			t.Fatal("expected two completed and no live requests")
		}
		short, long := make(chan struct{}), make(chan struct{})
		begin := func(view *Transaction[*blockingInput], id int, hold chan struct{}) {
			go func() { _, err := ComputeContext(t.Context(), view, delayedCancellation{id, hold}); done <- err }()
		}
		begin(tx, 50, short)
		begin(tx, 60, short)
		begin(tx, 100500, long)
		synctest.Wait()
		if len(s.requests) != 3 || len(in.started) != 3 {
			t.Error("expected three live workers")
		}
		checkPending := func(want int32) {
			t.Helper()
			synctest.Wait()
			var count int32
			e.idleMu.Lock()
			for view := range e.closing {
				count += view.drain.pending.Load()
			}
			e.idleMu.Unlock()
			if count != want || e.IsIdle() != (want == 0) {
				t.Fatalf("pending cancellations: got %d, want %d", count, want)
			}
		}
		go tx.Close()
		checkPending(3)
		// Exercise cache admission during cancellation. The public entry
		// point also takes a lifetime lock that Close holds until cleanup.
		rejected := query[*blockingInput, int, blockingKey]{999}
		if _, err := s.request(t.Context(), tx, nil, rejected); !errors.Is(err, context.Canceled) {
			t.Fatalf("closing cache admitted another task: %v", err)
		}
		close(short)
		checkPending(1)
		// Closing the next view must retain the old worker still in
		// cleanup and exclude the two that finished cancelling.
		next, err := e.Updater(in).Commit(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		begin(next, 300, long)
		synctest.Wait()
		go next.Close()
		checkPending(2)
		close(long)
		checkPending(0)
		for range 4 {
			if err := <-done; !errors.Is(err, context.Canceled) {
				t.Error(err)
			}
		}
		if len(s.requests) != 0 || s.graph.nodeCount() != 2 {
			t.Error("drain must preserve only completed results")
		}
		if _, err := ComputeContext(t.Context(), tx, blockingKey(999)); !errors.Is(err, ErrClosed) {
			t.Error(err)
		}
	})
}

// Buck2 core/versions.rs::version_epoch_relevant. Go binds the epoch
// when opening a transaction, so use a stale transaction to exercise
// rejection while an earlier version and a reopened one remain live.
func TestEpochPairsAcrossReopenedVersions(t *testing.T) {
	e, in := NewTrackedEngine[*inputs](), new(inputs)
	first := commitSnapshot(t, e.Updater(in))
	key := constant(1)
	expectValue(t, first, key, 1)
	// Present the same handles the root request path uses. A snapshot
	// must reject a handle from another epoch even on a cache hit.
	check := func(s *snapshot[*inputs], tx *Transaction[*inputs], want int) {
		t.Helper()
		tx.life.RLock()
		defer tx.life.RUnlock()
		v, err := s.request(t.Context(), tx, nil, query[*inputs, int, constant]{key})
		if want == 0 {
			if v != nil || !errors.Is(err, ErrClosed) {
				t.Errorf("wrong epoch admitted: value %v, error %v", v, err)
			}
		} else if err != nil || v == nil || v.value != (box[int]{want}) {
			t.Fatalf("live epoch returned %v, %v, want %d", v, err, want)
		}
	}
	check(first.snapshot, first, 1)
	check(first.snapshot, commitSnapshot(t, NewTrackedEngine[*inputs]().Updater(in)), 0)
	supply := func(value int) *Transaction[*inputs] {
		t.Helper()
		u := e.Updater(in)
		if err := ChangedTo(u, key, value); err != nil {
			t.Fatal(err)
		}
		tx := commitSnapshot(t, u)
		expectValue(t, tx, key, value)
		return tx
	}
	supply(2).Close()
	view := supply(3)
	if first.graph.invalidations.version != 1 || view.graph.invalidations.version != 3 || first.epoch == view.epoch {
		t.Fatal("version one and three need independent epochs")
	}
	check(first.snapshot, view, 0)
	check(view.snapshot, view, 3)
	check(view.snapshot, first, 0)
	closed := view.snapshot
	view.Close()
	reopened := commitSnapshot(t, e.Updater(in))
	if reopened.graph.invalidations.version != 3 || reopened.epoch == view.epoch || reopened.epoch == first.epoch {
		t.Fatal("reopening version three reused a previous epoch")
	}
	check(first.snapshot, view, 0)
	check(reopened.snapshot, view, 0)
	check(closed, reopened, 0)
	check(reopened.snapshot, reopened, 3)
	if _, err := ComputeContext(t.Context(), view, key); !errors.Is(err, ErrClosed) {
		t.Fatalf("stale version-three request returned %v", err)
	}
	expectValue(t, first, key, 1)
	expectValue(t, reopened, key, 3)
	first.Close()
	if e.readers != 1 || e.epoch != reopened.epoch {
		t.Fatal("closing an earlier version retired the reopened reader")
	}
	expectValue(t, reopened, key, 3)
}

// Buck2 epoch/task/tests.rs::never_ready_results_in_terminated.
// Goexit unwinds defers without returning a result from Compute.
type silentExit struct{}

func (silentExit) Equal(a, b int) bool { return a == b }
func (silentExit) Compute(c *Computations[*blockingInput]) (int, error) {
	if c.Input.calls.Add(1) == 1 {
		<-c.Input.release
		runtime.Goexit()
	}
	return 42, nil
}

func TestEpochWorkerExitWithoutResult(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tx, in := blockingTransaction(t)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		result := make(chan error, 1)
		go func() { _, err := ComputeContext(ctx, tx, silentExit{}); result <- err }()
		synctest.Wait()
		key := query[*blockingInput, int, silentExit]{silentExit{}}
		task := tx.requests[key]
		if task == nil || task.waiters != 1 {
			t.Fatal("expected one pending request")
		}
		close(in.release)
		synctest.Wait()
		select {
		case <-task.done:
		default:
			t.Fatal("worker returned no result and never signalled termination")
		}
		defer tx.Close()
		if err := <-result; !errors.Is(err, context.Canceled) {
			t.Fatalf("worker exit reported %v", err)
		}
		if task.owner != nil || task.value != nil || tx.requests[key] != nil || tx.graph.node(key) != nil {
			t.Fatal("terminated task left a worker or a cached result")
		}
		if got, err := ComputeContext(t.Context(), tx, silentExit{}); err != nil || got != 42 || in.calls.Load() != 2 {
			t.Fatal("retry after termination", got, err, in.calls.Load())
		}
	})
}
