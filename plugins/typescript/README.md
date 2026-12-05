# TypeScript

The `typescript` plugin compiles and type-checks a package's projects with the TypeScript the
package's own installation holds. Node is a mise tool; TypeScript comes
from the package's lock, installed by a package-manager plugin (`npm`, or
`yarn` for a workspace's root).

```yaml
plugins:
  npm: {}
  typescript: {}
```

The plugin starts with the configurations in `projects` (defaulting to
`tsconfig.json`) and follows their TypeScript references. Angular, tsdown
and Vite own the configurations they name in the same package. Frontseat
asks the installed
tools to resolve their settings, including Angular's default
`tsconfig.spec.json`. tsdown's automatic lookup leaves the configuration
available for a standalone type-check. Observing tsdown configuration
requires tsdown 0.21.9 or later.

A configuration needs at least one TypeScript input. A solution file
without inputs can still lead to projects through its references.

| Action | What it does |
|---|---|
| `//web:typescript.evaluate` | Resolves ownership and runs `tsc --showConfig` on the remaining configurations. |
| `//web:typescript.compile` | Emits from configurations with an explicit `outDir`, `outFile`, or a declaration-only `declarationDir`. Uses `tsc --build` when every reference is included in the compile. |
| `//web:typescript.check` | Runs `tsc --noEmit` on projects with `noEmit` or without an explicit output location. It fails on type errors and keeps no files. |

When a compile references a project outside its compile action,
Frontseat invokes `tsc --project` on the selected emitting projects in
dependency order. TypeScript still requires the declarations of any
referenced project whose output the compiler consumes. A check receives
outputs from the compile in its own package. Declarations produced only
by another package need a configured handoff.

## What it reads

The evaluation loads the native tool configurations from the installed packages.
TypeScript reads what its configuration leads it to: the bases a
configuration `extends`, from the repository or from a package, the
projects it `references`, its `include` and `files`, the `types` of what is
installed. The evaluation and the compile are therefore given the whole
repository and the package's installation, and are observed: each is kept
by what TypeScript was seen to read, each file by its content and each
directory it listed by the names in it, and runs again only where one of
those changed. Nothing of a directory whose name begins with a dot is in
the repository an action is given (a `.well-known` among public files, a
configuration kept in `.config/`): what a tool would read there it does
not find.

## What it keeps

The compile keeps the products of each emitting configuration, as TypeScript resolved its options, each required where
the configuration compiles implementation files. It keeps the directory
its JavaScript goes to (`outDir`), or its `outFile` (with its map under
`sourceMap`), and where its declarations go (`declarationDir`, else
`outDir`, else beside the `outFile`, with its map under `declarationMap`),
under `declaration`, `composite` or `emitDeclarationOnly`. A declaration-only compile keeps the declarations.
Its build information is kept too, optional, where TypeScript places it
(`tsBuildInfoFile`; else beside the `outFile`; else beneath `outDir` by
where the configuration is relative to `rootDir`; else beside the
configuration): it is no product, and a TypeScript before 5.6 writes it
only where the configuration is incremental; where it is out of the
package or in its installation (Vite's template keeps it in
`node_modules/.tmp`) it is written and not kept. A configuration of
another package can be built as a reference. Its outputs are retained by
its own package's build.

## What is refused

A configuration of the package's own that writes out of the package, at
its own directory or into its `node_modules`, where nothing written is
kept, as `output-outside-not-served`; build information where tsc would write
it that a build elsewhere left, as `build-information-not-served`: remove
it, or name it in `.frontseatignore`; a package that holds some of the
projects the option names and not others, as `missing-project`; and what
the evaluation left that is not what TypeScript says, as
`invalid-evaluation`. A configuration TypeScript cannot read fails the
evaluation with what tsc printed. The compile requires the package's own
installation at its own root, and is refused `missing-installation`
otherwise. A `package.json` whose name is white space alone is refused as
`invalid-json`; a package that says no name, or an empty one, is named by
its directory, as the npm plugin names it.

Not served yet: a member of a Yarn workspace, whose installation is its
root's (the `yarn` plugin's README).

## Prior art

- Nx `995f5ba0f9` uses the TypeScript parser in
  `packages/js/src/plugins/typescript/plugin.ts`, offers a standalone
  `--noEmit` mode in `typecheck-target.ts`, and asks Vite's `resolveConfig`
  in `packages/vite/src/plugins/plugin.ts`. Frontseat uses the installed
  tools and keeps the same distinction between a check and an emitting build.
- Bazel `94776af184` runs declared tool actions in `SpawnAction.java`.
  `rules_ts` `b179426` declares outputs in `ts/defs.bzl` and validates
  configuration with TypeScript. Frontseat uses `--showConfig` to derive
  those outputs. `rules_go` `f9689452` and `rules_rust` `d46392a`
  likewise attach language compiler inputs and products to explicit actions
  in `go/private/rules/library.bzl` and `rust/private/rustc.bzl`.
- Buck2 `903bfd7` delegates JS bundle work to the worker in
  `prelude/js/js_bundle.bzl`; its prelude also asks Go through
  `prelude/go/go_list.bzl`. Frontseat delegates configuration resolution
  to the build tool and plans the resulting command.
- Pants `511d4a7de5` makes package scripts cacheable targets in
  `backend/javascript/package_json.py`. Please `1419d4aa` exposes
  explicit `build_rule` in `rules/builtins.build_defs`; `please-js`
  `e630204` runs `tsc -p` on a declared config in
  `build_defs/javascript.build_defs`. Bob `b7a57f2` executes explicit
  pipeline tasks in `bob/run.go`. Frontseat takes explicit action
  boundaries and gets the command from native configuration.
- moon `97113e0783` builds declared task commands in
  `crates/task-runner/src/command_builder.rs`; its TypeScript toolchain
  `112845c` syncs project references in `tier1_sync.rs`. Frontseat
  follows the references in the existing configuration.

Angular's workspace reader is in `packages/angular_devkit/core/src/workspace`
(`f1ac88214d`), Vite's resolver in `packages/vite/src/node/config.ts`
(`eab6b3bb9`), and tsdown's configuration hooks in `src/config/options.ts`
(`c88a5a0`).

## Options

| Option | Kind | Default | Set by | What it does |
|---|---|---|---|---|
| `projects` | string list | `[tsconfig.json]` | the repository or an entity | The projects `tsc --build` builds, each a configuration file relative to the package, or a directory, its `tsconfig.json` (`tsconfig.build.json`, `[tsconfig.esm.json, tsconfig.cjs.json]`). Where it names none, the package is no project. |

```yaml
# frontseat.yaml
plugins:
  typescript:
    projects: [tsconfig.build.json]
```

## Catalog keys

| Key | Read by | What it does |
|---|---|---|
| `spec.frontseat.plugins.typescript` | the host | A Component's own setting of the option above, for its directory and what is beneath it, in place of the repository's: `projects: []` builds none of its packages with tsc. |
