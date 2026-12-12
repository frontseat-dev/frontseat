package openshell

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	client "github.com/ai-openshell/sdk-go/openshell/v1"
	"github.com/ai-openshell/sdk-go/openshell/v1/fake"
	"github.com/ai-openshell/sdk-go/openshell/v1/types"

	"github.com/frontseat-dev/frontseat/sandbox/driver"
)

// busyGateway is a gateway whose compute driver is slow, as the local
// stack's Podman is under a full gate: it refuses to delete a sandbox
// while something it asked of it is under way, so many times, as
// OpenShell refuses one whose making its caller gave up waiting for;
// and a stop it is asked for it answers with an error, the sandbox held
// then as the test says.
type busyGateway struct {
	client.ClientInterface
	sandboxes *busySandboxes
}

func (b busyGateway) Sandboxes() client.SandboxInterface { return b.sandboxes }

type busySandboxes struct {
	client.SandboxInterface
	// pending is how many deletes are refused as an operation of the
	// sandbox still pending; refusal, what each is refused with.
	pending int
	refusal error
	// replaced, where it is not empty, has the sandbox ended after the
	// first refusal and another made under its name, carrying this id.
	replaced string
	// stopTimesOut has every stop answered with the error the gateway
	// gives where its compute driver did not stop it in its time; after
	// it, the sandbox is held in each phase of afterStop, one look each,
	// and in the last from then on. None, it is held as it was.
	stopTimesOut bool
	afterStop    []client.SandboxPhase
	// lingers has every delete taken and the sandbox held all the same,
	// as OpenShell 0.1.10 holds one ending for good whose compute
	// driver's delete failed while its database was failing.
	lingers bool

	mu sync.Mutex
	// generation counts the sandboxes made under the name: the id the
	// gateway gives each.
	generation, deletes, looks, gets int
	stopped                          bool
}

func (b *busySandboxes) Delete(ctx context.Context, workspace, name string, options ...client.DeleteOptions) (*client.DeletionResult, error) {
	b.mu.Lock()
	b.deletes++
	refused, replace := b.deletes <= b.pending, b.deletes == 1 && b.replaced != ""
	b.mu.Unlock()
	if replace {
		if _, err := b.SandboxInterface.Delete(ctx, workspace, name); err != nil {
			return nil, err
		}
		spec := &client.SandboxSpec{Template: &client.SandboxTemplate{Image: "box"}}
		if _, err := b.SandboxInterface.Create(ctx, workspace, name, spec, client.WithLabels(map[string]string{identity: b.replaced})); err != nil {
			return nil, err
		}
		b.mu.Lock()
		b.generation++
		b.mu.Unlock()
	}
	if refused {
		return nil, b.refusal
	}
	if b.lingers {
		return &client.DeletionResult{}, nil
	}
	return b.SandboxInterface.Delete(ctx, workspace, name, options...)
}

func (b *busySandboxes) Get(ctx context.Context, workspace, name string) (*client.Sandbox, error) {
	b.mu.Lock()
	b.gets++
	b.mu.Unlock()
	held, err := b.SandboxInterface.Get(ctx, workspace, name)
	if err != nil {
		return held, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	held.ID = fmt.Sprintf("generation-%d", b.generation)
	if b.lingers && b.deletes > 0 {
		held.Status.Phase = client.SandboxDeleting
	}
	if b.stopped && len(b.afterStop) > 0 {
		held.Status.Phase = b.afterStop[min(b.looks, len(b.afterStop)-1)]
		b.looks++
	}
	return held, nil
}

// looked is how many times the sandbox was asked after.
func (b *busySandboxes) looked() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.gets
}

func (b *busySandboxes) asked() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.deletes
}

func (b *busySandboxes) Stop(ctx context.Context, workspace, name string) (*client.Sandbox, error) {
	if !b.stopTimesOut {
		return b.SandboxInterface.Stop(ctx, workspace, name)
	}
	b.mu.Lock()
	b.stopped = true
	b.mu.Unlock()
	return nil, &types.StatusError{Code: types.ErrorInternal, Message: "stop sandbox failed: timeout after 50s"}
}

// stillPending is what OpenShell 0.1.10 refuses a delete with while an
// operation of its compute driver on the sandbox is under way.
var stillPending = &types.StatusError{Code: types.ErrorConflict, GRPCCode: 9, Message: "previous driver operation is still pending; retry and deletion are blocked"}

// madeAtBusy is a sandbox the driver made at a busy gateway.
func madeAtBusy(t *testing.T, sandboxes *busySandboxes) (*Driver, driver.Sandbox, *fake.Client) {
	t.Helper()
	held := fake.NewClient()
	sandboxes.SandboxInterface = held.Sandboxes()
	d := overHeld(t, busyGateway{ClientInterface: held, sandboxes: sandboxes})
	record := driver.Sandbox{ID: "sbx-busy", Image: "box", Egress: driver.Egress{Block: true}}
	if _, err := d.Apply(t.Context(), record); err != nil {
		t.Fatal(err)
	}
	return d, record, held
}

