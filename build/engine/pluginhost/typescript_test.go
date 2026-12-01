package pluginhost_test

import (
	"testing"
	"time"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/conformance"
	"github.com/frontseat-dev/frontseat/testsupport/testbudget"
)

// typescriptPackage is a package that compiles its TypeScript with tsc.
const typescriptPackage = `{"name":"web","scripts":{"build":"tsc --build"},"devDependencies":{"typescript":"7.0.2"}}`

// typescriptSource is a package whose tsconfig.json extends a base above
// it, which names where tsc writes.
func typescriptSource() files {
	return files{
		"app/package.json":   typescriptPackage,
		"app/tsconfig.json":  `{"extends": "../tsconfig.base.json", /* the package's own */ "include": ["src"],}`,
		"tsconfig.base.json": `{"compilerOptions": {"outDir": "${configDir}/dist", "strict": true}}`,
	}
}

func typescriptFixture() conformance.Fixture {
	return installedFixture("typescript", "typescript-project", typescriptSource(),
		files{"app/package.json": `{"name":"library"}`, "app/tsconfig.json": `{}`},
		files{"app/package.json": typescriptPackage, "app/tsconfig.json": `{"compilerOptions": {outDir: "dist"}}`},
		[]conformance.Observation{
			{Import: "read", Argument: "app/package.json", Found: true},
			{Import: "read", Argument: "app/tsconfig.json", Found: true},
			{Import: "read", Argument: "tsconfig.base.json", Found: true},
		},
		asBuild(observedAction("compile", "npm", "exec", "--offline", "--", "tsc", "--build", "--force"), &pluginv1.Output{Path: "dist/", Optional: true}))
}

func BenchmarkTypescriptAnalyze(b *testing.B) {
	plugin := conformance.Plugin(b, "typescript")
	request := &pluginv1.AnalyzeRequest{Roots: []string{"app"}, Context: installedContext()}
	benchmarkAnalysis(b, plugin, "typescript", typescriptSource(), request)
}

// `go test -run '^$' -bench '^BenchmarkTypescriptAnalyze$' -benchmem
// -count=3 ./pluginhost` (in build/engine) measured 107–113 us and 550
// allocations on 2026-12-01: package.json read for what it depends on
// and then whole, a tsconfig.json and the base it extends read, the
// build information looked for, and one observed action held by the
// host.
func TestBudgetOfTypescriptAnalysis(t *testing.T) {
	testbudget.Hold(t, testbudget.Budget{Time: 1500 * time.Microsecond, Allocs: 580}, BenchmarkTypescriptAnalyze)
}
