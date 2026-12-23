# Angular

The `angular` plugin builds and tests the projects of an Angular workspace
as the Angular CLI builds and tests them, with the CLI from the package or
its pnpm workspace. Node is a mise tool. The CLI, its builders, TypeScript,
Vitest and the native modules of the worker's platform come from the
installation's lock, installed by `npm`, `pnpm` or `yarn`.

```yaml
plugins:
  npm: {}
  angular: {}
```

A package with `angular.json` and a dependency on `@angular/cli` is an
`angular-workspace`. With `pnpm: {}` beside `angular: {}`, a member listed
under `importers` in the nearest pnpm lock can also use the root's CLI.
For example, if `Source/pnpm-lock.yaml` lists `apps/web`, the install at
`Source` serves `Source/apps/web/angular.json`. Run `frontseat build
Source/apps/web/` or `frontseat test Source/apps/web/` to select that member.

The CLI runs from the member directory. A directly declared member CLI
takes precedence when installed there. Otherwise the plugin runs the root
launcher, including when pnpm hoists the CLI. A nested installation uses
its own lock. A package outside the importer list needs its own installation.

For each project `angular.json` names, the actions are:

| Action | What it does |
|---|---|
| `//web:angular.compile/<project>` | `node_modules/.bin/ng build <project>`, with `--configuration=development` in a development build and `--configuration=production` in a production one, where the target declares that configuration |
| `//web:angular.test/<project>` | `node_modules/.bin/ng test <project> --watch=false --reporters=default --reporters=junit --output-file=.frontseat-vitest.xml`, with `CI=true`: its unit tests on Vitest, once and in CI |

A project of a scope is named without its `@` in an action's name
(`@acme/ui` is `compile/acme/ui`), and by its own name to the CLI.

`//web:angular.compile` points at every application's compile, and
`//web:angular.test` at every project's tests. A target the CLI serves or
runs other than `build` and `test` (`serve`, `extract-i18n`, `lint`) is no
action.

## What it reads

The CLI and its builders read each project's sources, templates and
styles, its assets, its `tsconfig` files and what they extend, PostCSS and
browserslist configuration, the plugins a builder loads and what is
installed: only they know which. Each action is therefore given the whole
repository and the package's installation, and is observed: it is kept by
what the CLI was seen to read, and runs again only where one of those
changed. Nothing of a directory whose name begins with a dot is in the repository an
action is given (a `.well-known` among public files, a configuration kept
in `.config/`): what a tool would read there it does not find. `angular.json` is JSON with comments, which the plugin reads as
the CLI does, for which projects there are and where each is written.

## What it keeps

