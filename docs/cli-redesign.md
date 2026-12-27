# Frontseat CLI redesign

**Design proposal for review · 24 December 2026**

Baseline inspected at `5423fdae`. This document proposes future behavior. [Current CLI reference](command-line.md) describes the shipped contract.

## What we want to settle

Two [CLI distributions](cli-distributions.md) share one command language. Within each distribution, `frontseat` and `fs` invoke the same program. Every build has a build root. A trusted local checkout defaults to embedded execution without a platform account or sandbox. Enterprise adds managed workspaces. See the [build execution plan](build-execution.md).

**Owner direction** includes the shared CLI, Backstage entity references, named `--config`, an all-rules `check` with caching, distinct generation, and the policy model below. **Recommendations** in this document are proposals for the remaining choices. No command, wire format, repository rule or default changes until its mockup and contract have been reviewed.

## Deployment roadmap

The Phase 1 reference platform plan in Frontseat Enterprise governs implementation order. Finish and verify Phase 1 before starting Phase 2 design, development or validation. The second column of integrations is a backlog only. The CLI steps below are work within Phase 1.

| Capability | Phase 1 · Reference stack | Phase 2 · Banking stack |
|---|---|---|
| Kubernetes | K3s | Azure AKS |
| Source and CI | GitHub and GitHub Actions | GitLab and GitLab CI |
| Private registry | Artifact Keeper | Nexus Repository |
| Development environment | Frontseat workspace | Coder workspace |
| Observability | OpenTelemetry → HyperDX | OpenTelemetry → Dynatrace |
| Sandbox runtime | OpenShell | OpenShell |
| Remote execution and cache | Frontseat Grid (REAPI) | Frontseat Grid (REAPI) |
| Software catalog | Backstage | Backstage |

Frontseat provides its own REAPI service. Build also targets compatible third-party REAPI services. The table describes the managed reference deployments. Keep infrastructure choices out of developer commands. Use the same OpenTelemetry instrumentation in both deployments and configure the destination in the Collector wherever possible. Artifactory, EKS and GKE are later candidates.

### Acceptance for each deployment

- Run the same sample project from a developer workspace and CI with `fs build`, `fs test` and `fs check`. Verify matching target selection, policy outcomes and cache reuse within the permitted trust tier.
- Verify sandbox isolation for managed developer workloads, CI jobs and worker actions. In Phase 2, demonstrate how Coder and GitLab Runner use the approved isolation boundary without redundant provisioning. Do not infer isolation from a product name.
- Resolve dependencies through the designated registry and publish a test artifact to an isolated repository. Verify that a registry outage cannot silently redirect requests to a public upstream.
- Follow a build from its CLI invocation to worker actions in HyperDX for Phase 1 and Dynatrace for Phase 2. Verify correlated traces and logs, metrics delivery and credential redaction. Record any backend-specific changes needed beyond Collector configuration.

## Independent review

Claude Code Fable 5.2 reviewed the initial document without repository access. It supported the overall direction and recommended holding workspace discovery and policy implementation until their contracts are settled. Fable 5.2 reviewed the revised plan a second time and judged it ready for owner review once the remaining choices were explicit. Neither review evaluated code. Embedded execution, REAPI portability and the deployment roadmap were added after those reviews and still need independent review.

| Finding | Disposition |
|---|---|
| Workspace membership can widen writes or change a script’s target | Define membership precedence and separate read scope from the proposed write boundary. |
| A filtered scan, stale advisory data or old approval can hide a release failure | Record rule coverage and freshness. Re-evaluate current policy before tagging. |
| Legacy management commands can become targets | Preserve legacy routing during migration and refuse ambiguous inputs. |
| Program flags can be mistaken for Frontseat flags | Preserve existing forwarding. Teach the separator in examples. A stricter parser would break scripts. |
| Local workspaces are absent from workspace management | Use status for the current context and reserve workspace operations for managed resources. |

Retain named `--config`, `--output`, existing exit codes and directory-based routing. Fable suggested workspace overrides, a grammar version in repository settings and distinct new exit codes. Those add contracts and are deferred.

## First interaction

The approved Build layout has three sections. Enterprise adds Workspaces
and Account. This mockup includes planned commands. The executable lists
only commands that it currently supports.

