package service

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/tools/toolstest"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
)

// evicting is a grid that installs a tool anew each time it is asked
// for it, as a tree of its own, and may let go of what it installed: an
// action handed a tree it let go of is refused, as Buildbarn refuses an
// input it no longer holds (execution.ErrNotKept). It counts what it was
// asked for the tools, and keeps which tree of Go each action was handed.
type evicting struct {
	scripted

	mu sync.Mutex
	// installs and asks are how often a tool was installed and mise asked
	// for an environment.
	installs, asks int
	gone           map[string]bool
	// forever lets go of every tree it installs from now on, as soon as
	// it is installed.
	forever bool
	// together, where set, is how many actions handed what is gone are
	// held until that many are, before each is refused; reached is closed
	// once they are.
	together int
	refused  int
	reached  chan struct{}
	handed   []string
}

func (e *evicting) Execute(ctx context.Context, action execution.Action) (execution.Result, error) {
	e.mu.Lock()
	if strings.HasPrefix(action.Label, "mise install ") {
		defer e.mu.Unlock()
		e.installs++
		tree := fmt.Sprintf("%064d", e.installs)
		if e.forever {
			e.gone[tree] = true
		}
		left := map[string]execution.Held{}
		for _, output := range action.Outputs {
			left[output] = execution.Held{Digest: execution.Digest{Hash: tree, Size: 1}, Directory: true}
		}
		return execution.Result{Outputs: left}, nil
	}
	refused := false
	for at, each := range action.Held {
		refused = refused || e.gone[each.Digest.Hash]
		if strings.Contains(at, "installs/go") && !toolstest.Asks(action) {
			e.handed = append(e.handed, each.Digest.Hash)
		}
	}
	if toolstest.Asks(action) {
		e.asks++
	}
	if !refused {
		e.mu.Unlock()
		return e.scripted.Execute(ctx, action)
	}
	e.refused++
	if e.reached != nil && e.refused == e.together {
		close(e.reached)
	}
	reached := e.reached
	e.mu.Unlock()
	if reached != nil {
		select {
		case <-reached:
		case <-ctx.Done():
			return execution.Result{}, ctx.Err()
		}
	}
	return execution.Result{}, fmt.Errorf("reapi: %s: Failed to obtain input directory: the grid: %w", action.Label, execution.ErrNotKept)
}

// builtOnce is a daemon over an evicting grid that has built the module
// once, installing Go once.
func builtOnce(t *testing.T, workspace string) (*evicting, clients) {
	t.Helper()
	grid := &evicting{gone: map[string]bool{}}
	c := serve(t, grid, workspace, true)
	succeeded(t, c, create(t, c.builds))
	if installs, _, _ := grid.took(); installs != 1 {
		t.Fatalf("the first build installed Go %d times, want once", installs)
	}
	return grid, c
}

// letGo lets go of every tree installed so far.
func (e *evicting) letGo() {
	e.mu.Lock()
	defer e.mu.Unlock()
	for i := 1; i <= e.installs; i++ {
		e.gone[fmt.Sprintf("%064d", i)] = true
	}
}

// took returns how often a tool was installed and mise asked, and the
// trees of Go the actions since the last call were handed, each once.
func (e *evicting) took() (installs, asks int, trees []string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, tree := range e.handed {
		if !slices.Contains(trees, tree) {
			trees = append(trees, tree)
		}
	}
	e.handed = nil
	return e.installs, e.asks, trees
}

