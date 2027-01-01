package stage

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/source"
	"github.com/frontseat-dev/frontseat/common/confine"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/download"
	"github.com/frontseat-dev/frontseat/build/execution/reapi/reapitest"
	"github.com/frontseat-dev/frontseat/build/execution/tools"
)

// fixedRoot is the one root an action that reaches no network runs at.
const fixedRoot = "/slot/build/action/root"

// heldAt stages action with the grid's root at root, as a program where
// it is one, and says its key, its platform and the root the confiner is
// told it runs at.
func heldAt(t *testing.T, action plan.Action, root string) (string, map[string]string, string, error) {
	t.Helper()
	snapshot := workspace(t, map[string]string{"": "."}, map[string]map[string]string{".": greeting("hello")})
	provisioner := &tools.Provisioner{Executor: installed().Executor, Platform: installed().Platform, Root: root}
	stage := Of
	if action.Declared.GetProgram() != nil {
		stage = func(ctx context.Context, snapshot *source.Snapshot, _ plan.Excerpter, action plan.Action, provisioner *tools.Provisioner, downloads download.Fetcher, left map[string]execution.Held) (execution.Action, error) {
			return Program(ctx, snapshot, nil, action, provisioner, downloads, left, nil)
		}
	}
	got, err := stage(t.Context(), snapshot, nil, action, provisioner, &fetched{}, nil)
	if err != nil {
		return "", nil, "", err
	}
	var told confine.Action
	if err := json.Unmarshal(got.Told, &told); err != nil {
		t.Fatal(err)
	}
	return reapitest.Key(t, got), got.Platform, told.Root, nil
}

// Every action that reaches no network runs at the grid's one root and
// is recorded: a Go test, one given the whole repository and one that
// names the root alike are staged on one platform, the grid's with observe=v2, which
// only the runners that run at that root and record serve, and the
// confiner is told the root, to refuse to run it anywhere else. The
// controls are what reaches the network, a fetch and a program, even
// one that names the root: each is staged on the grid's platform that
// reaches it, with no observe=v2, and the confiner is told no root.
func TestEveryActionThatReachesNoNetworkRunsAtTheRootRecorded(t *testing.T) {
	observed := greetTest("")
	observed.Declared.Inputs = append(observed.Declared.Inputs, &pluginv1.Input{Kind: &pluginv1.Input_Repository{Repository: &pluginv1.WholeRepository{}}})
	naming := greetTest("")
	naming.Declared.Command.Arguments = append(naming.Declared.Command.Arguments, "-trimpath-map="+fixedRoot+"=/_")
	held := maps.Clone(installed().Platform)
	held[execution.ObserveProperty] = execution.ObserveVersion
	held[execution.FixedRootProperty] = fixedRoot
	for name, action := range map[string]plan.Action{"a Go test": greetTest(""), "an action given the whole repository": observed, "an action that names the root": naming} {
		key, platform, told, err := heldAt(t, action, fixedRoot)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !maps.Equal(platform, held) || told != fixedRoot {
			t.Errorf("%s: its platform is %v and the confiner is told %q, want %v and the root %s", name, platform, told, held, fixedRoot)
		}
		if other, _, _, _ := heldAt(t, action, "/worker/build/action/root"); other == key {
			t.Errorf("%s at another root is the same action, and would be served what was made at the first", name)
		}
	}
	fetch := modulesFetch()
	program := greetTest("")
	program.Declared.Kind = &pluginv1.Action_Program{Program: &pluginv1.Program{}}
	program.Declared.Command.Arguments = append(program.Declared.Command.Arguments, "--data="+fixedRoot+"/data")
	for name, action := range map[string]plan.Action{"a fetch": fetch, "a program that names the root": program} {
		_, platform, told, err := heldAt(t, action, fixedRoot)
		if err != nil {
			t.Fatalf("the control, %s: %v", name, err)
		}
		if !maps.Equal(platform, execution.Reaching(installed().Platform)) || told != "" {
			t.Errorf("the control, %s: its platform is %v and the confiner is told %q, want the platform that reaches the network and no root", name, platform, told)
		}
	}
}

// A test given services runs in a build directory of its own, so two
// run at once: it is held to no root, and one whose arguments or
// environment name the root is refused by name. The control is such a
// test that names no root, staged on the services runner with no
// observe=v2 and no root told.
func TestATestGivenServicesIsHeldToNoRoot(t *testing.T) {
	served := func(argument string) plan.Action {
		action := greetTest("")
		action.Beside = &plan.Beside{Environment: map[string]string{"DATABASE_URL": "postgres://db"}}
		action.Declared.Command.Arguments = append(action.Declared.Command.Arguments, argument)
		return action
	}
	if _, _, _, err := heldAt(t, served("-coverprofile="+fixedRoot+"/cover.out"), fixedRoot); err == nil || !strings.Contains(err.Error(), fixedRoot) {
		t.Errorf("a test given services that names the root: %v, want it refused naming it", err)
	}
	_, platform, told, err := heldAt(t, served("-v"), fixedRoot)
	if err != nil {
		t.Fatalf("the control: %v", err)
	}
	if _, observed := platform[execution.ObserveProperty]; observed || told != "" {
		t.Errorf("the control: a test given services is staged on %v and told the root %q, want no observe=v2 and no root: two run at once", platform, told)
	}
}

