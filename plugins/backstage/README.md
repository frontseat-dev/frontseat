# Backstage plugin

The Rust plugin discovers every document in `catalog-info.yaml` through the
SDK's tracked, bounded YAML reader. `Catalog` returns identities, source roots and relationships before `Analyze` discovers build projects. A component governs its descriptor's directory; organizational
and API entities acquire no source roots merely by sharing that file.

`catalog.rs` interprets the descriptor and built-in specification fields,
`metadata.rs` validates standard metadata, and `relations.rs` maps built-in fields
to Backstage relations and inverse names. Extension fields remain allowed.
Component, API, Resource, System, Domain, Group and User use Backstage's built-in
relation mappings; other kinds contribute their identity without invented relations.
A Location is held to Backstage's schema (a specification, whose `type` and
`target` are nonempty text, `targets` a list of them and `presence` required or
optional) and is otherwise kept as written, with no source and no relation: its
targets are Backstage's to read. Frontseat finds catalog files by their name and
follows no Location. This is catalog discovery, not a Backstage processor runtime:
Location targets, `$text`/`$json` substitutions and scaffolding are not executed
here. An API definition may be inline text or a mapping with a single `$text`
key naming its document. Discovery validates the reference shape. Backstage
loads the document when it processes the catalog. This repository's APIs name their definitions as paths, from the catalog
file's directory, and not as `$text` substitutions, since frontseat reads none:
Backstage shows such a definition as the text of the path, not the document it
names. The architecture test holds each path to what is in the repository.

The host validates all answers, refuses duplicate identities and ambiguous source
ownership, and assembles the graph. References are canonical and namespace relative.
External targets remain visible. Component `dependsOn` and `dependencyOf` are held
to source inference; authored catalog fields cannot create build edges. When a file
is out of step, the host asks the plugin what it should say (`Reconcile`), with the
components the source says each entity depends on and is depended on by. The
plugin answers edits: `spec.dependsOn` of the document that describes the entity,
and `spec.dependencyOf` only where the file states it. An entry that is no
component stays where it was, a component the source still names stays as it was
written, and the rest is added in canonical order. The host writes the edits
keeping comments and every other field, and refuses them where the plugin's own
reading of the result disagrees with the source.

`Arrange` has no work for catalog discovery. The SDK accepts an empty request and
refuses invented handed actions. The common real-Wasm harness covers the same
description, options, profiles, errors, tracked reads, cancellation, repetition and
concurrency checks used for Go. API specs live in
[`specs/build/catalog_test.go`](../../specs/build/catalog_test.go).

General plugin rule/rewrite results, CODEOWNERS inference and remote catalog
processing remain separate implementation work.

## The packages

The plugin also builds what the Backstage CLI builds, by the CLI's own
commands, as a repository's `package.json` scripts run them. A Backstage
repository is a Yarn install (`plugins/yarn`) whose root's `package.json`
depends on `@backstage/cli`; its packages are the workspaces that name a
role (`backstage.role`), one of the twelve the pinned CLI knows
(`@backstage/cli-node` 0.3.4).

| Project | Action | What it runs |
|---|---|---|
| The repository, at the install's root (`backstage-repository`) | `compile/types` | `tsc --incremental false`: the one compilation over every package, as Backstage's `tsc:full` runs it, writing `dist-types/` |
| Each package (`backstage-package`) | `compile` | `backstage-cli package build`, writing `dist/` |
| A `backend` package | `package`, in `compile`'s place | `backstage-cli package build --skip-build-dependencies`, which packs each workspace package it links as that package's own build left it, into `dist/bundle.tar.gz` and `dist/skeleton.tar.gz`, what a release ships |
| | `lint` | `backstage-cli package lint --format unix`, a check whose findings are reported at their files and lines |
| | `test` | `backstage-cli package test --no-watch --ci --json --outputFile=.frontseat-jest.json`, with `CI=true`: whether it ran tests is what Jest's own JSON report says, so a package of none, which the CLI has Jest pass, is idle, not passed |

Each runs the CLI the install laid out (`node_modules/@backstage/cli`) with
the Node `mise.toml` pins, and is handed only what its command reads, each
where it was installed:

