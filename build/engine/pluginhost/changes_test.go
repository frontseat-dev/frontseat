package pluginhost_test

import (
	"strings"
	"testing"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
)

// What changes in place is a build of nothing else, as the contract says
// (Action.changes): one that is a test, leaves an output, exports, says
// a platform, is versioned, or names .git, is refused. The control is a
// build that says its changes and nothing more.
func TestOnlyABuildOfNothingElseChangesInPlace(t *testing.T) {
	build := func() *pluginv1.Action {
		return &pluginv1.Action{Name: "generate", Kind: &pluginv1.Action_Build{Build: &pluginv1.Build{}}, Changes: &pluginv1.Changes{Patterns: []string{"**"}}}
	}
	for says, change := range map[string]func(*pluginv1.Action){
		"is no build":        func(a *pluginv1.Action) { a.Kind = &pluginv1.Action_Test{Test: &pluginv1.Test{}} },
		"leaves":             func(a *pluginv1.Action) { a.Outputs = []*pluginv1.Output{{Path: "out/"}} },
		"exports":            func(a *pluginv1.Action) { a.Exports = []*pluginv1.Export{{Name: "x"}} },
		"a platform":         func(a *pluginv1.Action) { a.Platform = "linux/amd64" },
		"is versioned":       func(a *pluginv1.Action) { a.Versioned = true },
		".git or .frontseat": func(a *pluginv1.Action) { a.Changes.Patterns = []string{".git/**"} },
	} {
		action := build()
		change(action)
		if err := pluginhost.CheckChanges("the action generate", action); err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("%s: %v; want it refused", says, err)
		}
	}
	if err := pluginhost.CheckChanges("the action generate", build()); err != nil {
		t.Errorf("a build that says its changes: %v", err)
	}
}
