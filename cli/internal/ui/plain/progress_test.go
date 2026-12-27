package plain

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/frontseat-dev/frontseat/internal/testing/testbudget"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
)

func TestProgressSeparatesEvaluationFromExecution(t *testing.T) {
	start := time.Unix(100, 0)
	for _, tc := range []struct {
		name   string
		offset time.Duration
		want   bool
	}{
		{"complete", 3 * time.Second, true}, {"reversed", -time.Second, false}, {"late", 6 * time.Second, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var b bytes.Buffer
			d := Display{stream: &b, printer: Printer{Out: &b}, mode: "plain", command: "build"}
			stage := func(s buildv1.Build_Stage, at time.Time) {
				t.Helper()
				if err := d.Event(&buildv1.BuildEvent{Time: timestamppb.New(at), Event: &buildv1.BuildEvent_StageChanged_{StageChanged: &buildv1.BuildEvent_StageChanged{Stage: s}}}); err != nil {
					t.Fatal(err)
				}
			}
			stage(buildv1.Build_STAGE_EVALUATING, start)
			stage(buildv1.Build_STAGE_EXECUTING, start.Add(tc.offset))
			if err := d.Event(&buildv1.BuildEvent{Event: &buildv1.BuildEvent_StartedOver_{StartedOver: &buildv1.BuildEvent_StartedOver{}}}); err != nil {
				t.Fatal(err)
			}
			d.summary(&buildv1.Build{EndTime: timestamppb.New(start.Add(5 * time.Second))})
			if strings.Contains(b.String(), "Evaluation") != tc.want || tc.want && !strings.Contains(b.String(), "Evaluation 3s   execution 2s") {
				t.Fatal(b.String())
			}
		})
	}
}

func TestUnfinishedActionIsNotAnError(t *testing.T) {
	var b bytes.Buffer
	p := Printer{Out: &b}
	p.Action(&buildv1.ActionResult{Label: "//:pending"})
	p.Action(&buildv1.ActionResult{Label: "//:broken", Outcome: buildv1.Outcome_OUTCOME_ERRORED})
	if !strings.HasPrefix(b.String(), "pending //:pending\nERROR   //:broken") {
		t.Fatal(b.String())
	}
}

func TestProgressShowsTheLongestActionAndForgetsItOnRestart(t *testing.T) {
	var b bytes.Buffer
	start := time.Unix(100, 0)
	width := 80
	d := Display{stream: &b, printer: Printer{Out: &b}, mode: "live", command: "test", id: "build_1", start: start, size: func() (int, int) { return width, 10 }}
	d.progress = progress{planned: true, total: 10, done: 4, cached: 3, active: map[string]time.Time{"//:second": start.Add(time.Second), "//:first\x1b[2J": start}}
	d.refresh(start.Add(17 * time.Second))
	text := b.String()
	if !strings.Contains(text, "40%") || !strings.Contains(text, "4 pending") || !strings.Contains(text, "3 cached") || strings.Index(text, "first") > strings.Index(text, "second") || strings.Contains(text, "\x1b[2J") {
		t.Fatal(text)
	}
	b.Reset()
	width = 35
	d.refresh(start.Add(18 * time.Second))
	if !strings.Contains(b.String(), "Longest active") || !strings.Contains(b.String(), "18s") {
		t.Fatal(b.String())
	}
	b.Reset()
	if err := d.Event(&buildv1.BuildEvent{Event: &buildv1.BuildEvent_StartedOver_{StartedOver: &buildv1.BuildEvent_StartedOver{Label: "//:retry"}}}); err != nil {
		t.Fatal(err)
	}
	if d.planned || d.cached != 0 || len(d.active) != 0 || !strings.Contains(b.String(), "starting over") {
		t.Fatal(b.String())
	}
}

func TestJSONPreservesLabelsWithoutTerminalControls(t *testing.T) {
	var b, errors bytes.Buffer
	d := Follow(&b, Printer{Out: &errors}, "test", "build_1", "json", nil)
	defer d.Close()
	r := &buildv1.ActionResult{Label: "//:hidden\u202e\x1b", Outcome: buildv1.Outcome_OUTCOME_FAILED}
	e := &buildv1.BuildEvent{Event: &buildv1.BuildEvent_ActionFinished_{ActionFinished: &buildv1.BuildEvent_ActionFinished{Result: r}}}
	if err := d.Event(e); err != nil {
		t.Fatal(err)
	}
	var decoded buildv1.BuildEvent
	if err := protojson.Unmarshal(b.Bytes(), &decoded); err != nil || decoded.GetActionFinished().GetResult().GetLabel() != r.Label || strings.ContainsAny(b.String(), "\u202e\x1b") || !strings.Contains(errors.String(), "FAILED  //:hidden") {
		t.Fatalf("%v %q %q", err, b.String(), errors.String())
	}
}

