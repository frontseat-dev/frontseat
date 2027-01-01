package tools_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/tools"
	"github.com/frontseat-dev/frontseat/build/execution/tools/toolstest"
	"github.com/frontseat-dev/frontseat/internal/testing/testpins"
)

// counting is a grid that installs at once and counts how often it is
// asked for the environment of the tools, holding each answer a moment,
// so that actions asking at once overlap, unless it is given up on.
type counting struct {
	installing
	asked atomic.Int32
}

func (c *counting) Execute(ctx context.Context, action execution.Action) (execution.Result, error) {
	if action.SharedSetup != toolstest.Asks(action) {
		return execution.Result{}, errors.New("only the shared environment request should have setup priority")
	}
	if toolstest.Asks(action) {
		c.asked.Add(1)
		// As a grid does, it gives up on what is given up on.
		select {
		case <-time.After(50 * time.Millisecond):
		case <-ctx.Done():
			return execution.Result{}, ctx.Err()
		}
	}
	return c.installing.Execute(ctx, action)
}

// abandoned is a grid that holds the first ask for the environment of
// the tools until it is given up on, closing held once it is asked and
// gaveUp once it has given up, and answers every ask after it at once,
// counting them all. It answers the first by no time of its own: an
// answer that came first would leave nothing to give up. Where it is
// never given up on, it lets go when the test ends (ended).
type abandoned struct {
	installing
	asked        atomic.Int32
	held, gaveUp chan struct{}
	ended        <-chan struct{}
}

func (a *abandoned) Execute(ctx context.Context, action execution.Action) (execution.Result, error) {
	if toolstest.Asks(action) && a.asked.Add(1) == 1 {
		close(a.held)
		select {
		case <-ctx.Done():
			close(a.gaveUp)
			return execution.Result{}, ctx.Err()
		case <-a.ended:
			return execution.Result{}, errors.New("the test ended with the ask held")
		}
	}
	return a.installing.Execute(ctx, action)
}

// awaited returns what comes on a channel, and fails the test where
// nothing has come within the time given what is not to wait (within):
// it waits for the event, and the time is a ceiling that fails one that
// never comes.
func awaited[T any](t *testing.T, what string, come <-chan T) T {
	t.Helper()
	var got T
	select {
	case got = <-come:
	case <-time.After(within):
		t.Fatalf("%s: not within %s", what, within)
	}
	return got
}

// Actions of a run that ask at once for the environment of the same
// tools wait for one answer, and the grid is asked once; another tool
// set is asked of its own.
func TestActionsThatAskAtOnceAreGivenOneEnvironment(t *testing.T) {
	grid := &counting{}
	_, p, action := pinnedGo(t, grid)
	var joined sync.WaitGroup
	for range 50 {
		joined.Go(func() {
			if _, err := p.Use(context.Background(), action, "repo", []string{"go"}, false, nil); err != nil {
				t.Error(err)
			}
		})
	}
	joined.Wait()
	if asked := grid.asked.Load(); asked != 1 {
		t.Errorf("50 actions asking at once asked the grid %d times; want once", asked)
	}
	if _, err := p.Use(context.Background(), action, "repo", nil, false, nil); err != nil {
		t.Fatal(err)
	}
	if asked := grid.asked.Load(); asked != 2 {
		t.Errorf("an action of no tool asked the grid %d times in all; want its own once more", asked)
	}
}

// An action that gives up waiting for the environment of its tools does
// not take it from another waiting for the same: the other is answered,
// the grid is asked once, and the one that gave up is told so.
func TestAnActionThatGivesUpWaitingTakesTheEnvironmentFromNoOther(t *testing.T) {
	grid := &counting{}
	root, p, action := pinnedGo(t, grid)
	synctest.Test(t, func(t *testing.T) {
		// Open the transaction inside the bubble so its cancellation channel
		// belongs to the same clock as the two callers and the grid.
		defer p.Join()
		installedGo(t, p, root)
		impatient, giveUp := context.WithCancel(context.Background())
		var joined sync.WaitGroup
		var gaveUp, waited error
		joined.Go(func() { _, gaveUp = p.Use(impatient, action, "repo", []string{"go"}, false, nil) })
		synctest.Wait()
		joined.Go(func() { _, waited = p.Use(context.Background(), action, "repo", []string{"go"}, false, nil) })
		// Both callers must be waiting before cancellation. The fake grid's
		// timer advances only once this goroutine blocks too.
		synctest.Wait()
		giveUp()
		joined.Wait()
		if !errors.Is(gaveUp, context.Canceled) {
			t.Errorf("the action that gave up was told %v, want that it was cancelled", gaveUp)
		}
		if waited != nil {
			t.Errorf("the action that waited was told %v", waited)
		}
		if asked := grid.asked.Load(); asked != 1 {
			t.Errorf("the grid was asked %d times, want once", asked)
		}
	})
}

