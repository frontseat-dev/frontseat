package pluginhost_test

import (
	"testing"
	"time"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/conformance"
	"github.com/frontseat-dev/frontseat/internal/testing/testbudget"
)

// angularSource is a workspace of one application, as ng new writes it.
func angularSource() files {
	return files{
		"app/package.json": `{"name":"web","devDependencies":{"@angular/cli":"22.3.0"}}`,
		"app/angular.json": `{
  "version": 1,
  "projects": {"web": {"root": "", "architect": {
    "build": {"builder": "@angular/build:application", "options": {"browser": "src/main.ts"}, "configurations": {"production": {}, "development": {}}},
    "test": {"builder": "@angular/build:unit-test"},
  }}}
}`,
	}
}

func angularFixture(t *testing.T) conformance.Fixture {
	const output = ".frontseat-angular.json"
	program := evaluationProgram(t, "sdk/plugin/src/javascript/angular.mjs", "plugins/angular/src/evaluate.mjs")
	evaluation := asEvaluation(observedAction("evaluate", "node", "--input-type=module", "-e", program, output, "development"), output)
	evaluation.Inputs = []*pluginv1.Input{pluginhost.SourceInput("angular.json"), pluginhost.SourceInput("package.json"), pluginhost.DependencyInput(installed, "{root}")}
	return installedFixture("angular", "angular-workspace", angularSource(),
		files{"app/package.json": `{"name":"web","devDependencies":{"@angular/cli":"22.3.0"}}`},
		files{"app/package.json": "{"},
		[]conformance.Observation{
			{Import: "read", Argument: "app/package.json", Found: true},
			{Import: "read", Argument: "app/angular.json", Found: true},
		},
		evaluation)
}

func BenchmarkAngularAnalyze(b *testing.B) {
	plugin := conformance.Plugin(b, "angular")
	request := &pluginv1.AnalyzeRequest{Roots: []string{"app"}, Context: installedContext()}
	benchmarkAnalysis(b, plugin, "angular", angularSource(), request)
}

// BenchmarkAngularAnalyze measured 880 allocations with the SDK YAML
// reader linked for the asset check, including module instantiation.
func TestBudgetOfAngularAnalysis(t *testing.T) {
	testbudget.Hold(t, testbudget.Budget{Time: 1500 * time.Microsecond, Allocs: 920}, BenchmarkAngularAnalyze)
}
