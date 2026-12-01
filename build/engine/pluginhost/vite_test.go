package pluginhost_test

import (
	"testing"
	"time"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/conformance"
	"github.com/frontseat-dev/frontseat/testsupport/testbudget"
)

// viteSource is a package that Vite builds and Vitest tests.
func viteSource() files {
	return files{
		"app/package.json":   `{"name":"web","scripts":{"test":"vitest"},"devDependencies":{"vite":"8.4.0","vitest":"5.1.2"}}`,
		"app/vite.config.ts": `export default {};`,
	}
}

func viteFixture() conformance.Fixture {
	return installedFixture("vite", "vite-project", viteSource(),
		files{"app/package.json": `{"name":"web","devDependencies":{"vite":"8.4.0"}}`},
		files{"app/package.json": `{"name":" ","devDependencies":{"vite":"8.4.0"}}`},
		[]conformance.Observation{
			{Import: "read", Argument: "app/package.json", Found: true},
			{Import: "glob", Argument: "vite.config.js\x00vite.config.mjs\x00vite.config.ts\x00vite.config.cjs\x00vite.config.mts\x00vite.config.cts\x00index.html", Directory: "app", Found: true},
		},
		asBuild(observedAction("compile", "npm", "exec", "--offline", "--", "vite", "build"), &pluginv1.Output{Path: "dist/", Optional: true}),
		asTest(observedAction("test", "npm", "run", "test", "--", "--run")))
}

func BenchmarkViteAnalyze(b *testing.B) {
	plugin := conformance.Plugin(b, "vite")
	request := &pluginv1.AnalyzeRequest{Roots: []string{"app"}, Context: installedContext()}
	benchmarkAnalysis(b, plugin, "vite", viteSource(), request)
}

// `go test -run '^$' -bench '^BenchmarkViteAnalyze$' -benchmem -count=3
// ./pluginhost` (in build/engine) measured 99–102 us and 542 allocations
// on 2026-12-01: package.json read for what it depends on and then
// whole, the package's directory globbed for a configuration file or an
// index.html, and two observed actions held by the host.
func TestBudgetOfViteAnalysis(t *testing.T) {
	testbudget.Hold(t, testbudget.Budget{Time: 1500 * time.Microsecond, Allocs: 570}, BenchmarkViteAnalyze)
}
