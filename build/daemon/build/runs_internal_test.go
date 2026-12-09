package build

import (
	"context"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
	"strings"
	"testing"
	"time"

	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
)

func aRun() *run {
	return &run{changed: make(chan struct{}), stop: make(chan struct{}), lasting: lasting[*buildv1.Run]{ended: make(chan struct{}), state: &buildv1.Run{}}}
}

// What a program printed is kept by its newest lines, each by its place
// among all it printed: a line let go is answered from the first kept.
func TestTheNewestLinesAreKeptEachByItsPlace(t *testing.T) {
	t.Parallel()
	r := aRun()
	_, _, _, changed := r.since(0)
	for i := range linesKept + 5 {
		r.printed(i%2 == 1, []byte{byte('a' + i%26)}, false, nil)
	}
	select {
	case <-changed:
	default:
		t.Error("whoever waited for a line was not told of one")
	}
	lines, next, ended, _ := r.since(0)
	if len(lines) != linesKept || next != linesKept+5 || ended {
		t.Fatalf("from the start: %d lines, next %d, ended %v", len(lines), next, ended)
	}
	if lines[0].GetText() != string(rune('a'+5%26)) {
		t.Errorf("the first kept is %q, want the sixth printed", lines[0].GetText())
	}
	lines, next, _, _ = r.since(linesKept + 3)
	if len(lines) != 2 || next != linesKept+5 || lines[1].GetText() != string(rune('a'+(linesKept+4)%26)) {
		t.Errorf("from the last two: %d lines, next %d", len(lines), next)
	}
	// Past the end is nothing, and the place asked for.
	if lines, next, _, _ := r.since(linesKept + 50); len(lines) != 0 || next != linesKept+50 {
		t.Errorf("past the end: %d lines, next %d", len(lines), next)
	}
}

// Long lines are kept to a budget of bytes, not a count alone.
func TestWhatIsKeptOfLongLinesIsBounded(t *testing.T) {
	t.Parallel()
	r := aRun()
	long := []byte(strings.Repeat("x", 64<<10))
	for range 400 {
		r.printed(false, long, false, nil)
	}
	lines, next, _, _ := r.since(0)
	if next != 400 || r.bytes > bytesKept || len(lines) >= 400 || len(lines) < bytesKept/(len(long)+64) {
		t.Errorf("of 400 lines of 64 KiB, %d are kept in %d bytes, next %d", len(lines), r.bytes, next)
	}
	// One line past the budget is still kept: the newest always is.
	huge := aRun()
	huge.printed(false, []byte(strings.Repeat("y", bytesKept+1)), false, nil)
	if lines, _, _, _ := huge.since(0); len(lines) != 1 {
		t.Errorf("a line past the budget: %d kept", len(lines))
	}
}

// A run says which action stopped its build.
func TestARunSaysWhichActionStoppedItsBuild(t *testing.T) {
	t.Parallel()
	passed := &buildv1.ActionResult{Label: "//m:go.fetch", Outcome: buildv1.Outcome_OUTCOME_PASSED}
	for want, results := range map[string][]*buildv1.ActionResult{
		"":                          {passed},
		": //m:go.compile failed":   {passed, {Label: "//m:go.compile", Outcome: buildv1.Outcome_OUTCOME_FAILED}, {Label: "//m:go.run/x", Outcome: buildv1.Outcome_OUTCOME_SKIPPED}},
		": //m:go.run/x: no such p": {passed, {Label: "//m:go.run/x", Outcome: buildv1.Outcome_OUTCOME_ERRORED, Message: "no such p"}},
	} {
		if got := stoppedBy(results); got != want {
			t.Errorf("stopped by %q, want %q", got, want)
		}
	}
}

// Runs that ended are let go beyond the newest; one that has not
// ended never is.
func TestRunsThatEndedAreLetGoBeyondTheNewest(t *testing.T) {
	t.Parallel()
	rs := &runs{}
	going := aRun()
	going.state.Id = "going"
	rs.made = append(rs.made, going)
	for range endedKept + 4 {
		over := aRun()
		close(over.ended)
		rs.made = append(rs.made, over)
	}
	rs.made = remembered(rs.made)
	if len(rs.made) != endedKept+1 || rs.made[0] != going {
		t.Errorf("%d are remembered, the first %q", len(rs.made), rs.made[0].state.GetId())
	}
}

