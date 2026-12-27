package service

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"testing"

	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/tools/toolstest"
	"github.com/frontseat-dev/frontseat/internal/testing/commits"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

// keptGrid is a grid that keeps what it ran, by the action as it was
// sent, and answers an action it kept from that, unless it is sent
// fresh; it notes, by label, whether each action it ran was sent fresh.
type keptGrid struct {
	leaving
	mu   *sync.Mutex
	kept map[string]bool
	ran  map[string][]bool
}

// Key is what the grid knows an action by.
func (k keptGrid) Key(_ context.Context, action execution.Action) (string, error) {
	return fmt.Sprint(action.Label, action.Arguments, action.Environment, action.Outputs), nil
}

// Prepare implements execution.Preparing: the daemon remembers what the grid
// answered by the action's key.
func (k keptGrid) Prepare(ctx context.Context, action execution.Action) (execution.Prepared, error) {
	return keyed(ctx, k, k.Key, action)
}

// keyed is an action made ready for an executor that knows it by key,
// to be answered by that executor as it is.
func keyed(ctx context.Context, executor execution.Executor, key func(context.Context, execution.Action) (string, error), action execution.Action) (execution.Prepared, error) {
	known, err := key(ctx, action)
	return execution.Prepared{Key: known, Execute: func(ctx context.Context) (execution.Result, error) { return executor.Execute(ctx, action) }}, err
}

func (k keptGrid) Execute(ctx context.Context, action execution.Action) (execution.Result, error) {
	if installs(action) || toolstest.Asks(action) {
		return k.leaving.Execute(ctx, action)
	}
	key, _ := k.Key(ctx, action)
	k.mu.Lock()
	kept := k.kept[key] && !action.Fresh
	if !kept {
		k.kept[key] = true
		k.ran[action.Label] = append(k.ran[action.Label], action.Fresh)
	}
	k.mu.Unlock()
	result, err := k.leaving.Execute(ctx, action)
	result.Cached = kept
	return result, err
}

// sent is, by label, whether each run of an action was sent fresh.
func (k keptGrid) sent(label string) []bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	return slices.Clone(k.ran[label])
}

// A release runs the actions that carry its version and those that
// package what it ships, whatever was kept of them: neither what the
// daemon remembers nor what the grid kept answers them, and each is
// sent to the grid to be run fresh. A package that a build for
// production built before, as the same action, is run again for the
// release. The control is a second build for production, which no
// worker runs anything for, the daemon remembering what the first was
// answered; and the release's action that neither carries its version
// nor packages it, which is answered from what was kept, as is the
// package of another component, which the release holds at its release
// and so does not move, that would be fresh were it moved; what of it
// carries its version is run again, told that release, and not fresh.
func TestAReleaseRunsItsVersionedAndPackagingActionsWhateverWasKept(t *testing.T) {
	t.Parallel()
	grid := keptGrid{mu: &sync.Mutex{}, kept: map[string]bool{}, ran: map[string][]bool{}}
	c, clone := releasingClients(t, grid, "release/1.0", func(remote string) {
		// greet's bundle reads what log packages and the version it
		// carries, so that a release of greet alone builds log's actions
		// too, a unit it does not move.
		for name, more := range map[string][2]string{"greet": {"  dependsOn: [component:default/log]\n", "      bundle:\n        command: [tool, bundle]\n        inputs: [\"//log:custom.pack\", \"//log:custom.says\"]\n        outputs: [out/bundle]\n"}, "log": {}} {
			write(t, remote, name+"/catalog-info.yaml", "apiVersion: backstage.io/v1alpha1\nkind: Component\nmetadata:\n  name: "+name+"\nspec:\n  type: library\n  lifecycle: production\n  owner: team\n"+more[0]+"  frontseat:\n    actions:\n      pack:\n        command: [tool, pack]\n        outputs: [out/"+name+".tgz]\n        kind: package\n      says:\n        command: [echo, \"{frontseat.version}\"]\n        outputs: [out/says.txt]\n        versioned: true\n      notes:\n        command: [tool, notes]\n        outputs: [out/notes.txt]\n"+more[1])
		}
	})
	const pack, says, notes = "//services/greet:custom.pack", "//services/greet:custom.says", "//services/greet:custom.notes"
	// log's, which a release of greet alone does not move.
	const logPack, logSays = "//services/log:custom.pack", "//services/log:custom.says"
	production := func(when string) {
		t.Helper()
		if ended := wait(t, c.builds, createAs(t, c.builds, typev1.Profile_PROFILE_PRODUCTION).GetId()); ended.GetExitCode() != buildv1.ExitCode_EXIT_CODE_SUCCESS {
			t.Fatalf("%s: a build for production ended %s: %s", when, ended.GetExitCode(), ended.GetFailure())
		}
	}
	production("first")
	for _, label := range []string{pack, says, notes, logPack, logSays} {
		if got := grid.sent(label); !slices.Equal(got, []bool{false}) {
			t.Fatalf("the first build for production sent %s %v (fresh, each time), want once and not fresh", label, got)
		}
	}
	// The control: built again, nothing is run again.
	production("again")
	for _, label := range []string{pack, says, notes, logPack, logSays} {
		if got := grid.sent(label); !slices.Equal(got, []bool{false}) {
			t.Errorf("the control: a second build for production had %s run again (%v), want it answered from what was kept", label, got)
		}
	}

	// log is released where the release is planned: what greet is
	// built with is that release.
	commits.Git(t, clone, "tag", "log/v1.0.0")
	s := &releaseService{Daemon: c.daemon}
	if release := releaseEnded(t, s, releaseBegun(t, s, "greet").GetId()); release.GetState() != buildv1.Release_STATE_SUCCEEDED || tagsOf(t, clone) != "greet/v1.0.0 log/v1.0.0" {
		t.Fatalf("the release ended %v (%s), the clone's tags %q", release.GetState(), release.GetFailure(), tagsOf(t, clone))
	}
	for _, label := range []string{pack, says} {
		if got := grid.sent(label); !slices.Equal(got, []bool{false, true}) {
			t.Errorf("the release sent %s %v (fresh, each time), want it run again, fresh, though the same action was kept", label, got)
		}
	}
	if got := grid.sent(notes); !slices.Equal(got, []bool{false}) {
		t.Errorf("the control: the release had %s, which neither carries its version nor packages it, run again (%v), want it answered from what was kept", notes, got)
	}
	if got := grid.sent(logPack); !slices.Equal(got, []bool{false}) {
		t.Errorf("the control: the release of greet had %s, of log, which it does not move, run again (%v), want it answered from what was kept: only a unit the release moves is built fresh", logPack, got)
	}
	if got := grid.sent(logSays); !slices.Equal(got, []bool{false, false}) {
		t.Errorf("the release of greet had %s, of log, which it holds at its release, sent %v, want it run again, told that release, and not fresh", logSays, got)
	}
}
