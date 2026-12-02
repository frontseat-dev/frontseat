# TypeScript

The `typescript` plugin compiles a package's TypeScript as its script runs
`tsc`, with the TypeScript the package's own installation holds.
Node is a mise tool; TypeScript comes from the package's lock, installed by
a package-manager plugin (`npm`, or `yarn` for a workspace's root).

```yaml
plugins:
  npm: {}
  typescript: {}
```

A package whose `package.json` names `typescript` among its own
dependencies, that holds the configuration a `tsc` of its scripts compiles
and that runs `tsc` in one of them (`"build": "tsc -b && vite build"`,
`"typecheck": "tsc --noEmit"`), directly or through `npx`, `npm exec`,
`pnpm exec`, `yarn`, `cross-env` or an assignment, is a project of kind
`typescript-project`. A package whose
check is a framework's wrapper of `tsc` (`vue-tsc`, `svelte-check`), for
which `tsc` alone fails what the package's own check passes, runs no `tsc`
and is no project of this plugin's. Its action is:

| Action | What it does |
|---|---|
| `//web:typescript.compile` | `npm exec --offline -- tsc <the script's arguments>`: checks the package and writes what it emits, as the script's `tsc` does, in the environment the script sets it |

The compiles follow the `tsc` commands of the build script where it runs
one, else of the first script, by name, that runs one that does not
watch: another script that only watches (`"dev": "tsc --watch"`) is passed
over. A
script is read as the shell npm runs it with reads it: commands joined by
`&&`, words quoted as the shell quotes them. A script that runs `tsc` more
than once (`"tsc -p tsconfig.esm.json && tsc -p tsconfig.cjs.json"`) is
compiled once for each, each named for the project it compiles
(`compile/tsconfig.esm`), or for where it is in the script
(`compile/1`) where two compile one project; what the script runs
beside `tsc` is no compile's. Each follows its configuration (`-p`,
`--project`, the project `--build` names, else `tsconfig.json`), its
options, whatever their case (`--outdir`), and `--noEmit`, under which it
only checks and leaves nothing. A
build (`-b`, `--build`) builds the configuration and every project it
references, so a solution file of `"files": []` and `references`, as Vite's
templates write, is built whole, and is given `--force`, which builds every
project whatever build information is there: the worker dates every file
alike, and `tsc --build` takes a project whose `.tsbuildinfo` is no older
than its sources for built, checking nothing. It fails where TypeScript
finds an error, as it does anywhere.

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

What `tsc` writes into is kept where the command line and the repository's
configuration files name it: `--outDir` and `--declarationDir` of the
command, over `outDir` and `declarationDir` of the configuration it
compiles, and those of each configuration it references, each as the nearest file of its `extends`
chain that sets it says, resolved as TypeScript resolves it (relative to
that file, or to the referencing one's directory where it begins
`${configDir}`). Each is an optional output: TypeScript writes nothing
where a configuration says `noEmit`. A directory a base from a package
alone names, one a referenced project of another package names (that
package's), and what TypeScript emits beside the sources where nothing
names a directory, are written and not kept; the compile passes or fails
all the same, as `tsc` does.

## What is refused

A `tsconfig.json`, or a configuration it extends or references, that is no
JSON TypeScript reads (comments and trailing commas are read) is refused as
`invalid-json`; a package whose compile is read through more than 256
configuration files, or a chain of `extends` longer than 64, as one that
extends itself is, as
`configurations-not-served`; a configuration of the package's own, or the
command line, that writes out of the package, at its own directory or into
its `node_modules`, where nothing written is kept, as
`output-outside-not-served`; a script that names `tsc` and is not read as
commands (a pipe, `;`, `||`, a redirection, an expansion) or runs it only
by what is not read (`sh -c 'tsc'`), where it is the build script or no
other script is followed (`script-not-served`); a script followed that
runs `tsc` watching, the build script among them, which never ends
(`watch-not-served`), where another script that only watches is passed
over (`"dev": "tsc --watch"`, `"dev": "concurrently 'tsc -w' 'vite'"`); and a build of several projects at once
(`projects-not-served`); and build information
beside the configuration compiled (`tsconfig.tsbuildinfo` beside
`tsconfig.json`), which a build elsewhere left and `tsc` would write over,
as `build-information-not-served`: remove it, or name it
in `.frontseatignore`. Build information a build elsewhere left beside a
referenced configuration is not looked for, and fails the compile as tsc
fails to write it. A UTF-8 byte-order mark before a configuration is
read past, as TypeScript reads it. The compile requires the package's own
installation at its own root, and is refused `missing-installation`
otherwise. A `package.json` whose name is missing, empty or blank is refused
as `invalid-json`.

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
