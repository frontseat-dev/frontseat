package runner

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	connect "connectrpc.com/connect/v2"

	sandboxv1 "github.com/frontseat-dev/frontseat/sandbox/api/frontseat/sandbox/v1alpha1"
	"github.com/frontseat-dev/frontseat/sandbox/api/frontseat/sandbox/v1alpha1/sandboxv1alpha1connect"
)

// turned is a sandbox service each of whose makings and removals lasts
// until it is let go, and which counts how many are under way at once.
type turned struct {
	sandboxv1alpha1connect.SandboxServiceClient
	mu        sync.Mutex
	now, most int
	asked     int
	letGo     chan struct{}
}

func (h *turned) begin() {
	h.mu.Lock()
	h.now++
	h.asked++
	h.most = max(h.most, h.now)
	h.mu.Unlock()
}

func (h *turned) end() {
	h.mu.Lock()
	h.now--
	h.mu.Unlock()
}

func (h *turned) DeleteSandbox(ctx context.Context, _ *sandboxv1.DeleteSandboxRequest) (*sandboxv1.DeleteSandboxResponse, error) {
	h.begin()
	defer h.end()
	<-h.letGo
	return &sandboxv1.DeleteSandboxResponse{}, nil
}

func (h *turned) CreateSandbox(_ context.Context, r *sandboxv1.CreateSandboxRequest) (*sandboxv1.CreateSandboxResponse, error) {
	h.begin()
	return &sandboxv1.CreateSandboxResponse{Sandbox: &sandboxv1.Sandbox{Id: r.GetRequestId(), Spec: r.GetSpec()}}, nil
}

// WaitSandbox answers once the sandbox is let go: it runs then, and is
// no longer being made.
func (h *turned) WaitSandbox(context.Context, *sandboxv1.WaitSandboxRequest) (*sandboxv1.WaitSandboxResponse, error) {
	defer h.end()
	<-h.letGo
	return &sandboxv1.WaitSandboxResponse{Sandbox: &sandboxv1.Sandbox{State: sandboxv1.Sandbox_STATE_RUNNING}}, nil
}

// underWay waits until n of what h is asked are under way, and a moment
// more, in which another would have begun were it not waiting its turn.
func (h *turned) underWay(t *testing.T, n int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		h.mu.Lock()
		now := h.now
		h.mu.Unlock()
		if now >= n {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d under way after ten seconds, want %d", now, n)
		}
		time.Sleep(time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond)
}

// A runner asks its gateway to remove only so many sandboxes at once,
// whichever attempts' cleanups ask, and every one is removed in its turn.
// The control: a runner let ask for all of them at once asks for all.
func TestARunnerAsksItsGatewayToRemoveSoManySandboxesAtOnce(t *testing.T) {
	soManyAtOnce(t, func(r *runner) func() error {
		return func() error { return r.remove(t.Context(), "sb") }
	})
}

// A runner asks its gateway for only so many sandboxes at once, each
// holding its turn until it runs, and the rest wait theirs: a build of
// many tests with services makes their sandboxes in turn and none fails
// for being one too many. The control: a runner let ask for all of them
// at once asks for all.
func TestARunnerAsksItsGatewayForSoManySandboxesAtOnce(t *testing.T) {
	soManyAtOnce(t, func(r *runner) func() error {
		a, _ := cleaning(t, r.sandboxes, nil)
		a.r = r
		return func() error {
			_, err := a.running(t.Context(), &sandboxv1.SandboxSpec{})
			return err
		}
	})
}

// soManyAtOnce asks six times at once of a runner let ask for two at
// once, and of one let ask for six, each asking made ready by ready, and
// holds that it asked its gateway for so many at once and for all six in
// the end.
func soManyAtOnce(t *testing.T, ready func(*runner) func() error) {
	t.Helper()
	for _, makings := range []int{2, 6} {
		h := &turned{letGo: make(chan struct{})}
		r := &runner{sandboxes: h, makings: makings, made: func(context.Context, string) error { return nil }}
		var wg sync.WaitGroup
		for range 6 {
			ask := ready(r)
			wg.Go(func() {
				if err := ask(); err != nil {
					t.Error(err)
				}
			})
		}
		h.underWay(t, makings)
		close(h.letGo)
		wg.Wait()
		if h.most != makings || h.asked != 6 {
			t.Errorf("let ask for %d at once, it asked for %d at once and %d in all, want %d and 6", makings, h.most, h.asked, makings)
		}
	}
}

// madeOnce is a sandbox service that holds one sandbox of an attempt,
// made by its one Create, and removes it when asked.
type madeOnce struct {
	sandboxv1alpha1connect.SandboxServiceClient
	mu      sync.Mutex
	made    *sandboxv1.Sandbox
	removed int
	// refuses has every removal refused, the sandbox held still.
	refuses bool
}