// An action that comes as the environment of its tools is being given
// to those that asked is given it too, and does not ask again: the grid
// is asked once, however the actions of a run fall about the answer.
func TestAnActionThatComesAsTheEnvironmentIsGivenDoesNotAskAgain(t *testing.T) {
	for trial := range 20 {
		grid := &counting{}
		root, p, action := pinnedGo(t, grid)
		installedGo(t, p, root)
		var joined sync.WaitGroup
		for n := range 200 {
			// Spread about the moment the answer comes, 50ms in.
			after := 40*time.Millisecond + time.Duration(n)*100*time.Microsecond
			joined.Go(func() {
				time.Sleep(after)
				if _, err := p.Use(context.Background(), action, "repo", []string{"go"}, false, nil); err != nil {
					t.Error(err)
				}
			})
		}
		go func() { _, _ = p.Use(context.Background(), action, "repo", []string{"go"}, false, nil) }()
		joined.Wait()
		if asked := grid.asked.Load(); asked != 1 {
			t.Fatalf("trial %d: the grid was asked %d times, want once", trial, asked)
		}
	}
}

// Asking stops when none waits for the answer: the grid is told to give
// up, nothing is kept of it, and an action that asks later asks anew and
// is answered. The action gives up once the grid holds its ask, and
// each step waits for the one before it, so that no answer of the grid
// comes before the giving up, however slow the machine.
func TestAskingForAnEnvironmentNoneWaitsForStops(t *testing.T) {
	grid := &abandoned{held: make(chan struct{}), gaveUp: make(chan struct{}), ended: t.Context().Done()}
	root, p, action := pinnedGo(t, grid)
	// Whatever asks the grid has returned before the test's files go.
	t.Cleanup(p.Join)
	installedGo(t, p, root)
	impatient, giveUp := context.WithCancel(context.Background())
	defer giveUp()
	told := make(chan error, 1)
	go func() {
		_, err := p.Use(impatient, action, "repo", []string{"go"}, false, nil)
		told <- err
	}()
	awaited(t, "the grid was never asked for the environment", grid.held)
	giveUp()
	if err := awaited(t, "the action that gave up was not told so", told); !errors.Is(err, context.Canceled) {
		t.Fatalf("the action that gave up was told %v", err)
	}
	awaited(t, "the grid was never told to give up: the asking goes on with none waiting for it", grid.gaveUp)
	later, done := context.WithTimeout(context.Background(), within)
	defer done()
	if _, err := p.Use(later, action, "repo", []string{"go"}, false, nil); err != nil {
		t.Fatalf("an action that asked later was told %v", err)
	}
	if asked := grid.asked.Load(); asked != 2 {
		t.Errorf("the grid was asked %d times, want once for each", asked)
	}
}

// holding is a grid that answers what mise is asked at once, and holds
// the install of Go until it is let go or given up on, counting the
// installs of Go it was asked for, and failing them while it refuses.
type holding struct {
	installing
	installs, gaveUp atomic.Int32
	refuse           atomic.Bool
	started          chan struct{}
	let              chan struct{}
}

func (h *holding) Execute(ctx context.Context, action execution.Action) (execution.Result, error) {
	if strings.HasPrefix(action.Label, "mise install go") || strings.HasPrefix(action.Label, "mise install core:go") {
		if h.installs.Add(1) == 1 {
			close(h.started)
		}
		select {
		case <-h.let:
		case <-ctx.Done():
			h.gaveUp.Add(1)
			return execution.Result{}, ctx.Err()
		}
		if h.refuse.Load() {
			return execution.Result{}, errors.New("the grid could not install it")
		}
	}
	return h.installing.Execute(ctx, action)
}

