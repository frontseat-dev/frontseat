package run

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/source/sourcetest"
	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/cache"
	"github.com/frontseat-dev/frontseat/build/execution/reapi"
	"github.com/frontseat-dev/frontseat/build/execution/reapi/reapitest"
	"github.com/frontseat-dev/frontseat/build/execution/tools"
	"github.com/frontseat-dev/frontseat/build/execution/tools/toolstest"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
)

// overtaken is a grid one of whose actions, once made ready, is sent
// only after something has happened to a file it reads: the order in
// which a fix's change lands under an action that reads the file too.
// What the tools package asks is answered as toolstest answers it.
type overtaken struct {
	*reapi.Grid
	tools toolstest.Configured
	// label is the action, then what is done once it is first made
	// ready, and happened is closed once it may be sent.
	label    string
	then     func()
	happened <-chan struct{}

	mu sync.Mutex
	// made is each key the action was made ready under, in order.
	made []string
}

func (o *overtaken) Prepare(ctx context.Context, action execution.Action) (execution.Prepared, error) {
	if toolstest.Installs(action) || toolstest.Asks(action) {
		return execution.Prepared{Key: fmt.Sprint(action.Label, action.Arguments), Execute: func(ctx context.Context) (execution.Result, error) { return o.tools.Execute(ctx, action) }}, nil
	}
	made, err := o.Grid.Prepare(ctx, action)
	if err == nil && action.Label == o.label {
		o.mu.Lock()
		o.made = append(o.made, made.Key)
		first := len(o.made) == 1
		o.mu.Unlock()
		if first {
			if o.then != nil {
				o.then()
			}
			<-o.happened
		}
	}
	return made, err
}

func (o *overtaken) Execute(ctx context.Context, action execution.Action) (execution.Result, error) {
	made, err := o.Prepare(ctx, action)
	if err != nil {
		return execution.Result{}, err
	}
	return made.Execute(ctx)
}