// The daemon keeps where the grid holds each tool from one run to the
// next, by the action that installs it, and what mise gave its actions,
// by everything it was asked with: a run in which nothing changed asks
// the grid nothing for its tools. The control is the repository's pins
// changed, which install the tool anew and ask mise again.
func TestASecondRunAsksTheGridNothingForItsTools(t *testing.T) {
	t.Parallel()
	grid := &evicting{gone: map[string]bool{}}
	workspace := oneModule(t)
	c := serve(t, grid, workspace, true)

	succeeded(t, c, create(t, c.builds))
	installs, asks, trees := grid.took()
	if installs != 1 || asks == 0 || !slices.Equal(trees, []string{fmt.Sprintf("%064d", 1)}) {
		t.Fatalf("the first run installed Go %d times, asked mise %d times and handed Go at %v; want once, at least once, and the one tree", installs, asks, trees)
	}

	succeeded(t, c, create(t, c.builds))
	again, asked, trees := grid.took()
	if again != installs || asked != asks || !slices.Equal(trees, []string{fmt.Sprintf("%064d", 1)}) {
		t.Errorf("the second run took Go to %d installs and mise to %d asks, and handed Go at %v; want %d and %d, the grid asked nothing, and Go where the first was handed it", again, asked, trees, installs, asks)
	}

	lock := filepath.Join(workspace, "mise.lock")
	pinned, err := os.ReadFile(lock)
	if err != nil {
		t.Fatal(err)
	}
	write(t, workspace, "mise.lock", strings.ReplaceAll(string(pinned), "sha256:", "sha256:0"))
	succeeded(t, c, create(t, c.builds))
	if changed, askedAgain, trees := grid.took(); changed != installs+1 || askedAgain == asked || !slices.Equal(trees, []string{fmt.Sprintf("%064d", 2)}) {
		t.Errorf("the control: once the lock changed, Go was installed %d times in all, mise asked %d times in all, and Go handed at %v; want %d, more than %d, and the tree installed anew", changed, askedAgain, trees, installs+1, asked)
	}
}

// A grid may let go of a tool between two runs. An action handed the
// tree the daemon kept is refused its input; the run lets go of what it
// kept, asks the grid where the tool is, which installs it again, and
// runs the action again, and the build passes. The control is the same
// grid letting go of nothing, where the second run asks nothing.
func TestAToolTheGridLetGoOfIsAskedForAgainAndTheBuildPasses(t *testing.T) {
	t.Parallel()
	for name, lets := range map[string]bool{"let go": true, "the control: kept": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			grid, c := builtOnce(t, oneModule(t))
			if lets {
				grid.letGo()
			}

			run := succeeded(t, c, create(t, c.builds))

			installs, _, trees := grid.took()
			want, tree := 1, fmt.Sprintf("%064d", 1)
			if lets {
				want, tree = 2, fmt.Sprintf("%064d", 2)
			}
			if installs != want || len(trees) == 0 || trees[len(trees)-1] != tree {
				t.Errorf("Go was installed %d times, and handed at %v; want %d, and last at %s", installs, trees, want, tree)
			}
			for label, action := range actions(t, c, run) {
				if action.GetOutcome() != buildv1.Outcome_OUTCOME_PASSED {
					t.Errorf("%s ended %s (%s); want it passed", label, action.GetOutcome(), action.GetMessage())
				}
			}
		})
	}
}

// A tool the grid lets go of again once it is asked for again is not
// asked for without end: a run asks once, and the build fails, saying
// what the grid let go; what the daemon kept is let go of all the same,
// so the next build asks again. The control is
// TestAToolTheGridLetGoOfIsAskedForAgainAndTheBuildPasses, the tool held
// once it is installed again.
func TestAToolTheGridLetGoOfAgainFailsTheBuildByName(t *testing.T) {
	t.Parallel()
	grid, c := builtOnce(t, oneModule(t))
	grid.mu.Lock()
	grid.forever = true
	grid.mu.Unlock()
	grid.letGo()

	run := wait(t, c.builds, create(t, c.builds).GetId())

	// Each run of the build (its evaluations, then its actions) starts
	// over once at most; this one fails in its evaluations, which are
	// one run or two.
	installs, _, _ := grid.took()
	if run.GetExitCode() == buildv1.ExitCode_EXIT_CODE_SUCCESS || installs < 2 || installs > 3 {
		t.Errorf("the run ended %s after %d installs of Go in all; want it failed after Go was asked for again once for each of its runs", run.GetExitCode(), installs)
	}
	named := strings.Contains(run.GetFailure(), "keeps nothing under that digest")
	for _, action := range actions(t, c, run) {
		named = named || action.GetOutcome() == buildv1.Outcome_OUTCOME_ERRORED && strings.Contains(action.GetMessage(), "keeps nothing under that digest")
	}
	if !named {
		t.Errorf("the run failed %q, and none of its actions is in error for what the grid let go; want it said", run.GetFailure())
	}

	// What the daemon kept is let go of though the run asks no more:
	// the next build asks the grid again, and, the grid holding what it
	// installs once more, passes.
	grid.mu.Lock()
	grid.forever = false
	grid.mu.Unlock()
	succeeded(t, c, create(t, c.builds))
	if again, _, _ := grid.took(); again != installs+1 {
		t.Errorf("the next build took Go to %d installs in all; want %d: asked for once more", again, installs+1)
	}
}