func TestAnIdleTestExplainsWhy(t *testing.T) {
	var b bytes.Buffer
	d := Follow(&b, Printer{Out: &b}, "test", "build_1", "plain", func() (int, int) { return 0, 0 })
	r := &buildv1.ActionResult{Label: "//:go.test", Outcome: buildv1.Outcome_OUTCOME_IDLE, Message: "no tests matched"}
	err := d.Event(&buildv1.BuildEvent{Event: &buildv1.BuildEvent_ActionFinished_{ActionFinished: &buildv1.BuildEvent_ActionFinished{Result: r}}})
	d.Close()
	if err != nil || !strings.Contains(b.String(), r.Message) {
		t.Fatal(err, b.String())
	}
}

// The display handles every cache hit, even on a build that executes nothing.
func TestBudgetOfProgressOnACacheHit(t *testing.T) {
	d := Display{mode: "plain", progress: progress{completed: make(map[string]time.Time)}}
	event := &buildv1.BuildEvent{Event: &buildv1.BuildEvent_ActionFinished_{ActionFinished: &buildv1.BuildEvent_ActionFinished{Result: &buildv1.ActionResult{Label: "//cli:go.compile", Outcome: buildv1.Outcome_OUTCOME_PASSED, Provenance: buildv1.Provenance_PROVENANCE_GRID_CACHE}}}}
	testbudget.Hold(t, testbudget.Budget{Time: time.Microsecond, Allocs: 0}, func(b *testing.B) {
		for b.Loop() {
			if err := d.Event(event); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func TestProgressSeparatesDependencyWaitFromDispatchAndWorkerTime(t *testing.T) {
	var b bytes.Buffer
	start := time.Unix(100, 0)
	d := Display{stream: &b, printer: Printer{Out: &b}, mode: "plain", command: "build", id: "build_1", start: start}
	send := func(seconds int, event *buildv1.BuildEvent) {
		event.Time = timestamppb.New(start.Add(time.Duration(seconds) * time.Second))
		if err := d.Event(event); err != nil {
			t.Fatal(err)
		}
	}
	for _, action := range []*buildv1.BuildEvent_PlannedAction{
		{Label: "//:link", Needs: []string{"//:a", "//:b"}}, {Label: "//:a"}, {Label: "//:b"},
	} {
		send(0, &buildv1.BuildEvent{Event: &buildv1.BuildEvent_Planned_{Planned: &buildv1.BuildEvent_Planned{Total: 3, Actions: []*buildv1.BuildEvent_PlannedAction{action}}}})
	}
	if strings.Count(b.String(), "0/3 complete") != 1 || !strings.Contains(b.String(), "2 ready") || !strings.Contains(b.String(), "1 waiting on dependencies") {
		t.Fatal(b.String())
	}
	finish := func(sec int, label string) {
		send(sec, &buildv1.BuildEvent{Event: &buildv1.BuildEvent_ActionFinished_{ActionFinished: &buildv1.BuildEvent_ActionFinished{Result: &buildv1.ActionResult{Label: label, Outcome: buildv1.Outcome_OUTCOME_PASSED}}}})
	}
	finish(1, "//:a")
	b.Reset()
	d.refresh(start.Add(time.Second))
	if !strings.Contains(b.String(), "1 waiting on dependencies") {
		t.Fatal(b.String())
	}
	finish(5, "//:b")
	b.Reset()
	d.refresh(start.Add(6 * time.Second))
	if !strings.Contains(b.String(), "1 ready") || strings.Contains(b.String(), "1 waiting on dependencies") {
		t.Fatal(b.String())
	}
	send(7, &buildv1.BuildEvent{Event: &buildv1.BuildEvent_ActionStarted_{ActionStarted: &buildv1.BuildEvent_ActionStarted{Label: "//:link"}}})
	finish(8, "//:link")
	send(8, &buildv1.BuildEvent{Event: &buildv1.BuildEvent_Finished_{Finished: &buildv1.BuildEvent_Finished{Build: &buildv1.Build{Cost: &buildv1.Cost{WorkerTime: durationpb.New(12 * time.Second), WallTime: durationpb.New(8 * time.Second)}}}}})
	if !strings.Contains(b.String(), "1.50 workers on average") || !strings.Contains(b.String(), "2s before dispatch  //:link") {
		t.Fatal(b.String())
	}
}

func TestAReadyActionRequiresSuccessfulDependencies(t *testing.T) {
	for _, outcome := range []buildv1.Outcome{buildv1.Outcome_OUTCOME_FAILED, buildv1.Outcome_OUTCOME_ERRORED, buildv1.Outcome_OUTCOME_SKIPPED, buildv1.Outcome_OUTCOME_PASSED, buildv1.Outcome_OUTCOME_IDLE, buildv1.Outcome_OUTCOME_REWRITTEN} {
		var b bytes.Buffer
		d := Display{mode: "plain", printer: Printer{Out: &b}, progress: progress{completed: make(map[string]time.Time)}}
		r := &buildv1.ActionResult{Label: "//:a", Outcome: outcome}
		if err := d.Event(&buildv1.BuildEvent{Event: &buildv1.BuildEvent_ActionFinished_{ActionFinished: &buildv1.BuildEvent_ActionFinished{Result: r}}}); err != nil {
			t.Fatal(err)
		}
		_, ready := d.readyAt([]string{r.Label})
		want := outcome == buildv1.Outcome_OUTCOME_PASSED || outcome == buildv1.Outcome_OUTCOME_IDLE || outcome == buildv1.Outcome_OUTCOME_REWRITTEN
		if ready != want {
			t.Errorf("after %s: ready %v, want %v", outcome, ready, want)
		}
	}
}

func TestGridWaitIsShownOnlyWhereReported(t *testing.T) {
	var b bytes.Buffer
	d := Display{mode: "plain", stream: &b, printer: Printer{Out: &b}}
	for _, line := range []string{
		`{"label":"//:first","outcome":"OUTCOME_PASSED","provenance":"PROVENANCE_EXECUTED","queueTime":"0s"}`,
		`{"label":"//:slow","outcome":"OUTCOME_PASSED","provenance":"PROVENANCE_EXECUTED","queueTime":"3s"}`,
		`{"label":"//:unknown","outcome":"OUTCOME_PASSED","provenance":"PROVENANCE_EXECUTED"}`,
		`{"label":"//:old","outcome":"OUTCOME_PASSED","provenance":"PROVENANCE_GRID_CACHE","queueTime":"99s"}`,
	} {
		var r buildv1.ActionResult
		if err := protojson.Unmarshal([]byte(line), &r); err != nil {
			t.Fatal(err)
		}
		if err := d.Event(&buildv1.BuildEvent{Event: &buildv1.BuildEvent_ActionFinished_{ActionFinished: &buildv1.BuildEvent_ActionFinished{Result: &r}}}); err != nil {
			t.Fatal(err)
		}
	}
	d.summary(&buildv1.Build{})
	if !strings.Contains(b.String(), "Grid queue  1.5s average over 2 actions   3s longest  //:slow") {
		t.Fatal(b.String())
	}
}

func TestGridWaitAverageCannotWrap(t *testing.T) {
	const longest = time.Duration(1<<63 - 1)
	p := progress{measured: 2, maxQueue: longest, meanQueue: float64(longest)}
	if got := p.queueLine(); strings.Contains(got, "-") {
		t.Fatal(got)
	}
}

func TestACachedCheckCanWarnWithoutFailing(t *testing.T) {
	for _, mode := range []string{"plain", "quiet", "live"} {
		var b bytes.Buffer
		d := Follow(&b, Printer{Out: &b}, "build", "build_1", mode, func() (int, int) { return 80, 24 })
		r := &buildv1.ActionResult{Label: "//web:angular.lint/assets", Outcome: buildv1.Outcome_OUTCOME_PASSED, Provenance: buildv1.Provenance_PROVENANCE_GRID_CACHE, Message: "warning: missing assets\u001b"}
		err := d.Event(&buildv1.BuildEvent{Event: &buildv1.BuildEvent_ActionFinished_{ActionFinished: &buildv1.BuildEvent_ActionFinished{Result: r}}})
		d.Close()
		if err != nil || !strings.Contains(b.String(), "warning: missing assets") || strings.Contains(b.String(), r.Message) || strings.Contains(b.String(), "FAILED") {
			t.Fatalf("%s: %v %q", mode, err, b.String())
		}
	}
}
