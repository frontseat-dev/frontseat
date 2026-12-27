package pluginhost_test

import (
	"testing"
	"time"

	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/conformance"
	"github.com/frontseat-dev/frontseat/internal/testing/testbudget"
)

func storybookSource() files {
	return files{
		"app/package.json":       `{"name":"web","devDependencies":{"storybook":"11.1.0"}}`,
		"app/.storybook/main.ts": `export default {framework: "@storybook/html-vite"};`,
	}
}

func storybookFixture() conformance.Fixture {
	compile := observedAction("compile", fromInstallation("storybook", "build", "--output-dir", "storybook-static", "--disable-telemetry")...)
	compile.Inputs = append(compile.Inputs, pluginhost.SourceInput(".storybook/**"), pluginhost.SourceInput("!.storybook/**/node_modules/**"))
	return installedFixture("storybook", "storybook-site", storybookSource(),
		files{"app/package.json": storybookSource()["app/package.json"]},
		files{"app/package.json": `{"name":" ","devDependencies":{"storybook":"11.1.0"}}`},
		[]conformance.Observation{
			{Import: "read", Argument: "app/package.json", Found: true},
			{Import: "glob", Argument: ".storybook/main.js\x00.storybook/main.mjs\x00.storybook/main.cjs\x00.storybook/main.jsx\x00.storybook/main.ts\x00.storybook/main.mts\x00.storybook/main.cts\x00.storybook/main.tsx", Directory: "app", Found: true},
		},
		asBuild(compile, &pluginv1.Output{Path: "storybook-static/"}))
}

func BenchmarkStorybookAnalyze(b *testing.B) {
	plugin := conformance.Plugin(b, "storybook")
	request := &pluginv1.AnalyzeRequest{Roots: []string{"app"}, Context: installedContext()}
	benchmarkAnalysis(b, plugin, "storybook", storybookSource(), request)
}

// go test -run '^$' -bench '^BenchmarkStorybookAnalyze$' -benchmem
// -benchtime=500ms ./build/engine/pluginhost measured 138 us and 517 allocations on arm64.
func TestBudgetOfStorybookAnalysis(t *testing.T) {
	testbudget.Hold(t, testbudget.Budget{Time: 1500 * time.Microsecond, Allocs: 535}, BenchmarkStorybookAnalyze)
}
