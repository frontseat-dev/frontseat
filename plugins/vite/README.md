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
`.cjs`, `.mts` or `.cts`) or an `index.html`, or names `vitest` and whose
`scripts.test` is a `vitest` command (`vitest`, `vitest run --coverage`),
is a project of kind `vite-project`. Its actions
are:

| Action | What it does |
|---|---|
| `//web:vite.evaluate` | Vite's own `resolveConfig`, run by Node from the package's installation as `vite build` resolves the configuration, in production, saying where it writes; where the package has Vite and its configuration (an evaluation, run as the package is planned) |
| `//web:vite.compile` | `npm exec --offline -- vite build`, where the package has Vite and its configuration and `vite build` builds something (declared by the package's Plan, from what the evaluation said) or an `index.html` and no configuration |

`vite build` builds the client, or the server where `build.ssr` says so,
and every environment where the configuration has a `builder`; an
environment builds something where it names a library (`build.lib`), a
server entry, or the input of its bundle (`rollupOptions.input`,
`rolldownOptions.input`), or, the client, where the package's root holds
an `index.html`. Where none does, as a configuration of Vitest's alone
(`test`), `vite build` would fail, and the package has no compile, unless
a script of the package runs `vite build` (`"build": "tsc -b && vite
build"`, `npx vite build` too): then the compile is declared, and fails as
that script's `vite build` fails.
| `//web:vite.test` | `npm run test -- --run`, with `CI=true`: the test script, as npm runs it, once, never watching, and in CI, where the package has Vitest |

A package whose build script also type-checks (`tsc -b && vite build`, as
Vite's templates write) is type-checked by the `typescript` plugin, listed
beside this one: its `tsconfig.json` makes it a TypeScript project too.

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
none required. With no
configuration, `dist/` is. The evaluation is given the whole repository and the package's installation,
which is built before the package is planned, and is kept by what Vite
read; the package's Plan requires its installation and provides nothing.
The test leaves nothing; it passes or fails by Vitest's exit code, and one
that finds no test fails, as Vitest does. Vitest runs in CI (`CI`, the
variable it reads for it): elsewhere it writes a snapshot that is not
there and passes, and what it wrote on a worker would be kept nowhere.

## What is refused

An evaluation that leaves no list of the directories its tool writes is
refused as `invalid-evaluation`. Refused `UNIMPLEMENTED` by name: an
output directory out of the package, the package's own directory or one in
its `node_modules`, where nothing Vite leaves would be kept
(`output-outside-not-served`); a `pretest` or `posttest` hook, which npm
runs around the test script (`test-hooks-not-served`); a test script that
runs more than one vitest command, an operator or a redirection among it
(`test-script-not-served`); and a
`packageManager` that names another manager than npm
(`package-manager-not-served`), as for
Jest. The actions require the package's own installation at its own root
(`missing-installation`). A package whose test script runs something else
(`"test:unit": "vitest"` beside it among them) is tested by none of this
plugin's actions. Not served by the host:
a test given services is not observed, so a Vitest test of a Component that
consumes an API is refused by the host.

## Prior art

Nx's `@nx/vite/plugin` infers `build` and `test` targets from each Vite
configuration file, which it loads with Vite to learn `build.outDir`, and
hashes the project's files; `rules_js` runs Vite with a declared output
directory and declared sources. Here the configuration file says a package
is Vite's, and what Vite read is seen rather than hashed or declared.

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
