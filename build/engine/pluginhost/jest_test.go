package pluginhost_test

import (
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/conformance"
	"github.com/frontseat-dev/frontseat/internal/testing/testbudget"
	"github.com/frontseat-dev/frontseat/internal/testing/testmodule"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"strings"
	"testing"
	"time"
)

// refusedFor is the reason an action is refused by, or nothing where it
// is not refused.
func refusedFor(action *pluginv1.Action) string {
	said := ""
	for _, detail := range action.GetRefusal().GetDetails() {
		var info errdetails.ErrorInfo
		if detail.UnmarshalTo(&info) == nil {
			said = info.GetReason()
		}
	}
	return said
}

func jestContext() *pluginv1.Context {
	return &pluginv1.Context{Profile: typev1.Profile_PROFILE_DEVELOPMENT}
}

func jestFixture() conformance.Fixture {
	coordinate := &pluginv1.Coordinate{Ecosystem: "javascript-install", Name: "web"}
	return conformance.Fixture{
		Name: "jest", ABI: 60, Description: &pluginv1.DescribeResponse{Name: "jest", Interests: []string{"**/package.json", "!**/node_modules/**", "!**/testdata/**"}},
		Source: files{"app/package.json": npmPackage}, Absent: files{"app/package.json": `{"name":"library"}`}, Malformed: files{"app/package.json": strings.Replace(npmPackage, `"name":"web"`, `"name":" "`, 1)}, ErrorCode: "INVALID_JSON",
		Analyze: &pluginv1.AnalyzeRequest{Context: jestContext(), Roots: []string{"app"}},
		Projects: []*pluginv1.Project{{Root: "app", Name: "web", Kind: "jest-suite", Manifest: "app/package.json", AlwaysArranged: true,
			Requires:  []*pluginv1.Requirement{{Coordinate: coordinate, Origin: &pluginv1.Origin{Path: "app/package.json", Line: 1}}},
			Actions:   []*pluginv1.Action{{Name: "test", Command: &pluginv1.Command{Arguments: jest()}, Inputs: []*pluginv1.Input{{Kind: &pluginv1.Input_InputSet{InputSet: "javascript-source"}}, pluginhost.DependencyInput(coordinate, "{root}")}, Tools: []string{"node"}, Kind: &pluginv1.Action_Test{Test: &pluginv1.Test{Report: &pluginv1.TestReport{Source: &pluginv1.ResultSource{Source: &pluginv1.ResultSource_File{File: ".frontseat-jest.json"}}}}}}},
			InputSets: []*pluginv1.InputSet{javascriptSource},
		}},
		Reads:   []conformance.Observation{{Import: "read", Argument: "app/package.json", Found: true}},
		Arrange: &pluginv1.ArrangeRequest{Context: jestContext(), Root: "app", Actions: []string{"test"}, Handed: []*pluginv1.Handoff{{Coordinate: coordinate, Into: "."}}}, Files: []*pluginv1.File{},
		InvalidArrange: &pluginv1.ArrangeRequest{Context: jestContext(), Root: "app", Actions: []string{"test"}}, ArrangeErrorCode: "MISSING_INSTALLATION", ArrangeErrorPath: "app/package.json",
	}
}

// jest is what tests web: Jest itself, writing its JSON report.
func jest() []string {
	return fromInstallation("jest", "--ci", "--json", "--outputFile=.frontseat-jest.json", "--passWithNoTests")
}

// TestJestIsRunItselfWhateverThePackagesScriptsSayAndRequiresItsOwnInstallation
// holds that a package that depends on Jest is tested by Jest itself,
// whatever its scripts say, hooks around them among it: no script is run
// or read. The control is a package whose test script is jest and that
// does not depend on Jest, which is no suite. Its installation is handed
// at its own root alone.
func TestJestIsRunItselfWhateverThePackagesScriptsSayAndRequiresItsOwnInstallation(t *testing.T) {
	t.Parallel()
	plugin := conformance.Plugin(t, "jest")
	manifest := func(scripts string) string {
		return strings.Replace(npmPackage, `"test":"jest"`, scripts, 1)
	}
	assertScriptIndependentSuite(t, plugin, jestContext(), jest(), manifest,
		`{"name":"web","scripts":{"test":"jest"}}`,
		`"test":"jest"`,
		`"test":"jest --passWithNoTests"`,
		`"test":"vitest"`,
		`"lint":"eslint ."`,
		`"pretest":"node setup.js","test":"jest","posttest":"node finish.js"`,
	)
	for _, into := range []string{".", "../other", "", "node_modules"} {
		f := jestFixture()
		f.Arrange.Handed[0].Into = into
		_, err := plugin.Call(t.Context(), f.Source, "Arrange", f.Arrange, new(pluginv1.ArrangeResponse))
		if (err == nil) != (into == ".") {
			t.Fatalf("installation at %q: %v", into, err)
		}
	}
}

func TestNpmPreparesDependenciesWithoutATestRunner(t *testing.T) {
	t.Parallel()
	module, err := testmodule.Plugin("npm")
	if err != nil {
		t.Fatal(err)
	}
	plugin := conformance.Load(t, module)
	s := files{"app/package.json": `{"name":"web","dependencies":{"a-library":"1.0.0"}}`, "app/package-lock.json": strings.ReplaceAll(npmLock, "jest", "a-library")}
	answer := new(pluginv1.AnalyzeResponse)
	if _, err := plugin.Call(t.Context(), s, "Analyze", &pluginv1.AnalyzeRequest{Roots: []string{"app"}, Context: npmContext()}, answer); err != nil {
		t.Fatal(err)
	}
	project := answer.Analyses[0].Projects[0]
	if len(project.Actions) != 3 || project.Actions[0].GetSharedFetch() == nil || len(project.Provides) != 1 {
		t.Fatalf("unexpected preparation: %v", project)
	}
	for _, a := range project.Actions {
		if a.GetTest() != nil {
			t.Fatal("npm declares a test")
		}
	}
}

func BenchmarkJestAnalyze(b *testing.B) {
	module, err := testmodule.Plugin("jest")
	if err != nil {
		b.Fatal(err)
	}
	plugin := conformance.Load(b, module)
	s := files{"app/package.json": npmPackage}
	request := &pluginv1.AnalyzeRequest{Roots: []string{"app"}, Context: jestContext()}
	for b.Loop() {
		answer := new(pluginv1.AnalyzeResponse)
		if _, err := plugin.Call(b.Context(), s, "Analyze", request, answer); err != nil {
			b.Fatal(err)
		}
		if err := pluginhost.CheckAnalysis("jest", request.Roots, answer); err != nil {
			b.Fatal(err)
		}
	}
}

// `mise exec -- go test -run '^$' -bench 'BenchmarkJestAnalyze$' -benchmem
// -count=3 ./build/engine/pluginhost` measured 104–170 us and
// 556–557 allocations on 2026-11-14. Time allows host scheduling noise.
func TestBudgetOfJestAnalysis(t *testing.T) {
	testbudget.Hold(t, testbudget.Budget{Time: 1500 * time.Microsecond, Allocs: 600}, BenchmarkJestAnalyze)
}
