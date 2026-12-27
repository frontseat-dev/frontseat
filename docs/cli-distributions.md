# Frontseat Build and Enterprise

**Proposal for review.** Two distributions share the same build commands and engine. Each installs `frontseat` with the shorthand `fs`. Let the user choose the package explicitly. Avoid silently replacing another installation. Show the distribution in `fs version`.

## Developer experience

Planned command groups from the [CLI redesign](cli-redesign.md). See
[the command reference](command-line.md) for current behavior.

```text
$ fs --help
Frontseat
Build orchestrator for the AI age

Build         build  test  run  check  lint  format  generate  release
Explore       query  execution
System        status  completion  version  help
```

Enterprise uses the same sections and adds these commands.

```text
$ fs --help
Frontseat Enterprise
Build orchestrator for the AI age.

…
Account       login  logout  credential
Workspaces    workspace
```

A trusted checkout in either distribution should work immediately.

```text
$ fs build gateway
$ fs test gateway
$ fs check gateway
```

An Enterprise user can also enter a managed environment.

```text
$ fs workspace create payments
$ fs workspace add payments gateway
$ fs workspace ssh payments
payments $ fs build gateway
```

The build root describes source inputs. It can include multiple repositories. Preserve the existing manifest spelling `.frontseat/workspace.yaml` pending separate review. A managed workspace has an owner, permissions and a sandbox lifecycle. Only Enterprise deals with those resources.

## Repository boundary

**Owner decision.** Keep only the core build offering and the files needed to develop, test, document and distribute it in `frontseat-build`. Move everything else to `frontseat-enterprise`. This includes source, generated bindings, private protocols, tests, fixtures, deployment assets, CI and operational documentation. Remove migrated implementations from the Build tree. Build tags, unused packages and private submodules would still leave Enterprise material in the public checkout.

```text
frontseat-build                       frontseat-enterprise
  CLI and daemon client                 CLI entry point and management SDK
  graph, plugins and rules              control plane and policy enforcement
  embedded execution and disk cache     managed workspaces and sandbox drivers
  portable REAPI client                 managed grid and worker extensions
  Backstage build plugin and entity refs  complete Backstage portal
  independent tests and examples        platform integration and deployment tests
```

The only repository dependency runs from Enterprise to Build. Installing, compiling, generating bindings, testing and packaging Build must work without an Enterprise checkout, credentials, private registry or running platform. Enterprise can use Build through public interfaces. An organization using standard REAPI can connect to the managed grid with ordinary endpoint credentials.

## What qualifies as core

A component stays in Build when it implements a capability below or directly supports its development, testing, documentation or distribution. Record the capability and its independent verification for every retained package, plugin, fixture and workflow. Split mixed components first. Move everything outside this scope to Enterprise, even if it has no Enterprise imports.

| Core capability | What stays in Build |
|---|---|
| Work with source | Build roots, multi-repository membership, entity references, graph construction, queries and target selection |
| Perform build work | CLI, daemon, build SDK, build, test, run, generation, local job inspection and release operations |
| Evaluate repository rules | Formatting, linting, checks, conformance levels, compliance statuses and repository-defined policy |
| Execute and cache | Embedded execution, persistent local cache, standard remote cache and REAPI, endpoint authentication and portable diagnostics |
| Extend the build | Plugin host, public contracts, SDK, testkit and plugins that serve the core capabilities independently of the managed platform |
| Maintain the offering | Core tests, self-build, examples, contributor tooling, CI, packaging, public documentation and required licenses and notices |

### Applying the boundary

- Keep Backstage entity parsing and package builds. Retire the local guest portal. The existing Enterprise portal stays in Enterprise.
- Keep release planning and plugins that publish directly using the caller's tools and credentials. Move managed forge connections, credential brokering and organizational approvals.
- Verify service plugins such as PostgreSQL against an independent execution backend. Move managed-only implementations and their tests. Track any feature gap before removing a caller.
- Keep standard telemetry instrumentation. Move platform dashboards, collectors, deployment recipes and vendor integrations.
- Audit hidden directories, CI workflows, dependency manifests, build scripts, generated outputs and documentation. Move platform design records and migration plans to Enterprise when the split is complete. Build should contain only its own usage and contributor guidance.

## Current implementation

Build contains the CLI, [daemon client](../sdk/go/buildclient/client.go),
build and plugin contracts and optional [local Buildbarn deployment](../grid/buildbarn/README.md).
Managed platform code was removed from this checkout. Git history retains
the earlier implementations. With no build settings file, the CLI starts
the embedded executor with a per-user disk cache. Remote builds use the same disk
cache for requested files and logs. Each disk hit requires a successful
read from the configured grid.

The embedded executor runs trusted code with the user's host permissions.
Each action gets a temporary input tree. The cache key covers the staged
inputs, host OS and architecture, and the directly invoked host executable.
Pin and stage tools invoked indirectly by scripts. Host libraries, network
responses and other undeclared host files can change without changing this key.
Actions requiring a fixed worker root, observation, in-place generation or
prepared services currently require a compatible remote worker. A remote
failure never triggers execution on the host.

### Source review

The source paths and commit prefixes below come from the adjacent checkouts, using `git rev-parse --short HEAD` in each.

| Project | Source | What carries over |
|---|---|---|
| Bazel 94776af184 | src/main/cpp/blaze.cc | Communicate sends commands to the server. Keep daemon connection handling separate from build selection. |
| Buck2 903bfd7 | app/buck2_client_ctx/src/daemon/client.rs | A daemon connector tracks daemon constraints. Keep process lifecycle outside the SDK. |
| Pants 511d4a7de5 | src/python/pants/bin/local_pants_runner.py | The local runner holds a graph session. Keep graph queries on the build client. |
| Please 1419d4aa | src/please.go | Build dispatch passes targets to runBuild. Keep direct operations. |
| Nx 995f5ba0f9 | packages/nx/src/daemon/client/client.ts | A dedicated daemon client sends typed messages. Use the existing generated Connect clients. |
| moon 97113e0783 | crates/app/src/session.rs | The session holds a daemon client. Keep connection selection in the caller. |
| bob b7a57f2 | bob/build.go | Build takes a context and task name. Expose a direct build method. |
| rules_go f9689452 and rules_rust d46392a | go/private/rules/binary.bzl and rust/private/rust.bzl | Rules construct actions. Keep language details in plugins. |
| Buck2 prelude 903bfd7 and Pants Go backend 511d4a7de5 | prelude/go/go_binary.bzl and src/python/pants/backend/go/goals/package_binary.py | Go binary compilation and packaging belong in language rules. Keep the client language independent. |
