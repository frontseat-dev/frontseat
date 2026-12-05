# esbuild

The `esbuild` plugin finds the packages that depend on esbuild, and
refuses their compile by name: esbuild has no configuration of its own
that says what it bundles and where it writes. It is told so by its
command line, in a script, or by a program of its API, and a plugin reads
neither: a script says what a person chose to run, not what the tool
says of its configuration.

```yaml
plugins:
  npm: {}
  esbuild: {}
```

A package whose `package.json` names `esbuild` among its own dependencies
is a project of kind `esbuild-package`. Its one action is:

| Action | What it does |
|---|---|
| `//web:esbuild.compile` | refused, `build-not-described-not-served`, whatever the package's scripts say |

Only the compile is refused: a build that asks for nothing of it runs.
The build is written as an action of the package's Component
(`spec.frontseat.actions`, `docs/configuration.md`), with its command,
what it reads and what it leaves, and the esbuild plugin is then listed
no longer:

```yaml
# web/catalog-info.yaml
spec:
  frontseat:
    actions:
      bundle:
        command: [node_modules/.bin/esbuild, src/index.ts, --bundle, --outfile=dist/index.js]
        tools: [node]
        inputs: [":npm.install", "src/**", package.json]
        outputs: [dist/index.js]
```

The command runs esbuild by its installed entry, never a script: its
`bin`, which may be esbuild's own native program, run as it is.

## Prior art

Nx has no inference plugin for esbuild: `@nx/esbuild:esbuild` runs
esbuild's API with options written in `project.json`, its outputs the
`outputPath` written there; Bazel's `rules_esbuild` declares the entry
points, every source and the output. Both have a person say the build,
as an action of the Component says it here.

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
