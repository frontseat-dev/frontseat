# Angular

The `angular` plugin builds and tests the projects of an Angular workspace
as the Angular CLI builds and tests them, with the CLI the package's own
installation holds. Node is a mise tool; the CLI, its builders, TypeScript,
Vitest and the native modules of the worker's platform come from the
package's lock, installed by a package-manager plugin (`npm`, or `yarn` for
a workspace's root).

```yaml
plugins:
  npm: {}
  angular: {}
```

A package whose `package.json` names `@angular/cli` among its own
dependencies, and that holds an `angular.json`, is a project of kind
`angular-workspace`. For each project `angular.json` names, its actions are:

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
would be kept (`output-outside-not-served`). No script of the package is
read: each application is built as `angular.json` says. An `angular.json` that is no JSON the
CLI reads is refused as `invalid-json`. The actions require the package's
own installation at its own root (`missing-installation`).

A production build whose `index.html` links fonts the CLI inlines
(`optimization.fonts`, Google's fonts that `ng add @angular/material`
links) fetches them, and fails on a worker, which reaches no network; this
was not tried.

A workspace `ng new` writes names npm in `packageManager`, which the `npm`
plugin takes for npm's, and installs.

## Prior art

Nx's `@nx/angular` plugin infers a target for each target of `angular.json`
(`ng build`, `ng test`, `ng run <project>:<target>`), reads `angular.json`
statically, takes `outputPath` or `dist/<project>` as the output, and hashes
the project's files; moon runs `ng build` with hand-written inputs. Here
`angular.json` is read as Nx reads it, and what the CLI read is seen rather
than hashed.

## Options

None. The plugin is listed with nothing set, and an option written for
it is refused by name.

```yaml
# frontseat.yaml
plugins:
  angular: {}
```

## Catalog keys

None: nothing a catalog file says reaches the plugin.

## Release artifacts

Each application contributes a tar of its built output in production. Library targets need their own package action.
