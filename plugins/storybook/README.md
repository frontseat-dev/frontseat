# Storybook

Build the static site with the package's installed Storybook CLI. For an npm
package in `web/`, pin Node with mise, commit the npm lock and list the
plugins in `frontseat.yaml`.

```yaml
plugins:
  npm: {}
  storybook: {}
```

Run `frontseat build //web:storybook.compile`. The command invokes
`node_modules/.bin/storybook build --output-dir storybook-static --disable-telemetry`
from `web/`. The result is the directory `web/storybook-static/` on the
grid. Another action in the same component can read it with
`inputs: [":storybook.compile"]`.

A `storybook-site` requires a direct dependency or dev dependency on
`storybook` in the package or its pnpm workspace root and a `.storybook/main`
module beside the site's `package.json`. Supported
extensions are `.js`, `.mjs`, `.cjs`, `.jsx`, `.ts`, `.mts`, `.cts` and `.tsx`.
Storybook chooses the module, loads its presets and decides which files
to render. Frontseat never invokes package scripts.

## Inputs and cache

For shared pnpm installs, enable `pnpm` and `storybook`. The nearest lock
must list the site in `importers`. Declare Storybook in the member or at
the workspace root. The build runs inside the member and prefers its locally
declared launcher when present. Nested locks take precedence. A parent Yarn
installation cannot supply the site. The action
receives the installed dependencies, package sources including generated
files, repository files and the hidden `.storybook/` configuration.
The grid observes the files the CLI actually reads. A change to a
configuration module, story or imported file that it read invalidates
the build. Production adds a package action that reads the static output.

The grid spec uses Storybook 11.1.0 with the HTML/Vite framework.
Include a `tsconfig.json` or `jsconfig.json` in the package or an ancestor
inside the repository. Without one, this version's story indexer searches
up to the filesystem root, which the worker cannot list. Projects using
a non-default configuration directory need their own build action. A
package declaring `@storybook/angular` alongside `angular.json` is skipped
so that its Angular architect target can own the build.

## Tests, previews and services

A site build starts no server and reports no tests. An installed test
runner or Vitest addon alone supplies no evidence that tests ran.

For browser testing, use the build output as the input of a static HTTP
service. Its readiness check should request the generated story index,
and its Resource should export the endpoint to the browser test. The
test owns browser setup, the report and the verdict. This keeps server
lifetime and browser processes outside the cacheable compile action.
A live development server would be a separate `run` action. These
integrations are outside the current static-site plugin.

## Prior art

The source checkouts below informed the design.

| Source | Decision |
|---|---|
| Nx `995f5ba0f9`, `packages/storybook/src/plugins/plugin.ts` | Nx discovers main modules and separates static, development and test targets, with special handling for Angular. Keep one CLI build for conventional sites. |
| moon `97113e0783`, `website/docs/guides/examples/storybook.mdx` and `crates/task-builder/tests/__fixtures__/builder/tokens/moon.yml` | The task names inputs including the hidden configuration and an output directory. Include `.storybook/**` explicitly. |
| Pants `511d4a7de5`, `src/python/pants/backend/javascript/nodejs_project.py`, and rules_js `272208f`, `npm/private/pnpm.bzl` | Pants groups workspace packages by project. rules_js reads lock importers. Leave lock ownership to the install plugin. |
| Bazel `94776af184`, `LocalSpawnRunner.java`, rules_go `f9689452`, `go/private/context.bzl`, and rules_rust `d46392a`, `rust/private/rustc.bzl` | Bazel chooses the execution root. Its rules control tool paths such as GOPATH and CARGO_MANIFEST_DIR. Use the installed launcher under the action root. |
| Buck2 `903bfd7`, `prelude/js/js_library.bzl` | Pass JS dependencies through an explicit provider. Require the package's installation as a declared input. |
| Please `1419d4aa`, `src/build/build_step.go`, and please-js `e630204`, `build_defs/javascript.build_defs` | Please stages sources in a temporary directory and please-js sets NODE_PATH there. Let the SDK stage the installation beside sources. |
| bob `b7a57f2`, `pkg/cmdutil/run.go` | The runner sets a working directory. Run the CLI in its own package. |
| Frontseat archive `5742fcb0`, the Vite plugin’s `oaths/actions.md` | The old Vite plugin inferred literal output paths. Here the CLI receives the output directory explicitly. |

## Options

None.

## Catalog keys

None.

## Release artifacts

`//web:storybook.package` leaves `storybook-static.tar` with the site's
contents at the archive root.
