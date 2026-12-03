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
`.cjs`, `.mts` or `.cts`) or an `index.html`, or whose build runs Vite,
or names `vitest` and whose
`scripts.test` is a `vitest` command (`vitest`, `vitest run --coverage`),
is a project of kind `vite-project`. Its actions
are:

| Action | What it does |
|---|---|
| `//web:vite.evaluate` | Vite's own `resolveConfig`, run by Node from the package's installation as `vite build` resolves the configuration, in production or the mode the build gives it, saying where it writes; where the package has Vite and its configuration (an evaluation, run as the package is planned) |
| `//web:vite.compile` | `npm run build`, the package's build as npm runs it, where it runs `vite`, whatever else it runs (`tsc -b && vite build`, `npm run build:client && npm run build:server`); else `npm exec --offline -- vite build`; where the package has Vite and its configuration and Vite writes something (declared by the package's Plan, from what the evaluation said) or an `index.html` and no configuration; refused by name (`build-arguments-not-served`) where the build runs Vite and the package holds neither, since Vite then builds nothing in the package's own directory (`cd site && vite build`) |

`vite build` builds the client, or the server where `build.ssr` says so,
and every environment where the configuration has a `builder`; an
environment builds something where it names a library (`build.lib`), a
server entry, or the input of its bundle (`rollupOptions.input`,
`rolldownOptions.input`), or, the client, where the package's root holds
an `index.html`. Where none does, as a configuration of Vitest's alone
(`test`), `vite build` would fail, and the package has no compile, unless
its build runs Vite: then the compile is declared, and fails as that build
fails.

The build is `npm run build` as npm runs it: the build script, its
`prebuild` and `postbuild` hooks, and each script it runs by name (`npm
run build:esm`), with their hooks where what runs it runs them: npm and Yarn 1 do,
pnpm and Yarn from its second version do not, Yarn's version read from
the nearest `packageManager` from the package up, as corepack chooses it, else its lockfile, else the repository's pin, each by its major alone
(`1.22` is Yarn 1): one of no major known (an address, `latest`) is
refused (`yarn-version-not-served`). It is read by its words alone, as moon
reads a script for its outputs, never as commands: a tool is known to run
by its name among them, and where it writes by the words after an option
that says so in that tool's own commands, up to the next shell operator,
never another's (`tsc -d && tsdown` gives tsdown no `-d`). No other
script is read.

| `//web:vite.test` | `npm run test -- --run`, with `CI=true`: the test script, as npm runs it, once, never watching, and in CI, where the package has Vitest |

A package whose build also type-checks (`tsc -b && vite build`, as Vite's
templates write) is a TypeScript project too, where the `typescript`
plugin is listed beside this one: the host makes its compile and this
one, which run the same build, one action, which runs once and keeps what
each says.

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
the function prints. With no configuration, `dist/` is. Where the build
gives `vite build` an `--outDir`, each directory it names is required, and
what the configuration says is optional beside it; a directory beneath
another is kept by that one. The evaluation is given the whole repository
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
(`output-outside-not-served`); a build that watches or serves (`-w`, `--watch`, `vite`, `vite dev`,
`vite serve`, `vite preview`, `watch-not-served`), each command that
runs Vite read as Vite's command line (cac 7) reads it: an option `build`
does not declare, written before it (`vite --force build`), takes the
next word, and the dev server runs; one that gives Vite `--`, after which
its command line reads no command or option and which cannot be told
from npm's (`npm exec vite -- build`); a root other than the package's
own directory (`vite build sub`; `vite build .` is built); help, or the
version where no command is named, which cac prints in place of running
one;
an option Vite reads by a name the build's readers do not (`--out-dir`);
an option that changes what it writes as no path says: another
configuration (`-c`, `--config`), every environment (`--app`), two modes
(`-m`, `--mode`, a `vite build` that names none building in production;
one is the evaluation's, as `vite build --mode` resolves it, and read as
cac reads it, a number where it is one: `--mode 0123` is 123 to both), a
mode or an `--outDir` the shell expands, or a server entry (`--ssr`) where no
`--outDir` says where it is written; and a build that runs Vite in a
package that holds neither a configuration nor an `index.html`, where
Vite builds nothing in the package's own directory (`cd site && vite
build`) (`build-arguments-not-served`), each of which refuses the compile
alone, the package's test still run; a `pretest` or `posttest` hook, which npm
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

The build script is read through each script it has npm, pnpm or Yarn
run of its package. A command that has the manager run scripts of other
packages (`pnpm -r build`, `--filter`, `--workspaces`, `--prefix` or
`--cwd` naming another directory, `yarn workspace`, `yarn workspaces
foreach`), however the option is written, is not modelled: Frontseat
itself builds every member of a workspace, so such a script is the tool's
own way of doing what Frontseat does. It is read as running no tool of
this package: a monorepo's root that builds its members is no project of
its own, and each member is built by its own build. pnpm's `-w`
(`--workspace-root`) is not followed either: it runs the script of the
workspace's root, which from a member is another package's, and from
the root itself is pointless. One that runs
a script with arguments, which the manager hands the script
(`npm run lib extra`, `pnpm run lib --outDir x`), or after an option that
may take the script's name for its value (`npm run --loglevel warn lib`),
as `build-arguments-not-served`.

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
