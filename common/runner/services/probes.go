package services

import (
	"context"
	"errors"
	"fmt"
	"time"

	runnerv1 "github.com/frontseat-dev/frontseat/common/runner/runnerapi/frontseat/runner/v1alpha1"
	"github.com/frontseat-dev/frontseat/common/runner/testservice"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

// Only these messages go to clients. Never include command arguments, response bodies or URLs.
type probeFailure struct{ error }

type probe func(context.Context, *typev1.ServiceReady) (bool, error)

func validatePolicies(r *runnerv1.RunnerService) error {
	for _, p := range []*runnerv1.ProbePolicy{r.Readiness, r.Liveness} {
		if p == nil {
			continue
		}
		for _, n := range []int32{p.PeriodSeconds, p.TimeoutSeconds, p.FailureThreshold} {
			if n < 1 || n > 3600 {
				return errors.New("invalid probe policy")
			}
		}
	}
	if (r.Liveness == nil) != (len(r.LiveChecks) == 0) {
		return errors.New("liveness requires checks and a policy")
	}
	if r.Liveness != nil {
		return testservice.Application(&typev1.Service{Ports: r.Service.Ports, Ready: r.LiveChecks})
	}
	return nil
}

// A single deadline bounds the whole round. Slow probes never overlap.
func rounds(ctx context.Context, entity, phase string, p *runnerv1.ProbePolicy, checks []*typev1.ServiceReady, run probe) error {
	start := time.Now()
	next := start
	period := time.Duration(p.PeriodSeconds) * time.Second
	if phase == "liveness" {
		next = next.Add(period)
	}
	failures := int32(0)
	for {
		if delay := time.Until(next); delay > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(delay):
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		next = time.Now().Add(period)
		attempt, cancel := context.WithTimeout(ctx, time.Duration(p.TimeoutSeconds)*time.Second)
		failed := ""
		for i, check := range checks {
			ok, err := run(attempt, check)
			if err == nil && ok && attempt.Err() == nil {
				continue
			}
			kind := "command"
			if check.GetHttp() != nil {
				kind = "HTTP on port " + check.GetHttp().Port
			} else if check.GetPort() != "" {
				kind = "TCP on port " + check.GetPort()
			}
			outcome := "failed"
			if attempt.Err() != nil || errors.Is(err, context.DeadlineExceeded) {
				outcome = "timed out"
			}
			failed = fmt.Sprintf("check %d (%s) %s", i+1, kind, outcome)
			break
		}
		cancel()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if failed == "" {
			if phase == "readiness" {
				return nil
			}
			failures = 0
			continue
		}
		failures++
		if failures >= p.FailureThreshold {
			return probeFailure{fmt.Errorf("%s %s: %s after %d consecutive failures in %s", entity, phase, failed, failures, time.Since(start).Round(time.Millisecond))}
		}
	}
}

func endpoint(r *runnerv1.RunnerService, check *typev1.ServiceReady) (string, string, string) {
	h := check.GetHttp()
	path := h.GetPath()
	if h != nil && path == "" {
		path = "/"
	}
	return loopback(r.Service.Ports[testservice.PortOf(check)]), path, h.GetBody()
}
func awaitReady(ctx context.Context, r *runnerv1.RunnerService, run probe) error {
	if r.Readiness != nil {
		return rounds(ctx, r.Entity, "readiness", r.Readiness, r.Service.Ready, run)
	}
	ctx, cancel := context.WithTimeout(ctx, r.Service.Timeout.AsDuration())
	defer cancel()
	for i, check := range r.Service.Ready {
		for {
			ok, err := run(ctx, check)
			if err != nil {
				return fmt.Errorf("%s readiness check %d: %w", r.Entity, i+1, err)
			}
			if ok {
				break
			}
			select {
			case <-ctx.Done():
				return fmt.Errorf("%s readiness check %d: %w", r.Entity, i+1, ctx.Err())
			case <-time.After(150 * time.Millisecond):
			}
		}
	}
	return ctx.Err()
}
