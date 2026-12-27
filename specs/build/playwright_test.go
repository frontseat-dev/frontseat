package build_test

import (
	"strings"
	"testing"

	. "github.com/onsi/gomega"
)

// Playwright / A native API test uses the URL of its Resource, reuses a
// passing result, and runs again when the service changes. No browser,
// checkout server or package lifecycle script is needed.
func TestPlaywrightReachesItsResourceAndKeepsTheResultByTheService(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := spec.pnpmWorkspace("playwright", "pnpm: {}, playwright: {}, backstage: {}, container: {}", "playwright", "backstage", "container")
	const test = "//:playwright.test"
	// Use the pinned BusyBox image of the other service specs.
	service, _, found := strings.Cut(greeterService, "      arguments:")
	spec.Expect(found).To(BeTrue())
	service += `      arguments: [sh, -ec, "echo hello > /tmp/hello && exec httpd -f -p 7000 -h /tmp"]
      ports: {http: 7000}
      ready: [{http: {port: http, path: /hello, body: hello}}]
      exports: {BASE_URL: "http://{host}:{port.http}"}
      writable: [/tmp]
`
	writeService := func(settings string) {
		workspace.write("catalog-info.yaml", greeterComponent(true)+"---\n"+greeterResource(settings))
	}
	writeService(service)
	workspace.write("tests/greeter.spec.ts", workspace.file("tests/greeter.spec.ts")+"\n// "+nonce(spec)+"\n")
	built, first := workspace.builtAndTested(test, test)
	spec.Expect(built.outcome()).To(Equal("SUCCESS"), built.diagnostics())
	spec.Expect(first.outcomeOf(test)).To(Equal("passed"), "%s\n%s", first.diagnostics(), first.printed(test))
	spec.Expect(first.cameFrom(test)).To(Equal("executed"))
	spec.Expect(workspace.tested(test).cameFrom(test)).NotTo(Equal("executed"))
	writeService(strings.Replace(service, "echo hello", "echo hello-again", 1))
	changed := workspace.tested(test)
	spec.Expect(changed.outcomeOf(test)).To(Equal("failed"), "%s\n%s", changed.diagnostics(), changed.printed(test))
	spec.Expect(changed.printed(test)).To(ContainSubstring("greeter response hello-again"))
}

// Playwright / An empty run and a run in which every test is skipped
// report no tests, and a real test failure fails the run.
func TestPlaywrightCountsOnlyTheCasesThatRan(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := spec.pnpmWorkspace("playwright", "pnpm: {}, playwright: {}", "playwright")
	const test = "//:playwright.test"
	for _, body := range []string{"", "test.skip('idle', () => {})"} {
		workspace.write("tests/greeter.spec.ts", "import { test } from '@playwright/test';\n"+body+"\n")
		empty := workspace.tested(test)
		spec.Expect(empty.outcome()).To(Equal("NO_TESTS_FOUND"), "%s\n%s", empty.diagnostics(), empty.printed(test))
		spec.Expect(empty.outcomeOf(test)).To(Equal("idle"))
	}
	workspace.write("tests/greeter.spec.ts", `import { test } from '@playwright/test';
test('failed', () => { throw Error('intentional Playwright failure') });
`)
	failure := workspace.tested(test)
	spec.Expect(failure.outcomeOf(test)).To(Equal("failed"), failure.diagnostics())
	spec.Expect(failure.printed(test)).To(ContainSubstring("intentional Playwright failure"))
}

// Playwright / Chromium reaches the application from a separate Resource.
// The API-only fixture shares the package lock and needs no browser image.
func TestPlaywrightDrivesChromiumInAResource(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := spec.pnpmWorkspace("playwright", "pnpm: {}, playwright: {}, backstage: {}, container: {}", "playwright", "backstage", "container")
	spec.copied("testdata/playwright-browser", workspace.directory)
	const test = "//:playwright.test"
	const script = "tests/greeter.spec.ts"
	workspace.write(script, workspace.file(script)+"\n// "+nonce(spec)+"\n")
	first := workspace.tested(test)
	spec.Expect(first.outcomeOf(test)).To(Equal("passed"), "%s\n%s", first.diagnostics(), first.printed(test))
	spec.Expect(first.cameFrom(test)).To(Equal("executed"))
	workspace.tested(test).ranNothingSince(first)
}

// Playwright / A locked workspace member runs from its own directory
// using the installation produced at the pnpm root.
func TestPlaywrightUsesTheSharedPnpmInstallation(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := spec.pnpmWorkspace("playwright", "pnpm: {}, playwright: {}", "playwright")
	const suite = "//apps/e2e:playwright.test"
	workspace.write("apps/e2e/package.json", workspace.file("package.json"))
	workspace.write("package.json", `{"name":"root","private":true}`)
	workspace.write("pnpm-workspace.yaml", "packages:\n  - apps/*\n")
	workspace.write("pnpm-lock.yaml", strings.Replace(workspace.file("pnpm-lock.yaml"), "  .:\n", "  .: {}\n  apps/e2e:\n", 1))
	workspace.write("playwright.base.ts", "export { testDir } from './defaults';\n")
	workspace.write("defaults.ts", "export const testDir = './tests';\n")
	workspace.write("apps/e2e/playwright.config.ts", "import { testDir } from '../../playwright.base';\nexport default { testDir };\n")
	workspace.remove("playwright.config.ts")
	workspace.write("shared/value.json", "{\"value\":42}\n")
	workspace.write("shared/helper.ts", "export const suffix = '/apps/e2e';\n")
	workspace.write("apps/e2e/tests/member.spec.ts", `import { test, expect } from '@playwright/test';
import { suffix } from '../../../shared/helper';
const data = require('../../../shared/value.json');
test('member', () => {
  expect(process.cwd().endsWith(suffix)).toBe(true);
  expect(data.value).toBe(42);
});
`)
	first := workspace.tested(suite)
	spec.Expect(first.outcomeOf(suite)).To(Equal("passed"), "%s\n%s", first.diagnostics(), first.printed(suite))
	spec.Expect(first.needsOf(suite)).To(ContainElement(pnpmInstall))
	workspace.write("unrelated.ts", "export const value = true;\n")
	repeat := workspace.tested(suite)
	spec.Expect(repeat.outcomeOf(suite)).To(Equal("passed"), repeat.diagnostics())
	spec.Expect(repeat.cameFrom(suite)).NotTo(Equal("executed"))
	workspace.write("defaults.ts", "export const testDir = './tests/.'; // "+nonce(spec)+"\n")
	changed := workspace.tested(suite)
	spec.Expect(changed.outcomeOf(suite)).To(Equal("passed"), changed.diagnostics())
	spec.Expect(changed.cameFrom(suite)).To(Equal("executed"))
	workspace.write("shared/value.json", "{\"value\":43}\n")
	wrong := workspace.tested(suite)
	spec.Expect(wrong.outcomeOf(suite)).To(Equal("failed"), wrong.diagnostics())
	spec.Expect(wrong.printed(suite)).To(ContainSubstring("43"))
	workspace.remove("defaults.ts")
	missing := workspace.tested(suite)
	spec.Expect(missing.diagnostics()).To(ContainSubstring("./defaults"))
}
