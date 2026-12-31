// Adapted from Buck2 903bfd7a61, dice/dice/src/epoch/tests.
// Copyright (c) Meta Platforms, Inc. and affiliates. See compare/LICENSE-MIT.
package dice

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
)

type epochData int

func (epochData) Equal(a, b int) bool                       { return a == b }
func (epochData) Compute(c *Computations[int]) (int, error) { return c.Input, nil }

func TestBuck2EpochTransactionData(t *testing.T) {
	e := NewEngine[int]()
	var views [2]*Transaction[int]
	for i := range views {
		tx, err := e.Updater(i).Commit(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Close()
		views[i] = tx
	}
	for i, tx := range views {
		if v, err := Compute(tx, epochData(i)); err != nil || v != i {
			t.Fatal(i, v, err)
		}
	}
}

func TestBuck2EpochInjectedVersion(t *testing.T) {
	e := NewTrackedEngine[*inputs]()
	for range 2 {
		u := e.Updater(new(inputs))
		k := injectedNumber{}
		if err := ChangedTo(u, k, 0); err != nil {
			t.Fatal(err)
		}
		tx := commitSnapshot(t, u)
		expectValue(t, tx, k, 0)
		if version := tx.graph.invalidations.version; version != 2 {
			t.Fatalf("injected version = %d, want 2", version)
		}
		tx.Close()
	}
}

// general.rs and keys.rs run ten distinct requests against the same
// barrier. Only the general case opens a new transaction for each one.
func TestBuck2EpochRequestBarrier(t *testing.T) {
	for _, mode := range []string{"separate views", "shared view", "identical requests"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				checkEpochBarrier(t, mode)
			})
		})
	}
}

func checkEpochBarrier(t *testing.T, mode string) {
	requests, workers := 10, 10
	if mode == "identical requests" {
		requests, workers = 3, 1
	}
	e := NewEngine[*blockingInput]()
	in := &blockingInput{started: make(chan int, requests), release: make(chan struct{})}
	results := make(chan int, requests)
	var tx *Transaction[*blockingInput]
	for i := range requests {
		if i == 0 || mode == "separate views" {
			var err error
			tx, err = e.Updater(in).Commit(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Close()
		}
		key := blockingKey(i%workers + 1)
		go func(view *Transaction[*blockingInput]) {
			got, err := ComputeContext(t.Context(), view, key)
			if err != nil || got != int(key) {
				t.Errorf("key %d returned %d, %v", key, got, err)
			}
			results <- got
		}(tx)
	}
	synctest.Wait()
	started := len(in.started)
	close(in.release)
	for range requests {
		<-results
	}
	if started != workers || int(in.calls.Load()) != workers {
		t.Fatalf("started %d workers before release, ran %d in total, want %d", started, in.calls.Load(), workers)
	}
}

func TestBuck2EpochReopensAfterCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tx, in := blockingTransaction(t)
		engine := tx.engine
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { _, err := ComputeContext(ctx, tx, blockingKey(1)); done <- err }()
		<-in.started
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		tx.Close()
		if engine.graph.nodeCount() != 0 || engine.active != nil {
			t.Fatal("cancelled request survived closing its only transaction")
		}
		next, err := engine.Updater(in).Commit(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer next.Close()
		close(in.release)
		if v, err := ComputeContext(t.Context(), next, blockingKey(1)); err != nil || v != 1 || in.calls.Load() != 2 {
			t.Fatal(v, err, in.calls.Load())
		}
	})
}

// Buck2 ctx_spawned.rs starts each child before awaiting its value.
type epochSum int

func (epochSum) Equal(a, b int) bool { return a == b }
func (n epochSum) Compute(c *Computations[*inputs]) (int, error) {
	c.Input.builds++
	keys := []injectedNumber{{index: 0}, {index: 1}}
	sum := 0
	for _, key := range keys[:n] {
		observed := make(chan int, 1)
		await := Spawned(c, func(child *Computations[*inputs]) (int, error) {
			v, err := Compute(child, key)
			observed <- v
			return v, err
		})
		// The child must have read its input before anyone awaits it.
		got := <-observed
		v, err := await()
		if err != nil {
			return 0, err
		}
		if got != v {
			return 0, errors.New("spawned result changed")
		}
		sum += v
	}
	return sum, nil
}

