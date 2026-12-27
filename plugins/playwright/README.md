# Playwright Test

Run Playwright suites with `@playwright/test` declared in the package
or at its pnpm workspace root. API tests can use an HTTP Resource
alone. A browser test can also connect to Chromium in a separate Resource.

```yaml
# frontseat.yaml
plugins:
  pnpm: {}
  playwright: {}
  backstage: {}
  container: {}
```

Pin Node and pnpm with mise and commit their worker locks and the
package's pnpm lock. Select the suite with `frontseat test //e2e:playwright.test`
or `frontseat test e2e/`. A build prepares the installation and runs no
tests. The plugin can consume any package manager's compatible
`javascript-install` at the package root. A pnpm member must appear in the nearest lock's
`importers`. It runs in its own directory with the workspace installation
and automatically includes shared modules loaded during collection.
The plugin prefers
a locally declared launcher when present. A nested lock takes precedence.
An ancestor Yarn installation cannot supply the suite.

## Discovery and execution

A package must have a sibling `playwright.config` with a `.ts`, `.js`,
`.mts`, `.mjs`, `.cts` or `.cjs` suffix. Analysis checks presence without
executing the configuration. Playwright loads it in the test sandbox and
owns project selection, matching files, fixtures, global setup and teardown,
project dependencies, and retries. One action per suite keeps those phases
together. A suite with no configuration is ignored to avoid claiming
unrelated JavaScript tests.

