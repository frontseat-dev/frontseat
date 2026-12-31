package services

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/moby/moby/client"

	runnerv1 "github.com/frontseat-dev/frontseat/common/runner/runnerapi/frontseat/runner/v1alpha1"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

// Setup is a single operation. A failure never enters the probe retry loop.
func (s *session) setup(ctx context.Context, r *runnerv1.RunnerService, id string) error {
	setup := r.Setup
	start := time.Now()
	attempt, cancel := context.WithTimeout(ctx, time.Duration(setup.TimeoutSeconds)*time.Second)
	defer cancel()
	var err error
	mode := "command"
	if setup.Image != "" {
		mode = "container"
		err = s.setupContainer(attempt, r)
	} else {
		check := &typev1.ServiceReady{Check: &typev1.ServiceReady_Command{Command: &typev1.ServiceCommandReady{Arguments: setup.Command}}}
		var ok bool
		ok, err = s.containerProbe(r, id)(attempt, check)
		if !ok && err == nil {
			err = errors.New("setup returned a nonzero status")
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err == nil && attempt.Err() == nil {
		return nil
	}
	outcome := "failed"
	if errors.Is(attempt.Err(), context.DeadlineExceeded) {
		outcome = "timed out"
	}
	// The private status pipe carries only this summary. Engine errors may
	// include the original command or private registry information.
	return probeFailure{fmt.Errorf("%s setup %s %s after %s", r.Entity, mode, outcome, time.Since(start).Round(time.Millisecond))}
}

func (s *session) setupContainer(ctx context.Context, r *runnerv1.RunnerService) error {
	setup := r.Setup
	job := &runnerv1.RunnerService{Service: &typev1.Service{Image: setup.Image, Arguments: setup.Arguments, Writable: []string{"/tmp"}}}
	for _, port := range setup.Ports {
		job.Routes = append(job.Routes, &runnerv1.RunnerRoute{Service: r.Name, Port: port, LocalPort: r.Service.Ports[port]})
	}
	job.Routes = listeners(job.Routes)
	// Launch tracks this job in the same cleanup budget as its owner.
	// On failure or cancellation the whole attempt is removed in reverse order.
	id, err := s.launch(ctx, job)
	if err != nil {
		return err
	}
	wait := s.cli.ContainerWait(ctx, id, client.ContainerWaitOptions{})
	select {
	case <-ctx.Done():
		return ctx.Err()
	case err := <-wait.Error:
		return err
	case exit := <-wait.Result:
		if exit.Error != nil || exit.StatusCode != 0 {
			return fmt.Errorf("setup container exited with status %d", exit.StatusCode)
		}
		// The next consumer may start only after the one-shot job is gone.
		// Keep the ID for final cleanup if the removal was interrupted.
		_, err = s.cli.ContainerRemove(ctx, id, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true})
		if err == nil {
			s.ids = s.ids[:len(s.ids)-1]
		}
		return err
	}
}