```text
$ fs
Frontseat
Build orchestrator for the AI age

Usage:
  fs <command> [targets...] [options]

Build
  build        Build projects
  test         Run tests
  run          Build and run a program
  check        Evaluate all applicable rules
  lint         Check code quality
  format       Format source files
  generate     Verify or update generated source
  release      Release projects and publish artifacts

Explore
  query        Explore projects, rules and dependencies
  execution    Inspect and manage executions

System
  status       Show the current build environment
  completion   Generate shell completions
  version      Show version information
  help         Show command help
```

Print the invoked executable name. Keep the command list first. Follow with examples, routing, settings and exit codes. Help for a specific command gives its default scope, write behavior, usage, examples, applicable flags and failure cases. Help and completion must work outside a workspace without contacting a server.

## One grammar

Direct verbs take targets. Groups take operations. Never interpret a positional target as a subcommand of a direct verb. Use plural collections for graph queries and singular resources for lifecycle operations. Use `list` for a collection, `describe` for one item and `delete` for removal. Use the same spellings in help, completions, diagnostics and automation. Require an operation for groups. A bare group shows help without doing work.

| Proposed form | Meaning |
|---|---|
| `fs build [TARGET...]` | Build selected projects, including applicable checks and generated-source verification. Preserve the current test-prerequisite behavior. |
| `fs test [TARGET...]` | Run tests and what they require. Exit 4 if none run. |
| `fs run [OPTIONS] PROGRAM [-- ARGS...]` | Require one program. Frontseat options precede it. Forward every following argument, consuming an optional separator. Return its exit code. |
| `fs generate [TARGET...]` | Verify generated source. Write only with `--fix`. Generation remains separate from rules. |
| `fs check [TARGET...]` | Evaluate all applicable rules in scope. No required flags. |
| `fs format [TARGET...]` | Apply formatting. `--check` only reports. Show the write default in help. |
| `fs lint [TARGET...]` | Report lint findings. `--fix` applies supported fixes. |
| `fs query rules [TARGET]` | Discover rule IDs, categories, implementation, fix support and effective policy. |
| `fs query projects [TARGET]` | List entities or inspect a selection. |
| `fs query dependencies TARGET`, `fs query dependents TARGET`, `fs query why FROM TO` | Show dependencies, dependents or a shortest path with evidence. Preserve external requirements and resolved versions. |
| `fs query actions TARGET`, `fs query inputs ACTION`, `fs query outputs ACTION` | Inspect planned actions and declared inputs or outputs without executing the requested actions. |
| `fs execution list`, `fs execution describe ID`, `fs execution cancel ID` | Inspect and control executions. Scope history to the resolved workspace. |
| `fs execution events ID`, `fs execution actions ID`, `fs execution logs ID [ACTION]` | Follow events, inspect actions or retrieve logs. Build logs require an action. If omitted, show available actions and a corrected invocation. Run logs refer to the program. |
| `fs release ENTITY...` | Require explicit entities. Calculate versions, build for production, tag, push and publish configured artifacts where authorized. |
| `fs workspace create`, `add`, `list`, `describe`, `ssh`, `forward`, `delete` | Require a name for `workspace describe`. List and describe cover managed resources. Use `status` for the current context. Create provisions a workspace. Add brings sources into an existing one. SSH already supports one command. Require explicit names for management operations on an existing workspace in the new grammar. |
| `fs credential set HOST`, `list`, `delete HOST` | Manage credentials through the control plane. Preserve secret input and origin restrictions. |
| `fs status`, `version`, `completion SHELL`, `help [COMMAND...]` | Utilities. Status reports observed state, including unknown or unavailable fields. |

**Examples for review**

```sh
fs build gateway ledger
fs test //platform/... --watch
fs check component:payments/gateway
fs run --config development //app:server -- --port 8080
fs query why gateway ledger
fs workspace ssh payments -- frontseat build //...
fs release system:payments
```

### Release as a direct verb

| Example | Expected behavior |
|---|---|
| `fs release gateway` | Release the current checkout. A release with nothing to do succeeds without publishing. |

Git or CI selects the commit through the checkout. Keep `plan` and `create` available as entity names. Review how authorized sandboxed CI jobs can publish before enabling delivery. Today's managed workspace restrictions are documented in the [release contract](../api/build-proto/frontseat/build/v1alpha1/release.proto).

## Managed workspace sandboxing in Enterprise

When managed isolation is configured, developers and CI use the same commands as a standalone checkout. No manual workspace creation, SSH, or sandbox flags are needed for ordinary work.

