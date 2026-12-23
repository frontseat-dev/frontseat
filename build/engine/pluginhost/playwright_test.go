package pluginhost_test

import (
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/conformance"
)

func playwrightFixture() conformance.Fixture {
	const report = ".frontseat-playwright.xml"
	const manifest = `{"name":"web","devDependencies":{"@playwright/test":"1.58.2"}}`
	test := asTest(&pluginv1.Action{
		Name:    "test",
		Command: &pluginv1.Command{Arguments: fromInstallation("playwright", "test", "--workers=1", "--forbid-only", "--pass-with-no-tests", "--reporter=list,junit")},
		Inputs:  []*pluginv1.Input{{Kind: &pluginv1.Input_InputSet{InputSet: "javascript-source"}}, pluginhost.DependencyInput(installed, "{root}")},
		Tools:   []string{"node"},
	}, report)
	test.Command.Environment["PLAYWRIGHT_JUNIT_OUTPUT_FILE"] = report
	return installedFixture("playwright", "playwright-suite",
		files{"app/package.json": manifest, "app/playwright.config.ts": "export default {}"},
		files{"app/package.json": manifest},
		files{"app/package.json": "{"},
		[]conformance.Observation{
			{Import: "read", Argument: "app/package.json", Found: true},
			{Import: "read", Argument: "app/playwright.config.ts", Found: true},
		}, test)
}
