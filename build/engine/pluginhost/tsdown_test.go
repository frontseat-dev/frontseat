package pluginhost_test

import (
	"testing"
	"time"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/conformance"
	"github.com/frontseat-dev/frontseat/testsupport/testbudget"
)

// tsdownSource is a package that bundles itself with tsdown.
func tsdownSource() files {
	return files{
		"app/package.json":     `{"name":"web","devDependencies":{"tsdown":"0.23.7"}}`,
		"app/tsdown.config.ts": `export default { entry: ["src/index.ts"] };`,
	}
}

func tsdownFixture() conformance.Fixture {
	return installedFixture("tsdown", "tsdown-package", tsdownSource(),
		files{"app/package.json": `{"name":"web","devDependencies":{"tsdown":"0.23.7"}}`},
		files{"app/package.json": `{"name":" ","devDependencies":{"tsdown":"0.23.7"}}`},
		[]conformance.Observation{
			{Import: "read", Argument: "app/package.json", Found: true},
			{Import: "glob", Argument: "tsdown.config.ts\x00tsdown.config.mts\x00tsdown.config.cts\x00tsdown.config.js\x00tsdown.config.mjs\x00tsdown.config.cjs\x00tsdown.config.json", Directory: "app", Found: true},
		},
		asBuild(observedAction("compile", "npm", "exec", "--offline", "--", "tsdown"), &pluginv1.Output{Path: "dist/", Optional: true}))
}

func BenchmarkTsdownAnalyze(b *testing.B) {
	plugin := conformance.Plugin(b, "tsdown")
	request := &pluginv1.AnalyzeRequest{Roots: []string{"app"}, Context: installedContext()}
	benchmarkAnalysis(b, plugin, "tsdown", tsdownSource(), request)
}

// `go test -run '^$' -bench '^BenchmarkTsdownAnalyze$' -benchmem
// -count=3 ./pluginhost` (in build/engine) measured 91–94 us and 501
// allocations on 2026-12-01: package.json read for what it depends on
// and then whole, the package's directory globbed for a configuration
// file, and one observed action held by the host.
func TestBudgetOfTsdownAnalysis(t *testing.T) {
	testbudget.Hold(t, testbudget.Budget{Time: 1500 * time.Microsecond, Allocs: 525}, BenchmarkTsdownAnalyze)
}
