# npm

The `npm` plugin prepares locked dependencies independently of test runners.
Node, including its bundled npm, comes from the repository's
`mise.toml` and checked `mise.lock`. Jest comes from `package-lock.json`.

List `npm` and your catalog adapter in `frontseat.yaml`, pin Node through
mise, and commit a standalone package and its native v3 lock.
The actions of a package in `web/` are:

| Action | What it does |
|---|---|
| `//web:npm.fetch` | `npm ci --ignore-scripts --no-audit --no-fund`, through the registry proxy, failed where what npm left is short of what the lock says this platform installs; retains only npm's content cache |
| `//web:npm.install` | `npm ci --offline --no-audit --no-fund`; retains `node_modules/` |

The project provides `javascript-install:<package name>` (a package that
says no name, or an empty one, by its directory, written as no package can
be named, `./<directory>`, `.` at the repository's root: npm names such a
package by its folder, and takes it for another than a package named as
the folder is) with the exact
`node_modules/` output of `install`. Consumers ask for that coordinate, naming
no npm actions. Frontseat schedules preparation and passes the output by digest.

The cache and installation are optional outputs: native npm creates neither
when there is nothing to install, including when it excludes every dependency
for the worker's platform. The same native commands still check the lock;
Frontseat preserves absence rather than manufacturing an empty directory.

The SDK first checks that each lock integrity is one canonical SHA-512 value;
npm verifies the downloaded bytes against it. npm itself accepts some malformed
integrity values as though no checksum were supplied, so its verifier alone
is insufficient. npm skips an optional dependency it could not bring, a
platform's binary (`@esbuild/linux-arm64`) among them, and succeeds: the
fetch then builds the tree `npm ci` builds, with npm's own Arborist and
configuration, leaves out what npm leaves out (what it is told to omit, and
an optional package `npm-install-checks` says this platform or Node cannot
take, with each that only it needed), and fails, naming each, where npm's
cache does not hold a package's archive by the lock's digest, as the
offline install reads it. So a
cache that lacks what the worker's platform installs is never kept, and
read offline by every install after it. Dependency install hooks
run only during offline installation. A root manifest may declare scripts
such as `prepare` or `postinstall`. The offline install stages a copy of the
manifest with those lifecycle entries removed, at the usual package path.
Acquisition currently uses the whole lock: npm's single-URL cache command cannot be given the lock's integrity,
and Frontseat's archive download contract does not yet support npm's SHA-512
tarball handoff. This costs extraction twice and invalidates acquisition when
the lock changes.

A `packageManager` that names npm, at whatever version (`npm@11.19.1`, as
`ng new` writes it), is npm's: the npm the pinned Node brings installs the
package, and reads nothing of the field, as npm itself does; only Corepack
holds a package to it.

The first adapter accepts npm v3 locks of SHA-512-locked archives from
`registry.npmjs.org`. What npm reads and the plugin does not build yet is
refused `UNIMPLEMENTED`, each by its own reason: npm workspaces
(`workspaces-not-served`), a `packageManager` that names another manager
than npm (`package-manager-not-served`), a shrinkwrap (`shrinkwrap-not-served`), a
package Yarn or pnpm installs (`yarn-not-served`, `pnpm-not-served`),
`.npmrc`
(`npmrc-not-served`) and an implicit root `binding.gyp` build
(`native-addons-not-served`). A lock that is missing or not v3, and
local/git/linked or bundled dependencies, other checksum algorithms or SRI
expressions, are refused as `invalid-manifest`; a `package.json` whose name
is white space alone as `invalid-json`. Test-script semantics belong
to the framework adapter.
Dependency hooks that require network access fail offline. Hooks that need
undeclared tools or outputs outside `node_modules/` are not supported.

A repository installs with one of npm, Yarn and pnpm, and lists the one
plugin. A package a Yarn or pnpm install serves, one whose directory holds
its lockfile (`yarn.lock`, `pnpm-lock.yaml`) or, beneath the nearest such
lockfile above it, a workspace the root's `package.json` lists (Yarn) or
any package (pnpm, whose `pnpm-workspace.yaml` is not read: YAML costs
every call), is refused by that manager's name
(`yarn-not-served`, `pnpm-not-served`, at its lockfile), saying which
plugin to list in place of npm (`plugins/yarn`, `plugins/pnpm`).
Private registries, npm workspaces and generated application
builds remain unimplemented. See `plugins/jest/README.md` for tests.

## Options

None. The plugin is listed with nothing set, and an option written for
it is refused by name.

```yaml
# frontseat.yaml
plugins:
  npm: {}
```

## Catalog keys

None: nothing a catalog file says reaches the plugin.
