# tsdown

The `tsdown` plugin bundles a package as tsdown bundles it, with the tsdown
the package's own installation holds. Node is a mise tool; tsdown, Rolldown
and the native binding of the worker's platform come from the package's
lock, installed by a package-manager plugin (`npm`, or `yarn` for a
workspace's root).

```yaml
plugins:
  npm: {}
  tsdown: {}
```

A package whose `package.json` names `tsdown` among its own dependencies,
and that holds a tsdown configuration file (`tsdown.config.ts`, `.mts`,
`.cts`, `.js`, `.mjs`, `.cjs` or `.json`) or whose `scripts.build` is a
tsdown command (through `npx`, `npm exec`, `pnpm exec`, `yarn`, `cross-env`
or an assignment too), is a project of kind `tsdown-package`. A package whose only
script of tsdown's is another (`"dev": "tsdown --watch"`) is none. Its
actions are:

| Action | What it does |
|---|---|
| `//web:tsdown.evaluate` | tsdown's own build, run by Node from the package's installation, given what tsdown's command line gives its build of the build script's arguments, in the environment the script sets, and stopped once each configuration is resolved, before anything is cleaned, bundled or run: it says where each configuration writes (an evaluation, run as the package is planned) |
| `//web:tsdown.compile` | `npm run build`, the build script as npm runs it, where it is a tsdown command; else `npm exec --offline -- tsdown`: bundles the package as its configuration and its arguments say (declared by the package's Plan, from what the evaluation said) |

The build script's arguments are given to the evaluation as tsdown's
command line gives them to its build, parsed as cac parses them with
tsdown's options: every option, camel-cased and nested as tsdown does
(`--out-dir lib` is `outDir`, `--deps.never-bundle` is `deps.neverBundle`),
and the words that are no option's as its entries (`tsdown src/cli.ts`),
quoted or not, so that the configuration resolves as the build resolves
it.

## What it reads

A tsdown configuration is a program: it may import anything, read any file
and load plugins, and tsdown then reads the entries, what they import, the
`tsconfig.json` it finds and what is installed. The compile is therefore
given the whole repository and the package's installation, and is
observed: it is kept by what tsdown was seen to read, the configuration and
whatever it loaded among it, and runs again only where one of those
changed. Nothing of a directory whose name begins with a dot is in the repository an
action is given (a `.well-known` among public files, a configuration kept
in `.config/`): what a tool would read there it does not find.

## What it keeps

Each configuration's `outDir`, as tsdown resolved it in the evaluation, a
computed one too, is a required output. The evaluation is given the
whole repository and the package's installation, which is built before the
package is planned, and is kept by what tsdown read; the package's Plan
requires its installation and provides nothing.

## What is refused

An evaluation that leaves no list of the directories its tool writes is
refused as `invalid-evaluation`. Refused `UNIMPLEMENTED` by name: an
output directory out of the package, the package's own directory or one in
its `node_modules`, where nothing tsdown leaves would be kept
(`output-outside-not-served`); a package whose tsdown writes its exports
(`exports` in its configuration, `--exports`), which tsdown writes over
the `package.json` it reads, a source no action may write
(`rewrite-not-served`); a build script that is more than one tsdown
command, or holds what the shell reads otherwise than as words
(`build-script-not-served`); a `prebuild` or `postbuild` hook
(`build-hooks-not-served`); a build script that watches (`-w`, `--watch`,
`watch-not-served`); and one that builds what no output of the package
keeps (`--workspace`, `--exe`), or names no value after an option of
tsdown's that takes one (`build-arguments-not-served`). The
compile requires the package's own installation at its own root
(`missing-installation`). A `package.json` whose name is missing, empty or
blank is refused as `invalid-json`, once it names tsdown among its
dependencies.

## Prior art

Nx infers a build target for Rolldown and Vite from their configuration
files, which it loads with the tool to learn the output directory; moon and
Turborepo run the package's script and hash the files of the package. Here
the configuration file says a package is tsdown's, and what tsdown read is
seen rather than hashed or declared.

## Options

None. The plugin is listed with nothing set, and an option written for
it is refused by name.

```yaml
# frontseat.yaml
plugins:
  tsdown: {}
```

## Catalog keys

None: nothing a catalog file says reaches the plugin.