// A run that fixes passes whichever of a check's fix and another action
// that reads the file the fix rewrites comes first: an action made
// ready before the run wrote its file is made ready again, as what the
// file holds now, run as that and remembered as that. Nothing is made
// ready again that no write overtook (the control), and a file written
// by anything but the run fails its action, by the file's name, as it
// did.
func TestAnActionWhoseFileItsRunRewroteIsMadeReadyAgainAndRunAsThat(t *testing.T) {
	check := plan.Action{
		Label: model.Label{Path: "app", Plugin: "custom", Name: "format"}, ProjectRoot: "app",
		Sources: []pattern.Group{{Directory: "app", Patterns: []string{"f.txt"}}},
		Declared: &pluginv1.Action{Name: "format", Kind: &pluginv1.Action_Check{Check: &pluginv1.Check{
			Fix: &pluginv1.Command{Arguments: []string{"sh", "-c", "printf 'fixed\\n' > f.txt"}}, Rewrites: []string{"f.txt"}}},
			Inputs: []*pluginv1.Input{{Kind: &pluginv1.Input_Source{Source: "f.txt"}}}, Command: &pluginv1.Command{Arguments: []string{"true"}}},
	}
	reader := plan.Action{
		Label: model.Label{Path: "app", Plugin: "custom", Name: "compile"}, ProjectRoot: "app",
		Sources:  []pattern.Group{{Directory: "app", Patterns: []string{"f.txt"}}},
		Declared: &pluginv1.Action{Name: "compile", Inputs: []*pluginv1.Input{{Kind: &pluginv1.Input_Source{Source: "f.txt"}}}, Command: &pluginv1.Command{Arguments: []string{"true"}}},
	}
	for name, c := range map[string]struct {
		// fixes is whether the run fixes, and edited whether the file is
		// written by another than the run once the reader is made ready.
		fixes, edited bool
		ends          buildv1.Outcome
		made          int
	}{
		"the control, a run that writes nothing":         {ends: buildv1.Outcome_OUTCOME_PASSED, made: 1},
		"a fix that lands once the reader is made ready": {fixes: true, ends: buildv1.Outcome_OUTCOME_PASSED, made: 2},
		"a file another than the run writes":             {edited: true, ends: buildv1.Outcome_OUTCOME_ERRORED, made: 1},
	} {
		t.Run(name, func(t *testing.T) {
			snapshot := sourcetest.Workspace(t, map[string]string{"": "."}, map[string]string{"app/f.txt": "as it is " + t.Name() + "\n"})
			served := &reapitest.Keeping{}
			dialed, err := reapi.Dial(t.Context(), reapi.Config{Address: served.Serve(t)})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { dialed.Close() })
			happened := make(chan struct{})
			var once sync.Once
			let := func() { once.Do(func() { close(happened) }) }
			grid := &overtaken{Grid: dialed, label: reader.Label.String(), happened: happened}
			kept := &cache.Remembering{Executor: grid}

			needed := []plan.Action{reader}
			switch {
			case c.fixes:
				needed = append(needed, check)
			case c.edited:
				grid.then = func() {
					if err := os.WriteFile(filepath.Join(snapshot.Root, "app", "f.txt"), []byte("written by another\n"), 0o644); err != nil {
						t.Error(err)
					}
				}
				let()
			default:
				let()
			}
			var mu sync.Mutex
			ended := map[string]*buildv1.ActionResult{}
			events := told(make(chan buildv1.Outcome, len(needed)))
			finish := events.Finished
			events.Finished = func(result *buildv1.ActionResult) {
				mu.Lock()
				ended[result.GetLabel()] = result
				mu.Unlock()
				// The fix has written by the time its check ends, however
				// it ended: the reader is held no longer.
				if result.GetLabel() == check.Label.String() {
					let()
				}
				finish(result)
			}
			events.Patched = func(string, []string) { let() }

			// The grid of the test observes nothing: the actions run at no
			// root of the grid's, and are kept by what they are given.
			shared := &tools.Shared{Executor: grid}
			defer shared.Join()
			runner := Runner{Executor: grid, Answers: kept, Tools: shared, Fix: c.fixes, Kept: t.TempDir()}
			if err := runner.Run(t.Context(), snapshot, needed, events); err != nil {
				t.Fatal(err)
			}

			got := ended[reader.Label.String()]
			if got.GetOutcome() != c.ends {
				t.Fatalf("the reader ended %v (%s); want %v", got.GetOutcome(), got.GetMessage(), c.ends)
			}
			if c.fixes && ended[check.Label.String()].GetOutcome() != buildv1.Outcome_OUTCOME_PASSED {
				t.Fatalf("the check ended %v (%s)", ended[check.Label.String()].GetOutcome(), ended[check.Label.String()].GetMessage())
			}
			if len(grid.made) != c.made {
				t.Errorf("the reader was made ready %d times, as %v; want %d", len(grid.made), grid.made, c.made)
			}
			if c.edited {
				if want := "app/f.txt"; !strings.Contains(got.GetMessage(), want) {
					t.Errorf("the reader of a file another wrote says %q; want %s named as changed", got.GetMessage(), want)
				}
				return
			}
			// What is remembered is what ran: run again, the reader as its
			// file is now is answered from what the daemon remembers, by
			// its definition, without being made ready, and the grid is
			// sent nothing.
			looked, sent, _ := served.Asked()
			again := &overtaken{Grid: dialed, label: reader.Label.String(), happened: happened}
			kept.Executor = again
			finished := make(chan buildv1.Outcome, 1)
			if err := (Runner{Executor: again, Answers: kept, Tools: shared, Kept: t.TempDir()}).Run(t.Context(), snapshot, []plan.Action{reader}, told(finished)); err != nil {
				t.Fatal(err)
			}
			if outcome := <-finished; outcome != buildv1.Outcome_OUTCOME_PASSED {
				t.Fatalf("run again, the reader ended %v", outcome)
			}
			lookedAgain, sentAgain, _ := served.Asked()
			if len(again.made) != 0 || len(sentAgain) != len(sent) || len(lookedAgain) != len(looked) {
				t.Errorf("run again the reader was made ready as %v and the grid was asked %d times more; want it answered from what was remembered of what it last ran as, %s", again.made, len(sentAgain)-len(sent)+len(lookedAgain)-len(looked), grid.made[len(grid.made)-1])
			}
		})
	}
}
