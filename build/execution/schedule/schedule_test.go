package schedule

import (
	"context"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/plan/plantest"
	"github.com/frontseat-dev/frontseat/build/execution"
)

// action is an action of the project "p", by name, with what it needs.
var action = plantest.Action

// recorder is a runner that writes down what it is asked.
type recorder struct {
	mu sync.Mutex
	// fails are the names of the actions that fail.
	fails map[string]bool
	// each is called while an action runs, where a test wants it.
	each func(name string)
	// ran are the names of the actions that ran, each with the paths it
	// was handed; skipped are the ones not run, each with what stopped
	// it.
	ran     []string
	skipped []string
}

func (r *recorder) Run(_ context.Context, a plan.Action, given []Handed) Ending {
	if r.each != nil {
		r.each(a.Label.Name)
	}
	var handed []string
	for _, each := range given {
		for at := range each.Left {
			handed = append(handed, at)
		}
	}
	sort.Strings(handed)
	r.mu.Lock()
	r.ran = append(r.ran, strings.TrimSpace(a.Label.Name+" "+strings.Join(handed, ",")))
	r.mu.Unlock()
	if r.fails[a.Label.Name] {
		return Ending{Outcome: Failed}
	}
	return Ending{Outcome: Passed, Left: map[string]execution.Held{"out/" + a.Label.Name: {}}}
}

func (r *recorder) Skip(a plan.Action, need model.Label, ended Outcome) {
	said := map[Outcome]string{Failed: "failed", Skipped: "was not run"}[ended]
	r.mu.Lock()
	r.skipped = append(r.skipped, a.Label.Name+": "+need.Name+" "+said)
	r.mu.Unlock()
}

func sorted(names []string) string {
	out := append([]string(nil), names...)
	sort.Strings(out)
	return strings.Join(out, "; ")
}

func TestDuplicateLabelsRejectTheScheduleBeforeDispatch(t *testing.T) {
	r := new(recorder)
	actions := []plan.Action{action("compile"), action("compile")}
	if err := All(t.Context(), actions, 2, r); err == nil || !strings.Contains(err.Error(), "compile") || len(r.ran) != 0 {
		t.Fatalf("error %v, ran %v", err, r.ran)
	}
	actions[1] = action("link", "compile")
	if err := All(t.Context(), actions, 2, r); err != nil || len(r.ran) != 2 {
		t.Fatalf("error %v, ran %v", err, r.ran)
	}
}

func TestMissingProducerRejectsTheScheduleBeforeDispatch(t *testing.T) {
	r := new(recorder)
	actions := []plan.Action{action("independent"), action("link", "compile")}
	if err := All(t.Context(), actions, 2, r); err == nil || !strings.Contains(err.Error(), "compile") || len(r.ran) > 0 {
		t.Fatalf("error %v, ran %v", err, r.ran)
	}
	actions = append(actions, action("compile"))
	if err := All(t.Context(), actions, 2, r); err != nil || len(r.ran) != 3 {
		t.Fatalf("error %v, ran %v", err, r.ran)
	}
}

func TestAnActionRunsAfterWhatItNeedsWithWhatThatLeft(t *testing.T) {
	r := &recorder{}

	All(context.Background(), []plan.Action{action("compile"), action("notice"), action("package", "compile", "notice")}, 8, r)

	if got := r.ran[len(r.ran)-1]; got != "package out/compile,out/notice" {
		t.Errorf("the last to run was %q, want package, handed what compile and notice left", got)
	}
}

func TestWhatNeedsAFailureIsNotRunAndHearsWhichStoppedIt(t *testing.T) {
	r := &recorder{fails: map[string]bool{"compile": true}}

	All(context.Background(), []plan.Action{action("compile"), action("package", "compile"), action("publish", "package"), action("lint")}, 8, r)

	if got := sorted(r.ran); got != "compile; lint" {
		t.Errorf("ran %q, want compile and lint alone", got)
	}
	if got := sorted(r.skipped); got != "package: compile failed; publish: package was not run" {
		t.Errorf("skipped %q", got)
	}
}

