package stage

import (
	"context"
	"encoding/json"
	"maps"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/engine/source"
	"github.com/frontseat-dev/frontseat/common/confine"

	"github.com/frontseat-dev/frontseat/build/engine/exec"
	"github.com/frontseat-dev/frontseat/build/engine/exec/download"
	"github.com/frontseat-dev/frontseat/build/engine/exec/reapi/reapitest"
	"github.com/frontseat-dev/frontseat/build/engine/exec/tools"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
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
		stage = func(ctx context.Context, snapshot *source.Snapshot, action plan.Action, provisioner *tools.Provisioner, downloads download.Fetcher, left map[string]exec.Held) (exec.Action, error) {
			return Program(ctx, snapshot, action, provisioner, downloads, left, nil)
		}
	}
	got, err := stage(t.Context(), snapshot, action, provisioner, &fetched{}, nil)
	if err != nil {
		return "", nil, "", err
	}
	var told confine.Spec
	if err := json.Unmarshal([]byte(got.Arguments[1]), &told); err != nil {
		t.Fatal(err)
	}
	return reapitest.Key(t, got), got.Platform, told.Root, nil
}

// Every action that reaches no network runs at the grid's one root and
// is recorded: a Go test, an observed action and one that names the root
// alike are staged on one platform, the grid's with observe=v1, which
// only the runners that run at that root and record serve, and the
// confiner is told the root, to refuse to run it anywhere else. The
// controls are what reaches the network, a fetch and a program, even
// one that names the root: each is staged on the grid's platform that
// reaches it, with no observe=v1, and the confiner is told no root.
func TestEveryActionThatReachesNoNetworkRunsAtTheRootRecorded(t *testing.T) {
	observed := greetTest("")
	observed.Declared.Observed = true
	naming := greetTest("")
	naming.Declared.Command.Arguments = append(naming.Declared.Command.Arguments, "-trimpath-map="+fixedRoot+"=/_")
	held := maps.Clone(installed().Platform)
	held[exec.ObserveProperty] = exec.ObserveVersion
	for name, action := range map[string]plan.Action{"a Go test": greetTest(""), "an observed action": observed, "an action that names the root": naming} {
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
		if !maps.Equal(platform, exec.Reaching(installed().Platform)) || told != "" {
			t.Errorf("the control, %s: its platform is %v and the confiner is told %q, want the platform that reaches the network and no root", name, platform, told)
		}
	}
}

// A test given services runs in a build directory of its own, so two
// run at once: it is held to no root, and one whose arguments or
// environment name the root is refused by name. The control is such a
// test that names no root, staged on the services runner with no
// observe=v1 and no root told.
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
	if _, observed := platform[exec.ObserveProperty]; observed || told != "" {
		t.Errorf("the control: a test given services is staged on %v and told the root %q, want no observe=v1 and no root: two run at once", platform, told)
	}
	// A test its plugin says is observed, given services, is run
	// unobserved: its runner records nothing of what it touches, so it is
	// kept by all it is given, with no observe=v1 and no root.
	observed := served("-v")
	observed.Declared.Observed = true
	_, platform, told, err = heldAt(t, observed, fixedRoot)
	if err != nil {
		t.Fatalf("an observed test given services: %v, want it run unobserved", err)
	}
	if _, recorded := platform[exec.ObserveProperty]; recorded || told != "" {
		t.Errorf("an observed test given services is staged on %v and told the root %q, want no observe=v1 and no root", platform, told)
	}
	staged, err := Of(t.Context(), workspace(t, map[string]string{"": "."}, map[string]map[string]string{".": greeting("hello")}), observed, installed(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if staged.Observed {
		t.Errorf("an observed test given services is staged as observed, want it kept by all it is given")
	}
	// The control: the same test given no services is still observed.
	alone := greetTest("")
	alone.Declared.Observed = true
	staged, err = Of(t.Context(), workspace(t, map[string]string{"": "."}, map[string]map[string]string{".": greeting("hello")}), alone, installed(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !staged.Observed || staged.Platform[exec.ObserveProperty] != exec.ObserveVersion {
		t.Errorf("the control: an observed test given no services is staged observed %v on %v, want observed", staged.Observed, staged.Platform)
	}
}

// An action that says it is observed is staged as observed, and carries
// the platform property only workers that see what it touches serve,
// where the grid is told no root too. The control is an action that is
// not observed, which carries none there, and one that reaches no
// network on a grid of a root: it carries the property, run recorded,
// and is still not staged as observed, so it is looked up by its key
// alone.
func TestAnObservedActionIsRoutedToWorkersThatSeeIt(t *testing.T) {
	snapshot := workspace(t, map[string]string{"": "."}, map[string]map[string]string{".": greeting("hello")})
	for name, observed := range map[string]bool{"observed": true, "the control: not observed": false} {
		action := greetTest("")
		action.Declared.Observed = observed
		got, err := Of(t.Context(), snapshot, action, installed(), nil, nil)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if routed := got.Platform[exec.ObserveProperty] == exec.ObserveVersion; routed != observed || got.Observed != observed {
			t.Errorf("%s: the action carries %s=%q and is staged observed %v, want %v", name, exec.ObserveProperty, got.Platform[exec.ObserveProperty], got.Observed, observed)
		}
	}
	got, err := Of(t.Context(), snapshot, greetTest(""), &tools.Provisioner{Executor: installed().Executor, Platform: installed().Platform, Root: fixedRoot}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Platform[exec.ObserveProperty] != exec.ObserveVersion || got.Observed {
		t.Errorf("the control: an action held to the root carries %s=%q and is staged observed %v, want %s and not observed", exec.ObserveProperty, got.Platform[exec.ObserveProperty], got.Observed, exec.ObserveVersion)
	}
}