// impatient asks for the Go the repository at root pins on a context it
// returns the cancelling of, and tells on the channel what it was told.
func impatient(p *tools.Provisioner, root string) (context.CancelFunc, <-chan error) {
	ctx, giveUp := context.WithCancel(context.Background())
	told := make(chan error, 1)
	go func() {
		_, _, err := p.Installed(ctx, root, nil, "repo", "go")
		told <- err
	}()
	return giveUp, told
}

// within is how long what is not to wait for an install is given.
const within = 5 * time.Second

// answered fails the test where what was begun has not answered in time,
// or answered with an error.
func answered(t *testing.T, what string, begun func() error) {
	t.Helper()
	told := make(chan error, 1)
	go func() { told <- begun() }()
	select {
	case err := <-told:
		if err != nil {
			t.Errorf("%s was told %v", what, err)
		}
	case <-time.After(within):
		t.Errorf("%s waited for the install of a tool it does not use", what)
	}
}

// While one tool is installed on the grid, which may take minutes,
// another tool of the repository is installed and an action of no tool
// is given its environment: neither waits for an install it does not
// use. Actions that need the tool being installed wait for that one
// install, and are given it once.
func TestAnInstallOfOneToolHoldsUpNoOther(t *testing.T) {
	grid := &holding{started: make(chan struct{}), let: make(chan struct{})}
	root, p, action := pinnedGo(t, grid)
	testpins.Node(t, root+"/repo")
	var installs sync.WaitGroup
	for range 3 {
		installs.Go(func() { installedGo(t, p, root) })
	}
	<-grid.started

	answered(t, "the install of another tool", func() error {
		_, _, err := p.Installed(context.Background(), root, nil, "repo", "node")
		return err
	})
	answered(t, "an action of no tool", func() error {
		_, err := p.Use(context.Background(), action, "repo", nil, false, nil)
		return err
	})

	close(grid.let)
	installs.Wait()
	if n := grid.installs.Load(); n != 1 {
		t.Errorf("three actions that need one tool at once installed it %d times; want once", n)
	}
}

// An action that gives up waiting for the install of its tool is told
// so at once, and takes the install from no other that waits for it.
func TestAnActionThatGivesUpWaitingForAnInstallIsToldSo(t *testing.T) {
	grid := &holding{started: make(chan struct{}), let: make(chan struct{})}
	root, p, _ := pinnedGo(t, grid)
	var waiting sync.WaitGroup
	waiting.Go(func() { installedGo(t, p, root) })
	<-grid.started
	giveUp, gaveUp := impatient(p, root)
	time.Sleep(10 * time.Millisecond)
	giveUp()

	select {
	case err := <-gaveUp:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("the action that gave up was told %v, want that it was cancelled", err)
		}
	case <-time.After(within):
		t.Error("the action that gave up went on waiting for the install")
	}
	if n := grid.gaveUp.Load(); n != 0 {
		t.Errorf("the install another waits for was given up on %d times", n)
	}
	close(grid.let)
	waiting.Wait()
	if n := grid.installs.Load(); n != 1 {
		t.Errorf("the tool was installed %d times; want once", n)
	}
}

// An install that failed is not kept: the next action that needs the
// tool has it installed again, and is given it.
func TestAnInstallThatFailedIsNotKept(t *testing.T) {
	grid := &holding{started: make(chan struct{}), let: make(chan struct{})}
	root, p, _ := pinnedGo(t, grid)
	close(grid.let)
	grid.refuse.Store(true)
	if _, _, err := p.Installed(context.Background(), root, nil, "repo", "go"); err == nil {
		t.Fatal("an install the grid failed was given")
	}
	grid.refuse.Store(false)
	installedGo(t, p, root)
	if n := grid.installs.Load(); n != 2 {
		t.Errorf("the tool was installed %d times; want again after it failed", n)
	}
}

