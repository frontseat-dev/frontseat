# Dependency downloads

Frontseat should download an immutable dependency once for all authorized
consumers that can use the same result, even when they talk directly to the
original registry. A mirror is optional. Count requests at the origin when
testing this property. A warm mirror can hide duplicate client downloads.

## What Frontseat shares today

- Within one repository and plugin, projects can declare the same
  [shared fetch](../sdk/plugin/README.md#share-a-dependency-across-projects)
  during analysis or planning. Identical declarations with the same name
  become one action. Conflicting declarations are rejected.
- The grid can reuse an identical cacheable action across builds. Different
  actions that run package managers can still download the same bytes.
  Storing identical outputs by digest saves space after the transfer.
- Within one daemon, the [download client](../build/execution/download/download.go)
  shares concurrent requests by effective URL, integrity pin and grid
  credentials. Two lockfile URLs mapped to the same mirror file can
  therefore share a transfer. Cancellation of one waiter leaves other
  waiters running. A refresh has its own freshness cutoff.
- Without `grid.assets`, a network worker verifies the archive in a
  separate action. Its inputs include the chosen URL, algorithm and pin.
  A new daemon can reuse the grid’s exact action result while the grid
  retains the file. With `grid.assets`, the Remote Asset service owns that
  cache. Independent daemons can still race on a cold miss.
- Neither path intercepts HTTP traffic from native package managers.
  [Registry routing](build-settings.md#verified-dependency-downloads)
  explains which archives workers can fetch and how to use a mirror.

### Plugin audit

The table covers dependency preparation. Tool installation, publishing,
service startup and container runtime image caches have separate lifecycles.

| Plugin | Work Frontseat can reuse | Where overlap remains |
|---|---|---|
| [go](../plugins/go/src/actions.rs) | Locked module files and archives as separate shared fetches | Distinct module identities or incompatible locks |
| [cargo](../plugins/cargo/src/actions.rs) | Individual checksummed crates when the lock supports it | Git or alternative registries can require a whole-lock fetch |
| [apko](../plugins/apko/src/actions.rs) | Locked APKs by architecture with verification of the locked parts | Different package locations or declarations |
| [dotnet](../plugins/dotnet/src/plan.rs) | Exact hashed NuGet pins for eligible graphs using one worker feed | Project configurations, multiple sources, incomplete pins and extra runtime packs |
| [maven](../plugins/maven/src/actions.rs) | Shared mojo-io release and one repository fetch per reactor | Separate reactors can resolve the same JARs and POMs |
| [pnpm](../plugins/pnpm/src/actions.rs), [npm](../plugins/npm/src/actions.rs) | Shared SHA-512 npm archives across locks, followed by native cache preparation | Custom registry and unsupported lock entries use the native manager |
| [yarn](../plugins/yarn/src/actions.rs) | One fetch per workspace | Independent locks can fetch the same archive |
| [uv](../plugins/uv/src/actions.rs) | Workspace resolution and cache preparation | Independent workspaces can download the same wheel |
| [helm](../plugins/helm/src/actions.rs) | Chart-specific `repositories.yaml` prepared offline | Each chart fetches its own dependencies |
| [gib](../plugins/gib/src/actions.rs) | A project fetch for a pinned base and platform | Other projects can pull the same base |
| [backstage](../plugins/backstage/src/packages.rs) | Production Yarn cache per application and platform | Independent production installations |
| angular, esbuild, jest, playwright, storybook, tsdown, typescript, vite, pytest | Consume installations prepared by another plugin | Fix repeated downloads in the owning package manager |
| buf, container, crossplane, github, openapi, openapi-generator, postgres, release | No separate package-manager fetch identified in the plugin actions | Check tool, service and release traffic separately |

The [pnpm store experiment](../plugins/pnpm/store.test.cjs) checks both
a shared dependency and a combined store populated by pnpm. The latter
supports two frozen offline installs in the fixture. Copying independent
stores over one another loses entries in pnpm 11's shared index. The
plugin still fetches per workspace.

## Rules for extending sharing

Keep registry selection, source mappings, authentication and verification
with the native tool. Respect its configuration precedence. If a plugin
cannot honor a private source, report that limitation before attempting
a public lookup. Some plugins still restrict custom registries, including
pnpm and Yarn.

Share the smallest immutable input the tool can consume safely. Keep
workspace linking, platform selection, scripts and native compilation
under the tool's control. For pnpm, adding a local tarball to the store
may still cause a download by registry identity. Replacing a registry
resolution with a file URL can fail lockfile verification. Preserve the
original lock and the package manager's supply-chain checks.

Before sharing across configurations, account for the effective source,
package identity, integrity, toolchain, platform and authorization scope.
Worker settings can change independently of the action key. Isolate cache
access across trust domains and verify access before reuse. Keep credentials
out of action inputs, keys, logs and outputs. Where isolation or identity
cannot be established, keep fetches separate. Advisory checks retain their
own freshness requirements.

## Acceptance test without a mirror

Use a counting origin with no caching proxy, separate empty native stores
and a fresh grid cache. Give two projects different locks that both pin
one archive. Run through Frontseat and count archive bodies separately
from metadata, authorization, checksums, retries and audit requests.

| Scenario | Required result for the shared archive |
|---|---|
| Concurrent cold builds within the same authorized grid cache | One successful transfer, both consumers verify and install |
| Warm build with empty native stores | No new transfer while the verified result is retained |
| Only an unrelated dependency changes | No new transfer for the unchanged pin |
| Offline installation after fetch | Both installations succeed without network access or credentials |
| Different origin, changed integrity or incompatible target | Re-evaluate eligibility and reject mismatched content |
| Private dependency, then unauthorized consumer with the same lock | No disclosure from cache and no public fallback |
| Interrupted download | No partial result is published and a retry can succeed |

Run the matrix with a public origin and a credentialed origin. Repeat with
a mirror to check routing separately. A passing mirror test alone does
not establish Frontseat's download count.
