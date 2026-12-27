package pluginhost_test

import (
	"testing"
	"time"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/conformance"
	"github.com/frontseat-dev/frontseat/internal/testing/testbudget"
)

// tsdownSource is a package that bundles itself with tsdown.
func tsdownSource() files {
	return files{
		"app/package.json":     `{"name":"web","devDependencies":{"tsdown":"0.23.7"}}`,
		"app/tsdown.config.ts": `export default { entry: ["src/index.ts"] };`,
	}
}

func tsdownFixture(t *testing.T) conformance.Fixture {
	return installedFixture("tsdown", "tsdown-package", tsdownSource(),
		files{"app/package.json": `{"name":"web"}`, "app/tsdown.config.ts": `export default {};`},
		files{"app/package.json": `{"name":" ","devDependencies":{"tsdown":"0.23.7"}}`},
		[]conformance.Observation{
			{Import: "read", Argument: "app/package.json", Found: true},
		},
		readingGenerated(asEvaluation(observedAction("evaluate", "node", "--input-type=module", "-e", evaluationProgram(t, "sdk/plugin/src/javascript/paths.mjs", "plugins/tsdown/src/evaluate.mjs"), ".frontseat-tsdown.json", "../", installedRoot), ".frontseat-tsdown.json")))
}

func BenchmarkTsdownAnalyze(b *testing.B) {
	plugin := conformance.Plugin(b, "tsdown")
	request := &pluginv1.AnalyzeRequest{Roots: []string{"app"}, Context: installedContext()}
	benchmarkAnalysis(b, plugin, "tsdown", tsdownSource(), request)
}

// `go test -run '^$' -bench '^BenchmarkTsdownAnalyze$' -benchmem
// -count=3 ./pluginhost` (in build/engine, FRONTSEAT_TEST_ARTIFACTS from
// prepare-modules) measured 185–216 us, on a shared machine, and 467
// allocations on 2026-12-04: package.json read for what it depends on and
// then whole, and one observed evaluation held by the host.
func TestBudgetOfTsdownAnalysis(t *testing.T) {
	testbudget.Hold(t, testbudget.Budget{Time: 1500 * time.Microsecond, Allocs: 525}, BenchmarkTsdownAnalyze)
}
