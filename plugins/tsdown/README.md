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

A package whose `package.json` names `tsdown` among its own dependencies
is a project of kind `tsdown-package`, whether it holds a tsdown
configuration file (`tsdown.config.ts`, `.mts`, `.cts`, `.js`, `.mjs`,
`.cjs` or `.json`) or none, which tsdown's own defaults stand for. No
script of the package is read: a build that gives tsdown what its
configuration does not say is an action written on the Component
(`spec.frontseat.actions`, `docs/configuration.md`). Its actions are:

| Action | What it does |
|---|---|
| `//web:tsdown.evaluate` | tsdown's own build, run by Node from the package's installation, given an entry of its own and stopped once each configuration is resolved, before anything is cleaned, bundled or run: it says where each configuration writes (an evaluation, run as the package is planned) |
| `//web:tsdown.compile` | `node_modules/.bin/tsdown` (declared by the package's Plan, from what the evaluation said); none where tsdown says it has no input files: no entry configured, and no `src/index.ts`, its default |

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
computed one too, is a required output. A directory beneath another is
kept by that one. The evaluation is given the whole repository and the package's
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
(`rewrite-not-served`).
The compile requires the package's own installation at its own root
(`missing-installation`). A `package.json` whose name is white space alone is
refused as `invalid-json`, once it names tsdown among its dependencies; a
package that says no name, or an empty one, is named by its directory, as
the npm plugin names it.

## Prior art

Nx infers a build target for Rolldown and Vite from their configuration
files, which it loads with the tool to learn the output directory, never
from a script; moon and Turborepo run the package's script and hash the
files of the package. Here tsdown resolves its configuration on the grid,
and what tsdown read is seen rather than hashed or declared.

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

## Release artifacts

Production packages the required build output directories into a tar. Optional output directories are omitted. To distribute a registry package, provide its manifest and packaging policy separately.