func TestActionsThatDoNotNeedEachOtherRunAtTheSameTime(t *testing.T) {
	// Each action waits for the other to have started: run one after the
	// other, neither would end.
	var both sync.WaitGroup
	both.Add(2)
	met := make(chan struct{})
	go func() { both.Wait(); close(met) }()
	r := &recorder{each: func(string) {
		both.Done()
		select {
		case <-met:
		case <-time.After(10 * time.Second):
		}
	}}

	All(context.Background(), []plan.Action{action("lint"), action("compile")}, 8, r)

	select {
	case <-met:
	default:
		t.Error("the two actions never ran at the same time")
	}
}

func TestNoMoreRunAtOnceThanAreAllowed(t *testing.T) {
	var mu sync.Mutex
	now, most := 0, 0
	r := &recorder{each: func(string) {
		mu.Lock()
		now++
		most = max(most, now)
		mu.Unlock()
		time.Sleep(20 * time.Millisecond)
		mu.Lock()
		now--
		mu.Unlock()
	}}
	var actions []plan.Action
	for _, name := range []string{"a", "b", "c", "d", "e", "f"} {
		actions = append(actions, action(name))
	}

	All(context.Background(), actions, 2, r)

	if most != 2 || len(r.ran) != 6 {
		t.Errorf("%d ran at once and %d ran in all, want 2 at once and all 6", most, len(r.ran))
	}
}

func TestARunThatIsOverReachesNothingMore(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	r := &recorder{each: func(string) { cancel() }}

	All(ctx, []plan.Action{action("compile"), action("package", "compile")}, 1, r)

	if got := sorted(r.ran); got != "compile" || len(r.skipped) != 0 {
		t.Errorf("ran %q and skipped %q, want compile alone and nothing said of package", got, r.skipped)
	}
}

func TestWholeRepositoryActionsLeaveRoomForOtherWork(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		limit := runtime.GOMAXPROCS(0)
		actions := []plan.Action{action("small")}
		for i := range limit + 2 {
			a := action(strconv.Itoa(i))
			a.Whole = true
			actions = append(actions, a)
		}
		started := make(chan string, len(actions))
		release := make(chan struct{})
		r := &recorder{each: func(name string) { started <- name; <-release }}
		go All(t.Context(), actions, len(actions), r)
		synctest.Wait()
		count := len(started)
		small := false
		for range count {
			if <-started == "small" {
				small = true
			}
		}
		close(release)
		synctest.Wait()
		if !small || count != limit+1 || len(r.ran) != len(actions) {
			t.Errorf("started %d including small=%v, finished %d of %d", count, small, len(r.ran), len(actions))
		}
	})
}

func TestCanceledActionsNeverStart(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	var actions []plan.Action
	for i := range 128 {
		a := action(strconv.Itoa(i))
		a.Whole = true
		actions = append(actions, a)
	}
	r := &recorder{}
	All(ctx, actions, len(actions), r)
	if len(r.ran) != 0 {
		t.Errorf("started %d canceled actions", len(r.ran))
	}
}

func TestRetainedScheduleKeepsEdgesAndNoResults(t *testing.T) {
	actions := []plan.Action{action("package", "compile"), action("compile"), action("lint")}
	graph, err := Compile(actions, nil)
	if err != nil {
		t.Fatal(err)
	}
	first := &recorder{fails: map[string]bool{"compile": true}}
	graph.All(t.Context(), actions, 2, first)
	if len(first.skipped) != 1 {
		t.Fatal(first.skipped)
	}
	next := plan.CloneActions(actions)
	if kept, err := Compile(next, graph); err != nil || kept != graph {
		t.Fatal("rebuilt identical dependency graph")
	}
	second := new(recorder)
	graph.All(t.Context(), next, 2, second)
	if got := sorted(second.ran); got != "compile; lint; package out/compile" {
		t.Fatal(got)
	}
	next[0] = action("package", "lint")
	changed, err := Compile(next, graph)
	if err != nil {
		t.Fatal(err)
	}
	if changed == graph {
		t.Fatal("missed changed edge")
	}
	third := new(recorder)
	changed.All(t.Context(), next, 2, third)
	if got := sorted(third.ran); got != "compile; lint; package out/lint" {
		t.Fatal(got)
	}
}