| Action | Handed, besides its own package |
|---|---|
| every one | the install's `node_modules` (`javascript-install:`), and the repository's `package.json`, `tsconfig.json`, `yarn.lock`, `backstage.json`, `app-config*.yaml` and ESLint's configuration (`backstage-configuration:`) |
| a library, plugin or CLI module's `compile` | the repository's declarations (`backstage-types:`); its imports are left to whoever depends on it |
| an app's `compile` (`frontend`, `frontend-dynamic-container`) | the sources of every workspace package it links, at any depth (`backstage-sources:`), which it bundles |
| a backend's `package` | those sources, and what each one's build left (`backstage-built:`), which it packs |
| `test` | the sources of every workspace package it links, which its imports reach |

A `backend`'s build is what it ships, as a package of the release: the
workspace it packed, `dist/bundle.tar.gz`, and the same workspace's
manifests alone, `dist/skeleton.tar.gz`, each with the root's `package.json`
and `yarn.lock`, and no `node_modules`, so the same bytes for every
platform. Its image installs from them as Backstage's own recipe does:
unpack the skeleton, `yarn workspaces focus --all --production`, unpack the
bundle over it, and start it with `node packages/<backend> --config
<the deployment's app-config.yaml>`. A build makes
that install too, in either profile, for each platform the backend's entity ships for
(`spec.frontseat.platforms`), on a worker of that platform
(`Action.platform`), so the native modules it builds are that platform's:

| Action | What it does |
|---|---|
| `fetch/production-<os>-<arch>` | `yarn install --immutable --mode=skip-build` from the backend's directory, handed what the Yarn install reads at the root, its `package.json`, `yarn.lock`, `.yarnrc.yml`, patches and every workspace's manifest (`javascript-manifests:`): every package the lock names, into Yarn's cache in the action's home, with nothing a dependency says run |
| `install/production-<os>-<arch>` | `yarn workspaces focus --production <root> <backend>`, offline from that cache, in `dist-app/<os>_<arch>/`, where it is handed the same, as the repository lays it out, and nothing of a workspace's sources or of the install; it leaves `node_modules` |

Both are declared in a development build too, since an image of the
backend is built in either; they run only where something asks for
them. A build whose daemon's settings
name no workers of a platform (`platforms`, `docs/build-settings.md`) is
refused `PLATFORM_NOT_SERVED`. Two backends of one
repository leave artifacts of one name, each its own Component's, which
a release keeps apart.

### An image of a backend

A backend provides what an image of it copies, each by its path from the
repository's root, as a file a project leaves (`file:`): its bundle,
`<backend>/dist/bundle.tar.gz`, from its `package`, and, for each
platform, `<backend>/dist-app/<os>_<arch>`, from that platform's install:
its `node_modules` and each workspace's it may leave. An image built by
gib (`plugins/gib`, gib 0.6.0 or later) lays them as Backstage's own
recipe does, the dependencies below and the bundle unpacked over them:

```yaml
# <backend>/jib.yaml
layers:
  properties:
    user: "65532"   # the base image's user, which the backend rewrites
    group: "65532"  # its frontend's configuration as
  entries:
    - name: dependencies
      files:
        - src: dist-app/${os}_${arch}
          dest: /app
          preserve: true   # Yarn's links of workspaces and launchers
    - name: app
      files:
        - src: dist/bundle.tar.gz
          dest: /app
          extract: true
```

A layer's file copied into `/app`, of a layer that holds no entry of
`/app` itself, makes `/app` root's again in the image: copy such files,
the deployment's configuration among them, in the bundle's layer, after
the bundle.

What the install leaves is a superset of what Backstage's recipe installs
from the skeleton: it focuses the root and the backend on the
repository's manifests, where the recipe installs the skeleton's, which
Backstage's packing rewrote. So a workspace only the root depends on is
linked in `node_modules` though the bundle does not hold it, a link that
leads nowhere in the image, and a package Backstage marks `bundled` has
its dependencies installed though its own are bundled. Whatever the
backend requires is installed; what is more is unused.

