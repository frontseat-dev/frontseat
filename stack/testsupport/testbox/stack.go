package testbox

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/stack"
	"github.com/frontseat-dev/frontseat/testsupport/testrun"
)

// StackVariable names the stack's image the gate built for the tests it
// runs, on the box it names by Variable.
const StackVariable = "FRONTSEAT_TEST_LOCAL_IMAGE"

// StackImage returns the stack's image the gate built, on the box it
// names by Variable. A machine with no container runtime skips the
// test; a test the gate did not run fails, saying how it is run.
func StackImage(t testing.TB) string {
	t.Helper()
	Image(t)
	image := os.Getenv(StackVariable)
	if image == "" {
		t.Fatalf("%s names no stack image: the gate builds it before the tests it runs (`mise run go:test -- ...`)", StackVariable)
	}
	return image
}

// Stack starts the local stack as one container of the gate's image, as
// the stack starts it (stack.Container), publishing nothing, so that it
// runs beside whatever stack this machine runs; and returns its name,
// which reaches it (docker exec, --network container:<name>). The
// container and its volume are the test's own: named by an id no other
// run draws (testrun.ID), outside the shared stack's names, labelled
// with this run (testrun.Label) for a run that was killed to be found
// by, and removed when the test ends, a minute before the test
// program's deadline, or when the program is interrupted (owned).
func Stack(t testing.TB) string {
	t.Helper()
	image := StackImage(t)
	o := own(t, testrun.ID(t, "frontseat-test-stack"))
	o.made(t, func() {
		if out, err := exec.Command("docker", "volume", "create", "--label", testrun.Label+"="+testrun.This(), o.name).CombinedOutput(); err != nil {
			t.Fatalf("making the test's stack's volume: %v: %s", err, out)
		}
		started(t, o.name, image)
	})
	return o.name
}

// Anew makes the container of a stack a test started (Stack) anew, on
// the volume it had, as the stack is brought up again: the container
// that was there is removed first, and what it kept on its volume is
// what the new one finds. The container is the test's own, by the name
// Stack gave it.
func Anew(t testing.TB, name string) {
	t.Helper()
	image := StackImage(t)
	ownedMu.Lock()
	o := owned[name]
	ownedMu.Unlock()
	if o == nil {
		t.Fatalf("%s is no stack this program started and has not removed", name)
	}
	o.made(t, func() { started(t, name, image) })
}

// containerEnds and volumeEnds are how long a test's stack is given to
// be removed, its container and then its volume, where the runtime is
// slow to; beforeDeadline is how long before the test program's
// deadline it is removed: a stack is removed in seconds.
const (
	containerEnds  = 3 * time.Minute
	volumeEnds     = 2 * time.Minute
	beforeDeadline = time.Minute
)

// ownedStack is a test's stack, which is made and removed one at a
// time: once its removal has begun, nothing more is made of it, and a
// removal waits for what is being made to be made.
type ownedStack struct {
	name string
	mu   sync.Mutex
	// ended is whether its removal has begun, and gone whether it was
	// removed whole.
	ended, gone bool
}

// owned is every test's stack this program started and whose test has
// not ended, by its name; interrupted is whether the program was
// interrupted, from when no stack is started.
var (
	ownedMu     sync.Mutex
	owned       = map[string]*ownedStack{}
	interrupted bool
	caught      sync.Once
)

// own takes a test's stack of a name for the test's own, before
// anything of it is made, and removes it: when the test ends; a minute
// before the test program's deadline (go test -timeout), past which the
// program ends with no cleanup run; and when the program is interrupted
// (SIGINT, SIGTERM), which ends it so too. A program killed outright
// leaves its stack, found by its label. Removed before the deadline,
// the stack is gone from under a test that had a minute left: the
// test's own time is the program's, less that minute.
func own(t testing.TB, name string) *ownedStack {
	t.Helper()
	// A stack made within the minute before the deadline could not be
	// removed before it, and is not made.
	var deadline time.Time
	if timed, ok := t.(interface{ Deadline() (time.Time, bool) }); ok {
		deadline, _ = timed.Deadline()
	}
	if !deadline.IsZero() && time.Until(deadline) <= beforeDeadline {
		t.Fatalf("the test program's deadline is %s away, within the %s a stack is removed before it: no stack is started", time.Until(deadline).Round(time.Second), beforeDeadline)
	}
	o := &ownedStack{name: name}
	ownedMu.Lock()
	if interrupted {
		ownedMu.Unlock()
		t.Fatal("the test program was interrupted: no stack is started")
	}
	owned[name] = o
	ownedMu.Unlock()
	caught.Do(catch)
	t.Cleanup(func() {
		if err := o.remove(); err != nil {
			t.Error(err)
		}
		ownedMu.Lock()
		delete(owned, name)
		ownedMu.Unlock()
	})
	if !deadline.IsZero() {
		timer := time.AfterFunc(time.Until(deadline)-beforeDeadline, func() {
			_, _ = fmt.Fprintf(os.Stderr, "the test program's deadline is %s away: removing the test's stack %s\n", beforeDeadline, name)
			if err := o.remove(); err != nil {
				_, _ = fmt.Fprintln(os.Stderr, err)
			}
		})
		t.Cleanup(func() { timer.Stop() })
	}
	return o
}