// A sandbox the gateway refuses to end while an operation of it is
// still pending, as one whose making was given up, is ended once the
// gateway takes the delete, and not left running to no one. The
// controls: a delete refused otherwise is said as failed at once; one
// refused for as long as Delete is let ask fails saying so, having
// asked again; and one made in the sandbox's place between two asks,
// of another id or of the same, is not ended.
func TestASandboxTheGatewayIsStillMakingIsEndedOnceItCanBe(t *testing.T) {
	sandboxes := &busySandboxes{pending: 3, refusal: stillPending}
	d, record, _ := madeAtBusy(t, sandboxes)
	if err := d.Delete(t.Context(), record.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := d.Observe(t.Context(), record.ID); !errors.Is(err, driver.ErrNotFound) {
		t.Errorf("after Delete it is there: %v", err)
	}
	if got := sandboxes.asked(); got != 4 {
		t.Errorf("the gateway was asked to delete it %d times, want 4", got)
	}

	t.Run("refused otherwise", func(t *testing.T) {
		sandboxes := &busySandboxes{pending: 1, refusal: &types.StatusError{Code: types.ErrorInternal, Message: "the test's gateway failed"}}
		d, record, _ := madeAtBusy(t, sandboxes)
		if err := d.Delete(t.Context(), record.ID); err == nil {
			t.Fatal("a delete the gateway failed was said to have ended it")
		}
		if got := sandboxes.asked(); got != 1 {
			t.Errorf("the gateway was asked to delete it %d times, want 1", got)
		}
	})

	t.Run("refused for as long as it is asked", func(t *testing.T) {
		sandboxes := &busySandboxes{pending: 1 << 30, refusal: stillPending}
		d, record, _ := madeAtBusy(t, sandboxes)
		ctx, stop := context.WithTimeout(t.Context(), time.Second)
		defer stop()
		err := d.Delete(ctx, record.ID)
		if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, stillPending) {
			t.Errorf("Delete: %v, want its deadline and the gateway's last refusal", err)
		}
		if got := sandboxes.asked(); got < 2 {
			t.Errorf("the gateway was asked to delete it %d times, want it asked again", got)
		}
		if _, err := d.Observe(t.Context(), record.ID); err != nil {
			t.Errorf("the sandbox the gateway kept is not there: %v", err)
		}
	})

	for name, id := range map[string]string{"replaced by another's": "sbx-another", "replaced under its own id": "sbx-busy"} {
		t.Run(name, func(t *testing.T) {
			sandboxes := &busySandboxes{pending: 1, refusal: stillPending, replaced: id}
			d, record, held := madeAtBusy(t, sandboxes)
			if err := d.Delete(t.Context(), record.ID); err != nil {
				t.Fatalf("Delete: %v", err)
			}
			if got := sandboxes.asked(); got != 1 {
				t.Errorf("the gateway was asked to delete %d times, want 1", got)
			}
			if _, err := held.Sandboxes().Get(t.Context(), "default", named(record.ID)); err != nil {
				t.Errorf("the sandbox made in its place was ended: %v", err)
			}
		})
	}
}

// A pause whose stop the gateway answered with an error, its compute
// driver not done in the gateway's time, is followed while the gateway
// holds the sandbox stopping, and is paused once it holds it stopped.
// The controls: one held stopping for as long as the pause is waited
// for, one that comes to be in error, and one the gateway did not stop,
// are each said as failed, never paused.
func TestAPauseTheGatewayStoppedThoughItAnsweredOtherwiseIsPaused(t *testing.T) {
	stopping, stopped := client.SandboxStopping, client.SandboxStopped
	for name, c := range map[string]struct {
		after  []client.SandboxPhase
		paused bool
	}{
		"stopped then":           {after: []client.SandboxPhase{stopped}, paused: true},
		"stopping, then stopped": {after: []client.SandboxPhase{stopping, stopping, stopped}, paused: true},
		"stopping for good":      {after: []client.SandboxPhase{stopping}},
		"stopping, then failed":  {after: []client.SandboxPhase{stopping, client.SandboxError}},
		"not stopped":            {},
	} {
		t.Run(name, func(t *testing.T) {
			d, record, _ := madeAtBusy(t, &busySandboxes{stopTimesOut: true, afterStop: c.after})
			record.Paused = true
			ctx, stop := context.WithTimeout(t.Context(), 2*time.Second)
			defer stop()
			now, err := d.Apply(ctx, record)
			if c.paused && (err != nil || now.State != driver.Paused) {
				t.Errorf("paused: %v (%v), want it paused", now.State, err)
			}
			if !c.paused && err == nil {
				t.Errorf("a pause the gateway did not stop was answered %v and no error", now.State)
			}
		})
	}
}

