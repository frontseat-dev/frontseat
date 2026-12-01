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
`.cts`, `.js`, `.mjs`, `.cjs` or `.json`) or runs `tsdown` by a script, is
a project of kind
`tsdown-package`. Its one action is:

| Action | What it does |
|---|---|
| `//web:tsdown.evaluate` | tsdown's own build, run by Node from the package's installation, writing nothing, saying where each of its configurations writes (an evaluation, run as the package is planned) |
| `//web:tsdown.compile` | `npm exec --offline -- tsdown`: bundles the package as its configuration says (declared by the package's Plan, from what the evaluation said) |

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
computed one too, is a required output. A directory out of the package, or
in its `node_modules`, is written and not kept. The evaluation is given the
whole repository and the package's installation, which is built before the
package is planned, and is kept by what tsdown read; the package's Plan
requires its installation and provides nothing.

## What is refused

An evaluation that leaves no list of the directories its tool writes is
refused as `invalid-evaluation`. The compile requires the package's own installation at its own root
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