A project's `outputPath`, or its `base` where it is written with parts,
relative to the workspace, as the configuration `ng build` chooses says it
(that of the profile, else the target's default: of several,
`production,staging`, the last that sets it, as `ng` applies them in
turn), else the target's
options, else `dist/<project>`, is its output: required for an
application, where the CLI writes the browser's files beneath it, and
optional for any other builder (a library's `ng-packagr`, a third
party's), which says where it writes in files of its own. The test
leaves nothing. It fails by the CLI's exit code, and whether it ran
tests is what Vitest's own JUnit report says, which holds no coverage,
written beside the
workspace's `angular.json` (the reporters and the output file it names
replace those the target's options name): a run whose report says it did not finish fails though it ended
0. A project of no test file fails, as `ng test` fails it, before Vitest
runs. Vitest runs in
CI: elsewhere it writes a snapshot that is not there and passes.

## What is refused

Refused `UNIMPLEMENTED` by name, and alone: tests in Karma, by its
builder or by `"runner": "karma"` in the effective target configuration, since Karma needs a browser no worker
has (`karma-not-served`), and a `test` target of another builder, a third
party's (`builder-not-served`), and the tests of a package whose range
for `@angular/build` holds a major before 21 (`^20.3.0`), whose builder
writes no report to a file (`--output-file`, added in 21.0.0)
(`unit-test-builder-not-served`). The project's test is then an action that
says why (`Action.refusal`): a run asked for it fails it, saying so, and
builds the rest, the application among it. Refused by name, and with them
the analysis: a project whose name holds what no action's
name may, or begins with `-`, which `ng` would read as an option, and two
whose names would be one action's (`@acme/ui` and `acme/ui`), naming both
(`project-name-not-served`); an `outputPath` out of the package, at
its own directory or in its `node_modules`, where nothing the build leaves
would be kept (`output-outside-not-served`). Each application is built as
`angular.json` says. An `angular.json` that is no JSON the
CLI reads is refused as `invalid-json`. The actions require exactly one matching
installation at the package or pnpm workspace root (`missing-installation`).

A production build whose `index.html` links fonts the CLI inlines
(`optimization.fonts`, Google's fonts that `ng add @angular/material`
links) fetches them, and fails on a worker, which reaches no network; this
was not tried.

A workspace `ng new` writes names npm in `packageManager`, which the `npm`
plugin takes for npm's, and installs.

## Asset-copy warnings

`ng build` skips npm lifecycle hooks and any commands surrounding it in
a package script. An application can compile and still lack files at runtime.
Frontseat checks direct `node copy*assets*.js` calls, including local paths
and `.mjs` or `.cjs` files, in `prebuild`, `build` and `build:ci`.
`angular.lint/assets` reads the scripts as text. It warns when it sees a
copy operation and a reference to `src/assets`. It never executes the
scripts. This heuristic can miss indirect invocations or report a copy
from the directory. A local catalog action in the block form below silences
the warning when its command names the script and its `generates`
section targets the asset directory. Backstage validates the actual declaration.

Prefer Angular's `assets` for inputs within the workspace. For external
files in a custom webpack build, configure `copy-webpack-plugin`. To keep
an existing copier, declare a custom build action in the Component. This
example assumes a script that reads shared icons, accepts an output path,
and writes an `icons` subdirectory there.

```yaml
spec:
  frontseat:
    actions:
      copy-assets:
        command: [node, scripts/copy-assets.js, .generated-assets]
        tools: [node]
        inputs: [scripts/copy-assets.js, "/shared/icons/**", "//Source:pnpm.install"]
        outputs: [.generated-assets/]
        generates:
          - output: .generated-assets/
            into: src/assets
            files: ["icons/**"]
```

A warning leaves the build passing. Review the asset paths before changing
the build. Frontseat cannot infer a copier's inputs or destination safely.

## Prior art

Nx's `@nx/angular` plugin infers a target for each target of `angular.json`
(`ng build`, `ng test`, `ng run <project>:<target>`), reads `angular.json`
statically, takes `outputPath` or `dist/<project>` as the output, and hashes
the project's files; moon runs `ng build` with hand-written inputs. Here
`angular.json` is read as Nx reads it, and what the CLI read is seen rather
than hashed.

### Shared installations

| Source checkout | What Frontseat uses |
|---|---|
| Pants `511d4a7de5`, `src/python/pants/backend/javascript/nodejs_project.py` and Nx `995f5ba0f9`, `packages/nx/src/plugins/package-json/create-nodes.ts` | Pants groups members under a Node project. Nx reads pnpm workspace patterns. Keep each member addressable within one install. |
| rules_js `272208f`, `npm/private/pnpm.bzl` | Its v9 converter reads lock importers. Use the same membership as the pnpm install. |
| pnpm `c7c97c30d`, `exec/plugin-commands-script-runners/src/exec.ts` and Angular CLI `f1ac88214d`, `packages/angular/cli/src/utilities/config.ts` | pnpm searches local bins and Angular finds configuration from the project directory. Keep that directory when invoking a shared CLI. |
| moon `97113e0783`, `crates/task/src/task_options.rs` and bob `b7a57f2`, `pkg/cmdutil/run.go` | moon defaults to project scope and bob sets the command directory explicitly. Keep outputs relative to the member. |
| Bazel `94776af184`, `LocalSpawnRunner.java`, rules_go `f9689452`, `go/private/context.bzl`, and rules_rust `d46392a`, `rust/private/rustc.bzl` | Bazel provides an execution root. The rules manage tool paths such as GOPATH and CARGO_MANIFEST_DIR. Resolve the installation inside the action root. |
| Buck2 `903bfd7`, `prelude/js/js_library.bzl`, Please `1419d4aa`, `src/build/build_step.go`, and please-js `e630204`, `build_defs/javascript.build_defs` | Buck2 passes JS dependencies through providers. Please stages inputs and please-js sets NODE_PATH there. Require the installation as an explicit input and check where it was placed. |

## Options

None. The plugin is listed with nothing set, and an option written for
it is refused by name.

```yaml
# frontseat.yaml
plugins:
  angular: {}
```

## Catalog keys

No Angular-specific keys. The asset check looks for a local Backstage
action as described above.

## Release artifacts

Each application contributes a tar of its built output in production. Library targets need their own package action.
