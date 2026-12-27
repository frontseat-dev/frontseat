package pluginhost_test

import (
	"testing"
	"time"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/conformance"
	"github.com/frontseat-dev/frontseat/internal/testing/testbudget"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

// typescriptPackage is a package of TypeScript, whose build script no
// plugin reads.
const typescriptPackage = `{"name":"web","scripts":{"build":"tsc -p other.json"},"devDependencies":{"typescript":"7.0.2"}}`

// typescriptSource is a package whose tsconfig.json extends a base above
// it, which names where tsc writes.
func typescriptSource() files {
	return files{
		"app/package.json":   typescriptPackage,
		"app/tsconfig.json":  `{"extends": "../tsconfig.base.json", /* the package's own */ "include": ["src"],}`,
		"tsconfig.base.json": `{"compilerOptions": {"outDir": "${configDir}/dist", "strict": true}}`,
	}
}

// typescriptProjects is the plugin's option, as the host gives it where
// nothing sets it: tsconfig.json.
func typescriptProjects() *typev1.OptionValue {
	return &typev1.OptionValue{Value: &typev1.OptionValue_StringListValue{StringListValue: &typev1.OptionValue_StringList{Values: []string{"tsconfig.json"}}}}
}

func typescriptFixture(t *testing.T) conformance.Fixture {
	t.Helper()
	show := evaluationProgram(t, "sdk/plugin/src/javascript/paths.mjs", "sdk/plugin/src/javascript/angular.mjs", "plugins/typescript/src/plugin/evaluate.mjs")
	fixture := installedFixture("typescript", "typescript-project", typescriptSource(),
		files{"app/package.json": `{"name":"library"}`, "app/tsconfig.json": `{}`},
		files{"app/package.json": `{"name":" ","devDependencies":{"typescript":"7.0.2"}}`, "app/tsconfig.json": `{}`},
		[]conformance.Observation{
			{Import: "read", Argument: "app/package.json", Found: true},
			{Import: "read", Argument: "app/tsconfig.json", Found: true},
		},
		readingGenerated(asEvaluation(observedAction("evaluate", "node", "--input-type=module", "-e", show, ".frontseat-typescript.json", "../", installedRoot, "tsconfig.json"), ".frontseat-typescript.json")))
	fixture.Description.Options = []*pluginv1.OptionDeclaration{{Name: "projects", Default: typescriptProjects(), EntitySettable: true}}
	options := map[string]*typev1.OptionValue{"projects": typescriptProjects()}
	fixture.Analyze.Context.Options = options
	fixture.Arrange.Context.Options = options
	fixture.InvalidArrange.Context.Options = options
	return fixture
}

func BenchmarkTypescriptAnalyze(b *testing.B) {
	plugin := conformance.Plugin(b, "typescript")
	context := installedContext()
	context.Options = map[string]*typev1.OptionValue{"projects": typescriptProjects()}
	request := &pluginv1.AnalyzeRequest{Roots: []string{"app"}, Context: context}
	benchmarkAnalysis(b, plugin, "typescript", typescriptSource(), request)
}

// `go test -run '^$' -bench '^BenchmarkTypescriptAnalyze$' -benchmem
// -count=3 ./pluginhost` (in build/engine, FRONTSEAT_TEST_ARTIFACTS from
// prepare-modules) measured 162–205 us, on a shared machine, and 486
// allocations on 2026-12-04: package.json read for what it depends on and
// then whole, tsconfig.json looked for, and one observed evaluation held
// by the host.
func TestBudgetOfTypescriptAnalysis(t *testing.T) {
	testbudget.Hold(t, testbudget.Budget{Time: 1500 * time.Microsecond, Allocs: 580}, BenchmarkTypescriptAnalyze)
}