```sh
git clone https://example.com/acme/payments.git
cd payments
fs build
fs test
```

**Proposed behavior for managed execution**

1. The host CLI resolves the checkout and the authorized execution environment. Show where source will be processed. Never infer permission to upload local changes from a repository file. When no approved environment is available, explain how to configure one before sending source.
2. On the first workspace operation, provision an isolated sandbox through the configured local or remote control plane. Start the build daemon inside it. Reuse a compatible sandbox on subsequent commands. A command already inside the workspace uses that sandbox directly. No nested provisioning.
3. Present a consistent snapshot of eligible tracked edits, deletions and new inputs, including uncommitted work. Define inclusion and exclusion rules before implementation. Preserve the working directory and relevant index state. A clean clone of HEAD alone is insufficient.
4. Run workspace operations inside the sandbox and execute grid actions with their existing isolation. Relay output, exit codes and cancellation. Report provisioning failures clearly and never fall back to host execution.
5. Return only authorized edits to the originating checkout, including approved deletions. If the developer edited a file after the snapshot, refuse the conflicting update. Starting, stopping or deleting the sandbox must never delete the host checkout.

Use `fs status` to inspect the current checkout and sandbox without starting one. Use `fs workspace` for deliberate management of named workspaces, including isolated environments for agents. The control plane manages lifecycle. The build engine consumes the workspace it receives.

**Review before implementation.** This section applies only to managed environments. Specify checkout and worktree identity, source transport and trust, concurrent commands, watch synchronization, interactive program I/O, port access, release Git state and credentials, idle cleanup, failure recovery and CI teardown. Test cold provisioning and warm reuse separately from grid cache hits. Two checkouts must never share mutable source state. Reusing cached grid results must remain possible.

## Build root and scope

Resolve the build root first, then resolve targets inside it. The root determines daemon identity. Scope selects work within it. Moving within a build root preserves the execution settings, action identities and daemon. Crossing a checkout boundary can change membership.

| Situation | Proposed resolution |
|---|---|
| Standalone checkout with `frontseat.yaml` | Single-repository build root. No manifest written. Use embedded execution unless trusted settings select another backend. |
| Multi-repository build root | Reuse `.frontseat/workspace.yaml` and its existing validation. No new file format. A validated enclosing workspace that declares the checkout as a member takes precedence over its repository marker. |
| Independent checkout under an unrelated directory | A parent workspace cannot adopt a repository it does not declare. Keep standalone context where the membership check excludes it. |
| Enterprise managed sandbox | Use the supervisor's workspace and grid. Missing or invalid workspace state fails. Never fall back to an individual checkout. |
| No eligible root | Show what markers were sought and how to reach a workspace. Help, version and remote management stay usable. |

Apply the following precedence before resolving targets. This changes today's nearest-marker behavior and needs dedicated acceptance tests.

1. In Enterprise, detect managed execution through the supervisor lock. Refuse undeclared checkouts in the sandbox with a hint to add the repository from outside.
2. Outside, validate candidate manifests against the actual checkout root. A path prefix alone cannot confer membership. Refuse conflicting claims, incomplete or failed state, or unreadable and invalid manifests that make membership undecidable. Name the offending files.
3. A recognized checkout with its own marker and no membership stays independent. Exclude its projects from parent recursive selection. Before changing discovery, specify how to recognize nested checkouts and preserve legitimate vendored and submodule inputs.
4. Show the membership reason and root in status. From a checkout root, `./services` selects the same subtree standalone and as a member. `//services/...` starts at the workspace root. A separate checkout-root selector from arbitrary subdirectories is deferred.

Preserve ownership checks, repository containment, overlap refusals and credential boundaries. Reject ambiguous membership or invalid relevant manifests before running work. Prove these rules for local and CI checkouts as well as sandboxed execution. Resolve the workspace in the client and delegate graph selection to the daemon. Keep checkout-relative source and action identities stable across mounting locations.

**Recommended initial scope** is the whole resolved workspace when no targets are supplied, preserving today's build and CI behavior. `./` explicitly selects the current subtree. Fable's earlier alternative was the current subtree with `//...` for everything. Changing that default could silently narrow CI. Decide before implementation. Require an explicit program, release entities or destructive resource identifier regardless of scope.

