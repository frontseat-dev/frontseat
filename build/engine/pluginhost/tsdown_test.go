package pluginhost_test

import (
	"testing"
	"time"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/conformance"
	"github.com/frontseat-dev/frontseat/testsupport/testbudget"
)

// tsdownResolve is the program the tsdown plugin's evaluation runs:
// tsdown's own build, stopped once each configuration is resolved,
// saying where each writes and what package.json it writes exports over.
const tsdownResolve = `const {build} = await import("tsdown"); const stop = new Error("frontseat: resolved"); const outDirs = []; const rewrites = []; const optionalOutDirs = []; const {resolve} = await import("node:path"); const plugin = {name: "frontseat-resolved", async tsdownConfigResolved(config) { outDirs.push(config.outDir); const copies = typeof config.copy === "function" ? await config.copy(config) : config.copy; for (const entry of [copies ?? []].flat()) if (entry && typeof entry === "object" && entry.to) optionalOutDirs.push(resolve(config.cwd, entry.to)); if (config.exe) outDirs.push(resolve(config.cwd, config.exe.outDir || "build")); if (config.exports) rewrites.push(config.pkg.packageJsonPath); config.hooks = {"build:prepare": () => { throw stop; }}; }}; try { await build({entry: {frontseat: "package.json"}, logLevel: "silent", plugins: [plugin]}); } catch (error) { if (error !== stop) throw error; } const entries = {name: "frontseat-entries", tsdownConfigResolved(config) { config.hooks = {"build:prepare": () => { throw stop; }}; }}; try { await build({logLevel: "silent", plugins: [entries]}); } catch (error) { if (error !== stop && String(error?.message).includes("No input files")) { outDirs.length = 0; optionalOutDirs.length = 0; rewrites.length = 0; } } await (await import("node:fs/promises")).writeFile(process.argv[1], JSON.stringify({outDirs, optionalOutDirs, rewrites}));`

// tsdownSource is a package that bundles itself with tsdown.
func tsdownSource() files {
	return files{
		"app/package.json":     `{"name":"web","devDependencies":{"tsdown":"0.23.7"}}`,
		"app/tsdown.config.ts": `export default { entry: ["src/index.ts"] };`,
	}
}

func tsdownFixture() conformance.Fixture {
	return installedFixture("tsdown", "tsdown-package", tsdownSource(),
		files{"app/package.json": `{"name":"web"}`, "app/tsdown.config.ts": `export default {};`},
		files{"app/package.json": `{"name":" ","devDependencies":{"tsdown":"0.23.7"}}`},
		[]conformance.Observation{
			{Import: "read", Argument: "app/package.json", Found: true},
		},
		readingGenerated(asEvaluation(observedAction("evaluate", "node", "--input-type=module", "-e", tsdownResolve, ".frontseat-tsdown.json"), ".frontseat-tsdown.json")))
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
