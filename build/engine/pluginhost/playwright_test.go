package pluginhost_test

import (
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/conformance"
	"github.com/frontseat-dev/frontseat/internal/testing/testmodule"
)

func playwrightFixture(t *testing.T) conformance.Fixture {
	t.Helper()
	const output = ".frontseat-playwright-imports.json"
	const manifest = `{"name":"web","devDependencies":{"@playwright/test":"1.58.2"}}`
	script, err := testmodule.Read("plugins/playwright/src/discover.mjs")
	if err != nil {
		t.Fatal(err)
	}
	test := readingGenerated(asEvaluation(observedAction("evaluate", "node", "--input-type=module", "-e", string(script), output, "../", "node_modules/.bin/playwright", "test", "--list", "--pass-with-no-tests", "--reporter=list"), output))
	return installedFixture("playwright", "playwright-suite",
		files{"app/package.json": manifest, "app/playwright.config.ts": "export default {}"},
		files{"app/package.json": manifest},
		files{"app/package.json": "{"},
		[]conformance.Observation{
			{Import: "read", Argument: "app/package.json", Found: true},
			{Import: "read", Argument: "app/playwright.config.ts", Found: true},
		}, test)
}