func TestBuck2EpochJoinedInputs(t *testing.T) {
	e, in := NewEngine[*inputs](), new(inputs)
	check := func(want, calls int, changes ...int) {
		t.Helper()
		u := e.Updater(in)
		for i, value := range changes {
			if err := ChangedTo(u, injectedNumber{index: i}, value); err != nil {
				t.Fatal(err)
			}
		}
		tx := commitSnapshot(t, u)
		defer tx.Close()
		n := max(1, len(changes))
		got, err := ComputeMany(tx, []epochSum{epochSum(n)}, 2)
		if err != nil || !slices.Equal(got, []int{want}) || in.builds != calls {
			t.Fatal(got, err, in.builds)
		}
	}
	check(42, 1, 42)
	check(100, 2, 100)
	check(100, 2)
	check(200, 3, 200)
	check(30, 4, 10, 20)
}

// events.rs and activation_tracker.rs use the same pipeline. Both stages
// return a constant, so the second activation of the outer stage is reuse.
type epochStage int
type stageData struct{}

func (epochStage) Equal(a, b int) bool { return a == b }
func (k epochStage) Compute(c *Computations[*inputs]) (int, error) {
	if err := c.StoreEvaluationData(stageData{}); err != nil {
		return 0, err
	}
	if c.StoreEvaluationData(stageData{}) == nil {
		return 0, errors.New("evaluation data overwritten")
	}
	_, err := Compute(c, k-1)
	return 1, err
}

func TestBuck2EpochStageCutoff(t *testing.T) {
	var events []Event
	var activations []Activation
	e := NewEngineWithOptions[*inputs](Options{
		Event:     func(e Event) { events = append(events, e) },
		Activated: func(a Activation) { activations = append(activations, a) },
	})
	const input, inner, outer = epochStage(0), epochStage(1), epochStage(2)
	for i, value := range []int{123, 456} {
		events, activations = nil, nil
		u := e.Updater(new(inputs))
		if err := ChangedTo(u, input, value); err != nil {
			t.Fatal(err)
		}
		tx := commitSnapshot(t, u)
		expectValue(t, tx, outer, 1)
		expectValue(t, tx, outer, 1)
		tx.Close()
		want := []Event{
			{Started, outer}, {ComputeStarted, outer}, {Started, inner}, {ComputeStarted, inner},
			{ComputeFinished, inner}, {Finished, inner}, {ComputeFinished, outer}, {Finished, outer},
		}
		active := []Activation{
			{Key: inner, Dependencies: []any{input}, Data: stageData{}},
			{Key: outer, Dependencies: []any{inner}, Data: stageData{}},
		}
		if i == 1 {
			want = []Event{
				{Started, outer}, {CheckDepsStarted, outer}, {Started, inner}, {CheckDepsStarted, inner},
				{CheckDepsFinished, inner}, {ComputeStarted, inner}, {ComputeFinished, inner}, {Finished, inner},
				{CheckDepsFinished, outer}, {Finished, outer},
			}
			active[1].Data, active[1].Reused = nil, true
		}
		if !slices.Equal(events, want) || !reflect.DeepEqual(activations, active) {
			t.Fatalf("input %d: events %v, activations %+v", value, events, activations)
		}
	}
}

func TestEpochFailureFinishesWorker(t *testing.T) {
	var events []Event
	var active int
	e := NewEngineWithOptions[*inputs](Options{
		Event:     func(e Event) { events = append(events, e) },
		Activated: func(Activation) { active++ },
	})
	const selector = file("selector")
	first := commitSnapshot(t, e.Updater(&inputs{files: map[file]string{selector: "a", "a": "ab"}}))
	expectValue(t, first, length{}, 2)
	first.Close()
	if active != 3 {
		t.Fatal(active)
	}
	events, active = nil, 0
	u := e.Updater(new(inputs))
	if err := Changed(u, selector); err != nil {
		t.Fatal(err)
	}
	tx := commitSnapshot(t, u)
	if _, err := Compute(tx, length{}); err == nil {
		t.Fatal("missing file resolved")
	}
	want := []Event{
		{Started, length{}}, {CheckDepsStarted, length{}},
		{Started, selector}, {ComputeStarted, selector}, {ComputeFinished, selector}, {Finished, selector},
		{CheckDepsFinished, length{}}, {Finished, length{}},
	}
	if !slices.Equal(events, want) || active != 0 {
		t.Fatal(events, active)
	}
}

