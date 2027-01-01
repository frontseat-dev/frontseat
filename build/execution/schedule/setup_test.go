package schedule

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"

	"github.com/frontseat-dev/frontseat/build/engine/plan"
	"github.com/frontseat-dev/frontseat/build/execution"
)

type setupRecorder struct {
	recorder
	prepared, failed []string
}

func (r *setupRecorder) SetupKey(a plan.Action) string {
	switch a.Label.Name {
	case "a", "b", "later":
		return "shared"
	case "other":
		return "other"
	case "blocked", "replayed":
		return "unreachable"
	case "broken", "also-broken":
		return "broken"
	}
	return ""
}
func (r *setupRecorder) Prepare(_ context.Context, a plan.Action) error {
	key := r.SetupKey(a)
	r.prepared = append(r.prepared, key)
	if key == "broken" {
		return errors.New("cannot resolve")
	}
	return nil
}
func (r *setupRecorder) SetupFailed(_ context.Context, a plan.Action, err error) {
	r.failed = append(r.failed, a.Label.Name+" "+err.Error())
}

func TestReadyConsumersShareSetupBeforeDispatch(t *testing.T) {
	r := new(setupRecorder)
	r.each = func(name string) {
		if !slices.Equal(r.prepared, []string{"shared", "other"}) {
			t.Errorf("%s dispatched after %v", name, r.prepared)
		}
	}
	if err := All(t.Context(), []plan.Action{action("a"), action("b"), action("other"), action("later", "a")}, 1, r); err != nil {
		t.Fatal(err)
	}
	if len(r.ran) != 4 {
		t.Fatalf("ran %v", r.ran)
	}
}
func TestSetupFailureBlocksOnlyItsConsumers(t *testing.T) {
	r := new(setupRecorder)
	actions := []plan.Action{action("broken"), action("also-broken"), action("blocked", "broken"), action("other")}
	if err := All(t.Context(), actions, 1, r); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.prepared, []string{"broken", "other"}) || len(r.failed) != 2 || len(r.skipped) != 1 || !slices.Equal(r.ran, []string{"other"}) {
		t.Fatalf("setup %v errors %v skipped %v ran %v", r.prepared, r.failed, r.skipped, r.ran)
	}
}

func TestSeededActionsNeedNoSetup(t *testing.T) {
	actions := []plan.Action{action("replayed"), action("other", "replayed")}
	g, err := Compile(actions, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := new(setupRecorder)
	g.Run(t.Context(), actions, 1, r, []int{0}, func(context.Context, int, int) map[string]execution.Held { return nil })
	if !slices.Equal(r.prepared, []string{"other"}) || !slices.Equal(r.ran, []string{"other"}) {
		t.Fatalf("setup %v ran %v", r.prepared, r.ran)
	}
}

type overlapSetup struct {
	setupRecorder
	started chan struct{}
}

func (r *overlapSetup) Prepare(context.Context, plan.Action) error {
	close(r.started)
	return nil
}

func TestSetupOverlapsProducerButConsumerWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &overlapSetup{started: make(chan struct{})}
		release := make(chan struct{})
		r.each = func(name string) {
			if name == "producer" {
				<-release
			}
		}
		done := make(chan error, 1)
		go func() { done <- All(t.Context(), []plan.Action{action("producer"), action("a", "producer")}, 2, r) }()
		synctest.Wait()
		select {
		case <-r.started:
		default:
			t.Error("setup waited for producer")
		}
		if len(r.ran) != 0 {
			t.Errorf("premature execution %v", r.ran)
		}
		close(release)
		if err := <-done; err != nil || !slices.Equal(r.ran, []string{"producer", "a out/producer"}) {
			t.Fatalf("%v %v", r.ran, err)
		}
	})
}

type waitingSetup struct {
	setupRecorder
	started, release chan struct{}
}

func (r *waitingSetup) Prepare(ctx context.Context, _ plan.Action) error {
	close(r.started)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-r.release:
		return nil
	}
}

func TestFailedProducerDropsOnlyItsOwnSetupInterest(t *testing.T) {
	for _, shared := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			r := &waitingSetup{started: make(chan struct{}), release: make(chan struct{})}
			r.fails = map[string]bool{"producer": true}
			r.each = func(name string) {
				if name == "producer" {
					<-r.started
				}
			}
			actions := []plan.Action{action("producer"), action("a", "producer")}
			if shared {
				actions = append(actions, action("b"))
			}
			done := make(chan struct{})
			go func() {
				defer close(done)
				if err := All(t.Context(), actions, 2, r); err != nil {
					t.Error(err)
				}
			}()
			synctest.Wait()
			select {
			case <-done:
				if shared {
					t.Error("setup abandoned with a live consumer")
				}
			default:
				if !shared {
					t.Error("orphaned setup held the build open")
				}
			}
			close(r.release)
			<-done
			if len(r.failed) != 0 || len(r.skipped) != 1 || slices.Contains(r.ran, "b") != shared {
				t.Fatalf("ran %v skipped %v failed %v", r.ran, r.skipped, r.failed)
			}
		})
	}
}

func TestSetupLeavesLastSlotForProducer(t *testing.T) {
	r := new(setupRecorder)
	r.fails = map[string]bool{"producer": true}
	actions := []plan.Action{action("a", "producer"), action("other", "producer"), action("producer")}
	if err := All(t.Context(), actions, 1, r); err != nil {
		t.Fatal(err)
	}
	if len(r.prepared) != 0 || len(r.skipped) != 2 || len(r.ran) != 1 {
		t.Fatalf("prepared %v ran %v skipped %v", r.prepared, r.ran, r.skipped)
	}
}

type setupReplay struct{ setupRecorder }

func (*setupReplay) Candidate(i int) bool { return i > 0 }
func (*setupReplay) ReplayEdge(_ context.Context, i int, _ []int, _ []Handed, _ bool) (map[string]execution.Held, bool) {
	return nil, i == 1
}

func TestOnlyReplayMissesRequestSetup(t *testing.T) {
	for _, slots := range []int{1, 3} {
		r := new(setupReplay)
		actions := []plan.Action{action("producer"), action("replayed", "producer"), action("a", "producer"), action("b", "a")}
		if err := All(t.Context(), actions, slots, r); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(r.prepared, []string{"shared"}) || !slices.Equal(r.ran, []string{"producer", "a out/producer", "b out/a"}) {
			t.Fatalf("prepared %v, ran %v", r.prepared, r.ran)
		}
	}
}
