package services

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	runnerv1 "github.com/frontseat-dev/frontseat/common/runner/runnerapi/frontseat/runner/v1alpha1"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

func TestLivenessCountsConsecutiveFailures(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &runnerv1.ProbePolicy{PeriodSeconds: 5, TimeoutSeconds: 1, FailureThreshold: 2}
		r := fixture().Services[0]
		start := time.Now()
		calls := 0
		err := rounds(t.Context(), r.Entity, "liveness", p, r.Service.Ready, func(ctx context.Context, _ *typev1.ServiceReady) (bool, error) {
			calls++
			if calls == 2 {
				return true, nil
			}
			<-ctx.Done()
			return false, ctx.Err()
		})
		if calls != 4 || err == nil || !strings.Contains(err.Error(), "liveness") || !strings.Contains(err.Error(), r.Entity) || time.Since(start) != 21*time.Second {
			t.Fatalf("calls=%d elapsed=%v error=%v", calls, time.Since(start), err)
		}
	})
}
func TestReadinessRequiresAllChecksInOneRound(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &runnerv1.ProbePolicy{PeriodSeconds: 1, TimeoutSeconds: 2, FailureThreshold: 2}
		r := fixture().Services[0]
		calls := 0
		err := rounds(t.Context(), r.Entity, "readiness", p, append(r.Service.Ready, r.Service.Ready...), func(context.Context, *typev1.ServiceReady) (bool, error) { calls++; return calls != 2, nil })
		if err != nil || calls != 4 {
			t.Fatalf("calls=%d error=%v", calls, err)
		}
	})
}
