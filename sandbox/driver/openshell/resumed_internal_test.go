package openshell

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	client "github.com/ai-openshell/sdk-go/openshell/v1"
	"github.com/ai-openshell/sdk-go/openshell/v1/fake"
	"github.com/ai-openshell/sdk-go/openshell/v1/types"

	"github.com/frontseat-dev/frontseat/sandbox/driver"
)

// stopsAsItStarts is a gateway that, as OpenShell's Podman driver does
// under load, stops a sandbox's container as it starts it: the first
// starts it is told of, it holds the sandbox starting a moment, then
// failed as such a one is held (its container exited, its configuration
// pending, nothing of what it runs reported), until it is stopped.
type stopsAsItStarts struct {
	client.ClientInterface
	sandboxes *stoppingSandboxes
}

func (s stopsAsItStarts) Sandboxes() client.SandboxInterface { return s.sandboxes }

type stoppingSandboxes struct {
	client.SandboxInterface
	// failing is how many starts are stopped; failed, the status of a
	// sandbox that is, which it is held to until it is stopped.
	failing int
	failed  client.SandboxStatus
	// slow, where it is not nil, holds each Stop after a start until it
	// is closed: a pause before any start is not held.
	slow chan struct{}
	// refuses names the call that fails once a start was stopped again
	// (Start or WaitStopped), where it names one.
	refuses string
	// lost are the starts, counted from one, that are begun and their
	// answer lost: the gateway starts the sandbox, and says the call
	// failed.
	lost []int
	// refusesAll has every start refused, the first among them.
	refusesAll bool
	// held, where it is not nil, holds a look asked on a context that
	// carries observing: it says what it found on it, then waits for it
	// to be closed.
	held chan client.SandboxPhase
	let  chan struct{}

	mu      sync.Mutex
	starts  int
	looks   int
	stopped bool
}

// refused is the refusal of a call that the test has fail once a
// start was stopped again.
func (s *stoppingSandboxes) refused(call string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.refuses == call && (s.starts > 0 || s.refusesAll) {
		return errors.New("the test's gateway refused " + call)
	}
	return nil
}

func (s *stoppingSandboxes) WaitStopped(ctx context.Context, workspace, name string, options ...client.WaitOptions) (*client.Sandbox, error) {
	if err := s.refused("WaitStopped"); err != nil {
		return nil, err
	}
	return s.SandboxInterface.WaitStopped(ctx, workspace, name, options...)
}

func (s *stoppingSandboxes) Start(ctx context.Context, workspace, name string) (*client.Sandbox, error) {
	if err := s.refused("Start"); err != nil {
		return nil, err
	}
	started, err := s.SandboxInterface.Start(ctx, workspace, name)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.starts++
	s.looks, s.stopped = 0, s.starts <= s.failing
	if err == nil && slices.Contains(s.lost, s.starts) {
		return nil, errors.New("the test's gateway lost what Start answered")
	}
	return started, err
}

// observing marks the context of a look the test holds.
type observing struct{}

