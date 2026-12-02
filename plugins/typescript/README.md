# TypeScript

The `typescript` plugin compiles a package's TypeScript as its build runs
`tsc`, with the TypeScript the package's own installation holds.
Node is a mise tool; TypeScript comes from the package's lock, installed by
a package-manager plugin (`npm`, or `yarn` for a workspace's root).

```yaml
plugins:
  npm: {}
  typescript: {}
```

A package whose `package.json` names `typescript` among its own
dependencies, whose build runs `tsc` (`"build": "tsc -b && vite build"`,
`"build": "tsc -p shared && tsc -p app"`), and that holds a configuration a
`tsc` of it compiles, or gives `tsc` files, is a project of kind
`typescript-project`. A package that runs `tsc` only in another script
(`"typecheck": "tsc --noEmit || true"`, `"clean": "tsc -b --clean"`) is
none, and so is one whose check is a framework's wrapper of `tsc`
(`vue-tsc`, `svelte-check`). Its action is:

| Action | What it does |
|---|---|
| `//web:typescript.compile` | `npm run build`: the package's build, as npm runs it, once, whatever else it runs, each `tsc` of it in order, one reading what another wrote |

The build is `npm run build` as npm runs it: the build script, its
`prebuild` and `postbuild` hooks, and each script it runs by name (`npm
run build:esm`), with their hooks where what runs it runs them: npm and Yarn 1 do,
pnpm and Yarn from its second version do not, Yarn's version read from
the nearest `packageManager` from the package up, as corepack chooses it, else its lockfile, else the repository's pin. It is read by its words alone, as moon
reads a script for its outputs, never as commands: a tool is known to run
by its name among them, and where it writes by the words after an option
that says so in that tool's own commands, up to the next shell operator,
never another's (`tsc -d && tsdown` gives tsdown no `-d`). No other
script is read. A `tsc` command's own words, up to the
next shell operator, say what it compiles: its configuration (`-p`,
`--project`, each project `--build` names, else `tsconfig.json`), or the
files it is given (`tsc src/a.ts --outDir lib`), under which it reads no
configuration; its options are read whatever their case and by one dash or two
(`--outdir`, `-outDir`), and one given twice by the last, as tsc reads
them. It
fails where TypeScript finds an error, as it does anywhere.

## What it reads

TypeScript reads what its configuration leads it to: the bases a
configuration `extends`, from the repository or from a package, the
projects it `references`, its `include` and `files`, the `types` of what is
installed. The compile is therefore given the whole repository and the
package's installation, and is observed: it is kept by what TypeScript was
seen to read, each file by its content and each directory it listed by
the names in it, and runs again only where one of those changed. A file it
did not read changes nothing. Nothing of a directory whose name begins with a dot is in the repository an
action is given (a `.well-known` among public files, a configuration kept
in `.config/`): what a tool would read there it does not find.

## What it keeps

What each `tsc` of the build writes into is kept where its command line and
the repository's configuration files name it: `--outDir` and
`--declarationDir` of the command, over `outDir` and `declarationDir` of
the configuration it compiles, and those of each configuration it
references, each as the nearest file of its `extends` chain that sets it
says, resolved as TypeScript resolves it (relative to that file, or to the
referencing one's directory where it begins `${configDir}`), and its
`--outFile`. A command that only checks (`--noEmit`) keeps nothing. Each
is an optional output: TypeScript writes nothing where a configuration
says `noEmit`. A directory a base from a package alone names, one a
referenced project of another package names (that package's), and what
TypeScript emits beside the sources where nothing names a directory, are
written and not kept; the compile passes or fails all the same, as `tsc`
does.

## What is refused

A `tsconfig.json`, or a configuration it extends or references, that is no
JSON TypeScript reads (comments and trailing commas are read) is refused as
`invalid-json`; a package whose compile is read through more than 256
configuration files, or a chain of `extends` longer than 64, as one that
extends itself is, as
`configurations-not-served`; a configuration of the package's own, or the
command line, that writes out of the package, at its own directory or into
its `node_modules`, where nothing written is kept, as
`output-outside-not-served`; a build that runs `tsc` watching, which
never ends (`watch-not-served`); a `tsc` given files with nothing that
says where it writes (no `--outDir`, `--declarationDir` or `--outFile`),
which writes each beside its source (`output-at-package-not-served`); a
place named by what the shell expands (`build-arguments-not-served`); and
build information
beside the configuration compiled (`tsconfig.tsbuildinfo` beside
`tsconfig.json`), which a build elsewhere left and `tsc` would write over,
as `build-information-not-served`: remove it, or name it
in `.frontseatignore`. Build information a build elsewhere left beside a
referenced configuration is not looked for, and fails the compile as tsc
fails to write it. A UTF-8 byte-order mark before a configuration is
read past, as TypeScript reads it. The compile requires the package's own
installation at its own root, and is refused `missing-installation`
otherwise. A `package.json` whose name is white space alone is refused as
`invalid-json`; a package that says no name, or an empty one, is named by
its directory, as the npm plugin names it.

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

Not served yet: a member of a Yarn workspace, whose installation is its
root's (the `yarn` plugin's README).

## Prior art

Nx's `@nx/js/typescript` plugin infers a `tsc --build` target from each
`tsconfig.json` and computes its outputs from `outDir`, `declarationDir`
and the `references`, read through TypeScript's own parser. Bazel's
`rules_ts` declares every source and output to `ts_project` and forces
`--outDir`; here the inputs are what TypeScript was seen to read, as the
.NET plugin keeps MSBuild.

## Options

None. The plugin is listed with nothing set, and an option written for
it is refused by name.

```yaml
# frontseat.yaml
plugins:
  typescript: {}
```

## Catalog keys

None: nothing a catalog file says reaches the plugin.
