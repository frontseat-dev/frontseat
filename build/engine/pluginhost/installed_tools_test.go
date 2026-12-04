package pluginhost_test

import (
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/conformance"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

// The plugins of JavaScript tools that run from a package's own
// installation (the SDK's javascript::Runner): each finds a package named
// web at app, requires its installation, and is arranged only with it.

func installedContext() *pluginv1.Context {
	return &pluginv1.Context{Profile: typev1.Profile_PROFILE_DEVELOPMENT}
}

// installed is web's own installation, as the npm plugin provides it.
var installed = &pluginv1.Coordinate{Ecosystem: "javascript-install", Name: "web"}

// observedAction is an action of web given the whole repository and its
// installation, kept by what it was seen to read, running arguments.
func observedAction(name string, arguments ...string) *pluginv1.Action {
	return &pluginv1.Action{Name: name, Command: &pluginv1.Command{Arguments: arguments},
		Inputs: []*pluginv1.Input{{Kind: &pluginv1.Input_Repository{Repository: &pluginv1.WholeRepository{}}}, pluginhost.DependencyInput(installed, "{root}")},
		Tools:  []string{"node"}}
}

// asBuild is an observed action that builds, leaving outputs.
func asBuild(action *pluginv1.Action, outputs ...*pluginv1.Output) *pluginv1.Action {
	action.Kind = &pluginv1.Action_Build{Build: &pluginv1.Build{}}
	action.Outputs = outputs
	return action
}

// asEvaluation is an action that evaluates its project, leaving file.
func asEvaluation(action *pluginv1.Action, file string) *pluginv1.Action {
	action.Kind = &pluginv1.Action_Evaluate{Evaluate: &pluginv1.Evaluate{Result: &pluginv1.ResultSource{Source: &pluginv1.ResultSource_File{File: file}}}}
	return action
}

// asTest is an observed action that tests, in CI.
func asTest(action *pluginv1.Action) *pluginv1.Action {
	action.Kind = &pluginv1.Action_Test{Test: &pluginv1.Test{}}
	action.Command.Environment = map[string]string{"CI": "true"}
	return action
}

// installedFixture is the conformance of the plugin name, which finds web
// at app in source, of kind, with actions, reading what reads says, and
// nothing in absent; malformed is refused INVALID_JSON.
func installedFixture(name, kind string, source, absent, malformed files, reads []conformance.Observation, actions ...*pluginv1.Action) conformance.Fixture {
	context := installedContext()
	var names []string
	for _, action := range actions {
		names = append(names, action.GetName())
	}
	return conformance.Fixture{
		Name: name, ABI: 33, Description: &pluginv1.DescribeResponse{Name: name, Interests: []string{"**/package.json", "!**/node_modules/**", "!**/testdata/**"}},
		Source: source, Absent: absent, Malformed: malformed, ErrorCode: "INVALID_JSON",
		Analyze: &pluginv1.AnalyzeRequest{Context: context, Roots: []string{"app"}},
		Projects: []*pluginv1.Project{{Root: "app", Name: "web", Kind: kind, Manifest: "app/package.json", AlwaysArranged: true,
			Requires: []*pluginv1.Requirement{{Coordinate: installed, Origin: &pluginv1.Origin{Path: "app/package.json", Line: 1}}},
			Actions:  actions,
		}},
		Reads:   reads,
		Arrange: &pluginv1.ArrangeRequest{Context: context, Root: "app", Actions: names, Handed: []*pluginv1.Handoff{{Coordinate: installed, Into: "."}}}, Files: []*pluginv1.File{},
		InvalidArrange: &pluginv1.ArrangeRequest{Context: context, Root: "app", Actions: names}, ArrangeErrorCode: "MISSING_INSTALLATION", ArrangeErrorPath: "app/package.json",
	}
}
