# pnpm

The `pnpm` plugin installs a pnpm workspace from its lock, offline. Node
and pnpm come from the repository's `mise.toml` and checked `mise.lock`;
pnpm is pinned as its own release, held to its checksum, which mise's
aqua backend records:

```toml
# mise.toml
[tools]
node = "24.22.3"
pnpm = "10.34.9"

[tool_alias]
pnpm = "aqua:pnpm/pnpm"
```

An install is a directory whose `package.json` has a `pnpm-lock.yaml`
beside it. Its packages are the importers its lock names, beneath it;
they are no projects of their own, and every package beneath the lock is
taken for pnpm's. A repository installs with one of npm, Yarn and pnpm,
and lists the one plugin: a package no pnpm install serves is refused,
`yarn-not-served` where a Yarn install serves it, `npm-not-served` where
it has a `package-lock.json`, each saying which plugin to list in place
of pnpm, and `invalid-lock` where no lock serves it. The actions of an
install in `web/` are:

| Action | What it does |
|---|---|
| `//web:pnpm.fetch` | `pnpm fetch`, from npm's registry; retains only pnpm's store and cache, `.pnpm-store/` and `.pnpm-cache/` |
| `//web:pnpm.install` | `pnpm install --offline --frozen-lockfile` from that store; retains `node_modules/`, the root's and each package's |

The install provides `javascript-install:<name>` with the root's
`node_modules/` and each package's, as the Yarn plugin provides a Yarn
workspace's, named by the root's `package.json`, or, where it says no
name, by its directory (`.` at the repository's root), as Nx names a
project with no name.

## How pnpm is run

Every action runs the pnpm `mise.toml` pins, with its store and its cache
in the install's own directory (`--store-dir`, `--cache-dir`). A
`packageManager` naming another pnpm is refused, so pnpm never switches
to another. The fetch reads the lock alone, checks every archive against
its integrity and runs nothing, so no dependency's code runs with a
network; it fetches from npm's registry, which a pnpm lock does not name
and pnpm reaches where nothing names another. The install runs offline from the
store, refuses a lock that no longer matches the manifests
(`--frozen-lockfile`), and builds what pnpm builds, started by the pinned
Node so that node-gyp is told that Node's headers (`npm_config_nodedir`)
and a native module is built from the source its checked archive holds
(`npm_config_build_from_source`). What pnpm builds is what the workspace
lets it: pnpm 10 and later run no dependency's install script unless
`pnpm-workspace.yaml` allows that package (`onlyBuiltDependencies`).
The install reads the manifests, the lock, `pnpm-workspace.yaml` and
`patches/`.

Both outputs of each action are optional: pnpm writes no store and no
`node_modules` where there is nothing to install.

## What is refused

What pnpm reads and the plugin does not build yet is refused
`UNIMPLEMENTED`, each by its own reason: an `.npmrc` (`npmrc-not-served`);
a setting of `pnpm-workspace.yaml` that changes where pnpm fetches from or
how, or where the store and what it installs are: a registry, a proxy, a
certificate, `storeDir`, `virtualStoreDir`, `modulesDir` or `cacheDir`
(`settings-not-served`); a `preinstall`, `install`, `postinstall` or
`prepare` script of a package of the workspace (`install-hooks-not-served`);
and a package locked from a tarball, a git repository, a directory or a
file, or beyond the workspace's root (`resolution-not-served`). A lock of
another version than 9.0, and a package locked with no integrity, are
refused as `invalid-lock`; a `packageManager` naming another than the
pinned pnpm as `invalid-package-manager`; a pinned pnpm other than 9 or
10 as `unsupported-pnpm`: pnpm 11 and later take a lock in the store
before reading it, and the install is handed the store the fetch kept to
read, not to write; a pin with no major as `inexact-pnpm`; and an
unpinned pnpm as `unpinned-tool`. A refusal of the lock names its line and never repeats
what is written there.

The lock is read line by line, in the layout pnpm writes, rather than as
a YAML document: a large workspace's lock holds more than the SDK reads
of one.

Not served yet: private registries, and a test framework run with pnpm.

## Options

None. The plugin is listed with nothing set, and an option written for
it is refused by name.

```yaml
# frontseat.yaml
plugins:
  pnpm: {}
```

## Catalog keys

None: nothing a catalog file says reaches the plugin.
