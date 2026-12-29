package pluginhost_test

import (
	"testing"
	"time"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/conformance"
	"github.com/frontseat-dev/frontseat/internal/testing/testbudget"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

func dotnetContext() *pluginv1.Context {
	return &pluginv1.Context{Profile: typev1.Profile_PROFILE_DEVELOPMENT, Tools: map[string]string{"dotnet": "10.0.403"}, Root: "/slot/build/action/root"}
}

// quietly is the environment of every action of the .NET plugin: no
// telemetry, no first run, no node that outlives the command, and a
// certificate's revocation checked by what NuGet holds.
func quietly(more map[string]string) map[string]string {
	environment := map[string]string{
		"DOTNET_CLI_TELEMETRY_OPTOUT":               "1",
		"DOTNET_NOLOGO":                             "1",
		"DOTNET_SKIP_FIRST_TIME_EXPERIENCE":         "1",
		"DOTNET_CLI_WORKLOAD_UPDATE_NOTIFY_DISABLE": "1",
		"DOTNET_GENERATE_ASPNET_CERTIFICATE":        "false",
		"TESTINGPLATFORM_TELEMETRY_OPTOUT":          "1",
		"MSBUILDDISABLENODEREUSE":                   "1",
		"NUGET_CERT_REVOCATION_MODE":                "offline",
	}
	for name, value := range more {
		environment[name] = value
	}
	return environment
}

// dotnetFixture is a test project of MSTest.Sdk: the fetch of the SDK
// its file names, and the evaluation of its restore graph, given the
// whole repository and what the fetch left. It has no check, and reads
// no findings.
func dotnetFixture(t *testing.T) conformance.Fixture {
	context := dotnetContext()
	return arrangingNothing(context, conformance.Fixture{
		Name: "dotnet", ABI: 57, Description: &pluginv1.DescribeResponse{Name: "dotnet", Interests: []string{"**/*.csproj", "**/*.fsproj", "!**/testdata/**"}},
		Source: fixtureSource(t, "dotnet", "valid"), Absent: files{}, Malformed: fixtureSource(t, "dotnet", "malformed"), ErrorCode: "INVALID_MANIFEST",
		Analyze: &pluginv1.AnalyzeRequest{Context: context, Roots: []string{"app"}},
		Projects: []*pluginv1.Project{{Root: "app", Name: "app", Kind: "dotnet-project", Manifest: "app/app.csproj",
			Actions: []*pluginv1.Action{
				{Name: "fetch/sdk", Command: &pluginv1.Command{Arguments: []string{"dotnet", "package", "download", "MSTest.Sdk@4.5.3", "-o", ".frontseat-dotnet/sdks"}, Environment: quietly(nil)},
					Tools: []string{"dotnet"}, Outputs: []*pluginv1.Output{{Path: ".frontseat-dotnet/sdks/"}}, Kind: &pluginv1.Action_Fetch{Fetch: &pluginv1.Fetch{}}},
				{Name: "evaluate/restore", Command: &pluginv1.Command{Arguments: []string{"dotnet", "msbuild", "app.csproj", "-nologo", "-fl", "-flp:LogFile=/dev/stderr;ErrorsOnly", "-t:GenerateRestoreGraphFile", "-p:RestoreGraphOutputPath=/slot/build/action/root/app/.frontseat-dotnet/restore.json", "-p:Configuration=Debug"},
					Environment: quietly(map[string]string{"NUGET_PACKAGES": "/slot/build/action/root/app/.frontseat-dotnet/sdks"})},
					Tools: []string{"dotnet"}, Inputs: []*pluginv1.Input{{Kind: &pluginv1.Input_Repository{Repository: &pluginv1.WholeRepository{}}}, {Kind: &pluginv1.Input_Output{Output: "fetch/sdk"}}},
					Kind: &pluginv1.Action_Evaluate{Evaluate: &pluginv1.Evaluate{Result: &pluginv1.ResultSource{Source: &pluginv1.ResultSource_File{File: ".frontseat-dotnet/restore.json"}}}}},
			},
		}},
		Reads: []conformance.Observation{
			{Import: "glob", Argument: "*.csproj\x00*.fsproj", Directory: "app", Found: true},
			{Import: "read", Argument: "app/app.csproj", Found: true},
			{Import: "glob", Argument: "nuget.config\x00NuGet.config\x00NuGet.Config\x00Directory.Build.props\x00Directory.Build.targets\x00global.json", Directory: "app", Found: true},
			{Import: "glob", Argument: "nuget.config\x00NuGet.config\x00NuGet.Config\x00Directory.Build.props\x00Directory.Build.targets\x00global.json", Found: true},
		},
	})
}

func BenchmarkDotnetAnalyze(b *testing.B) {
	plugin := conformance.Plugin(b, "dotnet")
	source := fixtureSource(b, "dotnet", "valid")
	request := &pluginv1.AnalyzeRequest{Roots: []string{"app"}, Context: dotnetContext()}
	benchmarkAnalysis(b, plugin, "dotnet", source, request)
}

// `go test -run '^$' -bench '^BenchmarkDotnetAnalyze$' -benchmem -count=3
// ./pluginhost` (in build/engine) measured 129–143 us and 686
// allocations on 2026-12-01: a project file read whole as XML, the
// global.json and NuGet configuration looked for above it, and two
// actions held by the host. Helm's, beside it, measured 130 us and 834.
func TestBudgetOfDotnetAnalysis(t *testing.T) {
	testbudget.Hold(t, testbudget.Budget{Time: 1500 * time.Microsecond, Allocs: 720}, BenchmarkDotnetAnalyze)
}