func (s *stoppingSandboxes) Stop(ctx context.Context, workspace, name string) (*client.Sandbox, error) {
	s.mu.Lock()
	held := s.slow != nil && s.starts > 0
	s.mu.Unlock()
	if held {
		select {
		case <-s.slow:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	s.mu.Lock()
	s.stopped = false
	s.mu.Unlock()
	return s.SandboxInterface.Stop(ctx, workspace, name)
}

func (s *stoppingSandboxes) Get(ctx context.Context, workspace, name string) (*client.Sandbox, error) {
	held, err := s.SandboxInterface.Get(ctx, workspace, name)
	if err != nil || held.Status.Phase != client.SandboxReady {
		return held, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.starts == 0 {
		return held, nil
	}
	s.looks++
	switch {
	case s.looks == 1:
		held.Status.Phase = client.SandboxStarting
	case s.stopped:
		held.Status = s.failed
	}
	if s.held != nil && ctx.Value(observing{}) != nil {
		s.held <- held.Status.Phase
		s.mu.Unlock()
		<-s.let
		s.mu.Lock()
	}
	return held, nil
}

func (s *stoppingSandboxes) started() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.starts
}

// exitedAsStarted is the status OpenShell 0.1.10 gave a sandbox whose
// container its Podman driver stopped as it resumed it: its program
// never started, its configuration still pending.
var exitedAsStarted = client.SandboxStatus{
	Phase:                  client.SandboxError,
	ConfigurationAdmission: &types.SandboxConfigurationAdmission{State: types.ConfigurationAdmissionPending},
	Conditions: []client.SandboxCondition{
		{Type: "Ready", Status: "False", Reason: "ContainerExited"},
		{Type: "ConfigurationReady", Status: "False", Reason: "ConfigurationPending", Message: "Waiting for effective configuration validation before workload activation"},
	},
}

// overStopping is a driver over a gateway that stops a sandbox as it
// starts it, as sandboxes says, which looks again at one so stopped for
// a moment alone.
func overStopping(t *testing.T, sandboxes *stoppingSandboxes, held *fake.Client) *Driver {
	t.Helper()
	d := overHeld(t, stopsAsItStarts{ClientInterface: held, sandboxes: sandboxes})
	d.grace = 200 * time.Millisecond
	t.Cleanup(d.letGoAll)
	return d
}

// pausedThenResumed makes a sandbox, pauses it, and asks for it to be
// resumed, which is answered within a second: what the resume answered.
func pausedThenResumed(t *testing.T, d *Driver) driver.Sandbox {
	t.Helper()
	record := driver.Sandbox{ID: "sbx-resumed", Image: "box", Egress: driver.Egress{Block: true}}
	if _, err := d.Apply(t.Context(), record); err != nil {
		t.Fatal(err)
	}
	record.Paused = true
	if now, err := d.Apply(t.Context(), record); err != nil || now.State != driver.Paused {
		t.Fatalf("paused: %v (%v)", now.State, err)
	}
	record.Paused = false
	ctx, stop := context.WithTimeout(t.Context(), time.Second)
	defer stop()
	now, err := d.Apply(ctx, record)
	if err != nil {
		t.Fatalf("resumed: %v", err)
	}
	return now
}

// settledAs waits until the driver says a sandbox is no longer
// starting, and its resume is no longer under way: where it is then.
func settledAs(t *testing.T, d *Driver, id string) driver.Sandbox {
	t.Helper()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		now, err := d.Observe(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		if now.State != driver.Starting && !d.underWay(id) {
			return now
		}
		if time.Now().After(deadline) {
			t.Fatalf("it is still %v", now.State)
		}
	}
}

// A paused sandbox whose container the gateway stopped as it resumed it
// is resumed: stopped and started again, as the gateway says one in
// error is, and running. The controls: one the gateway stops every time
// it starts it is said to have failed, once it was started three times;
// one whose own program exited is failed and not started again; and so
// is one whose own program started and exited fast, before what it
// reported came: its container exited and no exit of its own is said
// yet, but it ran.
func TestASandboxTheGatewayStoppedAsItResumedItIsResumed(t *testing.T) {
	exited := int32(3)
	ownExit := client.SandboxStatus{Phase: client.SandboxError, ExitCode: &exited, Conditions: []client.SandboxCondition{
		{Type: "Ready", Status: "False", Reason: "MainProcessFailed", Message: "Canonical main process exited with status 3"},
	}}
	ranAndExited := client.SandboxStatus{
		Phase:                  client.SandboxError,
		MainProcessStartedAtMs: time.Now().UnixMilli(),
		ConfigurationAdmission: &types.SandboxConfigurationAdmission{State: types.ConfigurationAdmissionAccepted},
		Conditions: []client.SandboxCondition{
			{Type: "Ready", Status: "False", Reason: "ContainerExited"},
			{Type: "ConfigurationReady", Status: "True", Reason: "ConfigurationAccepted"},
		},
	}
	for name, c := range map[string]struct {
		failing int
		failed  client.SandboxStatus
		want    driver.State
		starts  int
	}{
		"stopped once as it started":                 {failing: 1, failed: exitedAsStarted, want: driver.Running, starts: 2},
		"stopped every time it started":              {failing: 1 << 10, failed: exitedAsStarted, want: driver.Failed, starts: resumes},
		"failed by its own program's exit":           {failing: 1, failed: ownExit, want: driver.Failed, starts: 1},
		"its own program ran and exited, unreported": {failing: 1, failed: ranAndExited, want: driver.Failed, starts: 1},
	} {
		t.Run(name, func(t *testing.T) {
			held := fake.NewClient()
			sandboxes := &stoppingSandboxes{SandboxInterface: held.Sandboxes(), failing: c.failing, failed: c.failed}
			d := overStopping(t, sandboxes, held)
			pausedThenResumed(t, d)
			if now := settledAs(t, d, "sbx-resumed"); now.State != c.want {
				t.Errorf("resumed, it is %v (%q), want %v", now.State, now.Message, c.want)
			}
			if got := sandboxes.started(); got != c.starts {
				t.Errorf("it was started %d times, want %d", got, c.starts)
			}
		})
	}
}

// A resume is answered once the gateway was asked to start the sandbox,
// and not after it was stopped and started again: a stop takes as long
// as the gateway's supervisor takes to end, which may be longer than
// whoever asked waits (the control plane's pass). Until it is done, the
// sandbox is said to be starting, never failed or paused; then it runs.
func TestAResumeIsAnsweredBeforeItsSandboxIsStoppedAndStartedAgain(t *testing.T) {
	held := fake.NewClient()
	sandboxes := &stoppingSandboxes{SandboxInterface: held.Sandboxes(), failing: 1, failed: exitedAsStarted, slow: make(chan struct{})}
	d := overStopping(t, sandboxes, held)
	if now := pausedThenResumed(t, d); now.State == driver.Failed || now.State == driver.Paused {
		t.Errorf("resumed, it is answered %v", now.State)
	}
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if now, err := d.Observe(t.Context(), "sbx-resumed"); err != nil || now.State != driver.Starting {
			t.Fatalf("while it is stopped again, it is %v (%v), want it starting", now.State, err)
		}
	}
	close(sandboxes.slow)
	if now := settledAs(t, d, "sbx-resumed"); now.State != driver.Running || sandboxes.started() != 2 {
		t.Errorf("stopped and started again, it is %v, started %d times; want it running, started twice", now.State, sandboxes.started())
	}
}

// A sandbox stopped again as it was resumed, which the gateway then
// would not see stopped or start, has failed, saying why: it is never
// left paused, as if it had been asked to pause. Once the gateway runs
// it, it runs. The control is
// TestASandboxTheGatewayStoppedAsItResumedItIsResumed, where both are
// answered and it runs.
func TestAResumeThatCouldNotStartASandboxAgainHasFailed(t *testing.T) {
	for _, call := range []string{"WaitStopped", "Start"} {
		t.Run(call, func(t *testing.T) {
			held := fake.NewClient()
			sandboxes := &stoppingSandboxes{SandboxInterface: held.Sandboxes(), failing: 1, failed: exitedAsStarted, refuses: call}
			d := overStopping(t, sandboxes, held)
			pausedThenResumed(t, d)
			now := settledAs(t, d, "sbx-resumed")
			if now.State != driver.Failed || !strings.Contains(now.Message, "refused "+call) {
				t.Errorf("its %s refused, it is %v (%q), want it failed saying so", call, now.State, now.Message)
			}
			// Brought to run all the same, it runs.
			if _, err := held.Sandboxes().Start(t.Context(), d.config.Workspace, named("sbx-resumed")); err != nil {
				t.Fatal(err)
			}
			if now := settledAs(t, d, "sbx-resumed"); now.State != driver.Running {
				t.Errorf("its %s refused and the gateway running it then, it is %v (%q), want it running", call, now.State, now.Message)
			}
		})
	}
}

// A sandbox whose start the gateway began though its answer was lost is
// followed to where the gateway brings it: the first start, asked for
// by the resume, and one asked again alike. Where the gateway stopped
// it as it started, that start is one of its three, and the next is
// asked. Each runs, not failed by the lost answer. The control: a
// first start the gateway refuses, starting nothing, is failed, saying
// so, and runs once it is resumed again and the gateway starts it.
func TestAResumeWhoseStartWasAnsweredOtherwiseIsFollowedToWhereItRuns(t *testing.T) {
	for name, c := range map[string]struct {
		failing int
		lost    []int
		refused bool
		want    driver.State
		starts  int
	}{
		"its first start's answer lost":                        {failing: 1, lost: []int{1}, want: driver.Running, starts: 2},
		"its second start's answer lost":                       {failing: 1, lost: []int{2}, want: driver.Running, starts: 2},
		"its second start's answer lost, and it stopped again": {failing: 2, lost: []int{2}, want: driver.Running, starts: 3},
		"its first start refused":                              {refused: true, want: driver.Failed, starts: 0},
	} {
		t.Run(name, func(t *testing.T) {
			held := fake.NewClient()
			sandboxes := &stoppingSandboxes{SandboxInterface: held.Sandboxes(), failing: c.failing, failed: exitedAsStarted, lost: c.lost}
			d := overStopping(t, sandboxes, held)
			if c.refused {
				sandboxes.refuses, sandboxes.refusesAll = "Start", true
			}
			pausedThenResumed(t, d)
			now := settledAs(t, d, "sbx-resumed")
			if now.State != c.want || sandboxes.started() != c.starts {
				t.Errorf("it is %v (%q), started %d times; want it %v, started %d times", now.State, now.Message, sandboxes.started(), c.want, c.starts)
			}
			if !c.refused {
				return
			}
			if !strings.Contains(now.Message, "refused Start") {
				t.Errorf("its start refused, it says %q", now.Message)
			}
			// Resumed again once the gateway starts what it is asked
			// to, it runs.
			sandboxes.mu.Lock()
			sandboxes.refuses = ""
			sandboxes.mu.Unlock()
			if _, err := d.Apply(t.Context(), driver.Sandbox{ID: "sbx-resumed", Image: "box", Egress: driver.Egress{Block: true}}); err != nil {
				t.Fatal(err)
			}
			if now := settledAs(t, d, "sbx-resumed"); now.State != driver.Running {
				t.Errorf("resumed again, it is %v (%q), want it running", now.State, now.Message)
			}
		})
	}
}

// What is said of a sandbox being resumed is of one moment: a look at
// the gateway that found it failed while it was being started again,
// answered after it was, says it runs, not that it failed.
func TestWhatIsSaidOfASandboxBeingResumedIsOfOneMoment(t *testing.T) {
	held := fake.NewClient()
	sandboxes := &stoppingSandboxes{SandboxInterface: held.Sandboxes(), failing: 1, failed: exitedAsStarted, slow: make(chan struct{})}
	d := overStopping(t, sandboxes, held)
	pausedThenResumed(t, d)
	// Its stopping again is held; a look then finds it failed, and is
	// held too.
	sandboxes.mu.Lock()
	sandboxes.held, sandboxes.let = make(chan client.SandboxPhase), make(chan struct{})
	sandboxes.mu.Unlock()
	type seen struct {
		now driver.Sandbox
		err error
	}
	looked := make(chan seen, 1)
	go func() {
		now, err := d.Observe(context.WithValue(t.Context(), observing{}, true), "sbx-resumed")
		looked <- seen{now, err}
	}()
	for phase := <-sandboxes.held; phase != client.SandboxError; phase = <-sandboxes.held {
		// Not yet found failed: looked at again.
		sandboxes.let <- struct{}{}
	}
	// It is started again and runs, while what the look found is held.
	sandboxes.mu.Lock()
	sandboxes.held = nil
	sandboxes.mu.Unlock()
	close(sandboxes.slow)
	for deadline := time.Now().Add(10 * time.Second); d.underWay("sbx-resumed"); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("it is still being resumed")
		}
	}
	close(sandboxes.let)
	if got := <-looked; got.err != nil || got.now.State != driver.Running {
		t.Errorf("looked at as it was started again, it is said %v (%q, %v), want it running", got.now.State, got.now.Message, got.err)
	}
}