// An install none waits for any more is stopped: the grid is told to
// give up, and the next action that needs the tool installs it anew.
func TestAnInstallNoneWaitsForIsStopped(t *testing.T) {
	grid := &holding{started: make(chan struct{}), let: make(chan struct{})}
	root, p, _ := pinnedGo(t, grid)
	giveUp, gaveUp := impatient(p, root)
	<-grid.started
	giveUp()
	if err := <-gaveUp; !errors.Is(err, context.Canceled) {
		t.Fatalf("the action that gave up was told %v", err)
	}
	for begun := time.Now(); grid.gaveUp.Load() == 0; time.Sleep(time.Millisecond) {
		if time.Since(begun) > within {
			t.Fatal("the grid was never told to give up: the install goes on with none waiting for it")
		}
	}
	close(grid.let)
	installedGo(t, p, root)
	if n := grid.installs.Load(); n != 2 {
		t.Errorf("the tool was installed %d times; want anew after it was stopped", n)
	}
}

// A provisioner that is joined has stopped whatever it still had the
// grid doing: an install none waits for any more, told to stop when the
// last gave up, is still inside its call to the grid, and Join returns
// only once that call has. The control is the same install before it is
// let, which had not ended. Joined, the provisioner asks the grid
// nothing more: a tool it was not answered for is refused by name.
func TestAJoinedProvisionerHasStoppedWhatItHadTheGridDo(t *testing.T) {
	grid := toolstest.NewUnwinding()
	root, p, _ := pinnedGo(t, grid)
	giveUp, gaveUp := impatient(p, root)
	grid.Begun(t)
	giveUp()
	if err := <-gaveUp; !errors.Is(err, context.Canceled) {
		t.Fatalf("the action that gave up was told %v", err)
	}
	joined := make(chan struct{})
	go func() { p.Join(); close(joined) }()
	grid.KeepsBack(t, "the provisioner's join", joined)
	// Bounded, so that a provisioner that began the install again fails
	// this by what it says.
	bounded, cancel := context.WithTimeout(context.Background(), within)
	defer cancel()
	if _, _, err := p.Installed(bounded, root, nil, "repo", "go"); !errors.Is(err, tools.ErrEnded) {
		t.Errorf("a joined provisioner asked for a tool answered %v; want %v", err, tools.ErrEnded)
	}
}

// pinsRead is a run's files as they are on the disk, which counts how
// often the lock of a repository's pins is read. A read of it waits
// until as many as asking have read it, or a while has passed, so that
// whoever asks for a tool at once reads it at once where each reads it.
type pinsRead struct {
	asking int32
	read   atomic.Int32
	all    chan struct{}
}

func (f *pinsRead) File(string) (string, int64, bool, error) {
	return "", 0, false, errors.New("nothing but the pins is read here")
}

func (f *pinsRead) Content(at string) ([]byte, error) {
	if filepath.Base(at) == "mise.lock" {
		if f.read.Add(1) == f.asking {
			close(f.all)
		}
		select {
		case <-f.all:
		case <-time.After(200 * time.Millisecond):
		}
	}
	return os.ReadFile(at)
}

// Actions of a run that ask for one tool at once read its repository's
// pins once, as the run reads any file, and not once each: the first
// reads them while the rest wait for what it read. The control: actions
// that ask for two tools read the pins once for each.
func TestActionsThatAskForAToolAtOnceReadItsPinsOnce(t *testing.T) {
	for name, tc := range map[string]struct {
		tools []string
		reads int32
	}{
		"one tool":               {[]string{"go"}, 1},
		"the control, two tools": {[]string{"go", "node"}, 2},
	} {
		t.Run(name, func(t *testing.T) {
			root, p, _ := pinnedGo(t, installing{})
			testpins.Node(t, filepath.Join(root, "repo"))
			const asking = 8
			files := &pinsRead{asking: asking, all: make(chan struct{})}
			var actions sync.WaitGroup
			for i := range asking {
				tool := tc.tools[i%len(tc.tools)]
				actions.Go(func() {
					if _, _, err := p.Installed(context.Background(), root, files, "repo", tool); err != nil {
						t.Error(err)
					}
				})
			}
			actions.Wait()
			if got := files.read.Load(); got != tc.reads {
				t.Errorf("%d actions that asked for %v at once read the lock %d times; want %d", asking, tc.tools, got, tc.reads)
			}
		})
	}
}
