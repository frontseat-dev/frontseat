package pluginhost_test

import (
	"strings"
	"testing"
	"time"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/conformance"
	"github.com/frontseat-dev/frontseat/testsupport/testbudget"
)

func pytestSource() files {
	source := uvSource()
	// The root's dev group holds pytest, which uv installs by default.
	dev := "    { name = \"lib\" },\n]\n\n[package.dev-dependencies]\ndev = [\n    { name = \"pytest\" },\n]\n"
	source["app/uv.lock"] = strings.Replace(uvLock, "    { name = \"lib\" },\n]\n", dev, 1) + "\n[[package]]\nname = \"pytest\"\nversion = \"8.4.2\"\nsource = { registry = \"https://pypi.org/simple\" }\n"
	return source
}

func pytestFixture() conformance.Fixture {
	coordinate := &pluginv1.Coordinate{Ecosystem: "python-install", Name: "app"}
	run := []string{"uv", "run", "--frozen", "--no-sync", "--offline", "--no-python-downloads", "--python", "python", "pytest", "--junitxml=.frontseat-pytest.xml"}
	return conformance.Fixture{
		Name: "pytest", ABI: 32, Description: &pluginv1.DescribeResponse{Name: "pytest", Interests: []string{"**/uv.lock", "!**/.venv/**", "!**/testdata/**"}},
		Source: pytestSource(), Absent: uvSource(), Malformed: files{"app/uv.lock": "version = \n"}, ErrorCode: "INVALID_TOML",
		Analyze: &pluginv1.AnalyzeRequest{Context: uvContext(), Roots: []string{"app"}},
		Projects: []*pluginv1.Project{{Root: "app", Name: "app", Kind: "pytest-suite", Manifest: "app/pyproject.toml", AlwaysArranged: true,
			Requires: []*pluginv1.Requirement{{Coordinate: coordinate, Origin: &pluginv1.Origin{Path: "app/pyproject.toml", Line: 1}}},
			Actions:  []*pluginv1.Action{{Name: "test", Command: &pluginv1.Command{Arguments: run}, Inputs: []*pluginv1.Input{{Kind: &pluginv1.Input_Repository{Repository: &pluginv1.WholeRepository{}}}, pluginhost.DependencyInput(coordinate, "{root}")}, Tools: []string{"uv", "python"}, Kind: &pluginv1.Action_Test{Test: &pluginv1.Test{Report: &pluginv1.TestReport{Source: &pluginv1.ResultSource{Source: &pluginv1.ResultSource_File{File: ".frontseat-pytest.xml"}}, NoTestsExitCode: 5}}}}},
		}},
		Reads:   []conformance.Observation{{Import: "read", Argument: "app/uv.lock", Found: true}, {Import: "read", Argument: "app/pyproject.toml", Found: true}},
		Arrange: &pluginv1.ArrangeRequest{Context: uvContext(), Root: "app", Actions: []string{"test"}, Handed: []*pluginv1.Handoff{{Coordinate: coordinate, Into: "."}}}, Files: []*pluginv1.File{},
		InvalidArrange: &pluginv1.ArrangeRequest{Context: uvContext(), Root: "app", Actions: []string{"test"}}, ArrangeErrorCode: "MISSING_INSTALLATION", ArrangeErrorPath: "app/pyproject.toml",
	}
}

func BenchmarkPytestAnalyze(b *testing.B) {
	plugin := conformance.Plugin(b, "pytest")
	request := &pluginv1.AnalyzeRequest{Roots: []string{"app"}, Context: uvContext()}
	benchmarkAnalysis(b, plugin, "pytest", pytestSource(), request)
}

// `go test -run '^$' -bench '^BenchmarkPytestAnalyze$' -benchmem -count=3
// ./pluginhost` (in build/engine) measured 293–369 us and 706–707
// allocations on 2026-12-01: the lock and the manifest read as TOML, and
// one test held by the host.
func TestBudgetOfPytestAnalysis(t *testing.T) {
	testbudget.Hold(t, testbudget.Budget{Time: 1500 * time.Microsecond, Allocs: 745}, BenchmarkPytestAnalyze)
}
