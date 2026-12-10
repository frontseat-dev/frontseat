package openshell

import (
	"context"
	"errors"
	"fmt"
	"time"

	client "github.com/ai-openshell/sdk-go/openshell/v1"
	"github.com/ai-openshell/sdk-go/openshell/v1/types"

	"github.com/frontseat-dev/frontseat/core/poll"
	"github.com/frontseat-dev/frontseat/sandbox/driver"
)

// resumes is how many times a sandbox is started, on one resume, before
// one whose container the gateway stopped as it started is taken to
// have failed.
const resumes = 3

// graceDefault is how long a sandbox that looks stopped as it was
// resumed is looked at again before it is taken to be: OpenShell's own
// command line waits as long for a container's exit to be followed by
// what its program reported (PROVISIONAL_CONTAINER_EXIT_RECONCILIATION_TIMEOUT).
const graceDefault = 5 * time.Second

// resumeLasts is the longest a resume is seen to: past it, the sandbox
// is as the gateway holds it. A start the gateway brings no further in
// that time is the gateway's own to fail.
const resumeLasts = 10 * time.Minute

// resumption is a resume under way: what stops it, and what is closed
// once it has stopped.
type resumption struct {
	stop context.CancelFunc
	done chan struct{}
}

// resume sees a sandbox the gateway was asked to start come back, on a
// context of its own, so that whoever asked waits no longer than the
// start: until it is done, the sandbox is said to be starting (Observe).
//
// OpenShell's Podman driver (0.1.10) starts a sandbox's container before
// its supervisor's, and stops that container where it finds it running
// beside no supervisor: a look or an event that lands between the two
// stops the sandbox it is starting, which the gateway then holds as
// failed for good. A sandbox so stopped (exitedAsItStarted) is stopped
// and started again, as the gateway says one in error is, up to resumes
// starts in all; one that fails otherwise, or every time, is left
// failed. A pause, a delete and the driver's closing stop it (letGo).
func (d *Driver) resume(id, name string) {
	ctx, stop := context.WithTimeout(context.Background(), resumeLasts)
	r := &resumption{stop: stop, done: make(chan struct{})}
	d.mu.Lock()
	d.tracking()
	d.resuming[id] = r
	delete(d.failures, id)
	d.changes[id]++
	d.mu.Unlock()
	go func() {
		err := d.bringBack(ctx, id, name)
		d.mu.Lock()
		if d.resuming[id] == r {
			delete(d.resuming, id)
			d.changes[id]++
			if err != nil {
				// One stopped again and not started is failed, never
				// paused: no one asked for it to pause.
				d.failures[id] = fmt.Sprintf("openshell: resuming %s, whose container exited as it started: %v", id, err)
			}
		}
		d.mu.Unlock()
		stop()
		close(r.done)
	}()
}

// bringBack stops and starts again a sandbox the gateway stopped as it
// started it, and says what failed where it could not.
func (d *Driver) bringBack(ctx context.Context, id, name string) error {
	sandboxes := d.gateway.Sandboxes()
	for started := 1; ; started++ {
		if !d.stoppedAsItStarted(ctx, id) || started == resumes {
			return nil
		}
		if _, err := sandboxes.Stop(ctx, d.config.Workspace, name); err != nil {
			return fmt.Errorf("stopping it: %w", err)
		}
		if _, err := sandboxes.WaitStopped(ctx, d.config.Workspace, name); err != nil {
			return fmt.Errorf("it had not stopped: %w", err)
		}
		if _, err := sandboxes.Start(ctx, d.config.Workspace, name); err != nil && !d.cameUp(ctx, id) {
			// A start whose answer was lost may have begun all the
			// same: it has failed only where the gateway does not
			// bring the sandbox to run.
			return fmt.Errorf("starting it again: %w", err)
		}
	}
}

