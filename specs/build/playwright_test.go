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
