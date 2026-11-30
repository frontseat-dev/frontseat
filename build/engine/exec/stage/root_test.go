package stage

import (
	"encoding/json"
	"maps"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/common/confine"

	"github.com/frontseat-dev/frontseat/build/engine/exec"
	"github.com/frontseat-dev/frontseat/build/engine/exec/reapi/reapitest"
	"github.com/frontseat-dev/frontseat/build/engine/exec/tools"
)

// fixedRoot is the one root an action held to one runs at.
const fixedRoot = "/slot/build/action/root"

// heldAt stages action with the grid's root at root, and says its key,
// its platform and the root the confiner is told it runs at.
func heldAt(t *testing.T, action plan.Action, root string) (string, map[string]string, string, error) {
	t.Helper()
	snapshot := workspace(t, map[string]string{"": "."}, map[string]map[string]string{".": greeting("hello")})
	got, err := Of(t.Context(), snapshot, action, &tools.Provisioner{Executor: installed().Executor, Platform: installed().Platform, Root: root}, nil, nil)
	if err != nil {
		return "", nil, "", err
	}
	var told confine.Spec
	if err := json.Unmarshal([]byte(got.Arguments[1]), &told); err != nil {
		t.Fatal(err)
	}
	return reapitest.Key(t, got), got.Platform, told.Root, nil
}

// An action held to the grid's root, being observed or naming the root
// or the temporary directory an action held to it has in its arguments
// or environment, says the root in its platform, which
// is part of its key, so a grid whose root changes serves nothing made
// at another; and the confiner is told it, to refuse to run it anywhere
// else. Every other action, as a Go compile, is staged as before: its
// platform is the grid's alone, and the confiner is told no root.
func TestAnActionHeldToTheRootSaysItInItsKey(t *testing.T) {
	observed := greetTest("")
	observed.Declared.Observed = true
	naming := greetTest("")
	naming.Declared.Command.Arguments = append(naming.Declared.Command.Arguments, "-trimpath-map="+fixedRoot+"=/_")
	temporary := greetTest("")
	temporary.Declared.Command.Arguments = append(temporary.Declared.Command.Arguments, "-trimpath-map="+tools.HeldTemporary+"=/_")
	for name, action := range map[string]plan.Action{"an observed action": observed, "an action that names the root": naming, "an action that names its temporary directory": temporary} {
		key, platform, told, err := heldAt(t, action, fixedRoot)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if platform[exec.RootProperty] != fixedRoot || told != fixedRoot {
			t.Errorf("%s: its platform says %v and the confiner is told %q, want the root %s in both", name, platform, told, fixedRoot)
		}
		if other, _, _, _ := heldAt(t, action, "/worker/build/action/root"); other == key {
			t.Errorf("%s at another root is the same action, and would be served what was made at the first", name)
		}
	}
	key, platform, told, err := heldAt(t, greetTest(""), fixedRoot)
	if err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(platform, installed().Platform) || told != "" {
		t.Errorf("the control: a Go compile's platform is %v and the confiner is told %q, want the grid's platform alone and no root", platform, told)
	}
	if other, _, _, _ := heldAt(t, greetTest(""), "/worker/build/action/root"); other != key {
		t.Error("the control: a Go compile is another action on a grid of another root")
	}
}

// A test given services runs in a build directory of its own, so two
// run at once: it is held to no root, and one whose arguments or
// environment name the root is refused by name. The control is such a
// test that names no root, staged as before.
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
	if platform[exec.RootProperty] != "" || told != "" {
		t.Errorf("the control: a test given services says the root %q and is told %q, want none: two run at once", platform[exec.RootProperty], told)
	}
}

// An observed action carries the platform property only workers that see
// what it touches serve, so that it is part of what the action is and it
// is sent only to them, and is staged as observed. The control is an
// action that is not observed, which carries none.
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
}
