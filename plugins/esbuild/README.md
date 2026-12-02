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
dependencies, and whose `scripts.build` is an esbuild command (through
`npx`, `npm exec`, `pnpm exec`, `yarn`, `cross-env` or an assignment too,
its words quoted as the shell quotes them), is a project
of kind `esbuild-package`:

```json
{"scripts": {"build": "esbuild src/index.ts --bundle --platform=node --outfile=dist/index.js"}}
```

Its one action is:

| Action | What it does |
|---|---|
| `//web:esbuild.compile` | `npm run build`: the build script, as npm runs it |

A package whose build script runs something else, a build program of
esbuild's API among it, is no project of this plugin's.

## What it reads

esbuild reads its entry points, what they import, the `tsconfig.json` and
`package.json` files it finds on its way and what is installed: only
esbuild knows which. The compile is therefore given the whole repository
and the package's installation, and is observed: it is kept by what esbuild
was seen to read, and runs again only where one of those changed. Nothing of a directory whose name begins with a dot is in the repository an
action is given (a `.well-known` among public files, a configuration kept
in `.config/`): what a tool would read there it does not find.

## What it keeps

The directory the command's `--outdir` names, the last of them where
several are written, is a required output: esbuild writes there what it
bundles beside its source maps and styles. The file its `--outfile` names
is required, and what esbuild writes beside it (`<file>.map`,
`<file>.LEGAL.txt`, `<name>.css`, `<name>.css.map`) is kept where it is
written, and nothing else of its directory. The file
`--metafile` names is required too, where it is in no directory kept. A
command that names none of them writes to standard output, which is what
it printed.

## What is refused

Refused `UNIMPLEMENTED` by name: a build script that is more than one
esbuild command, or holds what the shell reads otherwise than as words
(an operator, an expansion, a redirection, a comment), since it may write
elsewhere than its options say (`build-script-not-served`); a
`prebuild` or `postbuild` hook, which npm runs around it
(`build-hooks-not-served`); and `--watch`, `--serve` or `--servedir`, a
build that never ends (`watch-not-served`); and an `--outdir`,
`--outfile` or `--metafile` out of the package or in its `node_modules`,
where nothing esbuild leaves would be kept (`output-outside-not-served`);
an `--outdir` that is the package's own directory, where esbuild writes
beside the sources by names its entry points and options give, which
cannot be listed from the command (`output-at-package-not-served`); and an
`--outfile` beside which a `file` or `copy` loader writes assets, by names
esbuild hashes (`output-assets-not-served`). The compile requires the
package's own installation at its own root (`missing-installation`); a
`packageManager` that names another manager than npm is refused as for
Jest (`package-manager-not-served`).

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
