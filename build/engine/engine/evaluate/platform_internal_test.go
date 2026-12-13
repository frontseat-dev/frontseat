package evaluate

import (
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/graph"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
)

// An action runs on a platform its project is shipped for, as its
// plugin was told (Context.platforms), and is of a kind that may say
// one: refused by name, a platform the project is not shipped for, one
// said of a project shipped for none, and one said by a program, a
// shared fetch, a shared build or a check with a fix. The controls: a build, a test, a
// check, a fetch and a package on a platform the project ships for,
// and an action that says none, are taken.
func TestAnActionRunsOnAPlatformItsProjectIsShippedFor(t *testing.T) {
	shipped := &pluginv1.Context{Platforms: []string{"linux/amd64", "linux/arm64"}}
	action := func(platform string, kind func(*pluginv1.Action)) *pluginv1.Action {
		declared := &pluginv1.Action{
			Name:     "install",
			Command:  &pluginv1.Command{Arguments: []string{"tool"}},
			Outputs:  []*pluginv1.Output{{Path: "out/"}},
			Kind:     &pluginv1.Action_Build{Build: &pluginv1.Build{}},
			Platform: platform,
		}
		if kind != nil {
			kind(declared)
		}
		return declared
	}
	for name, c := range map[string]struct {
		context *pluginv1.Context
		action  *pluginv1.Action
		says    string
	}{
		"not shipped for":  {shipped, action("linux/riscv64", nil), `runs on "linux/riscv64", and its project is shipped for [linux/amd64 linux/arm64] alone`},
		"shipped for none": {&pluginv1.Context{}, action("linux/amd64", nil), "its project is shipped for no platform"},
		"a program": {shipped, action("linux/amd64", func(a *pluginv1.Action) {
			a.Kind, a.Outputs = &pluginv1.Action_Program{Program: &pluginv1.Program{}}, nil
		}), "is a program to run: only a build, a test, a check, a fetch or a package says one"},
		"a shared fetch": {shipped, action("linux/amd64", func(a *pluginv1.Action) {
			a.Name, a.Kind = "fetch/tool@1", &pluginv1.Action_SharedFetch{SharedFetch: &pluginv1.SharedFetch{}}
		}), "is a shared fetch: only"},
		"a shared build": {shipped, action("linux/amd64", func(a *pluginv1.Action) {
			a.Name, a.Kind = "compile/std", &pluginv1.Action_SharedBuild{SharedBuild: &pluginv1.SharedBuild{}}
		}), "is a shared build: only"},
		"a check with a fix": {shipped, action("linux/amd64", func(a *pluginv1.Action) {
			a.Kind = &pluginv1.Action_Check{Check: &pluginv1.Check{Fix: &pluginv1.Command{Arguments: []string{"tool", "-w"}}}}
		}), "is a check with a fix"},
		"the control: a build":   {shipped, action("linux/arm64", nil), ""},
		"the control: a test":    {shipped, action("linux/amd64", func(a *pluginv1.Action) { a.Kind = &pluginv1.Action_Test{Test: &pluginv1.Test{}} }), ""},
		"the control: a check":   {shipped, action("linux/amd64", func(a *pluginv1.Action) { a.Kind = &pluginv1.Action_Check{Check: &pluginv1.Check{}} }), ""},
		"the control: a fetch":   {shipped, action("linux/amd64", func(a *pluginv1.Action) { a.Kind = &pluginv1.Action_Fetch{Fetch: &pluginv1.Fetch{}} }), ""},
		"the control: a package": {shipped, action("linux/amd64", func(a *pluginv1.Action) { a.Kind = &pluginv1.Action_Package{Package: &pluginv1.Package{}} }), ""},
		"the control: none":      {&pluginv1.Context{}, action("", nil), ""},
	} {
		found := graph.Project{Repository: "lab", Root: "web", Plugin: "yarn", Kind: "yarn", Name: "web", Platforms: c.context.GetPlatforms()}
		project := &pluginv1.Project{Root: "web", Kind: "yarn", Name: "web", Actions: []*pluginv1.Action{c.action}}
		err := admit(found, project, false, c.context, &Evaluation{}, false)
		switch {
		case c.says == "" && err != nil:
			t.Errorf("%s: refused, %v", name, err)
		case c.says != "" && (err == nil || !strings.Contains(err.Error(), c.says) || !strings.Contains(err.Error(), "the action ")):
			t.Errorf("%s: err = %v, want it to say %q of the action", name, err, c.says)
		}
	}
}