func (m *madeOnce) CreateSandbox(_ context.Context, r *sandboxv1.CreateSandboxRequest) (*sandboxv1.CreateSandboxResponse, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.made = &sandboxv1.Sandbox{Id: r.GetRequestId(), Spec: r.GetSpec()}
	return &sandboxv1.CreateSandboxResponse{Sandbox: m.made}, nil
}

func (m *madeOnce) WaitSandbox(context.Context, *sandboxv1.WaitSandboxRequest) (*sandboxv1.WaitSandboxResponse, error) {
	return &sandboxv1.WaitSandboxResponse{Sandbox: &sandboxv1.Sandbox{State: sandboxv1.Sandbox_STATE_RUNNING}}, nil
}

func (m *madeOnce) ListSandboxes(context.Context, *sandboxv1.ListSandboxesRequest) (*sandboxv1.ListSandboxesResponse, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.made == nil {
		return &sandboxv1.ListSandboxesResponse{}, nil
	}
	return &sandboxv1.ListSandboxesResponse{Sandboxes: []*sandboxv1.Sandbox{m.made}}, nil
}

func (m *madeOnce) DeleteSandbox(context.Context, *sandboxv1.DeleteSandboxRequest) (*sandboxv1.DeleteSandboxResponse, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.refuses {
		return nil, connect.NewError(connect.CodeInternal, "the record could not be kept")
	}
	m.made = nil
	m.removed++
	return &sandboxv1.DeleteSandboxResponse{}, nil
}

// A sandbox whose making was given up on, which may go on being made
// apart from whoever asked for it, keeps its turn until its attempt's
// cleanup has removed it, which stops its making: another sandbox waits
// for it meanwhile, and is asked for once it is removed. The control: a
// sandbox that came to run gives its turn back at once.
func TestASandboxWhoseMakingWasGivenUpOnKeepsItsTurnUntilItIsRemoved(t *testing.T) {
	for _, givenUp := range []bool{true, false} {
		m := &madeOnce{}
		a, weight := cleaning(t, m, nil)
		r := a.r
		r.makings = 1
		r.made = func(context.Context, string) error {
			if givenUp {
				return context.DeadlineExceeded
			}
			return nil
		}
		if _, err := a.running(t.Context(), &sandboxv1.SandboxSpec{}); (err != nil) != givenUp {
			t.Fatalf("given up %v: running answered %v", givenUp, err)
		}
		if free := r.asking.TryAcquire(1); free == givenUp {
			t.Fatalf("given up %v: the runner's one turn was free %v after the making", givenUp, free)
		} else if free {
			r.asking.Release(1)
		}
		a.cleanUp(t.Context(), weight)
		if m.removed != 1 {
			t.Fatalf("given up %v: its cleanup removed %d sandboxes, want 1", givenUp, m.removed)
		}
		if !r.asking.TryAcquire(1) {
			t.Fatalf("given up %v: the runner's one turn was not given back once the sandbox was removed", givenUp)
		}
	}
}

// One waiting its turn behind another gives up when its action does,
// and is not asked for.
func TestOneWaitingBehindAnotherGivesUpWhenItsActionDoes(t *testing.T) {
	h := &turned{letGo: make(chan struct{})}
	r := &runner{sandboxes: h, makings: 1}
	first := make(chan error)
	go func() { first <- r.remove(context.Background(), "first") }()
	h.underWay(t, 1)
	ctx, cancel := context.WithCancel(t.Context())
	waiting := make(chan error)
	go func() { waiting <- r.remove(ctx, "second") }()
	time.Sleep(20 * time.Millisecond)
	cancel()
	if err := <-waiting; !errors.Is(err, context.Canceled) {
		t.Fatalf("a removal waiting behind another whose action ended was answered %v", err)
	}
	close(h.letGo)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if h.asked != 1 {
		t.Fatalf("the gateway was asked %d times, want once", h.asked)
	}
}

// A sandbox whose making was given up on and whose removal failed keeps
// its turn while its making may still go on, and gives it back once the
// making has ended all the same. The control: its making ended, the
// turn is given back though its removal failed.
func TestASandboxWhoseRemovalFailedKeepsItsTurnWhileItsMakingGoesOn(t *testing.T) {
	for _, underWay := range []bool{true, false} {
		m := &madeOnce{refuses: true}
		a, _ := cleaning(t, m, nil)
		r := a.r
		r.makings = 1
		// Given up on by whoever asked for it; then going on, or ended.
		asked := 0
		r.made = func(ctx context.Context, _ string) error {
			if asked++; asked == 1 {
				return context.DeadlineExceeded
			}
			if underWay {
				<-ctx.Done()
				return ctx.Err()
			}
			return nil
		}
		if _, err := a.running(t.Context(), &sandboxv1.SandboxSpec{}); err == nil {
			t.Fatalf("under way %v: a making given up on was answered as made", underWay)
		}
		if a.remove(t.Context()) {
			t.Fatalf("under way %v: a removal the service refused was taken for done", underWay)
		}
		free := r.asking.TryAcquire(1)
		if free == underWay {
			t.Errorf("under way %v: the runner's one turn was free %v after its removal failed", underWay, free)
		}
	}
}
