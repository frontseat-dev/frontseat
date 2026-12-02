package runner

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	connect "connectrpc.com/connect/v2"
	"golang.org/x/sync/semaphore"

	sandboxv1 "github.com/frontseat-dev/frontseat/sandbox/api/frontseat/sandbox/v1alpha1"
	"github.com/frontseat-dev/frontseat/sandbox/api/frontseat/sandbox/v1alpha1/sandboxv1alpha1connect"
)

// unlisting is a sandbox service that cannot list, so many times or for
// ever, and holds no sandbox once it can.
type unlisting struct {
	sandboxv1alpha1connect.SandboxServiceClient
	mu     sync.Mutex
	fails  int
	listed int
}

func (u *unlisting) ListSandboxes(context.Context, *sandboxv1.ListSandboxesRequest) (*sandboxv1.ListSandboxesResponse, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.listed++
	if u.fails < 0 || u.listed <= u.fails {
		return nil, connect.NewError(connect.CodeUnavailable, "the gateway is not answering")
	}
	return &sandboxv1.ListSandboxesResponse{}, nil
}

// cleaning is an attempt of a runner over a sandbox service, holding a
// weight of the runner's admission, as an action's attempt does.
func cleaning(t *testing.T, sandboxes sandboxv1alpha1connect.SandboxServiceClient, ending <-chan struct{}) (*attempt, int64) {
	t.Helper()
	r := &runner{sandboxes: sandboxes, admission: semaphore.NewWeighted(64), cleanups: time.Millisecond, ending: ending}
	r.creations.next = http.NotFoundHandler()
	a := &attempt{r: r, id: filepath.Base(t.TempDir()), mine: filepath.Join(t.TempDir(), "owned")}
	if err := os.Mkdir(a.mine, 0o700); err != nil {
		t.Fatal(err)
	}
	var err error
	if a.creating, err = r.creations.begin(a.id); err != nil {
		t.Fatal(err)
	}
	const weight = 3
	if !r.admission.TryAcquire(weight) {
		t.Fatal("the attempt was not admitted")
	}
	return a, weight
}

// An attempt whose cleanup failed is cleaned up again, later and later,
// until it is gone, and then gives back what it held of the runner: a
// gateway that did not answer for a while leaves the runner as many slots
// as it had. The control is a cleanup that does not fail, given back at
// once.
func TestAnAttemptWhoseCleanupFailedIsCleanedUpAgainUntilItIsGone(t *testing.T) {
	for _, fails := range []int{0, 3} {
		sandboxes := &unlisting{fails: fails}
		a, weight := cleaning(t, sandboxes, nil)
		a.cleanUp(t.Context(), weight)
		if !a.r.admission.TryAcquire(64) {
			t.Errorf("after %d failed cleanups, the runner kept what the attempt held", fails)
		}
		if sandboxes.listed != fails+1 {
			t.Errorf("after %d failed cleanups, it was listed %d times", fails, sandboxes.listed)
		}
		if _, err := os.Stat(a.mine); !os.IsNotExist(err) {
			t.Errorf("after %d failed cleanups, its files are left: %v", fails, err)
		}
	}
}

// A runner that is ending cleans up no more: what an attempt holds is
// kept, and found by the next runner's sweep.
func TestARunnerThatIsEndingCleansUpNoMore(t *testing.T) {
	ending := make(chan struct{})
	close(ending)
	a, weight := cleaning(t, &unlisting{fails: -1}, ending)
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.cleanUp(t.Context(), weight)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("a runner that is ending went on cleaning up")
	}
	if a.r.admission.TryAcquire(64) {
		t.Error("an attempt that was not cleaned up gave back what it held")
	}
}
