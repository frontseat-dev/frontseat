# esbuild

The `esbuild` plugin bundles a package as its build script runs esbuild,
with the esbuild the package's own installation holds. Node is a mise tool;
esbuild, and the native program of the worker's platform that it runs, come
from the package's lock, installed by a package-manager plugin (`npm`, or
`yarn` for a workspace's root).

```yaml
plugins:
  npm: {}
  esbuild: {}
```

esbuild has no configuration file: a package says how it bundles in its
build script. A package whose `package.json` names `esbuild` among its own
dependencies, and whose build runs `esbuild`, is a project of kind
`esbuild-package`:

```json
{"scripts": {"build": "esbuild src/index.ts --bundle --platform=node --outfile=dist/index.js"}}
```

Its one action is:

| Action | What it does |
|---|---|
| `//web:esbuild.compile` | `npm run build`: the package's build, as npm runs it, whatever else it runs (`rimraf dist && esbuild …`, `npm run build:esm && npm run build:cjs`) |

The build is `npm run build` as npm runs it: the build script, its
`prebuild` and `postbuild` hooks, and each script it runs by name (`npm
run build:esm`), with their hooks where what runs it runs them: npm and Yarn 1 do,
pnpm and Yarn from its second version do not, Yarn's version read from
the nearest `packageManager` from the package up, as corepack chooses it, else its lockfile, else the repository's pin. It is read by its words alone, as moon
reads a script for its outputs, never as commands: a tool is known to run
by its name among them, and where it writes by the words after an option
that says so in that tool's own commands, up to the next shell operator,
never another's (`tsc -d && tsdown` gives tsdown no `-d`). No other
script is read.

A package whose build runs something else, a build program of esbuild's
API among it (`node build.mjs`), is no project of this plugin's.

## What it reads

esbuild reads its entry points, what they import, the `tsconfig.json` and
`package.json` files it finds on its way and what is installed: only
esbuild knows which. The compile is therefore given the whole repository
and the package's installation, and is observed: it is kept by what esbuild
was seen to read, and runs again only where one of those changed. Nothing of a directory whose name begins with a dot is in the repository an
action is given (a `.well-known` among public files, a configuration kept
in `.config/`): what a tool would read there it does not find.

## What it keeps

Each directory an `--outdir` of the build names is a required output:
esbuild writes there what it bundles beside its source maps and styles.
Each file an `--outfile` names is required, and what esbuild writes beside
it (`<file>.map`, `<file>.LEGAL.txt`, `<name>.css`, `<name>.css.map`) is
kept where it is written, and nothing else of its directory. Each file a
`--metafile` names is required too, where it is in no directory kept.
What is beneath a directory kept is kept by it.

## What is refused

Refused `UNIMPLEMENTED` by name: a build that names no `--outdir` and no
`--outfile`, whose esbuild writes to standard output, which nothing keeps
(`output-not-served`); `--watch`, `--serve` or `--servedir`, a build that
never ends (`watch-not-served`); an `--outdir`, `--outfile` or
`--metafile` out of the package or in its `node_modules`, where nothing
esbuild leaves would be kept (`output-outside-not-served`), or named by
what the shell expands (`build-arguments-not-served`); an `--outdir` that
is the package's own directory, where esbuild writes beside the sources by
names its entry points and options give, which cannot be listed from the
build (`output-at-package-not-served`); and an `--outfile` beside which a
`file` or `copy` loader writes assets, by names esbuild hashes
(`output-assets-not-served`). The compile requires the package's own
installation at its own root (`missing-installation`); a `packageManager`
that names another manager than npm is refused as for Jest
(`package-manager-not-served`).

The build script is read through each script it has npm, pnpm or Yarn
run of its package. A command that has the manager run scripts of other
packages (`pnpm -r build`, `--filter`, `--workspaces`, `--prefix` or
`--cwd` naming another directory, `yarn workspace`, `yarn workspaces
foreach`), however the option is written, is not modelled: Frontseat
itself builds every member of a workspace, so such a script is the tool's
own way of doing what Frontseat does. It is read as running no tool of
this package: a monorepo's root that builds its members is no project of
its own, and each member is built by its own build. pnpm's `-w`, which runs the script of the workspace's root (where
pnpm finds `pnpm-workspace.yaml` from the package up), is this package's
own at that root, and followed, and another's in a member; it is no
tool here where pnpm would refuse it (a misnamed workspace file is
nearer), and where the repository's mise settings may say the workspace
is elsewhere (`NPM_CONFIG_WORKSPACE_DIR`, or an environment read from a
file), which a plugin cannot read whole. One that runs
a script with arguments, which the manager hands the script
(`npm run lib extra`, `pnpm run lib --outDir x`), or after an option that
may take the script's name for its value (`npm run --loglevel warn lib`),
as `build-arguments-not-served`.

## Prior art

Nx's `@nx/esbuild:esbuild` executor runs esbuild's API with options written
in `project.json`, its outputs the `outputPath` written there; Bazel's
`rules_esbuild` declares the entry points and every source, and the output
directory or file; moon and Turborepo run the package's own script. Here the
package's own script runs, its output is read from its options, and what
esbuild read is seen rather than declared.

## Options

None. The plugin is listed with nothing set, and an option written for
it is refused by name.

```yaml
# frontseat.yaml
plugins:
  esbuild: {}
```

## Catalog keys

None: nothing a catalog file says reaches the plugin.
