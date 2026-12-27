# pnpm

The `pnpm` plugin installs a pnpm workspace from its lock, offline. Node
and pnpm come from the repository's `mise.toml` and checked `mise.lock`;
pnpm is pinned as its own release, held to its checksum, which mise's
aqua backend records:

```toml
# mise.toml
[tools]
node = "24.22.3"
pnpm = "11.29.0"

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
| `//web:pnpm.fetch` | Fills the store from the configured npm registry with scripts and pnpmfile hooks disabled. Retains only pnpm's store and cache, `.pnpm-store/` and `.pnpm-cache/` |
| `//web:pnpm.install` | `pnpm install --offline --frozen-lockfile` from that store; retains `node_modules/`, the root's and each package's |

The install provides `javascript-install:<name>` with the root's
`node_modules/` and each package's, as the Yarn plugin provides a Yarn
workspace's, named by the root's `package.json`, or, where it says no
name, by its directory as no package can be named (`./<directory>`, `.`
at the repository's root), as the npm plugin names one.

## How pnpm is run

On pnpm 11 from 11.21, Frontseat shares SHA-512 registry tarballs
across locks using the same archive actions as npm. The networked fetch
registers a Frontseat fetcher that delegates to pnpm's own local tarball
reader. pnpm keeps the original lock, integrity and registry checks.
Optional and platform-specific packages remain under pnpm's control.
Projects using pnpmfiles, local tarballs or copied directories use
ordinary pnpm acquisition, as do earlier versions and repositories that
set a custom registry in the mise environment. The offline install
continues to use the workspace's own hooks.

Each pnpm command runs the pnpm `mise.toml` pins, with its store and its cache
in the install's own directory (`--store-dir`, `--cache-dir`). A
`packageManager` naming another pnpm is refused, so pnpm never switches
to another. When pnpm 11 installs a workspace with members, the fetch
runs `pnpm install --frozen-lockfile --ignore-pnpmfile --ignore-scripts`
to verify the same manifests the offline install sees. Plain `pnpm fetch`
verifies an empty project, so the offline install can ask for registry
metadata missing from the cache. The fetch keeps only the store and cache.
The offline action creates the installation used by other actions.

With pnpm 9 or 10, a single package, a pnpmfile, or directories copied
into the install, the fetch still uses `pnpm fetch`. The latter two need
inputs available only offline, so pnpm 11 can still report missing
metadata in those cases.

Both fetch commands check integrity, disable lifecycle scripts and ignore
the workspace's pnpmfile. Fetch uses `PNPM_CONFIG_REGISTRY`, then
`npm_config_registry`, defaulting to `https://registry.npmjs.org/`.
Use a registry URL without credentials, query or fragment. Fetch saves
that URL in `.pnpm-cache/frontseat-registry` because pnpm keys its
verification metadata by registry. Both commands pin it with
`--config.registry`, which takes precedence over settings in files.
A repository's mise environment can override worker defaults. Absolute
tarball URLs in a lockfile still name their original host. Restrict
network access to the mirror on the grid to enforce that destination.
Run `node --test plugins/pnpm/registry.test.cjs` to check registry selection.

The install runs offline from the
store, refuses a lock that no longer matches the manifests
(`--frozen-lockfile`), and builds what pnpm builds, started by the pinned
Node so that node-gyp is told that Node's headers (`npm_config_nodedir`)
and a native module is built from the source its checked archive holds
(`npm_config_build_from_source`). What pnpm builds is what the workspace
lets it: pnpm 10 and later run no dependency's install script unless
`pnpm-workspace.yaml` allows that package (`onlyBuiltDependencies`), or
allows every one (`dangerouslyAllowAllBuilds`), which runs them offline
as any other. A root or member manifest may declare its own install
lifecycle scripts, including `pnpm:devPreinstall`, `preprepare` and
`postprepare`. The offline install stages a copy of each affected manifest at
its usual path with those lifecycle entries removed. Only frozen installs read member manifests. Both actions read
the root manifest, the lock,
`pnpm-workspace.yaml`, an `.npmrc` that says nothing refused below, and
each patch `patchedDependencies` names, wherever it is, in
`pnpm-workspace.yaml` or, for pnpm 9 and 10, the root's `"pnpm"`. The
install reads the workspace's pnpmfile too, whose checksum the lock
holds: the one its `pnpmfile` setting names, else `.pnpmfile.cjs` and
`.pnpmfile.mjs` where they are; and what it may require beside it: the
files of its directory, or, for one at the workspace's root, the root's
own files, not those beneath, so that an edit elsewhere installs
nothing again. A pnpmfile that requires a file further away is given
none, and fails the install naming it.

A pnpmfile's hooks run in the install alone, and some of them act only
there (`updateConfig`, `fetchers`, `importPackage`). That holds what
the fetch keeps: the install is offline and confined, so a registry a
hook sets is never reached, and a hook that strays from what the fetch
brought fails the install loudly, missing from the store. What is not
held: a hook may make what the install leaves differ from what the
lock says, as any of the checkout's own code may.

What pnpm copies into the install, from beneath the workspace's root,
the install is given whole: every file of a directory the lock resolves
as one (`{directory: …, type: directory}`), a directory a package
depends on by `file:` and a workspace package another injects
(`dependenciesMeta`, `injected: true`) that pnpm copies, as it does
where the injected package's peers are its importer's
(`file:packages/lib(…)`). pnpm copies what is there and says nothing of
what is not, so a file left out would be missing from the install with
nothing failed; the fetch is given none of them, since pnpm fetches
nothing for one. A workspace package pnpm links is given whole to
neither: one not injected, and one injected that pnpm dedupes to a link
(`dedupe-injected-deps`, on by default), written `link:` beside
`injected: true`. A tarball a package depends on by `file:` is given to
both, which check it by the integrity the lock holds: one that is not
what the lock says fails the fetch (`ERR_PNPM_TARBALL_INTEGRITY`). Not
held: a link in a copied directory that leads out of the repository is
no file of the build, the build listing nothing that leads there, and
pnpm copies the directory without it and says nothing; the plugin does
not see links, so it neither refuses nor gives one. A link that leads
elsewhere in the repository is given as the file it leads to, where
the copied directory's own files are given.

Both outputs of each action are optional: pnpm writes no store and no
`node_modules` where there is nothing to install.

### Sharing a native store across workspaces

With the pnpm 11 executable from `internal/testing/testpins/testdata/pnpm` on
`PATH`, run `node --test plugins/pnpm/store.test.cjs`. This experiment
uses a loopback registry that counts requests and has no proxy cache.
Two workspaces each lock one common package and one distinct package.
With empty stores the common archive is downloaded twice. A separate
`pnpm fetch` for the common package followed by a private copy of that
store for each workspace reduces this to one download. Each workspace
still verifies its own lock online. A second experiment gives pnpm the
three pins in one fetch. Both workspaces then install offline using that
store and verification cache with their own manifests and locks. A changed
integrity pin fails offline.

The store experiment supplies the common lock explicitly. Frontseat
analyzes each workspace independently and shares verified archives by
digest. Each workspace builds its own native store and verification cache.

## What is refused

What pnpm reads and the plugin does not build yet is refused
`UNIMPLEMENTED`, each by its own reason, and never repeats a setting's
value: a setting of `pnpm-workspace.yaml` that changes where pnpm fetches
from or how, or where the store and what it installs are: a registry, a
proxy (`proxy`, `httpProxy`, `httpsProxy`, `noProxy`), an address of
this machine (`localAddress`), a certificate, `storeDir`,
`virtualStoreDir`, `modulesDir`, `cacheDir`, a Plug'n'Play install
(`nodeLinker: pnp`) and the global virtual store
(`enableGlobalVirtualStore: true`); a Node pnpm would fetch and run
itself (`useNodeVersion`, `nodeMirror:*`, `executionEnv`); and what pnpm
loads or reads from a file or a package no action is given
(`globalPnpmfile`, `configDependencies`, `onlyBuiltDependenciesFile`)
(`settings-not-served`); the same in an `.npmrc`, and a credential, a
scoped registry, a key of a variable (`${…}`) or a pnpmfile there
(`npmrc-not-served`), the `.npmrc` read as npm's `ini` reads it (lines
split at any carriage return or line feed, a byte-order mark dropped,
keys and values unquoted and cut at an inline comment); a patch or a pnpmfile beyond the
workspace's root (`files-beyond-workspace-not-served`); and a
package locked from a tarball other than npm's registry's over https or
one beneath the workspace's root, from a git repository, or from a
directory or a link beyond the root or that is the root itself
(`resolution-not-served`). A lock of
another version than 9.0, and a package locked with no integrity, are
refused as `invalid-lock`; a `packageManager` naming another than the
pinned pnpm as `invalid-package-manager`; a pinned pnpm other than 9, 10 or
11 as `unsupported-pnpm`: pnpm 12's fetch fails on the grid taking a
lock in its store (`pnpm-store-operation-locks`), which is not
understood yet; a pin with no major as `inexact-pnpm`; and an
unpinned pnpm as `unpinned-tool`. A refusal of the lock names its line and never repeats
what is written there.

Where pnpm sends what it asks for is held by what is pinned on the
command line, the registry, which no file can change; the settings
refused by name are those pinning cannot hold, and those that change
what is installed or run. A setting the plugin does not know is let
through: refusing every one would refuse what pnpm serves.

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
