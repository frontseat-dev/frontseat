package tools_test

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/reapi/reapitest"
	"github.com/frontseat-dev/frontseat/common/confine"
)

// sending is a grid that runs nothing and keeps every action it is
// sent: an install of a tool and the ask of mise's environment among
// them.
type sending struct {
	installing
	mu   sync.Mutex
	sent []execution.Action
}

func (s *sending) Execute(ctx context.Context, action execution.Action) (execution.Result, error) {
	s.mu.Lock()
	s.sent = append(s.sent, action)
	s.mu.Unlock()
	return s.installing.Execute(ctx, action)
}

// confinerNamed is how a command or a file would name a confiner: by
// its program's name, or a form of it.
var confinerNamed = regexp.MustCompile(`frontseat-confine|[0-9a-f]{64}`)

// Nothing of the confiner is in an action's key: not its path, nor a
// form or a digest of it, in the command the grid is sent, or in what
// the action's root tells the confiner, for an action, the ask of
// mise's environment and the install of a tool alike. The command is the
// action's own, as its plugin wrote it, and what the action is given is
// in its root (confine.ActionFile), not in its command or its
// environment. The control is a field of what its root tells the
// confiner, changed, which changes the key.
func TestNoActionsKeyNamesItsConfiner(t *testing.T) {
	grid := &sending{}
	_, p, action := pinnedGo(t, grid)
	action.Environment = map[string]string{"OWN": "value"}
	used, err := p.Use(context.Background(), action, "repo", []string{"go"}, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(used.Arguments, action.Arguments) || len(used.Environment) != 0 {
		t.Errorf("the action is sent %q with %v, want its own command and no environment", used.Arguments, used.Environment)
	}
	told, err := confine.ReadAction(used.Told)
	if err != nil || !slices.ContainsFunc(told.Environment, func(each confine.Variable) bool { return each.Name == "OWN" }) {
		t.Errorf("what the action is given is not what its root tells its confiner: %s (%v)", used.Told, err)
	}
	all := append([]execution.Action{used}, grid.sent...)
	kinds := map[string]bool{}
	for _, each := range all {
		switch {
		case strings.HasPrefix(each.Label, "mise install "):
			kinds["install"] = true
		case strings.HasPrefix(each.Label, "mise env"):
			kinds["environment"] = true
		}
		if each.Told == nil {
			t.Errorf("%s tells its confiner nothing", each.Label)
		}
		for _, argument := range each.Command().GetArguments() {
			if confinerNamed.MatchString(argument) {
				t.Errorf("%s's command names its confiner: %q", each.Label, each.Command().GetArguments())
			}
		}
		if confinerNamed.Match(each.Told) {
			t.Errorf("what %s's root tells its confiner names it: %s", each.Label, each.Told)
		}
	}
	if !kinds["install"] || !kinds["environment"] {
		t.Fatalf("an install and an ask of mise's environment were not sent, so this test proves less than it says: %v", kinds)
	}
	key := reapitest.Key(t, used)
	if again := reapitest.Key(t, used); again != key {
		t.Fatalf("one action has two keys, %s and %s", key, again)
	}
	changed := used
	if changed.Told, err = confine.Told(used.Told, 5, nil); err != nil {
		t.Fatal(err)
	}
	if reapitest.Key(t, changed) == key {
		t.Error("the control: what the root tells the confiner changed, and the key did not")
	}
}

// What the grid's runner gives an action, as the platform says it
// (given), is in the action's key: another record's value is another
// key. The control is the same value, the same key.
func TestAnActionsKeyHoldsWhatItIsGiven(t *testing.T) {
	_, p, action := pinnedGo(t, &sending{})
	used, err := p.Use(context.Background(), action, "repo", nil, false, nil)
	if err != nil {
		t.Fatal(err)
	}
	keyed := func(value string) string {
		each := used
		each.Platform = map[string]string{"OSFamily": "linux", "given": value}
		return reapitest.Key(t, each)
	}
	one, other := strings.Repeat("a", 64), strings.Repeat("b", 64)
	if keyed(one) != keyed(one) {
		t.Fatal("the control: one action of one given has two keys")
	}
	if keyed(one) == keyed(other) {
		t.Error("an action given another record's value has the same key")
	}
}

func TestPreparedToolsKeepActionInputsAndRootsSeparate(t *testing.T) {
	_, p, base := pinnedGo(t, installing{})
	p.Root = execution.HeldRoot
	defer p.Join()
	use := func(name string, fetch bool) execution.Action {
		t.Helper()
		a := base
		a.Held = map[string]execution.Held{name: {}}
		a.Written = map[string]execution.Written{name + ".txt": {Content: []byte(name)}}
		got, err := p.Use(t.Context(), a, "repo", []string{"go"}, fetch, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := got.Held[name]; !ok || string(got.Written[name+".txt"].Content) != name {
			t.Fatal("action lost its own inputs")
		}
		if len(a.Held) != 1 || len(a.Written) != 1 {
			t.Fatal("changed the caller's input maps")
		}
		return got
	}
	first := use("first", true)
	second := use("second", false)
	for _, tc := range []struct {
		a    execution.Action
		root string
	}{{first, ""}, {second, execution.HeldRoot}} {
		var spec confine.Action
		if err := json.Unmarshal(tc.a.Told, &spec); err != nil || spec.Root != tc.root {
			t.Fatalf("root %q, want %q (%v)", spec.Root, tc.root, err)
		}
	}
	if _, ok := second.Held["first"]; ok {
		t.Fatal("inherited another action's artifact")
	}
	if _, ok := second.Written["first.txt"]; ok {
		t.Fatal("inherited another action's file")
	}
	clear(first.Held)
	clear(first.Written)
	third := use("third", false)
	if len(third.Held) != 2 || len(third.Written) != 3 || string(third.Told) != string(second.Told) {
		t.Fatal("another action changed the shared tools")
	}
}