// A sandbox the gateway took the delete of and holds all the same, as
// OpenShell holds one ending for good, is asked after less and less
// often while Delete waits for it to go: over three seconds, a handful
// of times, where asking every tenth of a second would be thirty, and a
// control plane that ends it again every minute would keep the gateway
// answering ten times a second for ever. The control is a sandbox the
// gateway ends at once, which Delete asks after twice, before its delete
// and once after, and finds gone.
func TestASandboxTheGatewayKeepsEndingIsAskedAfterLessAndLessOften(t *testing.T) {
	sandboxes := &busySandboxes{lingers: true}
	d, record, _ := madeAtBusy(t, sandboxes)
	// Given up on after three seconds, and not by a deadline, near which
	// Delete asks as often as at first.
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	time.AfterFunc(3*time.Second, stop)
	if err := d.Delete(ctx, record.ID); !errors.Is(err, context.Canceled) {
		t.Fatalf("Delete of a sandbox the gateway kept: %v, want it given up on", err)
	}
	if got := sandboxes.looked(); got > 10 {
		t.Errorf("a sandbox the gateway kept ending was asked after %d times in three seconds, want ten at most", got)
	}

	control := &busySandboxes{}
	d, record, _ = madeAtBusy(t, control)
	before := control.looked()
	if err := d.Delete(t.Context(), record.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if got := control.looked() - before; got != 2 {
		t.Errorf("a sandbox the gateway ended at once was asked after %d times, want twice: before its delete and once after", got)
	}
}

// A sandbox the gateway has held ending for longer than it takes to end
// one, as OpenShell can hold one whose compute driver's delete failed, is
// not asked to end again, which the gateway takes at once and ends it no
// sooner for: Delete waits a while asking nothing, looks once more, and
// says it ending, so that whoever deletes it, asking again at once, asks
// the gateway twice a while and not for a minute each time. The control
// is a sandbox held ending for less, asked to end again and waited for.
// Once the gateway holds it no more, the driver keeps nothing of it.
func TestASandboxTheGatewayHasHeldEndingLongIsNotAskedToEndAgain(t *testing.T) {
	for _, forGood := range []time.Duration{time.Millisecond, time.Hour} {
		sandboxes := &busySandboxes{lingers: true}
		d, record, held := madeAtBusy(t, sandboxes)
		d.forGood, d.idleForGood = forGood, 200*time.Millisecond
		// The first Delete is taken and then held: given up on after a
		// moment, as whoever deletes it gives up.
		ctx, stop := context.WithTimeout(t.Context(), 300*time.Millisecond)
		if err := d.Delete(ctx, record.ID); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("the first Delete of a sandbox the gateway kept: %v, want it given up on", err)
		}
		stop()
		time.Sleep(5 * time.Millisecond)
		looked, asked, began := sandboxes.looked(), sandboxes.asked(), time.Now()
		ctx, stop = context.WithTimeout(t.Context(), time.Second)
		err := d.Delete(ctx, record.ID)
		stop()
		took := time.Since(began)
		switch {
		case forGood == time.Millisecond && (!errors.Is(err, driver.ErrEnding) || sandboxes.looked()-looked != 2 || sandboxes.asked() != asked || took < d.idleForGood):
			t.Errorf("held ending long, Delete said %v after %s, asking after it %d times and to end it %d times, want it ending after %s, twice and none", err, took, sandboxes.looked()-looked, sandboxes.asked()-asked, d.idleForGood)
		case forGood == time.Hour && (!errors.Is(err, context.DeadlineExceeded) || sandboxes.asked() != asked+1):
			t.Errorf("held ending for a moment, Delete said %v, asking to end it %d times, want it waited for and asked once", err, sandboxes.asked()-asked)
		}
		// The gateway ends it at last.
		if _, err := held.Sandboxes().Delete(t.Context(), "default", named(record.ID)); err != nil {
			t.Fatal(err)
		}
		if err := d.Delete(t.Context(), record.ID); err != nil {
			t.Fatalf("Delete of a sandbox the gateway ended: %v", err)
		}
		d.mu.Lock()
		kept := len(d.endingSince)
		d.mu.Unlock()
		if kept != 0 {
			t.Errorf("the driver kept %d sandboxes it saw ending after the gateway held them no more", kept)
		}
	}
}

// A sandbox the gateway held ending long and replaced by another of its
// id while Delete waited is gone, and the driver keeps nothing of it.
func TestASandboxHeldEndingLongThatIsReplacedWhileDeleteWaitsIsGone(t *testing.T) {
	sandboxes := &busySandboxes{lingers: true}
	d, record, _ := madeAtBusy(t, sandboxes)
	d.forGood, d.idleForGood = time.Millisecond, 200*time.Millisecond
	ctx, stop := context.WithTimeout(t.Context(), 300*time.Millisecond)
	_ = d.Delete(ctx, record.ID)
	stop()
	time.Sleep(5 * time.Millisecond)
	time.AfterFunc(50*time.Millisecond, func() {
		sandboxes.mu.Lock()
		sandboxes.generation++
		sandboxes.mu.Unlock()
	})
	if err := d.Delete(t.Context(), record.ID); err != nil {
		t.Fatalf("Delete of a sandbox replaced while it waited: %v", err)
	}
	d.mu.Lock()
	kept := len(d.endingSince)
	d.mu.Unlock()
	if kept != 0 {
		t.Errorf("the driver kept %d sandboxes it saw ending after the gateway replaced them", kept)
	}
}
