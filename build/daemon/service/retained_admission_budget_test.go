package service

import (
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/internal/testing/testbudget"
)

// A burst of eight ListProjects requests through the daemon's graph API,
// over a workspace whose evaluation is kept, is held to 300 ms and 547000
// allocations. It is a budget of the path every warm graph request takes,
// not a limit on the heap or on how many requests wait. The budget command
// of mise run check includes this package.
//
// The owner raised its allocations from 195000 on 2026-12-04 for the move
// to `go list`, to be brought back down: each request holds what was
// planned of the workspace to what its evaluations left. Measured that
// day on an Apple M4 Max, five runs of `go test -run
// '^TestBudgetRetainedConcurrentGraphRequests$' -v ./build/daemon/service/`:
// 154 to 158 ms and 496,351 to 500,071 allocations, the median 496,720,
// where main (c47ee327) made 192,929 to 192,944 in 31 to 35 ms. The
// allocations allowed are a tenth more than the median, as the thousand
// modules' budgets allow; the time allowed still holds it.
func TestBudgetRetainedConcurrentGraphRequests(t *testing.T) {
	testbudget.Hold(t, testbudget.Budget{Time: 300 * time.Millisecond, Allocs: 547000}, func(b *testing.B) {
		benchmarkRetainedGraphAPI(b, "ListProjects", 8)
	})
}