// lookingSandboxes is a gateway that counts the looks asked on a
// context that carries observing, and has each of the first so many
// do what the test says as it is answered.
type lookingSandboxes struct {
	client.SandboxInterface
	during func()
	times  int

	mu    sync.Mutex
	looks int
}

func (s *lookingSandboxes) Get(ctx context.Context, workspace, name string) (*client.Sandbox, error) {
	held, err := s.SandboxInterface.Get(ctx, workspace, name)
	if ctx.Value(observing{}) == nil {
		return held, err
	}
	s.mu.Lock()
	s.looks++
	during := s.looks <= s.times
	s.mu.Unlock()
	if during {
		s.during()
	}
	return held, err
}

type lookingGateway struct {
	client.ClientInterface
	sandboxes *lookingSandboxes
}

func (g lookingGateway) Sandboxes() client.SandboxInterface { return g.sandboxes }

// A look at a sandbox is asked of the gateway again only where its own
// resume changed while it was asked, and then a few times at most:
// another sandbox's resumes, however many, ask nothing again, and its
// own, changing as often as it is looked at, are answered from the
// last look.
func TestASandboxIsLookedAtAgainOnlyForItsOwnResumeAndAFewTimes(t *testing.T) {
	for name, c := range map[string]struct {
		changing string
		most     int
	}{
		"another's resumes change": {changing: "sbx-other", most: 1},
		"its own resume changes":   {changing: "sbx-looked", most: 4},
	} {
		t.Run(name, func(t *testing.T) {
			held := fake.NewClient()
			sandboxes := &lookingSandboxes{SandboxInterface: held.Sandboxes(), times: 100}
			d := overHeld(t, lookingGateway{ClientInterface: held, sandboxes: sandboxes})
			if _, err := d.Apply(t.Context(), driver.Sandbox{ID: "sbx-looked", Image: "box", Egress: driver.Egress{Block: true}}); err != nil {
				t.Fatal(err)
			}
			sandboxes.during = func() { d.letGo(c.changing) }
			if _, err := d.Observe(context.WithValue(t.Context(), observing{}, true), "sbx-looked"); err != nil {
				t.Fatal(err)
			}
			if sandboxes.looks > c.most {
				t.Errorf("it was looked at %d times, want %d at most", sandboxes.looks, c.most)
			}
		})
	}
}
