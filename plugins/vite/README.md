# Vite

The `vite` plugin builds a package as `vite build` builds it, and tests it
as Vitest, Vite's test runner, tests it, with the Vite and Vitest the
package's own installation holds. Node is a mise tool; Vite, Vitest,
Rolldown and the native bindings of the worker's platform come from the
package's lock, installed by a package-manager plugin (`npm`, or `yarn` for
a workspace's root).

```yaml
plugins:
  npm: {}
  vite: {}
```

A package whose `package.json` names `vite` among its own dependencies and
that holds a Vite configuration file (`vite.config.js`, `.mjs`, `.ts`,
`.cjs`, `.mts` or `.cts`) or an `index.html`, or that names `vitest`
among its own dependencies, a suite, is a project of kind `vite-project`.
No script of the package is read for its build: a build that gives Vite
what its configuration does not say (another configuration, a mode, a
root) is an action written on the Component (`spec.frontseat.actions`,
`docs/configuration.md`). Its actions are:

| Action | What it does |
|---|---|
| `//web:vite.evaluate` | Vite's own `resolveConfig`, run by Node from the package's installation as `vite build` resolves the configuration, in production, its own defaults where there is no file, saying where it writes (an evaluation, run as the package is planned) |
| `//web:vite.compile` | `node_modules/.bin/vite build`, where Vite says it writes something (declared by the package's Plan, from what the evaluation said) |
| `//web:vite.test` | Starts the installed Vitest in run mode with its default and JUnit reporters. The JUnit report is written to `.frontseat-vitest.xml` beneath the package in the running action. |

`vite build` builds the client, or the server where `build.ssr` says so,
and every environment where the configuration has a `builder`; an
environment builds something where it names a library (`build.lib`), a
server entry, or the input of its bundle (`rollupOptions.input`,
`rolldownOptions.input`), or, the client, where the package's root holds
an `index.html`. Where none does, as a configuration of Vitest's alone
(`test`), `vite build` would fail, and the package has no compile.

A package that TypeScript checks too (`tsc -b && vite build`, as Vite's
templates write) is a TypeScript project, where the `typescript` plugin is
listed beside this one. TypeScript checks or compiles its own configurations in a separate action.

## What it reads

A Vite configuration is a program: it may import anything, read any file
and load plugins, and Vite and Vitest then read `index.html`, what it and
the tests import, the `tsconfig.json` and PostCSS configuration they find,
`.env` files and what is installed. Each action is therefore given the
whole repository and the package's installation, and is observed: it is
kept by what Vite or Vitest was seen to read, the configuration and
whatever it loaded among it, and runs again only where one of those
changed. Nothing of a directory whose name begins with a dot is in the repository an
action is given (a `.well-known` among public files, a configuration kept
in `.config/`): what a tool would read there it does not find.

## What it keeps

Where the configuration's `build.outDir` leads, resolved by Vite from its
`root`, as the evaluation said, is a required output: a computed one too,
since Vite computed it, and that of every environment built. Where the
builder's `buildApp`, or a plugin's, chooses which environments to build,
each environment's is an optional output: kept where it is written, and
none required. The evaluation sees a `buildApp` as the configuration says
it, a plugin of its own reading the configuration last, and never by how
the function prints. With no configuration, Vite's own default, `dist/`,
is, as Vite resolved it. The evaluation is given the whole repository
and the package's installation, which is built before the package is
planned, and is kept by what Vite read; the package's Plan requires its
installation and provides nothing. The test leaves nothing; it passes or
fails by Vitest's exit code, and one that finds no test fails, as Vitest
does. Vitest runs in CI (`CI`, the variable it reads for it): elsewhere it
writes a snapshot that is not there and passes, and what it wrote on a
worker would be kept nowhere.

## What is refused

An evaluation that leaves no list of the directories its tool writes is
refused as `invalid-evaluation`. Refused `UNIMPLEMENTED` by name: an
output directory out of the package, the package's own directory or one in
its `node_modules`, where nothing Vite leaves would be kept
(`output-outside-not-served`). A `pretest` or `posttest` hook is
accepted and never run: no script is. The actions require the package's own installation at its own root
(`missing-installation`). A test given services runs beside them and its cache key includes all its staged inputs.

## Prior art

Nx's `@nx/vite/plugin` infers `build` and `test` targets from each Vite
configuration file, which it loads with Vite to learn `build.outDir`, and
hashes the project's files; `rules_js` runs Vite with a declared output
directory and declared sources. Here Vite resolves its configuration on the
grid, never a script, and what Vite read is seen rather than hashed or
declared.

## Options

None. The plugin is listed with nothing set, and an option written for
it is refused by name.

```yaml
# frontseat.yaml
plugins:
  vite: {}
```

## Catalog keys

None: nothing a catalog file says reaches the plugin.

## Release artifacts

Production packages the required build output directories into a tar. Optional output directories are omitted.