**Proposed zero-target contract after the second review.** Selection always defaults to the whole workspace. A write never silently narrows the selection. In a workspace with multiple repositories, require an explicit target for every checkout write, even inside a member repository. This changes some legacy fix invocations and needs approval. Reject before editing and show `./` for the current subtree or `//...` for the whole workspace.

| No target supplied | One repository | Multiple repositories |
|---|---|---|
| `build`, `test`, `check`, `lint`, `generate`, `format --check` | Read across the repository | Read across the workspace |
| `format`, `build --fix`, `check --fix`, `lint --fix`, `generate --fix` | May write within the repository | Refuse with explicit scope examples |
| `run`, `release` | Require a target | Require a target |

Print the scope before editing and refuse changes outside it. The owner can instead choose read-only `format` with `--fix` to align every verification command. This would remove the need for `--check`.

**Remote selection** should never redirect local work. Today's selected workspace blocks local builds. During migration, retain the refusal for legacy selection state until the user explicitly clears it with `workspace close` (legacy operation retained during migration). Keep exit 2 for this refusal. Retire open/close only after there is an equivalent for creating a workspace from the current checkout and a documented path for existing SSH and editor workflows. Review the change to daemon routing and machine configuration before implementation. Preserve authentication and sandbox restrictions.

```text
$ fs status
Build root      /work/payments
Membership      Explicit multi-repository manifest
Invocation      Local checkout
Default scope   Whole build root
Checkout writes Require explicit targets (multiple repositories)
Config          development
Daemon          Stopped
Execution       Embedded
Cache           Local disk
```

Status must not provision a sandbox or start a daemon just to report its state. Grid actions keep their existing isolation independently of workspace sandboxing.

## Target resolution

| Spelling | Meaning |
|---|---|
| `gateway` | Component of this name in any namespace, only if unique |
| `payments/gateway` | Component in the payments namespace |
| `component:payments/gateway` | Exact Backstage identity |
| `system:payments`, `domain:retail` | Explicit kind, unique across namespaces |
| `./platform`, `./` | Directory and descendants from the current directory. An explicit file path selects its owning project. |
| `//...`, `//platform/...` | Entire workspace or subtree from the workspace root |
| `//platform/gateway:` | Only the project at that location |
| `//platform/gateway:go.compile` | Qualified action. Preserve existing grouped action and shard matching. |
| `:go.compile` | Action of the current project. Require an unambiguous project. |

Use the existing SDK entity parser and planner. Resolve project and path selectors to the same canonical locations in every command. Keep `run //app` and `run //app:server` as program selectors only where the program resolves uniquely. Multiple targets form a union. Deduplicate shared prerequisites. Reject unsupported selectors with an example. Never guess between two entities. Print canonical choices and return full references in JSON.

```text
$ fs build gateway
Ambiguous component "gateway". Choose one of
  fs build component:payments/gateway
  fs build component:retail/gateway
```

**Action filtering** remains a separate decision. Keep `--only` initially. It can filter multiple selected entities by action kind across plugins. Do not introduce `#` syntax or remove the flag without proving parity, including test prerequisites, partial names and in-place generator behavior. Recursive named actions such as `//...:compile` are deferred extensions, outside standard Bazel syntax.

## Flags, output and errors

| Proposed option | Shared contract |
|---|---|
| `-h, --help` | Local help. No server access. |
| `-v, --verbose`, `-q, --quiet` | More execution detail or diagnostics and summary only. Mutually exclusive. |
| `-o, --output auto\|plain\|json` | Auto chooses live progress on suitable terminals and plain output in pipes. JSON requires explicit selection. |
| `-w, --watch` | Repeat on relevant input changes. Reject combinations that write to the checkout. |
| `--config NAME` | Choose development (default) or production. Release always uses production. |
| `--fix`, `--check` | Opt into supported writes or verify a writing command without edits. Never combine. |
| `--type`, `--category`, `--rule` | Optional check and rule discovery filters. Intersect different dimensions. Do not expose them on release gates. |
| `--from EVENT`, `--yes` | Resume an event stream, or confirm a destructive operation. |

| Command | Proposed options beyond help |
|---|---|
| `build` | Progress, config, watch, fix, existing only |
| `test` | Progress, config, watch, existing only |
| `generate` | Progress, config, watch, fix |
| `check` | Progress, config, watch, fix, rule filters |
| `format` | Progress, config, check. Watch only with check. |
| `lint` | Progress, config, watch, fix |
| `run` | Config before the program. Preserve program streams. |
| `query`, `status` | Snapshot output. `query rules` also accepts rule filters. |
| `release` | No command-specific flags. |

