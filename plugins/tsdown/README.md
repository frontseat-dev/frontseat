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
`.cts`, `.js`, `.mjs`, `.cjs` or `.json`) or whose build runs `tsdown`, is
a project of kind `tsdown-package`. A package whose only script of
tsdown's is another (`"dev": "tsdown --watch"`) is none. Its actions are:

| Action | What it does |
|---|---|
| `//web:tsdown.evaluate` | tsdown's own build, run by Node from the package's installation, given an entry of its own and stopped once each configuration is resolved, before anything is cleaned, bundled or run: it says where each configuration writes (an evaluation, run as the package is planned) |
| `//web:tsdown.compile` | `npm run build`, the package's build as npm runs it, where it runs tsdown, whatever else it runs (`rimraf dist && tsdown`, `tsc --noEmit && tsdown`); else `npm exec --offline -- tsdown` (declared by the package's Plan, from what the evaluation said) |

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
computed one too, is a required output. Where the build gives tsdown
`-d`, `--out-dir` or `--outDir`, each directory it names is required, and
what the configuration says is optional beside it: tsdown writes there
only for a command that gives none. A directory beneath another is kept by
that one. The evaluation is given the whole repository and the package's
installation, which is built before the package is planned, and is kept by
what tsdown read; the package's Plan requires its installation and
provides nothing.

## What is refused

An evaluation that leaves no list of the directories its tool writes is
refused as `invalid-evaluation`. Refused `UNIMPLEMENTED` by name: an
output directory out of the package, the package's own directory or one in
its `node_modules`, where nothing tsdown leaves would be kept
(`output-outside-not-served`); a package whose tsdown writes its exports
(`exports` in its configuration), which tsdown writes over the
`package.json` it reads, a source no action may write
(`rewrite-not-served`); a build that watches (`-w`, `--watch`,
`watch-not-served`); and one that gives tsdown an option that changes what
it writes as no path says: another configuration or none (`-c`,
`--config`, `--no-config`), another directory (`--cwd`), Vite's
configuration (`--from-vite`), a workspace's packages (`-W`,
`--workspace`, `-F`, `--filter`), an executable (`--exe`), its exports
(`--exports`) or unbundled output (`--unbundle`); and an output directory
named by what the shell expands (`$OUT`), each `build-arguments-not-served`.
The compile requires the package's own installation at its own root
(`missing-installation`). A `package.json` whose name is white space alone is
refused as `invalid-json`, once it names tsdown among its dependencies; a
package that says no name, or an empty one, is named by its directory, as
the npm plugin names it.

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
