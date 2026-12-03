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

Declare Jest as a direct dependency in a standalone package, with
`"scripts": {"test": "jest"}`. Keep options in native Jest configuration.
The inferred `//web:jest.test` action runs `npm run test -- --ci` with the
package source and installed dependencies. Native script variables and
installed commands on `PATH` remain available.

Jest owns discovery, configuration, setup/teardown, workers and retries.
JavaScript executes only on the worker. Native output and exit status
determine the result; reports are not normalized. Empty selections retain
Jest's native behavior. Source and configuration changes invalidate the piece.

The installation must belong to this package's own repository and root.
A missing package-manager plugin or a provider from elsewhere is refused.
Services come from the owning Component's Resource dependencies and consumed
APIs through the same runtime mechanism as other tests.

The plugin takes no option: a suite is one piece, never cut into shards. A
test script that names `jest` and is more than `jest` (that passes
arguments) refuses the package's test alone, `UNIMPLEMENTED` by name
(`test-script-not-served`): the rest of a build runs. A package with no
test script, or one that names no `jest` (another runner's), is no suite. It refuses a `package.json` whose name is white
space alone (`invalid-json`); a package that says no name, or an empty one, is named by
its directory, as the npm plugin names it. Valid and not run yet, and refused `UNIMPLEMENTED` by
name: pretest/posttest hooks (`test-hooks-not-served`), npm workspaces
(`workspaces-not-served`) and a `packageManager` that names another
manager than npm (`package-manager-not-served`); one that names npm is
npm's. pnpm, Yarn, JUnit and Playwright adapters and
smaller Jest pieces remain unimplemented.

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