Progress covers output, verbose and quiet. Rule filters are `--type conformance` or `--type compliance`, `--category NAME` and `--rule ID`. For example, `fs run --config production //app:server -- --config app.yaml` gives Frontseat the production configuration and passes the file option to the program.

Only expose flags with defined behavior. Keep `run` program streams separate from Frontseat progress. Preserve existing protobuf JSON event streams and snapshot JSON shapes, stdout for structured data, diagnostics on stderr and established exit codes. Keep JSON mutually exclusive with verbose and quiet for progress commands. Watch results must delimit rounds. No automatic prompts in CI, no automatic colors in structured output and no unannounced schema changes.

## Rules and enforcement

A plugin declares check actions and the rules they can evaluate. A single action can evaluate many rules. Each rule has a stable qualified ID, category, description and fix capability. One effective policy type per applicable rule and scope determines enforcement. The category describes the subject, such as formatting, linting or supply-chain security.

| Classification | Meaning of an unmet requirement | Blocks a successful execution |
|---|---|---|
| Conformance · Bronze, Silver, Gold | Optional maturity improvement | Never |
| Compliance · Announce | Upcoming enforcement information | No |
| Compliance · Warn | Visible warning | No |
| Compliance · Fail | Mandatory violation | Yes |

Promotion changes policy while retaining rule identity. Define applicable levels cumulatively per entity. Show no rating for unevaluated or inapplicable tracks. A filtered result cannot claim full maturity or compliance. Report counts of rules, findings and executed actions separately. Rule implementation failures, malformed reports or missing required evidence must not masquerade as a clean check.

```text
$ fs check gateway
Conformance   Silver
  Gold        Runbook missing
Compliance    Passed with warnings
  Warn        Dependency scanning missing
```

For the same explicit targets, `fs format` means `fs check --category formatting --fix`, `fs format --check` verifies formatting, and `fs lint` means `fs check --category linting`. Reserve both category names. `fs check --fix` applies supported fixes and reports remaining findings. Filtered checks may share a tool execution. Apply fixes only when the tool can respect the requested selection. Refuse unsafe partial fixes and preserve existing checkout change detection and rechecking. Ordinary build and release evaluations enforce all applicable policies in their scope. Preserve current failures for unclassified legacy plugins until a reviewed mapping is available.

**Cache evidence and evaluate current policy.** Reuse complete findings across check, build and release when execution inputs match. Changes to tools, inputs, execution configuration or applicable external data invalidate affected evidence. A policy-only promotion from warn to fail should reuse evidence and immediately change the verdict. Missing, stale, truncated or otherwise incomplete evidence must trigger refresh or a clear failure. Never reuse a tool failure as a policy result. This requires verification of the existing cache and report contracts before promising nonzero-exit reuse.

### Gate and cache acceptance cases

- A normal build evaluates the same rules as an unfiltered check of the same projects and configuration. A partial `build --only compile` may skip checks. Label it partial. Never treat a partial build or filtered report as a complete assessment.
- Record evaluated rule IDs and scope, tool and plugin identity, input digests, execution settings and report completeness. A scan of X cannot satisfy X and Y. A complete scan may answer a narrower request. Never infer coverage from missing diagnostics.
- Require an identifiable, current external data version or an explicit freshness bound for external scans. Refresh expired evidence before release. Missing required evidence or policy blocks the gate with an execution diagnostic.
- The internal [release calculation](../build/engine/release/plan.go) binds the request and serialized plan including commits. Verify coverage of entities, revisions, versions, production configuration and any future test requirement. Re-evaluate current policy before tagging. A warn-to-fail promotion can block a release. Forbid `--only` and all rule filters on releases.
- Proposed release scope includes selected units and their first-party build dependencies. Define that boundary and test a blocking violation outside the named component before expanding the release contract.

## Rollout and review gates