For a nested package the worker first runs `playwright test --list`
with CI enabled. This loads configuration and top-level test code, so
keep side effects out of module initialization. Test bodies run only
during the test action. Nested suites require a Node pin that supports
[`--permission-audit`](https://nodejs.org/api/permissions.html#audit-mode).
Node reports file accesses to the discovery process. Frontseat includes
shared files read at collection time, including transitive imports,
JSON and configuration files. Keep service access and references to
test-only outputs inside test bodies or fixtures. Collection runs before
test resources start and before test-only outputs are available.
An unrelated edit can repeat discovery while reusing the test result.
A root suite already receives ordinary repository sources.

Use `spec.frontseat.test.inputs` for shared files that collection does
not open. Examples include fixtures read inside a test body, a global
setup script located only by `require.resolve()`, and directories whose
entries supply test names through `readdirSync()`.

The command runs in the package directory with `CI=true` and
`PLAYWRIGHT_JUNIT_OUTPUT_FILE=.frontseat-playwright.xml`.

```sh
node_modules/.bin/playwright test --workers=1 --forbid-only --pass-with-no-tests --reporter=list,junit
```

A single worker limits contention within each action. The grid can run
independent suites in parallel. The CLI selects the list and JUnit reporters,
overriding configured reporters such as Allure. Package scripts and their
lifecycle hooks do not run. Playwright's own configuration can still run a
`webServer` command. For a Frontseat-managed provider, conditionally disable
that command when its exported URL is present.

The SDK reads the JUnit report, counts executed cases, and excludes skipped
cases. An empty or all-skipped suite is idle. When no selected test ran,
`frontseat test` returns `NO_TESTS_FOUND`. Failed assertions and runner
errors fail the action. Missing or incomplete reports cannot prove a
successful run. The plugin does not publish traces, screenshots, videos or
HTML reports. Avoid writing credentials or session data to captured output.

## Services and inputs

The package's Component can depend on a Resource through `spec.dependsOn`
or consume an API provided by another Component. Frontseat starts the
provider and its dependencies, waits for readiness, exports addresses to
the test and owns cleanup. The application can be a built program or a
digest-pinned container. For example, a Resource called `greeter` with an
HTTP port can export `BASE_URL` as `http://{host}:{port.http}`. The suite
can read it in its own config.

```ts
import { defineConfig } from '@playwright/test';

export default defineConfig({
  testDir: './tests',
  use: { baseURL: process.env.BASE_URL },
});
```

Use Playwright's `request` fixture to exercise that endpoint without a
browser. The grid spec `TestPlaywrightReachesItsResourceAndKeepsTheResultByTheService`
demonstrates the catalog wiring, a cache hit and a changed provider.
`TestPlaywrightCountsOnlyTheCasesThatRan` checks failures and idle runs.

The action consumes the installed dependency tree and package source,
including generated inputs. The ordinary JavaScript source set excludes
`node_modules` and does not open hidden directories. Declare runtime-only fixtures
or generated programs with `spec.frontseat.test.inputs`. The
test does not receive the developer's environment. Use a local test
identity provider, isolated accounts and deterministic seed data. Live
external state does not belong in a cacheable suite. A service's definition,
program or image, and the test inputs affect reuse. A mutable deployment
behind a constant URL would change without changing that key.

## Chromium as a test Resource

The [browser fixture](../../specs/build/testdata/playwright-browser/catalog-info.yaml)
declares a small HTTP application and a Chromium Resource that depends on
it. The suite depends on both. The browser and the suite each need a
route to the application. The fixture uses distinct ports so both see
the same application URL. The browser exposes its Chrome DevTools Protocol
endpoint on loopback. Frontseat checks its TCP port because Chromium
rejects the HTTP probe’s `Host: service` header. The
[test](../../specs/build/testdata/playwright-browser/tests/greeter.spec.ts)
connects with `chromium.connectOverCDP`, opens a page, clicks a button
and checks that the page changed.

The image tag matches the client in the pnpm lock. Its digest pins the
multi-platform index so each worker selects its own Linux image. Update
both together. On a slow connection, prefetch the image into a running
local stack before the test if the worker times out pulling it.

```sh
docker exec --user frontseat frontseat-stack podman pull mcr.microsoft.com/playwright@sha256:6446946a1d9fd62d9ae501312a2d76a43ee688542b21622056a372959b65d63d
mise run go:test -- -count=1 -run '^TestPlaywrightDrivesChromiumInAResource$' ./specs/build/
```

This fixture disables Chromium's internal sandbox inside the isolated
Resource and loads only trusted inline test HTML. Keep the debugging
endpoint private to the test. Do not use this configuration for untrusted
pages. Suites that use Playwright's default local browser launch need
explicit connection setup. This example covers Chromium over CDP only.

## Remaining work

* Keep browser-free suites independent of browser images and downloads.
  Tests run offline with their declared services. Never run
  `playwright install` during a test.
* For native Playwright fixtures, investigate a Resource running a
  compatible Playwright server. Pin its image by digest and align the
  server and browser revisions with the locked client. Supply the service's
  WebSocket address in `use.connectOptions.wsEndpoint`. Give the browser
  service its own dependency on the application, a readiness check,
  writable profile and temporary directories, and enough shared memory.
  Verify that the browser can reach the application's advertised URL from
  its own sandbox. The test's loopback may have a different meaning there.
  Require a real page navigation, teardown, isolation from another suite,
  and invalidation on an image or app change before claiming support.
* An alternative for local launch is a separately fetched, integrity-checked
  browser tree selected from the locked `playwright-core` browser metadata,
  plus matching system libraries and fonts in the worker. This needs
  platform and provisioning decisions. Never silently substitute Chromium
  for an explicitly selected Edge channel.
* Additional iterations should preserve
  diagnostics while controlling report retention, and measure whether
  native sharding is worth repeated setup. Per-file scheduling must respect
  serial groups and project dependencies.
* A suite configured with a Windows executable path needs a portable
  launch configuration on Linux. Verify that its browser channel, login
  flow, test identity, application services and teardown work together.
  Decide how to retain sensitive reports and recordings before enabling
  them. Keep live credentials and local environment files out of the build.

## Prior art

| Source and commit | Decision |
|---|---|
| Frontseat archive `5742fcb0`, `plugins/playwright/internal/{discover,actions,browsers}` | Retain direct runner execution and Resource URLs. Defer per-file scheduling and replace hard-coded browser version tables with explicit provisioning. |
| Nx `995f5ba0f9`, `packages/playwright/src/plugins/plugin.ts` | Nx infers a suite from config, can split test files and models web servers. Start at suite scope with declared providers. |
| Bazel `94776af184`, `TestStrategy.java`, rules_js `272208f`, `js/private/js_binary.bzl`, rules_playwright `bf4a6ac`, `playwright/private/{unzip_browser,select_exec}.bzl` | Bazel isolates test directories, js_test stages Node inputs and rules_playwright exposes a browser tree. Separate installation, tests and browser inputs. |
| rules_go `f9689452`, `go/tools/bzltestutil/chdir/init.go`, rules_rust `d46392a`, `rust/runfiles/runfiles.rs` | Both resolve test files against staged locations. Keep package-relative paths and explicit extra inputs. |
| Buck2 `903bfd7`, `prelude/test/inject_test_run_info.bzl`, Pants `511d4a7de5`, `src/python/pants/backend/javascript/goals/test.py` | Buck2 exposes the test command to the runner. Pants groups compatible JavaScript tests over a package environment. Give the host a typed test and Playwright the suite. |
| Please `1419d4aa`, `src/remote/action.go`, moon `97113e0783`, `crates/task/src/task.rs`, bob `b7a57f2`, `pkg/cmdutil/run.go` | Please sets the test directory, moon models CI participation, and bob sets command scope explicitly. Run from the package with deterministic CI settings. |

The fixture's locked Playwright 1.58.2 supplies the config lookup in
`lib/common/configLoader.js`, runner flags in `lib/program.js`, report
destination in `lib/reporters/base.js` and connection handling in
`lib/index.js`.

## Options

None.

## Catalog keys

The host handles `spec.frontseat.test`, service references and provider
settings. The Playwright plugin introduces no additional keys.