A package links a workspace by its name, as Yarn links one by any range
its version meets, and each link is required at the line of its
`package.json` that makes it. The repository's project provides every
workspace's sources and requires only the install, since what a project
requires is handed with everything its provider requires: so a package
takes another's sources and nothing else, and two packages that link each
other, a cycle Yarn allows, link sources alone, which no action makes. Only
a package's `dist/` is its own project's to provide.

What a test reads beyond its package and what it links, its Component's
catalog file names (`spec.frontseat.test.inputs`), as for any test.

A `package.json` that names no role, and is no repository's root, is no
concern of this plugin's, whatever else it says or leaves out, and the
catalog file beside it is read as before. A role the pinned CLI does not
know is refused `invalid-role`, at its line; a package that names a role
and that no Yarn install serves `backstage-install-not-served`; a Yarn
install whose root does not depend on the CLI `missing-cli`; and a
repository's root of no name `invalid-manifest`.

Not held yet: an app's build is not reproduced byte for byte, since the
CLI writes the time it ran and `git describe` into its bundle
(`BUILD_INFO`), and nothing sets that time; no app is built by a spec; a
library's build is handed the whole repository's declarations, so a change
to any package's source builds every library again, though nothing it
bundles changed; Jest sizes its workers by the machine's processors, not
the action's; an image of a backend re-lays its whole `node_modules`
layer whenever its bundle changes, since one image action makes both
layers (an image of the dependencies alone, which the backend's image
starts from, would not); and a spec of the local stack holds, on its own
platform alone, that an image's layers unpacked load the backend's
workspace plugin and native module with the worker's Node, not that the
image starts as its user and serves, nor what the other platform's
image holds.

## Options

None. The plugin is listed with nothing set, and an option written for
it is refused by name.

```yaml
# frontseat.yaml
plugins:
  backstage: {}
```

## Catalog keys

The plugin reads each document of a `catalog-info.yaml` as Backstage
writes one, and nothing beneath `spec.frontseat`, which is the host's.

| Key | Read by | What it does |
|---|---|---|
| `apiVersion`, `kind` | the plugin | What the document is: a built-in kind is held to `backstage.io/v1alpha1` or `backstage.io/v1beta1`. |
| `metadata.name`, `metadata.namespace` | the plugin | The entity's identity; a namespace left out is `default`, as it is Backstage's. |
| `metadata` (`title`, `description`, `labels`, `annotations`, `tags`, `links`) | the plugin | Held to the shape Backstage gives each, and otherwise kept as written. |
| `spec.type`, `spec.lifecycle`, `spec.owner`, `spec.definition` | the plugin | Required of the kinds Backstage requires them of. |
| `spec.owner`, `spec.system`, `spec.domain`, `spec.subdomainOf`, `spec.subcomponentOf`, `spec.providesApis`, `spec.consumesApis`, `spec.dependsOn`, `spec.dependencyOf`, `spec.parent`, `spec.children`, `spec.members`, `spec.memberOf` | the plugin | The entity's relations, each with its inverse, as Backstage maps them. `dependsOn` and `dependencyOf` between Components are held to what the source says. |
| `metadata.uid`, `metadata.etag`, a Location's `spec.target`, `spec.targets` and `spec.presence`, a Group's `spec.profile`, among others | the plugin | Held to the shape Backstage gives each. |

```yaml
# catalog-info.yaml
apiVersion: backstage.io/v1alpha1
kind: Component
metadata:
  name: greet
spec:
  type: service
  lifecycle: production
  owner: team-a
  system: examples
```

## Release artifacts

Backstage's CLI determines the build format for each role. Frontseat declares a package for every role in production.

| Role | Release files |
| --- | --- |
| `backend` | The CLI's `bundle.tar.gz` and `skeleton.tar.gz` |
| `frontend`, `frontend-dynamic-container` | A tar of the built `dist/` contents |
| `cli`, `cli-module`, `web-library`, `node-library`, `common-library`, `frontend-plugin`, `frontend-plugin-module`, `backend-plugin`, `backend-plugin-module` | A Yarn `.tgz` containing the package manifest and the files Yarn selects |

Yarn packs offline from the compiled workspace. It uses the manifest version, honors `files` and `publishConfig`, and can run pack hooks. Set `files` to restrict what ships. A private workspace can produce a release artifact too. Review the destination of any publisher attached to its entity. This plugin never calls a registry publish command.
