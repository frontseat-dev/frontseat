# Jest

The `jest` plugin runs one configured Jest suite as one test piece. It
consumes installed dependencies from a package-manager plugin; Node is a
mise tool. The first supported preparation adapter is npm.

```yaml
plugins:
  backstage: {}
  npm: {}
  jest: {}
```

Declare Jest as a direct dependency in a standalone package. Keep options
in native Jest configuration. The inferred `//web:jest.test` action runs
Jest itself, from the package's own installation (`jest --ci --json
--outputFile=.frontseat-jest.json --passWithNoTests`), with the package
source and installed dependencies. The package's scripts are neither run
nor read: not its test script, nor the `pretest` and `posttest` hooks
around it; what a script or a hook would set up, the build gives the test
(the services of its Component, its environment).

Jest owns discovery, configuration, setup/teardown, workers and retries.
JavaScript executes only on the worker. Jest's exit status says whether
the tests that ran passed; whether tests ran is what Jest's own JSON
report says: a run whose report says it did not finish fails though it
ended 0, and an empty selection, which Jest passes as it is told, is
idle, not passed. Source and configuration changes invalidate the piece.

The installation must belong to this package's own repository and root.
A missing package-manager plugin or a provider from elsewhere is refused.
Services come from the owning Component's Resource dependencies and consumed
APIs through the same runtime mechanism as other tests.

The plugin takes no option: a suite is one piece, never cut into shards. A
package that depends on Jest directly is a suite, whatever its scripts
say. It refuses
a `package.json` whose name is white space alone (`invalid-json`); a
package that says no name, or an empty one, is named by its directory,
as the npm plugin names it. Valid and not run yet, and refused
`UNIMPLEMENTED` by name: npm workspaces (`workspaces-not-served`) and a `packageManager` that names
another manager than npm (`package-manager-not-served`); one that names
npm is npm's. pnpm, Yarn, JUnit and Playwright adapters and smaller Jest
pieces remain unimplemented.

## Options

None. The plugin is listed with nothing set, and an option written for
it is refused by name. A suite's own options are in its native
Jest configuration.

```yaml
# frontseat.yaml
plugins:
  jest: {}
```

## Catalog keys

| Key | Read by | What it does |
|---|---|---|
| `spec.frontseat.test` | the host | What the Component's tests are given beyond what the plugin gives them: `inputs` (files, each relative to the catalog file, or from the repository's root written `/…`), `tools` (pinned tools) and `environment` (variables). |