func TestSkippedWorkNeedsNoWholeRepositorySlot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		limit := runtime.GOMAXPROCS(0)
		release := make(chan struct{})
		r := &recorder{fails: map[string]bool{"fail": true}, each: func(name string) {
			if name != "fail" {
				<-release
			}
		}}
		actions := []plan.Action{action("fail")}
		for i := range limit {
			worker := action(strconv.Itoa(i))
			worker.Whole = true
			actions = append(actions, worker)
		}
		skipped := action("dependent", "fail", "0")
		skipped.Whole = true
		actions = append(actions, skipped)
		go All(t.Context(), actions, limit+1, r)
		synctest.Wait()
		if got := sorted(r.skipped); got != "dependent: fail failed" {
			t.Errorf("before releasing unrelated workers: %q", got)
		}
		close(release)
		synctest.Wait()
		if len(r.skipped) != 1 {
			t.Fatal(r.skipped)
		}
	})
}

func TestOnlyTheUnverifiedPartEntersTheQueue(t *testing.T) {
	actions := []plan.Action{action("consumer", "cached", "changed"), action("changed"), action("cached"), action("after", "consumer")}
	g, err := Compile(actions, nil)
	if err != nil {
		t.Fatal(err)
	}
	order := g.Closed(func(i int) bool { return actions[i].Label.Name != "changed" })
	if len(order) != 1 || order[0] != 2 {
		t.Fatal(order)
	}
	r := new(recorder)
	g.Run(t.Context(), actions, 2, r, order, func(ctx context.Context, i, offset int) map[string]execution.Held {
		if order[offset] != i {
			t.Fatal("replay offset does not match action")
		}
		return map[string]execution.Held{"out/cached": {}}
	})
	if got := sorted(r.ran); got != "after out/consumer; changed; consumer out/cached,out/changed" {
		t.Fatal(got)
	}
}

type edgeRecorder struct {
	recorder
	cancel context.CancelFunc
	cutoff bool
}

func (r *edgeRecorder) Candidate(i int) bool { return true }
func (r *edgeRecorder) ReplayEdge(ctx context.Context, i int, needs []int, handed []Handed, unchanged bool) (map[string]execution.Held, bool) {
	if i == 2 && unchanged && handed == nil {
		r.cutoff = true
		return map[string]execution.Held{"package": {}}, true
	}
	if i == 1 {
		if r.cancel != nil {
			r.cancel()
		}
		return map[string]execution.Held{"lib": {}}, true
	}
	if i == 3 && len(handed) == 2 && handed[0].From.Name == "library" && handed[1].From.Name == "report" && handed[0].Unchanged && !handed[1].Unchanged {
		return map[string]execution.Held{"package": {}}, true
	}
	return nil, false
}

func TestReplayedProducerStopsOutputSelectionAtNextConsumer(t *testing.T) {
	actions := []plan.Action{action("compile"), action("library", "compile"), action("package", "library"), action("deliver", "package")}
	r := new(edgeRecorder)
	if err := All(t.Context(), actions, 2, r); err != nil {
		t.Fatal(err)
	}
	if !r.cutoff || sorted(r.ran) != "compile; deliver package" {
		t.Fatal(r.cutoff, r.ran)
	}
}

func TestEdgeReplayWaitsForEveryProducer(t *testing.T) {
	actions := []plan.Action{action("compile"), action("library", "compile"), action("report", "compile"), action("package", "library", "report"), action("deliver", "package")}
	for _, fail := range []bool{false, true} {
		r := new(edgeRecorder)
		r.fails = map[string]bool{"report": fail}
		All(t.Context(), actions, 4, r)
		expected := "compile; deliver package; report out/compile"
		skipped := ""
		if fail {
			expected = "compile; report out/compile"
			skipped = "deliver: package was not run; package: report failed"
		}
		if sorted(r.ran) != expected || sorted(r.skipped) != skipped {
			t.Fatalf("failure=%t ran %v skipped %v", fail, r.ran, r.skipped)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r := &edgeRecorder{cancel: cancel}
	All(ctx, actions, 1, r)
	if sorted(r.ran) != "compile" {
		t.Fatal(r.ran)
	}
}
