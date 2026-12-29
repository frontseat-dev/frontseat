package pluginhost_test

import (
	"testing"
	"time"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/conformance"
	"github.com/frontseat-dev/frontseat/internal/testing/testbudget"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

func gibContext() *pluginv1.Context {
	return &pluginv1.Context{Profile: typev1.Profile_PROFILE_DEVELOPMENT, Tools: map[string]string{"gib": "0.5.0"}, Options: map[string]*typev1.OptionValue{"repository": &typev1.OptionValue{Value: &typev1.OptionValue_StringValue{}}}}
}

// gibFixture is an image from scratch of one layer, static/: gib builds
// it into a tarball named for its directory, which is what the project
// ships, from the build file and what the layer copies.
func gibFixture(t *testing.T) conformance.Fixture {
	context := gibContext()
	return arrangingNothing(context, conformance.Fixture{
		Name: "gib", ABI: 58, Description: &pluginv1.DescribeResponse{Name: "gib", Interests: []string{"**/jib.yaml", "!**/testdata/**"}, Options: []*pluginv1.OptionDeclaration{{Name: "repository", Default: &typev1.OptionValue{Value: &typev1.OptionValue_StringValue{}}, EntitySettable: true}}},
		Source: fixtureSource(t, "gib", "valid"), Absent: files{}, Malformed: fixtureSource(t, "gib", "malformed"), ErrorCode: "INVALID_YAML",
		Analyze: &pluginv1.AnalyzeRequest{Context: context, Roots: []string{"app"}},
		Projects: []*pluginv1.Project{{Root: "app", Name: "app", Kind: "jib-image", Manifest: "app/jib.yaml",
			Actions: []*pluginv1.Action{{Name: "package", Command: &pluginv1.Command{Arguments: []string{"gib", "build", "--build-file", "jib.yaml", "--target", "tar://app.tar", "--name", "image"}},
				Inputs: []*pluginv1.Input{pluginhost.SourceInput("jib.yaml"), pluginhost.SourceInput("static/**")}, Tools: []string{"gib"},
				Outputs: []*pluginv1.Output{{Path: "app.tar"}}, Kind: &pluginv1.Action_Package{Package: &pluginv1.Package{}}}},
			// What it ships, another image may read by the tarball's path.
			Provides: []*pluginv1.Provision{{Coordinate: &pluginv1.Coordinate{Ecosystem: "file", Name: "app/app.tar"}, Artifacts: []*pluginv1.OutputRef{{Action: "package", Output: "app.tar"}}}},
		}},
		Reads: []conformance.Observation{{Import: "read", Argument: "app/jib.yaml", Found: true}},
	})
}

func BenchmarkGibAnalyze(b *testing.B) {
	plugin := conformance.Plugin(b, "gib")
	source := fixtureSource(b, "gib", "valid")
	request := &pluginv1.AnalyzeRequest{Roots: []string{"app"}, Context: gibContext()}
	benchmarkAnalysis(b, plugin, "gib", source, request)
}

// `go test -run '^$' -bench '^BenchmarkGibAnalyze$' -benchmem -count=3
// ./build/engine/pluginhost`, given the prepared modules, measured
// 231–246 us and 780 allocations on 2026-12-01 (Helm's beside it 147–162
// us and 834): one build file read and one action answered. Time allows
// host scheduling noise, as Helm's does.
func TestBudgetOfGibAnalysis(t *testing.T) {
	testbudget.Hold(t, testbudget.Budget{Time: 1500 * time.Microsecond, Allocs: 840}, BenchmarkGibAnalyze)
}
