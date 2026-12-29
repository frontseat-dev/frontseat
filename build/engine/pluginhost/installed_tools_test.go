package pluginhost_test

import (
	"github.com/frontseat-dev/frontseat/internal/testing/testmodule"
	"slices"
	"testing"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/conformance"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

// The plugins of JavaScript tools that run from a package's own
// installation (the SDK's javascript::Runner): each finds a package named
// web at app, requires its installation, and is arranged only with it.

func installedContext() *pluginv1.Context {
	return &pluginv1.Context{Profile: typev1.Profile_PROFILE_DEVELOPMENT, Root: installedRoot}
}

// installedRoot is the root every action runs at, as the host says it.
const installedRoot = "/w/root"

// fromInstallation is how a JavaScript plugin runs a program the package's
// installation holds (the plugin SDK's javascript::entry), with its
// arguments.
func fromInstallation(program string, arguments ...string) []string {
	return append([]string{"node_modules/.bin/" + program}, arguments...)
}

// installed is web's own installation, as the npm plugin provides it.
var installed = &pluginv1.Coordinate{Ecosystem: "javascript-install", Name: "web"}

// observedAction is an action of web given the whole repository, the
// package's source with what is generated into it (javascriptSource) and
// its installation, kept by what it was seen to read, running arguments.
func observedAction(name string, arguments ...string) *pluginv1.Action {
	return &pluginv1.Action{Name: name, Command: &pluginv1.Command{Arguments: arguments},
		Inputs: []*pluginv1.Input{{Kind: &pluginv1.Input_Repository{Repository: &pluginv1.WholeRepository{}}}, {Kind: &pluginv1.Input_InputSet{InputSet: "javascript-source"}}, pluginhost.DependencyInput(installed, "{root}")},
		Tools:  []string{"node"}}
}

// javascriptSource is the input set every package of the SDK's JavaScript
// runner declares: its own files, but its installation, and what is
// generated into it.
var javascriptSource = &pluginv1.InputSet{Name: "javascript-source", AcceptsGenerated: true,
	Inputs: []*pluginv1.Input{{Kind: &pluginv1.Input_Source{Source: "**"}}, {Kind: &pluginv1.Input_Source{Source: "!**/node_modules/**"}}}}

// asBuild is an observed action that builds, leaving outputs.
func asBuild(action *pluginv1.Action, outputs ...*pluginv1.Output) *pluginv1.Action {
	action.Kind = &pluginv1.Action_Build{Build: &pluginv1.Build{}}
	action.Outputs = outputs
	return action
}

// asEvaluation is an action that evaluates its project, leaving file:
// given the whole repository and its installation, and no generated
// source (javascriptSource), as a tool that resolves its configuration
// alone is (vite).
func asEvaluation(action *pluginv1.Action, file string) *pluginv1.Action {
	action.Inputs = []*pluginv1.Input{{Kind: &pluginv1.Input_Repository{Repository: &pluginv1.WholeRepository{}}}, pluginhost.DependencyInput(installed, "{root}")}
	action.Kind = &pluginv1.Action_Evaluate{Evaluate: &pluginv1.Evaluate{Result: &pluginv1.ResultSource{Source: &pluginv1.ResultSource_File{File: file}}}}
	return action
}

// readingGenerated is an evaluation that reads what is generated into its
// package too (javascriptSource), after the whole repository and its
// installation, as a tool that lists the files it reads is (TypeScript,
// tsdown).
func readingGenerated(action *pluginv1.Action) *pluginv1.Action {
	action.Inputs = append(action.Inputs, &pluginv1.Input{Kind: &pluginv1.Input_InputSet{InputSet: "javascript-source"}})
	return action
}

// asTest is an observed action that tests, in CI, its runner reporting
// the run in the file report.
func asTest(action *pluginv1.Action, report string) *pluginv1.Action {
	action.Kind = &pluginv1.Action_Test{Test: &pluginv1.Test{Report: &pluginv1.TestReport{Source: &pluginv1.ResultSource{Source: &pluginv1.ResultSource_File{File: report}}}}}
	action.Command.Environment = map[string]string{"CI": "true"}
	return action
}

// installedFixture is the conformance of the plugin name, which finds web
// at app in source, of kind, with actions, reading what reads says, and
// nothing in absent; malformed is refused INVALID_JSON.
func installedFixture(name, kind string, source, absent, malformed files, reads []conformance.Observation, actions ...*pluginv1.Action) conformance.Fixture {
	context := installedContext()
	var names []string
	var sets []*pluginv1.InputSet
	for _, action := range actions {
		names = append(names, action.GetName())
		if sets == nil && (action.GetEvaluate() != nil || slices.ContainsFunc(action.GetInputs(), func(input *pluginv1.Input) bool { return input.GetInputSet() == javascriptSource.GetName() })) {
			sets = []*pluginv1.InputSet{javascriptSource}
		}
	}
	return conformance.Fixture{
		Name: name, ABI: 57, Description: &pluginv1.DescribeResponse{Name: name, Interests: []string{"**/package.json", "!**/node_modules/**", "!**/testdata/**"}},
		Source: source, Absent: absent, Malformed: malformed, ErrorCode: "INVALID_JSON",
		Analyze: &pluginv1.AnalyzeRequest{Context: context, Roots: []string{"app"}},
		Projects: []*pluginv1.Project{{Root: "app", Name: "web", Kind: kind, Manifest: "app/package.json", AlwaysArranged: true,
			Requires:  []*pluginv1.Requirement{{Coordinate: installed, Origin: &pluginv1.Origin{Path: "app/package.json", Line: 1}}},
			Actions:   actions,
			InputSets: sets,
		}},
		Reads:   reads,
		Arrange: &pluginv1.ArrangeRequest{Context: context, Root: "app", Actions: names, Handed: []*pluginv1.Handoff{{Coordinate: installed, Into: "."}}}, Files: []*pluginv1.File{},
		InvalidArrange: &pluginv1.ArrangeRequest{Context: context, Root: "app", Actions: names}, ArrangeErrorCode: "MISSING_INSTALLATION", ArrangeErrorPath: "app/package.json",
	}
}

// assertScriptIndependentSuite checks that a tool's dependency selects its
// native test action regardless of the package scripts.
func assertScriptIndependentSuite(t *testing.T, plugin *pluginhost.Plugin, context *pluginv1.Context, command []string, manifest func(string) string, control string, scripts ...string) {
	t.Helper()
	analyze := func(manifest string) []*pluginv1.Project {
		var answer pluginv1.AnalyzeResponse
		if _, err := plugin.Call(t.Context(), files{"app/package.json": manifest}, "Analyze", &pluginv1.AnalyzeRequest{Roots: []string{"app"}, Context: context}, &answer); err != nil {
			t.Fatalf("%s refused the analysis: %v", manifest, err)
		}
		return answer.GetAnalyses()[0].GetProjects()
	}
	for _, scripts := range scripts {
		projects := analyze(manifest(scripts))
		if len(projects) != 1 || len(projects[0].GetActions()) != 1 {
			t.Fatalf("%s: %v", scripts, projects)
		}
		test := projects[0].GetActions()[0]
		if said := refusedFor(test); test.GetTest() == nil || said != "" || !slices.Equal(test.GetCommand().GetArguments(), command) {
			t.Fatalf("%s: the test is refused by %q, or runs %v", scripts, said, test.GetCommand().GetArguments())
		}
	}
	if projects := analyze(control); len(projects) != 0 {
		t.Fatalf("%s without the runner dependency is a suite: %v", control, projects)
	}
}

func evaluationProgram(t *testing.T, files ...string) string {
	t.Helper()
	var program string
	for _, file := range files {
		data, err := testmodule.Read(file)
		if err != nil {
			t.Fatal(err)
		}
		program += string(data)
	}
	return program
}