// stoppedAsItStarted waits until the gateway is no longer bringing a
// sandbox it started, and says whether it holds it stopped as it
// started: so held then, and still after the grace, in which what its
// program reported would have come.
func (d *Driver) stoppedAsItStarted(ctx context.Context, id string) bool {
	var held *client.Sandbox
	var until time.Time
	// What is not answered is asked again; one that is gone is resumed
	// no more.
	err := poll.Until(ctx, 100*time.Millisecond, func() (bool, error) {
		found, err := d.find(ctx, id)
		if errors.Is(err, driver.ErrNotFound) {
			held = nil
			return true, nil
		}
		if err != nil {
			return false, nil
		}
		held = found
		switch {
		case starting(found.Status.Phase):
			return false, nil
		case !exitedAsItStarted(found.Status):
			return true, nil
		case until.IsZero():
			until = time.Now().Add(d.graceOr())
		}
		return time.Now().After(until), nil
	})
	return err == nil && held != nil && exitedAsItStarted(held.Status)
}

// cameUp waits until the gateway is no longer bringing a sandbox, and
// says whether it runs it then.
func (d *Driver) cameUp(ctx context.Context, id string) bool {
	var phase client.SandboxPhase
	err := poll.Until(ctx, 100*time.Millisecond, func() (bool, error) {
		found, err := d.find(ctx, id)
		if errors.Is(err, driver.ErrNotFound) {
			return true, err
		}
		if err != nil {
			return false, nil
		}
		phase = found.Status.Phase
		return !starting(phase), nil
	})
	return err == nil && phase == client.SandboxReady
}

// graceOr is the driver's grace, graceDefault where it was given none.
func (d *Driver) graceOr() time.Duration {
	if d.grace == 0 {
		return graceDefault
	}
	return d.grace
}

// starting is whether a phase is one the gateway is still bringing a
// sandbox to where it runs or fails.
func starting(phase client.SandboxPhase) bool {
	return phase == client.SandboxStarting || phase == client.SandboxProvisioning || phase == client.SandboxUnknown
}

// exitedAsItStarted is whether the gateway holds a sandbox as failed
// because its container exited before anything it runs could: in error,
// not ready because its container exited, with no exit of its program,
// its program never started on this start (the gateway sets when it did
// as the sandbox comes to run, and clears it as it starts it), and its
// configuration not accepted, without which nothing it runs is begun. A
// program of its own that exited fast has started, and is left failed,
// though what it reported has not come yet.
func exitedAsItStarted(status client.SandboxStatus) bool {
	if status.Phase != client.SandboxError || status.ExitCode != nil || status.MainProcessStartedAtMs != 0 {
		return false
	}
	if admission := status.ConfigurationAdmission; admission != nil && admission.State == types.ConfigurationAdmissionAccepted {
		return false
	}
	exited := false
	for _, condition := range status.Conditions {
		switch {
		case condition.Type == "Ready" && condition.Status != "True" && condition.Reason == "ContainerExited":
			exited = true
		case condition.Type == "ConfigurationReady" && condition.Status == "True":
			return false
		}
	}
	return exited
}

// failure is why a resume of a sandbox failed, where one did and it was
// not let go of since.
func (d *Driver) failure(id string) string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.failures[id]
}

// underWay is whether a resume of a sandbox is under way.
func (d *Driver) underWay(id string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.resuming[id] != nil
}

// letGo stops a resume of a sandbox that is under way, and returns once
// it has stopped.
func (d *Driver) letGo(id string) {
	d.mu.Lock()
	r := d.resuming[id]
	d.mu.Unlock()
	if r != nil {
		r.stop()
		<-r.done
	}
	d.mu.Lock()
	d.tracking()
	delete(d.failures, id)
	d.changes[id]++
	d.mu.Unlock()
}

// forget lets go of a sandbox that is ended: nothing of it is kept.
func (d *Driver) forget(id string) {
	d.letGo(id)
	d.mu.Lock()
	delete(d.changes, id)
	d.mu.Unlock()
}

// tracking makes what resumes are kept in, where nothing was yet; the
// driver's lock is held.
func (d *Driver) tracking() {
	if d.resuming == nil {
		d.resuming, d.failures, d.changes = map[string]*resumption{}, map[string]string{}, map[string]uint64{}
	}
}

// letGoAll stops every resume under way, and returns once each has.
func (d *Driver) letGoAll() {
	d.mu.Lock()
	under := make([]*resumption, 0, len(d.resuming))
	for _, r := range d.resuming {
		under = append(under, r)
	}
	d.mu.Unlock()
	for _, r := range under {
		r.stop()
		<-r.done
	}
}
