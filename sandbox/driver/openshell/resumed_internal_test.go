package openshell

import (
	"context"
	"sync"
	"testing"
	"time"

	client "github.com/ai-openshell/sdk-go/openshell/v1"
	"github.com/ai-openshell/sdk-go/openshell/v1/fake"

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

	mu      sync.Mutex
	starts  int
	looks   int
	stopped bool
}

func (s *stoppingSandboxes) Start(ctx context.Context, workspace, name string) (*client.Sandbox, error) {
	started, err := s.SandboxInterface.Start(ctx, workspace, name)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.starts++
	s.looks, s.stopped = 0, s.starts <= s.failing
	return started, err
}

func (s *stoppingSandboxes) Stop(ctx context.Context, workspace, name string) (*client.Sandbox, error) {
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
	return held, nil
}

func (s *stoppingSandboxes) started() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.starts
}

// exitedAsStarted is the status OpenShell 0.1.10 gave a sandbox whose
// container its Podman driver stopped as it resumed it.
var exitedAsStarted = client.SandboxStatus{Phase: client.SandboxError, Conditions: []client.SandboxCondition{
	{Type: "Ready", Status: "False", Reason: "ContainerExited"},
	{Type: "ConfigurationReady", Status: "False", Reason: "ConfigurationPending", Message: "Waiting for effective configuration validation before workload activation"},
}}

// A paused sandbox whose container the gateway stopped as it resumed it
// is resumed: stopped and started again, as the gateway says one in
// error is, and running. The controls: one the gateway stops every time
// it starts it is said to have failed, once it was started three times,
// and promptly; and one that failed otherwise, its own program having
// exited, is said to have failed and is not started again.
func TestASandboxTheGatewayStoppedAsItResumedItIsResumed(t *testing.T) {
	exited := int32(3)
	ownExit := client.SandboxStatus{Phase: client.SandboxError, ExitCode: &exited, Conditions: []client.SandboxCondition{
		{Type: "Ready", Status: "False", Reason: "MainProcessFailed", Message: "Canonical main process exited with status 3"},
	}}
	for name, c := range map[string]struct {
		failing int
		failed  client.SandboxStatus
		want    driver.State
		starts  int
	}{
		"stopped once as it started":       {failing: 1, failed: exitedAsStarted, want: driver.Running, starts: 2},
		"stopped every time it started":    {failing: 1 << 10, failed: exitedAsStarted, want: driver.Failed, starts: resumes},
		"failed by its own program's exit": {failing: 1, failed: ownExit, want: driver.Failed, starts: 1},
	} {
		t.Run(name, func(t *testing.T) {
			held := fake.NewClient()
			sandboxes := &stoppingSandboxes{SandboxInterface: held.Sandboxes(), failing: c.failing, failed: c.failed}
			d := overHeld(t, stopsAsItStarts{ClientInterface: held, sandboxes: sandboxes})
			record := driver.Sandbox{ID: "sbx-resumed", Image: "box", Egress: driver.Egress{Block: true}}
			ctx, stop := context.WithTimeout(t.Context(), 30*time.Second)
			defer stop()
			if _, err := d.Apply(ctx, record); err != nil {
				t.Fatal(err)
			}
			record.Paused = true
			if now, err := d.Apply(ctx, record); err != nil || now.State != driver.Paused {
				t.Fatalf("paused: %v (%v)", now.State, err)
			}
			record.Paused = false
			now, err := d.Apply(ctx, record)
			if err != nil {
				t.Fatal(err)
			}
			if now.State != c.want {
				t.Errorf("resumed, it is %v (%q), want %v", now.State, now.Message, c.want)
			}
			if observed, err := d.Observe(ctx, record.ID); err != nil || observed.State != c.want {
				t.Errorf("looked at after, it is %v (%v), want %v", observed.State, err, c.want)
			}
			if got := sandboxes.started(); got != c.starts {
				t.Errorf("it was started %d times, want %d", got, c.starts)
			}
			if ctx.Err() != nil {
				t.Errorf("it was resumed only as the test's time ran out")
			}
		})
	}
}