// Actions that find at once that the grid let go of the one tool they
// were handed have it installed once, not once each. The control is the
// tool held, which is not installed again.
func TestActionsThatMissOneToolAtOnceHaveItInstalledOnce(t *testing.T) {
	t.Parallel()
	// Each module asks for one graph on the configured worker.
	grid, c := builtOnce(t, twoModules(t))
	grid.mu.Lock()
	grid.together, grid.reached = 2, make(chan struct{})
	grid.mu.Unlock()
	grid.letGo()

	succeeded(t, c, create(t, c.builds))

	grid.mu.Lock()
	defer grid.mu.Unlock()
	select {
	case <-grid.reached:
	default:
		t.Fatalf("%d actions were handed the tree the grid let go of; want two at once", grid.refused)
	}
	if grid.installs != 2 {
		t.Errorf("after %d actions missed it at once, Go was installed %d times in all; want twice: once more", grid.refused, grid.installs)
	}
}

// dropping is a grid that, so many times, no longer holds something the
// module's lint was handed.
type dropping struct {
	scripted

	mu    sync.Mutex
	times int
}

func (d *dropping) Execute(ctx context.Context, action execution.Action) (execution.Result, error) {
	if action.Label == "//hello:go.lint" {
		d.mu.Lock()
		drop := d.times > 0
		d.times--
		d.mu.Unlock()
		if drop {
			return execution.Result{}, fmt.Errorf("the grid: its tools: %w", execution.ErrNotKept)
		}
	}
	return d.scripted.Execute(ctx, action)
}

// startedOver returns the run's events that say it started over, and
// the labels it planned after the last of them.
func startedOver(t *testing.T, c clients, run string) (over []*buildv1.BuildEvent_StartedOver, planned []string) {
	t.Helper()
	for _, event := range events(t, c.builds, run, 0) {
		if again := event.GetStartedOver(); again != nil {
			over, planned = append(over, again), nil
		}
		for _, action := range event.GetPlanned().GetActions() {
			planned = append(planned, action.GetLabel())
		}
	}
	return over, planned
}

// A grid may let go of what it kept while a run is under way: a tool,
// or what one action left for another. The action handed it was not run
// and has not failed. The run starts over, once: it asks the grid again
// where everything is, and the grid makes again what it let go.
func TestARunStartsOverWhenTheGridLetGoOfWhatAnActionWasHanded(t *testing.T) {
	t.Parallel()
	c := serve(t, &dropping{times: 1}, oneModule(t), true)

	run := wait(t, c.builds, create(t, c.builds).GetId())

	if run.GetExitCode() != buildv1.ExitCode_EXIT_CODE_SUCCESS || run.GetCounts().GetPassed() != 8 || run.GetCounts().GetErrored() != 0 || run.GetCounts().GetTotal() != 8 {
		t.Errorf("the run ended %s with %v; want SUCCESS, its eight actions passed and none in error", run.GetExitCode(), run.GetCounts())
	}
	over, planned := startedOver(t, c, run.GetId())
	if len(over) != 1 || over[0].GetLabel() != "//hello:go.lint" || !strings.Contains(over[0].GetReason(), "keeps nothing under that digest") {
		t.Fatalf("the run says it started over %v; want once, for the lint, with what the grid said", over)
	}
	if len(planned) != 8 {
		t.Errorf("after starting over the run planned %v; want its eight actions again", planned)
	}
	for label, action := range actions(t, c, run) {
		if action.GetOutcome() != buildv1.Outcome_OUTCOME_PASSED {
			t.Errorf("%s ended %s; want what it did after the run started over", label, action.GetOutcome())
		}
	}
}