// A test given services runs beside its own runner, which records
// nothing of what it touches: it is staged unobserved, and so kept by
// all it is given, the whole repository where it is given that. The
// control: the same test given no services is staged observed, and kept
// by what it is seen to read.
func TestATestGivenServicesIsKeptByAllItIsGiven(t *testing.T) {
	snapshot := workspace(t, map[string]string{"": "."}, map[string]map[string]string{".": greeting("hello")})
	served := greetTest("")
	served.Beside = &plan.Beside{Environment: map[string]string{"DATABASE_URL": "postgres://db"}}
	served.Declared.Inputs = append(served.Declared.Inputs, &pluginv1.Input{Kind: &pluginv1.Input_Repository{Repository: &pluginv1.WholeRepository{}}})
	staged, err := Of(t.Context(), snapshot, nil, served, rooted(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if staged.Observed {
		t.Errorf("a test given services is staged as observed, want it kept by all it is given")
	}
	alone := greetTest("")
	alone.Declared.Inputs = served.Declared.Inputs
	staged, err = Of(t.Context(), snapshot, nil, alone, rooted(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !staged.Observed || staged.Platform[execution.ObserveProperty] != execution.ObserveVersion {
		t.Errorf("the control: a test given no services is staged observed %v on %v, want observed", staged.Observed, staged.Platform)
	}
}

// A grid with no worker that sees what an action touches refuses every
// action that reaches no network, which is kept by what it is seen to
// read, by name: none is run unobserved, whatever its plugin said. The
// control: a fetch, which reaches the network and is kept by all it is
// given, is refused as the grid refused it.
func TestAGridWithNoObservingWorkerRefusesEveryOfflineActionByName(t *testing.T) {
	snapshot := workspace(t, map[string]string{"": "."}, map[string]map[string]string{".": greeting("hello")})
	refused := fmt.Errorf("Execute: %w", execution.ErrNoWorkers)
	staged, err := Of(t.Context(), snapshot, nil, greetTest(""), rooted(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if said := execution.Observable(staged, refused).Error(); !strings.Contains(said, staged.Label) || !strings.Contains(said, "no worker that sees what an action touches") {
		t.Errorf("an action that reaches no network refused for want of a worker: %q, want it named, and why", said)
	}
	fetch, err := Of(t.Context(), snapshot, nil, modulesFetch(), rooted(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if said := execution.Observable(fetch, refused); said != refused {
		t.Errorf("the control: a fetch refused for want of a worker: %v, want the grid's refusal as it is", said)
	}
}

// rooted is the grid's tools at its one root, where every action that
// reaches no network runs recorded.
func rooted() *tools.Provisioner {
	return &tools.Provisioner{Executor: installed().Executor, Platform: installed().Platform, Root: fixedRoot}
}

// Every action that reaches no network at the grid's root is staged
// observed, whatever its plugin says, and carries the platform property
// only workers that see what it touches serve; nothing of a plugin's
// chooses it. The controls are a fetch at the root and an action on a
// grid of no root, each staged unobserved.
func TestEveryActionThatReachesNoNetworkAtTheRootIsObserved(t *testing.T) {
	snapshot := workspace(t, map[string]string{"": "."}, map[string]map[string]string{".": greeting("hello")})
	got, err := Of(t.Context(), snapshot, nil, greetTest(""), rooted(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Platform["fixedRoot"] != fixedRoot {
		t.Errorf("recording worker must guarantee %q, got %v", fixedRoot, got.Platform)
	}
	if !got.Observed || got.Platform[execution.ObserveProperty] != execution.ObserveVersion {
		t.Errorf("an action at the root is staged observed %v on %v, want observed with %s=%s", got.Observed, got.Platform, execution.ObserveProperty, execution.ObserveVersion)
	}
	for name, c := range map[string]struct {
		action      plan.Action
		provisioner *tools.Provisioner
	}{
		"a fetch at the root":         {modulesFetch(), rooted()},
		"an action on a grid of none": {greetTest(""), installed()},
	} {
		got, err := Of(t.Context(), snapshot, nil, c.action, c.provisioner, nil, nil)
		if err != nil {
			t.Fatalf("the control, %s: %v", name, err)
		}
		if _, fixed := got.Platform["fixedRoot"]; fixed {
			t.Errorf("%s requested a fixed root on %v", name, got.Platform)
		}
		if got.Observed {
			t.Errorf("the control, %s: staged observed", name)
		}
	}
}

type recordingHost struct{ execution.Executor }

func (recordingHost) RecordsLocally() bool { return true }

func TestLocalRecordingUsesNoFixedRoot(t *testing.T) {
	snapshot := workspace(t, map[string]string{"": "."}, map[string]map[string]string{".": greeting("hello")})
	for _, tc := range []struct {
		action plan.Action
		record bool
	}{{greetTest(""), true}, {modulesFetch(), false}} {
		p := installed()
		p.Executor = recordingHost{p.Executor}
		got, err := Of(t.Context(), snapshot, nil, tc.action, p, &fetched{}, nil)
		if err != nil {
			t.Fatal(err)
		}
		var told confine.Action
		if err := json.Unmarshal(got.Told, &told); err != nil {
			t.Fatal(err)
		}
		if _, fixed := got.Platform["fixedRoot"]; fixed {
			t.Fatalf("embedded worker requested a fixed root on %v", got.Platform)
		}
		if got.Observed != tc.record || (got.Platform[execution.ObserveProperty] == execution.ObserveVersion) != tc.record || told.Root != "" {
			t.Fatalf("want recorded=%v, got recorded=%v platform=%v root=%q", tc.record, got.Observed, got.Platform, told.Root)
		}
	}
}
