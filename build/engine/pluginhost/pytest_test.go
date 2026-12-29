package pluginhost_test

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strings"
	"testing"
	"time"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/conformance"
	"github.com/frontseat-dev/frontseat/internal/testing/testbudget"
	"google.golang.org/protobuf/proto"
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
	return conformance.Fixture{
		Name: "pytest", ABI: 57, Description: &pluginv1.DescribeResponse{Name: "pytest", Interests: []string{"**/uv.lock", "!**/.venv/**", "!**/testdata/**"}},
		Source: pytestSource(), Absent: uvSource(), Malformed: files{"app/uv.lock": "version = \n"}, ErrorCode: "INVALID_TOML",
		Analyze: &pluginv1.AnalyzeRequest{Context: uvContext(), Roots: []string{"app"}},
		Projects: []*pluginv1.Project{{Root: "app", Name: "app", Kind: "pytest-suite", Manifest: "app/pyproject.toml", AlwaysArranged: true,
			Requires: []*pluginv1.Requirement{{Coordinate: coordinate, Origin: &pluginv1.Origin{Path: "app/pyproject.toml", Line: 1}}},
			Actions:  []*pluginv1.Action{pytestEvaluation()},
		}},
		Reads:   []conformance.Observation{{Import: "read", Argument: "app/uv.lock", Found: true}, {Import: "read", Argument: "app/pyproject.toml", Found: true}},
		Arrange: &pluginv1.ArrangeRequest{Context: uvContext(), Root: "app", Actions: []string{"test"}, Handed: []*pluginv1.Handoff{{Coordinate: coordinate, Into: "."}}}, Files: []*pluginv1.File{},
		InvalidArrange: &pluginv1.ArrangeRequest{Context: uvContext(), Root: "app", Actions: []string{"test"}}, ArrangeErrorCode: "MISSING_INSTALLATION", ArrangeErrorPath: "app/pyproject.toml",
	}
}

// pytestEvaluation is what a suite asks uv: what the workspace's install
// installs, as the sync it makes, made dry.
func pytestEvaluation() *pluginv1.Action {
	asked := []string{"uv", "sync", "--locked", "--all-packages", "--python", "python", "--no-python-downloads", "--offline", "--no-editable", "--dry-run", "--no-cache", "--output-format", "json"}
	return &pluginv1.Action{Name: "evaluate", Command: &pluginv1.Command{Arguments: asked}, Inputs: []*pluginv1.Input{
		pluginhost.SourceInput("uv.lock"), pluginhost.SourceInput("**/pyproject.toml"),
		{Kind: &pluginv1.Input_Repository{Repository: &pluginv1.WholeRepository{
			OnlyReads: true,
			Reads: []string{"app/pyproject.toml", "app/uv.toml", "app/.python-version",
				"pyproject.toml", "uv.toml", ".python-version", ".ignore", ".gitignore", "app/**"},
		}}},
	}, Tools: []string{"uv", "python"},
		Kind: &pluginv1.Action_Evaluate{Evaluate: &pluginv1.Evaluate{Result: &pluginv1.ResultSource{Source: &pluginv1.ResultSource_Stdout{Stdout: &pluginv1.StandardOutput{}}}}}}
}

// A suite is planned through the wasm from what uv said its install
// installs, and the Plan is held to the contract: where uv would install
// pytest, its test, run over the workspace's install; the control, where
// uv would install no pytest (locked for another platform alone), no
// action, which a test that could not start would be.
func TestThePytestPluginPlansItsTestFromWhatUvSays(t *testing.T) {
	t.Parallel()
	plugin := conformance.Plugin(t, "pytest")
	coordinate := &pluginv1.Coordinate{Ecosystem: "python-install", Name: "app"}
	analyzed := pytestFixture().Projects[0]
	// What uv 0.13.10 answers of the sync, dry, where it installs these.
	synced := func(installed ...string) []byte {
		var changes []string
		for _, name := range installed {
			changes = append(changes, `{"name": "`+name+`", "version": "1.0", "action": "installed"}`)
		}
		return []byte(`{"schema": {"version": "preview"}, "target": "project", "sync": {"action": "create", "changes": [` + strings.Join(changes, ", ") + `]}, "dry_run": true}`)
	}
	planned := func(said []byte) *pluginv1.Project {
		t.Helper()
		sum := sha256.Sum256(said)
		request := &pluginv1.PlanRequest{Context: uvContext(), Root: "app", Evaluations: []*pluginv1.EvaluationResult{{Root: "app", Action: "evaluate", Sha256: hex.EncodeToString(sum[:]), Size: uint64(len(said)), Content: said}}}
		answer := &pluginv1.PlanResponse{}
		if _, err := plugin.Call(t.Context(), pytestSource(), "Plan", request, answer); err != nil {
			t.Fatalf("planned: %v", err)
		}
		project, err := pluginhost.CheckPlan("pytest", analyzed, answer)
		if err != nil {
			t.Fatalf("the Plan is not held to the contract: %v", err)
		}
		return project
	}
	run := []string{"python", "-I", "-S", "-c", `import os, sys
environment = os.path.abspath(".venv")
os.environ["VIRTUAL_ENV"] = environment
os.environ["PATH"] = os.path.join(environment, "bin") + os.pathsep + os.environ["PATH"]
os.execv(sys.argv[1], sys.argv[1:])
`, ".venv/bin/pytest", "--junitxml=.frontseat-pytest.xml"}
	want := &pluginv1.Action{Name: "test", Command: &pluginv1.Command{Arguments: run}, Inputs: []*pluginv1.Input{{Kind: &pluginv1.Input_Repository{Repository: &pluginv1.WholeRepository{}}}, pluginhost.DependencyInput(coordinate, "{root}")}, Tools: []string{"python"}, Kind: &pluginv1.Action_Test{Test: &pluginv1.Test{Report: &pluginv1.TestReport{Source: &pluginv1.ResultSource{Source: &pluginv1.ResultSource_File{File: ".frontseat-pytest.xml"}}, NoTestsExitCode: 5}}}}
	tested := planned(synced("app", "pytest"))
	if !slices.ContainsFunc(tested.GetActions(), func(action *pluginv1.Action) bool { return proto.Equal(action, want) }) {
		t.Errorf("where uv installs pytest the suite has %v, want its test %v", tested.GetActions(), want)
	}
	if untested := planned(synced("app")); slices.ContainsFunc(untested.GetActions(), func(action *pluginv1.Action) bool { return action.GetName() == "test" }) {
		t.Errorf("where uv installs no pytest the suite has %v, want no test", untested.GetActions())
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
