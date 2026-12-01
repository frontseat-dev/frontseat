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
| `//web:tsdown.compile` | `npm exec --offline -- tsdown`: bundles the package as its configuration says |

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

`dist/`, where tsdown writes unless its configuration says otherwise, is an
optional output. Where a package's configuration names another `outDir`,
tsdown writes there and the compile passes or fails as tsdown does, but
what it wrote is not kept: what a program configures is known only by
running it, and an evaluation, which would, is given no installation to
run tsdown from.

## What is refused

The compile requires the package's own installation at its own root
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
