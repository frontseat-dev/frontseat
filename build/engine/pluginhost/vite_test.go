package pluginhost_test

import (
	"strings"
	"testing"
	"time"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/conformance"
	"github.com/frontseat-dev/frontseat/testsupport/testbudget"
)

// viteResolve is the program the Vite plugin's evaluation runs: Vite's
// own resolveConfig, as vite build resolves its configuration.
const viteResolve = `const {resolveConfig} = await import("vite"); const {resolve} = await import("node:path"); const {existsSync} = await import("node:fs"); const declared = process.argv[2] === "declared"; const given = process.argv[3]; const mode = given !== undefined && Number.isFinite(+given) ? +given : given; let custom = false; const seen = {name: "frontseat-builder", enforce: "post", config(user) { custom = typeof user.builder?.buildApp === "function"; }}; const config = await resolveConfig({plugins: [seen], mode}, "build", "production", "production"); const builds = (name) => { const build = config.environments[name].build; const input = build.rolldownOptions?.input ?? build.rollupOptions?.input; return Boolean(build.lib) || typeof build.ssr === "string" || input != null || (name === "client" && existsSync(resolve(config.root, "index.html"))); }; const names = config.builder ? Object.keys(config.environments) : [config.build.ssr ? "ssr" : "client"]; const chosen = Boolean(config.builder) && (custom || config.getSortedPlugins("buildApp").length > 0); const outDirs = names.filter((name) => declared || builds(name)).map((name) => resolve(config.root, config.environments[name].build.outDir)); await (await import("node:fs/promises")).writeFile(process.argv[1], JSON.stringify(chosen ? {outDirs: [], optionalOutDirs: outDirs} : {outDirs}));`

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
		asTest(observedAction("test", "npm", "run", "test", "--", "--run")))
}

// TestAVitestSuiteWhoseTestScriptIsNotRunHasItsTestRefusedAlone holds
// that a package that depends on Vitest is a suite: a test script that is
// not one vitest command, or none, refuses its test alone, by name, and
// the analysis is answered. The control is a vitest command, whose test
// is run.
func TestAVitestSuiteWhoseTestScriptIsNotRunHasItsTestRefusedAlone(t *testing.T) {
	plugin := conformance.Plugin(t, "vite")
	for script, reason := range map[string]string{
		`"test":"vitest run"`:                             "",
		`"test":"CI=1 vitest"`:                            "TEST_SCRIPT_NOT_SERVED",
		`"test":"npm run test:unit","test:unit":"vitest"`: "TEST_SCRIPT_NOT_SERVED",
		`"test":"vitest run && eslint ."`:                 "TEST_SCRIPT_NOT_SERVED",
		`"test:unit":"vitest"`:                            "TEST_SCRIPT_NOT_SERVED",
	} {
		s := files{"app/package.json": strings.Replace(`{"name":"web","scripts":{"test":"vitest"},"devDependencies":{"vitest":"5.1.2"}}`, `"test":"vitest"`, script, 1)}
		var answer pluginv1.AnalyzeResponse
		if _, err := plugin.Call(t.Context(), s, "Analyze", &pluginv1.AnalyzeRequest{Roots: []string{"app"}, Context: installedContext()}, &answer); err != nil {
			t.Fatalf("%s refused the analysis: %v", script, err)
		}
		actions := answer.GetAnalyses()[0].GetProjects()[0].GetActions()
		if len(actions) != 1 {
			t.Fatalf("%s: %v", script, actions)
		}
		test := actions[0]
		if said := refusedFor(test); test.GetTest() == nil || said != reason || (reason == "") != (test.GetCommand() != nil) {
			t.Fatalf("%s: the test is refused by %q, want %q: %v", script, said, reason, test)
		}
	}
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