// A daemon has only so many runs that have not ended: one more is
// refused before anything is built, and one that ended makes room.
func TestADaemonHasOnlySoManyRunsAtOnce(t *testing.T) {
	t.Parallel()
	rs := &runs{}
	for range runsAtOnce {
		rs.made = append(rs.made, aRun())
	}
	if _, err := rs.create(t.Context(), typev1.Profile_PROFILE_DEVELOPMENT, &buildv1.CreateRunRequest{Target: "//m:go.run/x"}); err != errTooManyRuns {
		t.Fatalf("one run more: %v", err)
	}
	if len(rs.made) != runsAtOnce {
		t.Errorf("a run that was refused is remembered: %d", len(rs.made))
	}
	// The daemon ending refuses too, and says that.
	rs.stopping = true
	if _, err := rs.create(t.Context(), typev1.Profile_PROFILE_DEVELOPMENT, &buildv1.CreateRunRequest{Target: "//m:go.run/x"}); err != errStopped {
		t.Errorf("a run of a daemon that is ending: %v", err)
	}
}

// A run is made with the run that builds its program, and says which
// at once: whoever made it follows the build without asking again.
func TestARunIsMadeWithItsBuild(t *testing.T) {
	t.Parallel()
	c := serve(t, printing(), oneModule(t), true)
	rs := c.daemon.runs
	made, err := rs.create(t.Context(), typev1.Profile_PROFILE_DEVELOPMENT, &buildv1.CreateRunRequest{Target: "//hello:go.run/none"})
	if err != nil {
		t.Fatal(err)
	}
	run := made.snapshot().GetBuildId()
	if run == "" {
		t.Fatal("the run was made with no run")
	}
	built, err := rs.builds.get(run)
	if err != nil || built.snapshot().GetTargets()[0] != "//hello:go.run/none" {
		t.Errorf("the run names the run %s, which is %v (%v); want the build of its program", run, built, err)
	}
	<-made.ended
}

// Cancelling a run returns at once, as cancelling a build does, with the
// run as it is then; the run is told to end, and WaitRun returns once it
// has. Cancelling it again changes nothing.
func TestCancellingARunReturnsAtOnceAndWaitFollows(t *testing.T) {
	t.Parallel()
	going := aRun()
	going.state.Id, going.state.State = "run_0123456789ab", buildv1.Run_STATE_RUNNING
	s := &runService{runs: &runs{made: []*run{going}}}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	cancelled, err := s.CancelRun(ctx, &buildv1.CancelRunRequest{RunId: going.state.GetId()})
	if err != nil || cancelled.GetRun().GetState() != buildv1.Run_STATE_RUNNING {
		t.Fatalf("cancelling a run that has not ended: %v, %v; want it answered at once, as it is", cancelled.GetRun().GetState(), err)
	}
	select {
	case <-going.stop:
	default:
		t.Fatal("the run was not told to end")
	}
	waited := make(chan *buildv1.Run, 1)
	go func() {
		ended, err := s.WaitRun(ctx, &buildv1.WaitRunRequest{RunId: going.state.GetId()})
		if err != nil {
			t.Error(err)
		}
		waited <- ended.GetRun()
	}()
	going.change(func(r *buildv1.Run) { r.State = buildv1.Run_STATE_CANCELLED })
	close(going.ended)
	if ended := <-waited; ended.GetState() != buildv1.Run_STATE_CANCELLED {
		t.Errorf("WaitRun after a cancel returned %v", ended.GetState())
	}
	if again, err := s.CancelRun(ctx, &buildv1.CancelRunRequest{RunId: going.state.GetId()}); err != nil || again.GetRun().GetState() != buildv1.Run_STATE_CANCELLED {
		t.Errorf("a run that has ended, cancelled again: %v, %v", again.GetRun().GetState(), err)
	}
}

// Whether a run or a release has not ended is read under the lock what
// is remembered is changed under, as a daemon's idle timer asks while a
// run or a release is made: the race detector sees it otherwise.
func TestWhetherADaemonIsBusyIsReadAsWhatItRemembersIsChanged(t *testing.T) {
	t.Parallel()
	rs, releasing := &runs{}, &releases{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 200 {
			// As create remembers what it made.
			rs.mu.Lock()
			rs.made = remembered(append(rs.made, aRun()))
			rs.mu.Unlock()
			releasing.mu.Lock()
			releasing.made = append(releasing.made, &made{lasting: lasting[*buildv1.Release]{ended: make(chan struct{}), state: &buildv1.Release{}}})
			releasing.mu.Unlock()
		}
	}()
	for {
		select {
		case <-done:
			if !rs.busy() || !releasing.busy() {
				t.Error("a run and a release that have not ended are not in hand")
			}
			return
		default:
			rs.busy()
			releasing.busy()
		}
	}
}

// A part of a line a program printed that continues is kept saying so,
// and its last part saying it ends the line.
func TestAPartOfALineThatContinuesIsKeptSayingSo(t *testing.T) {
	t.Parallel()
	r := aRun()
	r.printed(false, []byte("first "), true, nil)
	r.printed(false, []byte("and last"), false, nil)
	lines, _, _, _ := r.since(0)
	if len(lines) != 2 || !lines[0].GetContinues() || lines[1].GetContinues() {
		t.Errorf("the parts are kept as %v", lines)
	}
}
