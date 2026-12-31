# frontseat-plugin

What a Frontseat plugin is written against in Rust.

A plugin teaches Frontseat an ecosystem. It is a WebAssembly module that
Frontseat asks questions of: what it is, which projects a repository
holds and what each one builds, tests and checks, and what a check
found. It reads the repository only through what Frontseat serves it,
and runs nothing itself: it declares actions, and Frontseat runs them on
the grid. The contract between the two is the protobuf in
[`api/plugin-proto`](https://github.com/frontseat-dev/frontseat/tree/main/api/plugin-proto) and its
[ABI document](https://github.com/frontseat-dev/frontseat/blob/main/api/plugin-proto/ABI.md); this crate implements it
once, so a plugin is a type that implements `Plugin`.

## A plugin in five minutes

[`examples/make.rs`](https://github.com/frontseat-dev/frontseat/blob/main/sdk/plugin/examples/make.rs) is a plugin whole, and is what
follows. It finds a project wherever a `Makefile` is, runs `make test`
as its tests and `make lint` as a check, and reads what the check found
from what it printed:

```rust
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::join;

struct Make;

/// What `make lint` finds, each printed `path:line[:column]: message`.
const LINT: Finding = Finding {
    rule_id: "make/lint",
    help: "Fix what `make lint` reports.",
};

impl Plugin for Make {
    fn describe(&self) -> Description {
        Description {
            name: "make".into(),
            interests: vec!["**/Makefile".into()],
            ..Default::default()
        }
    }

    fn analyze(&self, repo: &Repository, root: &str) -> Result<Analysis, Error> {
        let manifest = join(root, "Makefile");
        if repo.read(&manifest)?.is_none() {
            return Ok(Analysis::default());
        }
        let action = |name: &str| {
            Action::new(name, Command::new(["make", name]))
                .tool("make")
                .inputs([Input::source("**")])
        };
        Ok(Analysis {
            projects: vec![Project {
                root: root.into(),
                name: if root.is_empty() {
                    "root".into()
                } else {
                    root.into()
                },
                kind: "make-project".into(),
                manifest,
                actions: vec![action("test").test(), action("lint").check()],
                ..Default::default()
            }],
            ..Default::default()
        })
    }

    fn report(
        &self,
        _repo: &Repository,
        root: &str,
        action: &str,
        printed: &Printed,
    ) -> Result<Vec<Diagnostic>, Error> {
        if action != "lint" {
            return Ok(Vec::new());
        }
        Ok(String::from_utf8_lossy(&printed.stdout)
            .lines()
            .filter_map(Located::read)
            .filter_map(|at| LINT.at(root, at.path, at.line, at.message))
            .collect())
    }
}

frontseat_plugin::serve!(Make);
```

- `describe` says what the plugin is, and its interests: patterns, in
  the language `host.proto` says, of the files it reads. Frontseat asks
  `analyze` only of a directory that holds one. The SDK leaves every
  `testdata` directory out: what is in one is a fixture, and no project.
- `analyze` reads through the `Repository` and answers the projects
  under a root, each with its actions. A project has a name, at the
  repository's root too, where its directory's is empty: Frontseat
  refuses one without. An action runs a command with the
  tools the repository pins (`mise.toml`), reads the inputs it names and
  leaves the outputs it names, and nothing else.
- `report` reads a check's findings from what it printed.
  `diagnostics::Located` reads the `path:line[:column]: message` most
  tools print, and `diagnostics::Finding` makes each a finding of a file
  of the project.
- A refusal is an `Error` with a reason: `Error::invalid` for a file that
  is not as the plugin reads one, `Error::not_served` for what is valid
  and the plugin does not build yet, `Error::new` for the rest.
- `serve!` makes the type the module's plugin.

What the plugin does not serve it leaves: the trait's other methods
answer that it serves none of it.

## Build it

A plugin is a library crate built as a `cdylib`, for `wasm32-wasip1`:

```toml
[lib]
crate-type = ["cdylib"]

[dependencies]
frontseat-plugin = "0.0.0"
```

```text
rustup target add wasm32-wasip1
cargo build --release --target wasm32-wasip1
```

The module is `target/wasm32-wasip1/release/<crate>.wasm`.

## Infer inputs with the native tool

See the [plugin discovery audit](../../docs/plugin-discovery.md) for the
tools each plugin asks and the files it still reads directly.

The goal for plugin authors is that users can change an import and run
the same command. For example, the Playwright plugin asks Playwright to
list a nested suite and uses Node's file access events to find
shared modules and configuration files.

Let the pinned tool resolve the project's configuration, dependencies,
inputs and outputs. Prefer its structured output or supported API.
Cargo's `cargo metadata`, Go's `go list` and TypeScript's
`tsc --showConfig` answer different parts of that question.

For a deterministic single-file query, declare a `MetadataProvider` in
`Description.metadata` and select the filename in `interests`. Choose one
provider for each filename.

- `MetadataProvider::embedded("go.mod", "modfile")` selects the WASI command
  in the plugin's `frontseat.metadata.modfile` custom section. The command
  reads up to 512 files from one repository on stdin and writes one reply
  per file in the same order on stdout. Prefix each file and reply with a
  four-byte little-endian unsigned byte count. An answer must depend only
  on its own file. See [ABI 55](../../api/plugin-proto/ABI.md) for limits. The host
  tracks the source read when requested and caches successful answers by
  content within this provider. Use `TestPlugin::with_provider` to run
  the same code natively in tests. See `plugins/go/src/lib.rs`.
- `MetadataProvider::command("go.work", "go", &["work", "edit", "-json"])`
  runs the pinned tool before analysis.

For command providers the host invokes the pinned tool with the declared arguments
and a final `./path/to/manifest` argument. Set fixed tool settings in
`MetadataProvider.environment` to disable ambient workspace or toolchain
selection. Read stdout with
`repo.metadata(path)?` using a repository-relative path. Analyze, Plan,
Shared and Arrange can read results for any matched file of this plugin
in the same repository. The host may
batch files and reuse each answer independently. A command must work
offline and must never consult another file in the batch. Use an
evaluation for discovery that depends on multiple files. See the
[evaluating example](examples/evaluating.rs).

1. During `Analyze`, identify the project and the minimum inputs needed
   to ask the tool. Reuse the SDK's discovery and installation helpers.
2. When discovery requires running the tool, declare a cacheable
   `Evaluate` action. In `Plan`, validate the answer and give each action
   the files and dependencies it needs. Use the same plan locally and
   remotely. Surface a tool failure with its diagnostic.
3. Parse a project file only for a fact the tool cannot expose or needs
   before it can run. Document the missing capability and the fields
   read. Reuse a shared reader and test its behavior against the tool.
   Decoding the tool's own answer is part of normal discovery.
4. Reserve explicit inputs for exceptional cases, such as a fixture
   selected by a runtime value that discovery cannot know. For tests,
   the existing escape hatch is `spec.frontseat.test.inputs`.

Test discovery with a shared file imported through another module.
The suite should run without a catalog entry for either import. A change
to the shared file should rerun the suite. An unrelated edit should reuse
the passing result. Check both execution modes, including a worker
without file-read tracking.

## Share a dependency across projects

Use `Action::shared_fetch` in `Analyze` for dependencies already known,
or in `Plan` (ABI 50) once the tool has resolved them. Declare only
dependencies the project needs. Each round returns its full set of
planned fetches. Within one repository and plugin, identical declarations
of the same name produce one action. The name must keep the same meaning
across projects and rounds. Conflicting declarations fail planning.

When a shared fetch command needs only part of an installed tool,
`Action::shared_fetch(name, outputs).fetch_tool_files("go", ["bin/go", "go.env"])`
declares the tool and the regular files to stage beneath its locked version.
Use this only when those files cover the command's requirements. Test the
command against the full installation, including its configuration defaults
and failure cases. Use `.tool("go")` to supply the whole installation.
The host resolves the environment against complete installations in both cases.

A shared fetch can download a verified asset or run a pinned tool.
Supply the immutable pin and any required configuration as action
inputs using `Action::file` or `Download`. Never include credentials.
It cannot read a project directory. Give it a distinct output under
`~/` and pass `Input::output` with its name to each consumer. Preserve
source policies and platform differences. When resolution depends on
project files, keep a project fetch. Keep installs that link a workspace
or run scripts local to that project and offline. Use `fresh_fetch`
for live checks such as advisory lookups.

## Share a computation across projects

Implement `Plugin::shared` and request its bytes with `repo.compute(key)?`
from `analyze` or `plan`. Include all parameters in the key. The host
supplies the repository view, records reads and listings, and isolates
plugins. A computation cannot request another computation. Native tests
run the same handler directly. The Go plugin shares merged workspace
checksums and applies module replacements in each consumer.

Use `DependencyInput.excerpted` for provider-relative source patterns when
a build or evaluation can use the consuming plugin's `Excerpt` result.
The patterns apply through transitive dependencies. A whole-file request
takes precedence. Generated files and artifacts always keep their contents.

Return `Excerpt::Content(bytes)` for an inline excerpt. To delegate to an
embedded WASI parser, return `Excerpt::Embedded(name)` with the name of a
declared embedded metadata provider. The host invokes it with `--excerpt`
using the metadata framing and original file bytes. Each reply depends only
on its own input. Leave a file whole whenever discovery might need more.
Files over 4 MiB bypass the embedded parser.

## Upgrade a plugin

The host in this checkout loads Wasm plugins built for ABI 59. A plugin
built for Frontseat 0.2.0 uses ABI 25. Rebuild custom modules with the
SDK from the same release as the host and replace their Wasm files before
starting the new daemon. Install the bundled plugins from that same release.

When porting an evaluator, declare where its tool writes its result with
`Action::evaluate(ResultSource::stdout())` or `ResultSource::file(path)`.
Return `Plan::keep` when analysis already describes the project's public
interface, or `Plan::replace` with the complete requirements and provisions
from the tool. JavaScript plugins that launch a package CLI can use
`javascript::entry`. Plugins using `javascript::Runner` must supply
its options function and optional test-report reader.

The wire contract and the host's rules for loading modules are in the
[plugin ABI](../../api/plugin-proto/ABI.md).

## Enable it

A build daemon loads every `<name>.wasm` of the directory its settings
name (`plugins`, in `build.yaml`), and a
repository enables a plugin by its name in its `frontseat.yaml`, with
the options it sets:

```yaml
plugins:
  make: {}
```

## Test it

[`frontseat-plugin-test`](https://docs.rs/frontseat-plugin-test) asks a plugin as Frontseat
asks it, on the machine that builds it, over a repository held in
memory: see its README.

## What is in the crate

| Where | What |
|---|---|
| `Plugin`, `Description`, `serve!` | what a plugin implements and says of itself |
| `Repository` | the repository, read: files, globs, typed TOML, YAML and JSON, options, pinned tools |
| `Action`, `Command`, `Output`, `Input` | what an action is, with constructors |
| `placeholders` | what a versioned action's command writes for the host to fill: a release's version, tag, commit and unit |
| `tool_version::Release`, `tool_version::major` | which release of a tool a repository pins, exactly, and whether it is at least one a plugin needs; the major of a pin of fewer numbers too |
| `Action::package`, `Repository::platforms`, `Action::on` | what a project ships: the action that makes it, the platforms its entity ships for, and the platform of the worker an action runs on |
| `Error` | a refusal, with its reason, file, line and help; a `std::error::Error`, printed as a person reads it |
| `diagnostics` | findings read from what a check printed |
| `repository` | paths: `join`, `beneath`, `resolve`, `plain`, `literal` |
| `checksum`, `entity`, `javascript` | what several plugins read alike |
| `wire`, `abi` | the contract's messages as generated, and the module's half of the ABI: what `serve!` and the testkit use |

The examples other than `make` are fixtures of the contract's
conformance tests, not plugins to start from.
