package pluginhost_test

import (
	"testing"
	"time"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/conformance"
	"github.com/frontseat-dev/frontseat/testsupport/testbudget"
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

func angularFixture() conformance.Fixture {
	ng := func(name string, arguments ...string) *pluginv1.Action {
		return observedAction(name, fromInstallation("ng", arguments...)...)
	}
	return installedFixture("angular", "angular-workspace", angularSource(),
		files{"app/package.json": `{"name":"web","devDependencies":{"@angular/cli":"22.3.0"}}`},
		files{"app/package.json": `{"name":"web","devDependencies":{"@angular/cli":"22.3.0"}}`, "app/angular.json": `{"projects": {`},
		[]conformance.Observation{
			{Import: "read", Argument: "app/package.json", Found: true},
			{Import: "read", Argument: "app/angular.json", Found: true},
		},
		asBuild(ng("compile/web", "build", "web", "--configuration=development"), &pluginv1.Output{Path: "dist/web/"}),
		asTest(ng("test/web", "test", "web", "--watch=false", "--reporters=default", "--reporters=junit", "--output-file=.frontseat-vitest.xml"), ".frontseat-vitest.xml"))
}

func BenchmarkAngularAnalyze(b *testing.B) {
	plugin := conformance.Plugin(b, "angular")
	request := &pluginv1.AnalyzeRequest{Roots: []string{"app"}, Context: installedContext()}
	benchmarkAnalysis(b, plugin, "angular", angularSource(), request)
}

// `go test -run '^$' -bench '^BenchmarkAngularAnalyze$' -benchmem
// -count=3 ./pluginhost` (in build/engine) measured 120–131 us and 583
// allocations on 2026-12-01: package.json read for what it depends on
// and then whole, angular.json read, and two observed actions held by
// the host.
func TestBudgetOfAngularAnalysis(t *testing.T) {
	testbudget.Hold(t, testbudget.Budget{Time: 1500 * time.Microsecond, Allocs: 615}, BenchmarkAngularAnalyze)
}