type epochFib int
type cycleLog struct {
	mu     sync.Mutex
	guards map[epochFib]*fibGuard
	t      *testing.T
}
type fibGuard struct {
	log      *cycleLog
	key      epochFib
	finished bool
	deps     []epochFib
}

func (l *cycleLog) Start(key any) CycleGuard {
	l.mu.Lock()
	defer l.mu.Unlock()
	k := key.(epochFib)
	if l.guards[k] != nil {
		l.t.Errorf("duplicate start %d", k)
	}
	g := &fibGuard{key: k, log: l}
	l.guards[k] = g
	return g
}
func (l *cycleLog) Finish(key any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	g := l.guards[key.(epochFib)]
	if g == nil || g.finished {
		l.t.Errorf("unexpected finish %v", key)
		return
	}
	g.finished = true
}
func (g *fibGuard) AddEdge(key any) {
	g.log.mu.Lock()
	defer g.log.mu.Unlock()
	if g.finished {
		g.log.t.Errorf("late edge %d to %v", g.key, key)
	}
	g.deps = append(g.deps, key.(epochFib))
}

func (epochFib) Equal(a, b int) bool { return a == b }
func (k epochFib) Compute(c *Computations[*inputs]) (int, error) {
	if g, ok := c.CycleGuard().(*fibGuard); !ok || g.key != k {
		return 0, errors.New("missing cycle guard for active key")
	}
	if k < 2 {
		return int(k), nil
	}
	values, err := ComputeJoin(c, []epochFib{k - 2, k - 1})
	if err != nil {
		return 0, err
	}
	return values[0] + values[1], nil
}

func TestBuck2EpochFibEdges(t *testing.T) {
	log := &cycleLog{t: t, guards: make(map[epochFib]*fibGuard)}
	tx := inject(t, NewEngineWithOptions[*inputs](Options{CycleDetector: log}))
	values, err := ComputeMany(tx, []epochFib{20}, 4)
	if err != nil || !slices.Equal(values, []int{6765}) {
		t.Fatal(values, err)
	}
	for k := epochFib(0); k <= 20; k++ {
		g := log.guards[k]
		if g == nil || !g.finished {
			t.Fatalf("missing finish for %d", k)
		}
		var want []epochFib
		if k >= 2 {
			want = []epochFib{k - 2, k - 1}
		}
		slices.Sort(g.deps)
		if !slices.Equal(g.deps, want) {
			t.Fatalf("Fib(%d) saw %v, want %v", k, g.deps, want)
		}
	}
}

func TestBuck2EpochCustomSpawner(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		jobs := make(chan func(), 2)
		e := NewEngineWithOptions[int](Options{Spawn: func(work func()) { jobs <- work }})
		tx, err := e.Updater(42).Commit(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Close()
		done := make(chan int, 1)
		go func() {
			v, err := ComputeContext(t.Context(), tx, epochData(1))
			if err != nil {
				t.Error(err)
			}
			done <- v
		}()
		synctest.Wait()
		if len(jobs) != 1 || len(done) != 0 {
			t.Fatalf("queued %d, completed %d", len(jobs), len(done))
		}
		(<-jobs)()
		if v := <-done; v != 42 || len(jobs) != 0 {
			t.Fatal(v, len(jobs))
		}
	})
}

func TestCycleGuardTracksLatePublication(t *testing.T) {
	log := &cycleLog{t: t, guards: make(map[epochFib]*fibGuard)}
	e := NewEngineWithOptions[*inputs](Options{CycleDetector: log})
	in := new(inputs)
	first := commitSnapshot(t, e.Updater(in))
	u := e.Updater(in)
	if err := Changed(u, constant(22)); err != nil {
		t.Fatal(err)
	}
	second := commitSnapshot(t, u)
	expectValue(t, first, epochFib(2), 1)
	clear(log.guards)
	expectValue(t, second, epochFib(2), 1)
	if g := log.guards[2]; g == nil || !slices.Equal(g.deps, []epochFib{0, 1}) {
		t.Fatalf("late dependency edges: %+v", g)
	}
}