// made makes what making makes of the stack, where its removal has not
// begun, and fails the test where it has.
func (o *ownedStack) made(t testing.TB, making func()) {
	t.Helper()
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.ended {
		t.Fatalf("the test's stack %s was removed, before the test program's deadline or as it was interrupted: nothing more is made of it", o.name)
	}
	making()
}

// remove removes the stack, once whole: asked again after it failed,
// it tries again.
func (o *ownedStack) remove() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.ended = true
	if o.gone {
		return nil
	}
	err := removed(o.name)
	o.gone = err == nil
	return err
}

// catch removes every test's stack this program has not yet removed
// when the program is interrupted, and then ends it as the signal ends
// a program. A second signal ends it at once. A signal the program was
// started ignoring, as a shell starts a job in the background with
// SIGINT, it goes on ignoring: it ends nothing, and removes nothing.
func catch() {
	var ending []os.Signal
	for _, each := range []os.Signal{os.Interrupt, syscall.SIGTERM} {
		if !signal.Ignored(each) {
			ending = append(ending, each)
		}
	}
	if len(ending) == 0 {
		return
	}
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, ending...)
	go func() {
		got := <-signals
		// This program asks for the signal no more: where nothing else
		// does, a second ends it at once, and so does the one sent
		// again below.
		signal.Stop(signals)
		ownedMu.Lock()
		interrupted = true
		stacks := slices.Collect(maps.Values(owned))
		ownedMu.Unlock()
		var removals sync.WaitGroup
		for _, o := range stacks {
			removals.Go(func() {
				if err := o.remove(); err != nil {
					_, _ = fmt.Fprintln(os.Stderr, err)
				}
			})
		}
		removals.Wait()
		if self, err := os.FindProcess(os.Getpid()); err == nil {
			_ = self.Signal(got)
		}
	}()
}

// removed removes a test's stack: its container, then its volume. Each
// is the test's own to delete: the test made it, under a name of an id
// no other run draws (testrun.ID), and nothing else is removed by that
// name. Each is given its own time, so that a container slow to end
// does not leave its volume, which the container holds until the
// runtime has ended it, perhaps after Remove gave up: the volume is
// asked for again until it is gone.
func removed(own string) error {
	ctx, cancel := context.WithTimeout(context.Background(), containerEnds)
	defer cancel()
	var failed []error
	if err := (stack.Stack{}).Remove(ctx, own); err != nil {
		failed = append(failed, fmt.Errorf("removing the test's stack's container: %w", err))
	}
	ctx, cancel = context.WithTimeout(context.Background(), volumeEnds)
	defer cancel()
	for {
		out, err := exec.CommandContext(ctx, "docker", "volume", "ls", "--quiet", "--filter", "name="+own).Output()
		if err == nil && !slices.Contains(strings.Fields(string(out)), own) {
			break
		}
		if err == nil {
			if out, err = exec.CommandContext(ctx, "docker", "volume", "rm", own).CombinedOutput(); err == nil {
				break
			}
			err = fmt.Errorf("%w: %s", err, out)
		}
		select {
		case <-ctx.Done():
			return errors.Join(append(failed, fmt.Errorf("removing the test's stack's volume %s: %w (docker volume ls --filter label=%s)", own, err, testrun.Label))...)
		case <-time.After(time.Second):
		}
	}
	return errors.Join(failed...)
}

// started removes the container of a test's stack where it is there,
// and starts it of an image on the volume of its name.
func started(t testing.TB, own, image string) {
	t.Helper()
	profile, err := stack.Profile(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := (stack.Stack{}).Remove(context.Background(), own); err != nil {
		t.Fatalf("removing the test's stack's container: %v", err)
	}
	c := stack.Container{Name: own, Image: image, Volume: own, Labels: map[string]string{testrun.Label: testrun.This()}}
	if out, err := exec.Command("docker", c.Arguments(profile)...).CombinedOutput(); err != nil {
		t.Fatalf("starting the stack's container: %v\n%s", err, out)
	}
}
