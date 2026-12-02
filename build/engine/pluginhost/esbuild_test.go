package pluginhost_test

import (
	"testing"
	"time"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/conformance"
	"github.com/frontseat-dev/frontseat/testsupport/testbudget"
)

// esbuildPackage is a package whose build script bundles it with esbuild.
const esbuildPackage = `{"name":"web","scripts":{"build":"esbuild src/index.ts --bundle --outfile=dist/index.js"},"devDependencies":{"esbuild":"0.28.2"}}`

func esbuildFixture() conformance.Fixture {
	return installedFixture("esbuild", "esbuild-package", files{"app/package.json": esbuildPackage},
		files{"app/package.json": `{"name":"library","scripts":{"build":"tsc"}}`},
		files{"app/package.json": `{"name":" ","devDependencies":{"esbuild":"0.28.2"}}`},
		[]conformance.Observation{{Import: "read", Argument: "app/package.json", Found: true}},
		asBuild(observedAction("compile", "npm", "run", "build", "--"), &pluginv1.Output{Path: "dist/index.js"},
			&pluginv1.Output{Path: "dist/index.js.map", Optional: true}, &pluginv1.Output{Path: "dist/index.js.LEGAL.txt", Optional: true},
			&pluginv1.Output{Path: "dist/index.css", Optional: true}, &pluginv1.Output{Path: "dist/index.css.map", Optional: true}))
}

func BenchmarkEsbuildAnalyze(b *testing.B) {
	plugin := conformance.Plugin(b, "esbuild")
	request := &pluginv1.AnalyzeRequest{Roots: []string{"app"}, Context: installedContext()}
	benchmarkAnalysis(b, plugin, "esbuild", files{"app/package.json": esbuildPackage}, request)
}

// `go test -run '^$' -bench '^BenchmarkEsbuildAnalyze$' -benchmem
// -count=3 ./pluginhost` (in build/engine) measured 118–121 us and 471
// allocations on 2026-12-01: package.json read for what it depends on
// and then whole, its build script read as words, and one observed
// action held by the host.
func TestBudgetOfEsbuildAnalysis(t *testing.T) {
	testbudget.Hold(t, testbudget.Budget{Time: 1500 * time.Microsecond, Allocs: 495}, BenchmarkEsbuildAnalyze)
}