// A grid that lets the same go again is not waited on: the run ends, and
// says why.
func TestARunStartsOverNoMoreThanOnce(t *testing.T) {
	t.Parallel()
	c := serve(t, &dropping{times: 5}, oneModule(t), true)

	run := wait(t, c.builds, create(t, c.builds).GetId())

	over, _ := startedOver(t, c, run.GetId())
	if len(over) != 1 {
		t.Errorf("the run started over %d times, want once", len(over))
	}
	lint := actions(t, c, run)["//hello:go.lint"]
	if run.GetExitCode() == buildv1.ExitCode_EXIT_CODE_SUCCESS || lint.GetOutcome() != buildv1.Outcome_OUTCOME_ERRORED || !strings.Contains(lint.GetMessage(), "keeps nothing under that digest") {
		t.Errorf("the run ended %s, its lint %s (%s); want the run not to succeed and the lint in error for what the grid let go", run.GetExitCode(), lint.GetOutcome(), lint.GetMessage())
	}
}

// forgetting is a grid that installs a tool anew each time it is asked,
// as a tree of its own, and lets go of the first once an evaluation has
// been handed it: whatever is handed that tree after is refused, as the
// grid refuses what it no longer keeps.
type forgetting struct {
	scripted

	mu        sync.Mutex
	installed int
	let       string
}

func (f *forgetting) Execute(ctx context.Context, action execution.Action) (execution.Result, error) {
	if strings.HasPrefix(action.Label, "mise install ") {
		f.mu.Lock()
		f.installed++
		tree := execution.Digest{Hash: fmt.Sprintf("%064d", f.installed), Size: 1}
		f.mu.Unlock()
		outputs := map[string]execution.Held{}
		for _, output := range action.Outputs {
			outputs[output] = execution.Held{Digest: tree, Directory: true}
		}
		return execution.Result{Outputs: outputs}, nil
	}
	first := fmt.Sprintf("%064d", 1)
	f.mu.Lock()
	handed := false
	for _, held := range action.Held {
		handed = handed || held.Digest.Hash == first
	}
	if handed && f.let == "" && listing(action) {
		f.let = first
	}
	gone := handed && f.let == first
	f.mu.Unlock()
	if gone {
		return execution.Result{}, fmt.Errorf("the grid: its tools: %w", execution.ErrNotKept)
	}
	return f.scripted.Execute(ctx, action)
}

// What a build's evaluations found the grid let go of, its actions are
// not handed: the evaluations start over and ask the grid again where the
// tool is, and the actions after them hold that answer, and so do not
// start over themselves. The control is the same grid letting go of
// nothing, where the tool is installed once for the whole build.
func TestWhatABuildsEvaluationsFoundTheGridLetGoOfItsActionsAreNotHanded(t *testing.T) {
	t.Parallel()
	for name, lets := range map[string]bool{"let go": true, "the control: kept": false} {
		t.Run(name, func(t *testing.T) {
			grid := &forgetting{}
			if !lets {
				grid.let = "nothing"
			}
			c := serve(t, grid, oneModule(t), true)
			run := succeeded(t, c, create(t, c.builds))
			if over, _ := startedOver(t, c, run.GetId()); len(over) != 0 {
				t.Errorf("the build's actions started over %v; want them handed where the tool is now", over)
			}
			want := 1
			if lets {
				want = 2
			}
			grid.mu.Lock()
			defer grid.mu.Unlock()
			if grid.installed != want {
				t.Errorf("the tool was installed %d times, want %d", grid.installed, want)
			}
		})
	}
}
