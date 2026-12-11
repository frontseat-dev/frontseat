package pluginhost_test

import (
	"testing"
	"time"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/conformance"
	"github.com/frontseat-dev/frontseat/testsupport/testbudget"
)

// viteResolve is the program the Vite plugin's evaluation runs: Vite's
// own resolveConfig, as vite build resolves its configuration.
const viteResolve = `const {resolveConfig} = await import("vite"); const {resolve} = await import("node:path"); const {existsSync} = await import("node:fs"); let custom = false; const seen = {name: "frontseat-builder", enforce: "post", config(user) { custom = typeof user.builder?.buildApp === "function"; }}; const config = await resolveConfig({plugins: [seen]}, "build", "production", "production"); const builds = (name) => { const build = config.environments[name].build; const input = build.rolldownOptions?.input ?? build.rollupOptions?.input; return Boolean(build.lib) || typeof build.ssr === "string" || input != null || (name === "client" && existsSync(resolve(config.root, "index.html"))); }; const names = config.builder ? Object.keys(config.environments) : [config.build.ssr ? "ssr" : "client"]; const chosen = Boolean(config.builder) && (custom || config.getSortedPlugins("buildApp").length > 0); const outputs = {outDirs: [], optionalOutDirs: []}; for (const name of names.filter(builds)) { const {outDir, write} = config.environments[name].build; const dirs = chosen || write === false ? outputs.optionalOutDirs : outputs.outDirs; dirs.push(resolve(config.root, outDir)); }; await (await import("node:fs/promises")).writeFile(process.argv[1], JSON.stringify(outputs));`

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
		asEvaluation(observedAction("evaluate", "node", "--input-type=module", "-e", viteResolve, ".frontseat-vite.json"), ".frontseat-vite.json"),
		asTest(observedAction("test", vitest()...), ".frontseat-vitest.xml"))
}

// vitest is what tests web, setting the JUnit report path from the package
// directory where the action runs.
func vitest() []string {
	return []string{"node", "--input-type=module", "-e", `import { resolve } from "node:path";
import { startVitest } from "vitest/node";

await startVitest("test", [], {
    watch: false,
    passWithNoTests: true,
    reporters: ["default", ["junit", { outputFile: resolve(process.argv[1]) }]],
});
`, ".frontseat-vitest.xml"}
}

// TestAVitestSuiteIsTestedByVitestItselfWhateverItsScriptsSay holds that
// a package that depends on Vitest is a suite, tested by Vitest itself,
// whatever its scripts say, hooks around them among it: no script is run
// or read. The control is a package whose test script is vitest and that
// does not depend on Vitest, which is no suite.
func TestAVitestSuiteIsTestedByVitestItselfWhateverItsScriptsSay(t *testing.T) {
	t.Parallel()
	manifest := func(scripts string) string {
		return `{"name":"web","scripts":{` + scripts + `},"devDependencies":{"vitest":"5.1.2"}}`
	}
	assertScriptIndependentSuite(t, conformance.Plugin(t, "vite"), installedContext(), vitest(), manifest,
		`{"name":"web","scripts":{"test":"vitest"},"devDependencies":{"vite":"8.4.0"}}`,
		`"test":"vitest"`,
		`"lint":"eslint ."`,
		`"test":"CI=1 vitest run && eslint ."`,
		`"test":"npm run test:unit","test:unit":"vitest"`,
		`"test":"vitest --reporter=junit --outputFile=junit.xml"`,
		`"pretest":"node setup.js","test":"vitest","posttest":"node finish.js"`,
	)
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