| Phase | Deliverable | Evidence required before proceeding |
|---|---|---|
| 0. Baseline | Correct the draft help tests after permission. Inventory shipped commands, flags, scripts and output. | Known-good baseline, help and JSON fixtures, cold and warm benchmarks. |
| 1. CLI consistency | One command registry, grouped help, `fs` invocation, shared flag definitions, `--config`. | Both names behave identically. Test completion, install collisions, daemon reuse, help and stream isolation. |
| 2. Workspace and selection | Resolve implicit and explicit membership, root-relative and working-directory selectors, old selection state. | Same graph from root, member and sandbox. Test ambiguity, path migration, ownership, unchanged action identity and cache reuse. |
| 2a. Automatic sandbox | Design and review the provisioning, source and edit protocols before switching daemon routing. | Verify local, remote, CI and already-inside flows. Test uncommitted changes, concurrent edits, parallel starts, no host fallback and cleanup. |
| 3. Inspection | Query operations, release naming and execution history. | Specify history IDs, permissions, location and unsupported operations first. Confirm the shared history can use existing execution IDs before designing a new service. |
| 4. Policy contract | Review metadata, policy source and precedence, diagnostics, cacheability, API and plugin ABI. | Old-plugin controls, mixed-policy action, promotion on cached evidence, failure and freshness tests. |
| 5. Rules CLI | Check, rule discovery, format, lint, fixes and watch support. | No flags required, no unauthorized edits, no filtered gate bypass, same results on warm cache. |
| 6. Delivery and migration | Finalize release verification, workspace lifecycle, docs and examples without compatibility aliases. | Old scripts either preserve meaning or fail with a migration instruction. Test checkout changes, release gates and remote flows. |

For each phase, show mockups and contract changes first. Confirm costly choices. Research the affected tools and ecosystem rules, reuse shared libraries, write failing specs with controls, implement, run focused checks and applicable repository gates, then obtain independent review. Record benchmark commands and compare against existing budgets. No version or removal date is assumed.

### Compatibility cases to test

- Never let `generate` start writing silently. Keep verification as the default in this proposal.
- Existing slash paths such as `services/api` can become entity references. Stage migration with explicit `./services/api` and `component:services/api` spellings and diagnostics before changing interpretation.
- Replace management forms directly, without legacy aliases. Test all scripts against the new grammar.
- Preserve the current release contract until a separate decision adds tests. Today releases do a production build without a general test run.
- Keep execution settings and cache credentials distinct from platform credentials. Do not overwrite an unrelated `fs` executable.
- Exercise command-like target names such as `logs` and `list` alongside `execution logs` and `execution list`.
- Reject the retired `--profile` and `--json` flags. Test old and new non-interactive jobs including argument forwarding.

### Decisions for the owner

Fable's second pass identified three choices to settle first.

- **Scope and writes.** Approve the zero-target table above, or choose subtree scope. Approve formatting writes by default or align all checks on explicit `--fix`.
- **Portable scripts.** Accept that `//` follows workspace membership and require checkout-relative scripts to start at the checkout root with `./`, or design a separate checkout anchor before rollout. Decide what qualifies as an independent nested checkout before Phase 2. Include submodules, worktrees and vendored project markers in the fixtures.
- **Naming and lifecycle.** Reserve `status` for current context and `workspace` for managed resources. Proposed successor for opening the current checkout is `workspace create` with no source arguments followed by `workspace ssh NAME`. Confirm how existing workspaces are reused. Closing a selection becomes unnecessary after legacy state is cleared. Use `--type` consistently for policy type.

Other decisions

- **Sandbox lifecycle.** How should users authorize a remote destination for checkout contents, inspect automatically created sandboxes and control their lifetime?

1. Verify that build and run IDs support a unified execution history.
2. Choose policy authority, precedence and offline behavior before designing configuration files. How should existing check failures map to policy?
3. Should release additionally run tests? If yes, define which tests and bind that requirement to the release.

## Design references

The baseline behavior lives in [directory discovery](../cli/internal/machine/directory.go), [manifest validation](../common/record/manifest/manifest.go), [entity patterns](../sdk/go/entity/pattern.go), [target selection](../build/engine/plan/target.go), [check execution](../build/execution/run/run.go), [plugin contract](../api/plugin-proto/frontseat/plugin/v1alpha1/plugin.proto) and [release handling](../cli/internal/cmd/release.go).

Prior comparisons used Bazel `94776af184` (target patterns and query), Buck2 `903bfd7` (package selectors and execution logs), Pants `511d4a7de5` (quality goals), Please `1419d4aa` (grouped queries), Nx `995f5ba0f9` (release plans), moon `97113e0783` (project graph) and bob `b7a57f2` (workspace commands). Inquisitor inspired the two policy classes. Frontseat proposes one effective class per rule in scope, whereas Inquisitor can reuse checks across tracks.
