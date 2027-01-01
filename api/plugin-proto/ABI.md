# The plugin ABI

How the messages of `frontseat.plugin.v1alpha1` cross between the host and
a plugin. With the four `.proto` files beside it, this is the whole
wire contract: a plugin in any language that compiles to wasm needs
nothing else. The Rust plugin SDK (`sdk/plugin`, the crate
`frontseat-plugin`) implements this ABI once; a plugin written against it
implements its `Plugin` trait and uses `serve!`, and maintains no dispatch
or host imports of its own.

## A plugin is a wasm module

- Target `wasm32-wasip1`, built as a reactor: the host calls `_initialize`
  once, then the functions below, any number of times.
- It is given no directory, no clock it can rely on, no network and no
  environment. Everything it reads comes through the imports below.
- The host bounds its memory to 256 MiB, and ends a call whose caller has
  gone.

ABI 60 lets Plan defer a follow-up evaluation with `Evaluate.when_selected`.
Its names refer to build or package actions of the same project. Selecting
one directly or as a dependency runs the evaluation and supplies its result
to Plan. A graph query uses the initial plan.

ABI 60 allows Analyze and Plan to declare shared builds with literal
repository source paths and named shared action dependencies. All declarations
of one shared label must agree, including their inputs. Shared fetches remain
independent of repository files.

ABI 59 gives each `FileExcerpt` a choice of inline content or the name
of an embedded provider declared in `DescribeResponse.metadata`. The host
runs that WASI command with arguments `<name> --excerpt` on the original
file bytes. The framing and limits are those of ABI 55. The command
returns one raw excerpt per file, independent of other files in the batch.
A file above the provider input limit is staged whole. The host checks all
paths and replies before retaining any excerpt.

ABI 58 adds optional `Action.resources`. CPU count and memory bytes are
positive estimates for the whole action including its children. Memory
must fit a signed 64-bit byte count. These guide admission only. Plugins
must include tool parallelism settings in the command itself.

ABI 57 adds `SharedFetch.tool_files`. A shared fetch command may select
a nonempty list of distinct, exact regular file paths per declared tool,
relative to its installation. Paths must be clean, use forward slashes
and traverse no symlinks. Missing files fail staging. The full installation
is used to resolve the environment. Tools without a selection remain whole.

ABI 56 adds optional `Action.depfiles` for ordinary build actions. Each
entry names a private file and a target relative to the project. An
action declares at most 64 reports, read within 64 KiB in total. The tool
writes a Make-style rule with repository-relative names. Frontseat treats
the named prerequisites as positive evidence only. Missing, unsupported
or oversized reports leave the declared dependencies in force.

ABI 55 uses `MetadataProvider` for each literal filename. A provider declares
either a tool with optional arguments and environment, or an embedded name.
The latter selects one custom section named `frontseat.metadata.<name>`
containing a WASI Preview 1 command exporting memory and `_start()`.
The host sends up to 512 manifests from one repository on stdin without
paths, filesystem access or imports beyond WASI. Each frame is a four-byte
little-endian unsigned length followed by that many bytes. Stdout must
contain one frame per input, in order. Each answer must depend only on
its own input. The host validates the complete batch before caching any
answer. Framed input and output are each limited to 4 MiB plus four bytes.
If replies together exceed this limit the host splits the batch. A single
oversized reply fails. Each batch gets a fresh instance, the plugin memory limit and
a ten-second deadline. A trap, nonzero exit or interruption yields no answer.

ABI 54 added `DescribeResponse.metadata` and `ReadRequest.metadata`. The host runs single-file queries with the declared tool environment before Analyze. Analyze itself has no execution capability.

ABI 53 adds provider-relative `DependencyInput.excerpted` patterns.
The consuming plugin excerpts matching dependency sources.

ABI 52 adds the `compute` import and the `Shared` plugin method.
During `Analyze` or `Plan`, a plugin can request a computation by key.
The host runs `Shared` on a fresh instance of the same plugin with that
key and the same repository view. Only `read` and `glob` are available
inside `Shared`. It receives no project options or evaluation outputs.
The result must depend only on the key and those reads. Each consumer
inherits those observations, including absent files and empty listings.
A failed computation fails the caller. Plugins must allow the host to
recompute a value at any time.

ABI 51 adds `Context.execution_platform` for the default execution worker.

ABI 50 permits shared fetches in Plan responses. Hosts merge identical
declarations across projects and reject conflicting ones. The messages
are unchanged. Plugins relying on this behavior require ABI 50.

ABI 49 adds `Fetch.fresh`. A host must execute such a fetch even when
its inputs are unchanged. An older host could reuse a stale audit result.

## The module's functions

| Function | Signature | What it does |
|---|---|---|
| `frontseat_abi` | `() -> i32` | The ABI the module speaks, and the one place it is said: `Describe` neither asks nor answers it. The host loads no module outside the range it supports, before it asks anything. This document is ABI 60. |
| `frontseat_alloc` | `(size: i32) -> i32` | Returns the address of `size` bytes the host may write to. |
| `frontseat_free` | `(ptr: i32, size: i32)` | Gives back what `frontseat_alloc` returned. |
| `frontseat_call` | `(ptr: i32, size: i32) -> i64` | Takes a serialized `Call`, returns a serialized `Reply`. |

A returned `i64` is an address in its high 32 bits and a size in its low
32. The host frees the `Call` it wrote, with `frontseat_free`. What
`frontseat_call` returns it reads and does not free: each call is made
on an instance of its own, which the host discards with its memory once
it has read the reply.

## Imports

Module `frontseat`. One import for each method of `HostService`, named in
lower case:

| Import | Request | Response |
|---|---|---|
| `read` | `ReadRequest` | `ReadResponse` |
| `glob` | `GlobRequest` | `GlobResponse` |
| `compute` | `ComputeRequest` | `ComputeResponse` |

Each has the signature `(ptr: i32, size: i32) -> i64`: a serialized request
in, a serialized response out, written by the host into memory it took
from `frontseat_alloc`. The module frees it, with the size it was given.

A result of zero is an empty response: the host wrote nothing, and every
field has its default. A read the host cannot serve is not reported to the
module; the host fails the call it was made in.

A read says the most of a file the plugin takes (`ReadRequest.most_bytes`,
at most 4 MiB, zero for 4 MiB), and a file larger is answered `too_large`
with none of its content, so that no file fills the module's memory. The
Rust SDK asks for 4 MiB and fails such a read with the reason
`file-too-large`, naming the file; a read that asks for more than 4 MiB
fails the call.
The SDK refuses malformed response bytes rather than decoding them as defaults.
Its Rust `read` and `glob` interfaces return `Result`, preserving source failures
in native hosts as well; absence remains a successful `None`.

`glob` takes a literal repository-relative directory separately from patterns
relative to that directory, in the pattern language `host.proto` says, which
is the whole of what a pattern may be. The empty directory means the repository root.
Returned paths are relative to the repository. The host records both directory
and patterns when deciding whether a previously computed answer still holds.

## A call

1. The host serializes a `Call`: the method's name as `PluginService`
   spells it, and its request.
2. It writes it into the module and calls `frontseat_call`.
3. The module answers with a `Reply`: the response or a `google.rpc.Status`
   failure. A method it does not serve returns `UNIMPLEMENTED` for the
   method's own reason: `CATALOG_NOT_SERVED`, `PLAN_NOT_SERVED`, `REPORT_NOT_SERVED`,
   `RECONCILE_NOT_SERVED`, `SERVICE_NOT_SERVED` and `EXCERPT_NOT_SERVED`,
   the method's name in capitals;
   `BRANCHING_STRATEGY_NOT_SERVED` for `Branch` and
   `VERSIONING_STRATEGY_NOT_SERVED` for `Version`, the kind of strategy.
   The same reason answers where the plugin claims no strategy of that
   kind, or no service; asked for one by a name it does not claim, where
   it claims others, it answers `INVALID_ARGUMENT` for the reason
   `UNCLAIMED_STRATEGY` or `UNCLAIMED_SERVICE`. Every plugin serves `Describe`, `Analyze` and `Arrange`; asked
   to arrange actions it declares no arrangement for, it answers
   `INVALID_ARGUMENT` for the reason `UNSUPPORTED_ARRANGEMENT`. The Rust
   SDK answers a method it does not know `UNIMPLEMENTED` for the reason
   `METHOD_NOT_SERVED`, which the host reads alike.

The methods are `Describe`, `Catalog`, `Analyze`, `Plan`, `Arrange`, `Report`,
`Reconcile`, `Service`, `Excerpt`, `Branch` and `Version`. `Excerpt` is told
files, each by its path and content, and answers what of each its tool
reads, for an action given them as their excerpt (`InputSet.excerpted`,
`WholeRepository.excerpted`); it reads nothing through the host, and the
host keeps each answer by the path and the content's digest. `Analyze` is told, beside its roots,
the files the plugin's interests selected directly in them (`matched`):
a plugin learns from them whether a file it looks for is at a root
without reading it, and a file read by name, there or not, is asked of
the host again whenever the analysis is to be kept. `Report` reads
what an action's tool reported, and is asked of three things, one in
each request (`ReportRequest.of`): a check once it has ended, with its
exit code and what it printed, each cut to its first MiB, for its
findings; a test that says where its runner reports the run
(`Test.report`), once it ended 0 or by its runner's code for a run of
no tests, for a `TestResult`; and an export its tool reports
(`Export.reported`), once its action passed, for the files that are
the export. A test's or an export's report is given whole, at most
16 MiB, with its sha256, and the host keeps the answer by that digest.
A plugin that does not serve `Report` (`UNIMPLEMENTED`,
`REPORT_NOT_SERVED`) has checks with no findings but their exit code
and what they printed, and the host records none; a test or an export
that needs it fails, naming the plugin. An answer that holds a part the
request did not ask about is refused. `UNIMPLEMENTED` for any other
reason is a failure of the call, as any other code is. A check writes nothing on the
grid. What a check's fix may change is declared on the action
(`rewrites`); the fix runs where the checkout is, over a copy, and the
host compares the copy with what the run read. A plugin writes nothing
itself.

A plugin runs nothing itself, while it analyzes or ever. Every action
that reaches no network is observed (there is no flag to say so): its
inputs say what is staged for it, the whole repository among them, and
it is kept by what the worker saw it touch of that (files by content,
names looked for and not there, directories by what they list, links
by where they lead), found again among what the grid kept of the same
command and platform; it is sent only to a worker that sees what it
touches, and refused by name where none can. A test given services is
the one exception: nothing records it beside its services, and it is
kept by all it is given. Where only a
project's own tool can say what the project is made of (MSBuild, Maven,
`go list`, `cargo metadata`),
`Analyze` declares an evaluation (`Action.evaluate`), observed as every
such action is, given the whole repository or, where its tool reads
nothing above its project, its project's own directory: `**` of the
project, less each project of the plugin nested in it, which a pattern
after every one that may select beneath it leaves out whole
(`!<directory>/**`); one that reaches above its project, or may be given
a file of a project of its plugin nested in its own, is refused by name.
It may cover other projects of the plugin's
(`Evaluate.covers`, a Maven reactor) and leaves one file for each
project it covers. What it says of its own project is its result
(`Evaluate.result`): a file it leaves, or its standard output, byte for
byte. Beside it, its tool may fill a directory of its project
(`Evaluate.directory`, ABI 37), cleared before it runs, with files of
its own making, as the go command fills a cache with the test main it
generates for each package: each that its patterns select
(`Evaluate.files`, relative to the directory, required with it) comes to
its project's `Plan` by its path (`EvaluationResult.path`), after the
result, and what else the tool left there (the go command's records of
when it wrote what it keeps) is neither given nor counted. It may be handed what its project's
`Analyze` requires of a provider that has no evaluation and whose
handoff its own `Analyze` actions leave (`Input.dependency`, a
JavaScript package's installation, which runs Vite or tsdown to load
their configuration); that is built before anything is planned. Every action that reaches no network and
is no test given services runs at one fixed root (`Context.root`),
recorded, and the confiner refuses to run it elsewhere, so what an
evaluation leaves names paths beneath that root and is the same wherever
it runs. Once the evaluations
that cover a project have run, the host asks `Plan` of the project with
what they left for it, whole, in the request (`EvaluationResult.content`,
beside each one's sha256 and size), at most 16 MiB of it in all: the
host reads each size from the digest the grid keeps it by, so more
fails the build before anything is brought, naming the project, and
nothing is cut; they are given sorted by their labels. `Plan` answers
the project's further actions (further evaluations among them, run in
at most four rounds, the first Analyze's: a fifth is refused by name),
and always says what becomes of the project's interface
(`PlanResponse.planned_interface`): `keep`, what `Analyze` said, as it
said it; or `replace`, the whole of what it provides and its whole
resolved closure of requirements, in place of what `Analyze` said,
none of which is taken. An answer that says neither is refused, and a
Plan never adds to `Analyze`'s interface. It finds no project and no
entity. Whatever needs the graph (a build, a run, a release's plan, a
query) evaluates every project with an evaluation, as Nx computes its
whole project graph: an evaluation that fails fails a build, a run or a
release, naming its project, only where what it selects reaches that
project, through its actions or a requirement; what else it selects is
planned and built as usual, and a query lists the project with why. An action's arguments
name the fixed root plainly where its tool needs it.

The shared SDK encodes each failure with `google.rpc.ErrorInfo` and
`frontseat.type.v1alpha1.Diagnostic`. The reason is upper snake case in the
domain `<plugin>.plugins.frontseat.dev`; the diagnostic's rule ID is
`<plugin>/<lower-kebab-case-reason>`. The diagnostic retains its message,
source location and remediation independently of the human-readable status
message. A source-free failure still retains remediation. The host validates
the code, identity and literal relative path, and supplies the repository
identity. These details survive graph RPC errors and persisted run failures.
Additional details may use the standard `google.rpc` error-detail messages:
RetryInfo, DebugInfo, QuotaFailure, PreconditionFailure, BadRequest, RequestInfo,
ResourceInfo, Help and LocalizedMessage. Unknown types, nested statuses and
malformed payloads are refused. Plugins extend reasons and rule IDs, not message
schemas that a generic JSON client would be unable to read.

What a plugin finds valid and does not build yet it refuses as every
server of Frontseat refuses what it does not serve: `UNIMPLEMENTED`, for
the reason `<WHAT>_NOT_SERVED` (`WORKSPACES_NOT_SERVED`), with the file it
is about. The host tells it from a method the plugin does not serve by
its reason, which names what is not served and not the method. A file
that is not as the plugin reads one is `FAILED_PRECONDITION`, for a
reason of the plugin's own. Where what it does not build is one action
of a project it builds otherwise (the tests of a framework it does not
run), it answers the action refused (`Action.refusal`, the failure it
would have answered, `Action::refused` in the Rust SDK), saying its name
and kind and nothing else, and the rest is built.

The host refuses a failure that is not as this section says, a refused
action's among them, each rule by a refusal of its own: a canonical code of a failure, and a message;
one `ErrorInfo`, its reason `[A-Z][A-Z0-9_]*`, its domain the plugin's;
one `Diagnostic`, its rule ID the plugin's name, a slash and the reason
as lower-case words of `[a-z0-9]` joined by single hyphens, with a
message, and where it names a file, a path relative to the repository's
root that stays within it, no repository and no line below zero. The
Rust SDK holds a failure to the same rules before it encodes one, and
sends in its place an `INTERNAL` failure for the reason
`invalid-failure` that says the rule broken and the message the plugin
wrote; one table of cases holds the two to agree
(`sdk/plugin-test/testdata/failures.json`).

A plugin's interests are patterns of the language `host.proto` says, of
files beneath the repository's root; the host refuses a plugin whose
interest is not one. The Rust SDK adds `!**/testdata/**` to any plugin's
interests, last: a `testdata` directory holds fixtures, and what is in
one is no project.

A module never traps to report a failure. A trap is a bug in the module,
and the host reports it as one, naming the plugin and the call, with the
end of what the module printed to standard error (its last 8 KiB): where
a Rust plugin's panic says its file, line and message. A call its caller
gave up, and one in which the host could not serve a read, are reported
as that, whatever the module did after.

## Rules a module can rely on, and must keep

- **The same reads and the same request give the same answer.** The host
  records every import a call makes: what an answer depended on.
- **An answer is used in the order it is given.** Projects, actions and
  what an action was handed keep the order a module returned them in, so
  a module returns them in an order that does not change from call to
  call.
- **The host holds an answer to the contract.** An answer that breaks it
  is an error the host reports, naming the plugin and the project.
- **Describe reads nothing.** A read through the host during Describe
  fails the call.
- **Options retain their types.** Defaults, call contexts and graph views use
  `frontseat.type.v1alpha1.OptionValue`. The SDK checks every declared option
  before ecosystem code runs. Missing, unknown, unset and mistyped values fail;
  empty strings/lists, false and zero are present values. All signed int64
  values are carried exactly, without floating-point conversion.
- **Profiles are explicit.** Analyze, Arrange, Report and Reconcile
  require development or production (`frontseat.type.v1alpha1.Profile`,
  the enum a build and a run of the build API say too). The SDK rejects unspecified and unknown values before source
  access, just as it validates options before ecosystem code.
- **Each call is made on an instance of its own.** Nothing a call
  leaves in memory is there for the next, and calls do not wait for
  each other.
- **The module's functions have the shapes above.** The host checks each
  function's parameters and results, and that the module exports a memory, before
  it runs any of the module; one that differs is not loaded.

## A catalog's files

A plugin that finds entities is asked, for a file out of step, what it
should say (`Reconcile`): for each entity, the components the source says
it depends on and that depend on it. It answers edits, each a sequence of
strings at a key path of one document of a file it was asked about; no
values take the key out. The plugin owns the schema: which field, how a
reference is spelled, which document is which entity. The host owns the
write, keeping the file's comments and other fields, and reads the
result back through the plugin: an edit after which the plugin's own
reading disagrees with the source is refused. A plugin that finds no
entities refuses the call as unsupported.

## A project's workspace

A tool may keep what a project is built with above the project: cargo
keeps `Cargo.lock` and the manifest its members inherit from at the
workspace root, and finds a path dependency by the path the manifest
names. The contract carries this in three places. `Project.workspace_files`
names literal files above the project, relative to the repository, that
every action of the project reads where they are. A dependency input's
`into` may be `{root}`, and what is handed is then placed at its
own root in the repository; `Handoff.into` tells the plugin the way there
from the project, such as `../greet`. A file an Arrange writes may sit
directly in a directory above the project, never beside it, for the
workspace, in place of the repository's own
(the workspace manifest, narrowed); staging refuses one in place of a
workspace file the project reads. One Arrange answer names each path
once, as it is cleaned (`a/./b` is `a/b`), and is refused, naming the
plugin, the project and the path, where it names one twice. A project
that says `always_arranged`
has its actions with dependency inputs arranged even when no workspace
handoffs resolve. Actions without dependency inputs are not arranged. A project at the
repository's root has nothing above it, and names no workspace file.

## Generated source

The contract carries `Describe.generates_sources`, `Project.generated_sources` and
`InputSet.accepts_generated`. Producers are analyzed first using committed
metadata. The host rejects discovery reads of generated content, including
cached observations. A contribution names a required directory output of its
action and where that output goes in the source: `directory`, relative to the
producing project and beneath it, or `destination`, relative to the repository,
for a place outside it and not holding it, never both. Either is written
plainly, with no `..` and no `.frontseat` part. Where it is at or beneath the
root of a project that accepts generated source, the nearest such root receives
it; where none does, no project is given it, and it is held to the checkout's
copy alone, which a run asked to fix writes, as every contribution is (ABI
40). The action itself still writes only beneath its own project; the host
places what it left. Where the place belongs to the producing project's own
Component (or the workspace has no Components), nothing more is asked. Where it
belongs to another Component, that Component must say, in its catalog file,
that the Component owning the producing project generates it:

```yaml
spec:
  frontseat:
    generated:
      - directory: gen        # relative to this catalog file
        by: component:api     # the Component whose project generates it
```

Anything else is refused by name: no such statement, one naming another
Component, one naming anything but a Component, one for a directory owned by a
Component nested in the one that says it, and any place with another
Component's directory beneath it. Patterns define authoritative generated paths;
output files outside them are errors, while handwritten checkout files outside
them remain visible. Nested accepting input selections retain each enclosing
scope. The host adds producer edges and transfers selected CAS files to both
the owning module and downstream source consumers. A copy of generated files
the checkout keeps is kept in step with what the worker generated, and
`build --fix` and `generate --fix` write it there. Whether the checkout keeps
one is the host's to read, of the checkout's version control, file by file: a
region of which the index tracks a file or the working tree holds one is
kept, a file the index tracks and the working tree lacks is missing, one the
checkout leaves out on purpose (skip-worktree, a sparse checkout's rules) is
neither compared nor written, and the region's owner may say `checked-in:
true` or `false` on its `generated` entry. A region of which nothing is
tracked or there is never given a copy.

Where a generator's files are not the plugin's to know, it says no patterns,
and the Component that owns the place says which of its files are generated
(`files` on its `generated` entry, which `by` may then leave out); the
owner's patterns are added to a plugin's wherever it says them. A region
whose patterns neither says is refused (`ownership-not-said`).

A plugin says which files it generates source from by patterns of them
(`Describe.generator_configurations`, ABI 45). Every file they select,
beneath no `testdata` directory and not hidden by `.frontseatignore`, takes
part (ABI 48): the plugin's interests select it too, and it declares the
action that generates from it in the project of the directory that holds
it, run there, naming the file (`GeneratedSource.configuration`, or
`Changes.configuration`). What it cannot serve of one it refuses at that
action, a build that says its name, its kind, `changes` naming the file and
nothing else, and why. A file the patterns select that no action names
fails the evaluation, naming the plugin. A mistake the host finds in what a
generator claims (its files said by no one, a committed manifest within its
region, another Component's directory without its consent, two regions
that meet) refuses that generator in the same way, its claims dropped. A
refused generator fails every run that selects anything of its
repository, before anything runs, naming its template and why; another
repository of the workspace builds, and `.frontseatignore` naming the
template builds its own.

A generator that writes in place, among files people write, where nobody
draws the line between the two, says so by its action's `changes` (ABI 46):
patterns, relative to its project, of what it may create, change or remove,
and the configuration it generates from. Such an action is a build with no
outputs, exports or platform; `frontseat build` runs it where a project
of what the build runs reads it (ABI 48): its own, or one an action of
which selects a file the checkout holds of what it changes;
`frontseat generate` runs it, and a test runs none. The host sends it to workers that give it its root as private copies it
may write (`changes=v1`), refusing it by name where the grid has none, and its
result is its effects: every path it wrote, made, linked or removed, a write
of the bytes a file already held among them. An effect outside the project or
its patterns, through a link, or in `.git`, `.frontseat`, a generated
directory or another Component fails the action, naming the path. Each is
held to the checkout as it is, a path version control ignores and does not
track being a byproduct, and `generate --fix` writes what is out of step over
the file the build read. A plugin is not told what the build is: it
declares what generates in place whatever the build, so that a project is
planned once for all of them. Patterns whose directory is `.git` or
`.frontseat` are refused; two actions whose patterns could name one path
are each refused, naming the other, where one run that writes (`--fix`)
runs both, which fails that run alone; what they select of a generated
directory or another Component is none of theirs.

An evaluation is given generated source as any action is: where an input set it
reads accepts it, the producer runs before the workspace is planned, and the
evaluation reads what it generated, never the checkout's copy. The producer's
action is one its Analyze declared and reads no generated file and nothing
handed; one that does not, or whose project awaits the plan of the project it
generates into, is refused by name.

A Plan may hand more of a project's files with a provision: one that replaces
the project's interface says them in the provision (`Provision.files`), and one
that keeps it says them beside the provision of their coordinate
(`KeepInterface.files`), so that nothing Analyze said is said again. Each is a
file of the project named plainly, as its tool named it, so that what a
dependent reads beneath a directory whose name begins with a dot is handed by
name. Analyze's provisions name none, and a Keep that hands files with a
coordinate the project does not provide is refused by name. One that
is no file of the project, nor generated into it, or that is of a project
nested in it, is refused by name.

A plan that keeps its analyzed interface may also add coordinates for built
artifacts and exports in `KeepInterface.provides`. Each new coordinate names
an output of this project. Existing requirements keep their analyzed origins.

## What an action reads

`Action.inputs` is the one list of what an
action reads, encoded as `Input` messages with an explicit `kind`:

- `source`: a project-relative source glob, including exclusions. No reference
  prefixes are interpreted within it. Beneath a directory whose name begins
  with a dot it selects only where its literal part names that directory.
- `source_all`: a source glob that selects what is beneath directories whose
  names begin with a dot too, at any depth, whether a part names the directory
  or a wildcard matches it (`all:static` takes `static/.well-known/x`,
  `.c*/a.json` takes `.cfg/a.json`); never `.git`, `.frontseat` or what the
  ignore file names. It takes no exclusion.
- `input_set`: a named set, expanded with its generated-source acceptance scopes.
- `output`: a declared output, or an action for all its outputs, of this plugin's
  project. The name has no leading colon. Missing, ambiguous and outputless
  producers are refused, as are references to another plugin's actions.
- `dependency`: a selection of all declared project requirements or one declared
  coordinate, with a required `into` placement. Transitive workspace handoffs
  are included; requirements with no workspace provider remain external.
- `repository`: the whole of the action's repository, but what actions leave
  and generated regions; an evaluation is given each generated region as its
  producer left it, where the producer is built before anything is planned
  (ABI 38), and the rest left out, as is a region whose producer failed. A
  Plan lists the repository as its Analyze did, without generated regions. Any action that reaches no network may be given it;
  a fetch, a shared fetch and a shared build are not.
- `export`: an export of an action of this plugin's project, by the action's
  name and the export's (`ExportRef`): what the export holds, at its paths.

An input without a supported kind is refused. Input sets may contain only
`source`, `source_all` and nested-set variants. Repeated transitive handoffs are included once;
conflicting placements are refused. Arrangement groups use the actual handed
coordinates and placements, not just a common destination template.

An output is written plainly beneath its project or, as `~/…`, in its action's
home; never the whole of either or `.frontseat`. Source patterns never select
outputs. Catalog shorthand is no part of the plugin wire format: the host reads it
into source patterns and references directly, and it never becomes these
messages. The SDK's constructors build each kind.

## Services for tests

A plugin may say how a service is started for a test. It says in
`Describe` the names it answers for (`services`), as a catalog entity
names what its service is: `spec.frontseat.service.as`. The host asks
`Service` of the plugin of the repository that claims the name, with the
name and what the entity's file wrote beside it, and is answered the
whole service: an image from outside, its arguments, the ports it serves
by name, its environment, when it is ready, how long it is given, where
a test reaches it (`endpoints`) and what a test is told. A service has
one shape, `frontseat.type.v1alpha1.Service`: it is what the catalog
file is read into, what the plugin is told and answers, and what the
worker's runner is told to start, so nothing is converted between them.
`{host}`, `{port.<name>}` and `{<name>.port.<name>}` in arguments,
environment, a readiness command, exports and endpoints are filled in by
the host.

- **Service reads nothing.** It is told a name and what was written, and
  nothing of a repository: a read through the host fails the answer. The
  same question has the same answer, and the host keeps it.
- **What was written is kept, whole.** Each field of `written` that is
  set is one a person wrote; the answer has it unchanged, and the host
  refuses an answer that has not. A field left empty is the plugin's to
  say, to fit what was written. The host refuses a catalog key written
  to say nothing, so a field that is set is always one a person wrote.
  What a plugin cannot make fit it refuses, and the host says so where
  the service is written.
- **The answer is held to what every service is**, whoever said it: an
  image named with its registry and digest, a port for each name,
  readiness and endpoints that name ports it serves, exports the shell
  can export. One implementation holds it (`common/runner/testservice`),
  for the daemon and again for the runner.
- **A service runs as no root, and writes what it says.** Each service
  runs in a sandbox of its own, which runs nothing as root: `user` is the
  user its image's processes run as, by number (an image that starts as
  root to give itself to a user of its own is told that user), and
  `writable` the directories of its image it writes. A service that says
  neither runs as the sandbox's own user, writing its temporary and
  working directories and the routes it is reached by alone.
- **A service may serve its Component's APIs.** It binds an API its
  Component provides to a port it names and to what a consumer is told,
  and the host checks that a plugin's answer keeps those bindings.
- **Endpoints are told to the test.** Each test given services is told,
  in `FRONTSEAT_ENDPOINTS`, a JSON object of each service by its entity
  reference, holding each endpoint it can reach with `{host}` and its
  port filled in where the test reaches them.
- **A test is told where its repository is.** Every test, whatever plugin
  made it, is told in `FRONTSEAT_TEST_SRCDIR` the path from the
  directory it runs in to its repository's root in its input root: what
  it reads beyond its package, as its Component's catalog file names it
  (`spec.frontseat.test.inputs`), is beneath it, and it never looks up
  from where it runs. A test given the name otherwise, by its
  Component's catalog file, a service or its plugin's command, is
  refused by name.
- **A name is claimed once.** Two plugins of a repository that claim one
  name are refused, and a name none claims is refused with those that
  are. A plugin asked for a name it did not claim refuses:
  `INVALID_ARGUMENT`, `UNCLAIMED_SERVICE`, where it claims others, and
  `UNIMPLEMENTED`, `SERVICE_NOT_SERVED`, where it claims none.

In the SDK, a plugin answers `Service` by implementing
`Plugin::service`; one that claims no name leaves it, and answers
`UNIMPLEMENTED`.

A plugin that only answers for services and reads no file of a
repository declares no interests and finds nothing. `container` starts
what is written and adds nothing; `postgres` says everything of a
PostgreSQL where nothing is written.

## Releasing

A plugin says what it serves of releasing (`release.proto`): the roles it
declares in `Describe.release`, branching strategies and versioning
strategies, and the calls the host asks of each: `Branch` and `Version`,
which read nothing through the host. The host asks them of a plugin that
says it serves a branching or a versioning strategy, when a release is
planned. Every answer is checked before any of it is in a plan.

A branching strategy says of a branch that it releases nothing, with
why; that it releases, held to a line or to none; or that it releases a
prerelease (`BranchResponse.prerelease`), held to no line, with how far
above the unit's highest release it is at least (`at_least`), where it
is heading for more than its commits say. It never spells a prerelease:
the host does, from the unit's own setting, the branch and the commit.
A line has as many numbers as the unit's scheme takes
(`ReleaseUnitFacts.scheme`): two under semver and calendar, one or two
under major-minor, one under number.

A versioning strategy says how far a unit moves (`VersionResponse.bump`)
and why, never to what (ABI 43): the host moves the version, by the
unit's scheme, and releases a unit never released at its first version.
It is told the last release's value as three numbers, to weigh by.

## How an action is named

An action is named a kind, or a kind, a slash and what piece of that
kind it is: `compile`, `generate/sdk`, `package/greet-linux-amd64`,
`fetch/github.com/spf13/cobra@v1.8.1`. Plugins use the same kinds for
the same things: `fetch`, `lint`, `format`, `compile`, `test`,
`package`, `run`, `publish`, `generate` (the Rust SDK's `kinds`). A run
asked for a kind (`--only generate`) builds every action of it, whole or
a piece, whichever plugin declared it; the label of a kind
(`//api:buf.generate`) points at every action of it of that project,
whole or a piece, so a plugin that declares a kind whole beside pieces
of it names the whole one a piece too (`compile/native`) where it is to
be pointed at alone. The
host reads nothing more of a name than that, but that only a test is
named `test` or a piece of it (below).

## What an action is

Every action is of one kind (`Action.kind`), and the host refuses one
that says none: a step of a build (`Build`), a test (`Test`), a check
(`Check`), a fetch of its project's lock (`Fetch`), a shared fetch
(`SharedFetch`), a shared step of a build (`SharedBuild`), a program to
run (`Program`), a package (`Package`) or what publishes (`Publish`). What only one kind says is said in that
kind: a test whether it may be idle, a check its fix and what the fix
may change, a shared fetch its downloads, what publishes the
variables it is given. So no action is two kinds at once, and nothing
of one kind is said of another.

An action may be told files (`Action.files`, ABI 37): written into its
directory or its home before it runs, and part of what it is, as its
command is. They are what the plugin computed for its tool to read, as
the import configuration a compiler is given for one package, or what a
shared fetch is told of the lock entry it fetches. Only a build, a
package, a check with no fix, a fresh fetch, a shared fetch and what publishes are told files.

A shared build belongs to the repository. It runs offline at the
repository root with its declared tools. It may select individual files
by literal repository-relative source paths and consume outputs by the
name of another shared action declared by the same plugin in that project.
It cannot use project input sets or project-local outputs. The host
runs it once when a selected consumer needs it. Declarations of the same
label must agree across projects and planning rounds.

## What a project ships

An action that makes what its project ships is of the kind `Package`: a program for a platform, a packed module, an
archive, as its tool makes one. Each file it leaves is an artifact of
the release that builds it, of the Component that owns its project,
known by the file's own name; each file within a directory it leaves
(ABI 44) is one too, known by its path from that directory, as a
repository's layout. No two artifacts of one Component share a name;
two Components may. A plugin
names nothing for a release and decides no layout of one: it lets its
tool write what that tool's users expect, `greet-1.4.0.tgz` or
`greet-linux-amd64`.

`Context.platforms` are the platforms the project's entity ships for,
each `<os>/<arch>`. A plugin whose tool makes one thing a platform makes
a package for each; one whose tool makes the same on every platform
makes nothing of them.

Where a tool makes what it ships only for the machine it runs on, as a
package manager builds a native module for its own, the action that runs
it says the platform it runs on (`Action.platform`, ABI 41): one of
`Context.platforms`, as `linux/amd64`. It is sent with the properties the
build daemon's settings name for that platform (`platforms`,
`docs/build-settings.md`) in place of its workers' own, its tools are
installed for that platform, and its result is kept apart from the same
action's on another. A build whose settings name no workers of it is
refused before any action it builds runs, `PLATFORM_NOT_SERVED` (what
plans the workspace may have run), and the action is
never run on the grid's own workers in its place. Refused by the host: a
platform the project is not shipped for, and one said by a shared fetch,
a shared build, an evaluation, a program, what publishes or a check with
a fix; and, when it is run, one said by a test given services, which runs
beside them on the grid's own workers.

A package is an ordinary step of the build it is declared for, read by
whatever names what it leaves. What a release builds is what a
production build builds: declare a package for the production profile
alone where a development build should not pay for it. Name it
`package`, or `package`, a slash and what it is of
(`package/greet-linux-amd64`): asked for by `package`, it is built with
every other.

Refused: a package that leaves nothing, or what it may not leave; and
an action named as a package that is none. A release that builds a
directory holding a link, or no file, fails before anything is tagged.

## What publishes a release

An action that sends what a release shipped somewhere is of the kind
`Publish`, and runs its tool's own way of doing so: a forge's
command line, a registry's client. Nothing of frontseat's speaks to a
forge or a registry for it.

It is no step of a build. No build runs it; a release does, once every
tag of the release is pushed, where the daemon is and never on the
grid, with its tools as the repository pins them, and never from a
cache. It runs for a unit that moves: the one that owns its project,
or, where no entity owns its project, each unit of its repository, one
at a time. It is given that unit's artifacts in one directory, each at
`<namespace>/<name>/<its name>` of the Component it belongs to (ABI
44), and, where there are any, `checksums.txt` beside them, their
sha256s as `sha256sum` writes them, each by that path, or by its base
name where its command names `{frontseat.artifacts}`, so that it checks
the files as a forge's release holds them. It runs in the
directory of the artifacts of the Component that owns its project, so
that `./<name>` is one of its own, or, where no entity owns its
project, in the directory of them all. It is ended after thirty
minutes.

Its command names what it is given as a versioned action names the
version, with `{frontseat.version}`, `{frontseat.tag}`,
`{frontseat.commit}` and `{frontseat.unit}`, and with:

| Written | Filled with |
|---|---|
| `{frontseat.artifacts}` | each file it is given and `checksums.txt`, an argument each; written as an argument by itself. A release whose unit would give it two of one base name is refused before anything is tagged, naming both: a forge's release, as GitHub's, holds its files by their base names |
| `{frontseat.notes}` | a file that holds the unit's release notes |
| `{frontseat.remote}` | where the unit's repository was brought from |
| `{frontseat.prerelease}` | `true` or `false` |
| `{frontseat.files}` | the directory of its own files (`Action.files`, ABI 42), beside its artifacts and never among them; named where it is given files, and only then |

A prerelease its unit tags (`prerelease-tag`) is published only by an
action that names `{frontseat.prerelease}`: one that names nothing of it
would publish the prerelease as a release, so the host refuses that
release by name, `PUBLISH_NOT_SERVED`, before anything is built or
tagged.

It may be given files of its own (`Action.files`), each at its path from
`{frontseat.files}`, a directory made for it that holds them and nothing
else, and none in a home, which it has none of: where its tool reads its
settings, as `mvn -s {frontseat.files}/settings.xml`. What it is given is
removed once it has run, and what is said of it never holds what one of
its files holds.

Analyze or Plan declares it: a Plan where only what an evaluation left
says where a project is published to (ABI 42), as a Maven repository a
project's POMs inherit.

`Publish.environment` names the variables of where the daemon runs that
its tool reads a token from, as `GH_TOKEN`. It is given one only where
whoever runs the daemon said it may be (`publish.environment`, in the
daemon's settings); its environment holds nothing else of where
the daemon runs. It runs as the daemon does, and is not confined. Name it
`publish`, or `publish`, a slash and what it publishes to.

It passes or fails by its exit code. One that fails fails the release,
which says so on the unit with what the tool printed; the tags stay
pushed.

Refused: one that runs nothing or names its program by something to be
filled, leaves or reads something, or says
where it runs; one said to be versioned; a variable that is no
name a tool reads one by, or one the host sets;
`{frontseat.artifacts}` anywhere but as an argument by itself; files
named nowhere, or `{frontseat.files}` named where it is given none.

## A release's version

An action that writes a version into what it makes says it is versioned
(`Action.versioned`), and names what it needs in its command:
`{frontseat.version}`, `{frontseat.tag}`, `{frontseat.commit}`,
`{frontseat.unit}`, in an argument or in a value of its environment. The
host fills them before the action is sent anywhere. `{frontseat.version}`
is the version of the entity that owns the action's project: its unit's,
with the entity's flavour last where it says one (`33.5.0-jre`), at most
128 bytes of digits, letters, dots and dashes, beginning with a digit. A plugin is told no
version, and decides nothing by one: it says where its tool takes it, a
linker's flag, a variable its packer reads, and the same action serves
every build.

Only the build a release makes for production is given what was planned
for the unit the action's project is released with; where the release
holds that unit, as what it moves needs it as it was released, its last
release: that release's version with the entity's flavour then, its tag,
the commit it tagged and the unit. Every other build is
given `0.0.0-dev` for the version and nothing for the rest, each time, so
a versioned action is one action from a commit to the next. Mark the one
action that writes the version, never a test or a check: each versioned
action is built again at every release. A prerelease its unit does not tag has no tag to give:
`{frontseat.tag}` is then nothing in the release's own build too.

A versioned build action can request `{frontseat.version:ecosystem:name}`,
for example `{frontseat.version:maven:org.example:lib}`. The host resolves
the project's declared requirement through the workspace graph. A catalog
action can use requirements declared at its project root. An undeclared,
external or missing provider fails planning. It fills
in the planned version, the last version of a held dependency, or
`0.0.0-dev` if the owner is outside the plan. A production action that reads
another project’s version requires that owner in the release plan. This
does not add an execution edge or copy any files. Publishers cannot use it.

Whatever begins `{frontseat.` is the host's to read. Refused: one of
these in an action that is not versioned; one the host does not fill,
or that does not close; one anywhere but an argument or a value of the
environment, as in a fix, a directory, a name of the environment, an
output, an input, a tool or a file; a versioned action that names none;
and a versioned fetch, shared fetch or program to run.

What is filled in is data, and a tag is whatever the repository's
catalog says a tag is, within what git allows a tag to be named: give
each to the tool as an argument or an environment value of its own,
never inside text a shell or another interpreter reads as a program.

## What a shared fetch downloads

A shared fetch that names `downloads` runs no tool. Each download is a plain
public https address and what the lock holds of what it serves, in one of two
forms, never both:

- `sha256` and `into`: the lock holds the sha256 of the whole download, a
  gzipped tar. The grid's asset service checks it before it keeps anything, and
  the action unpacks it into a directory of its home.
- `parts`: the lock holds a checksum of each of some runs of bytes and none of
  the whole, as an apk lock does of a package's sections. The asset service
  fetches the whole unchecked; the action cuts each part out by its offset and
  length, checks it against its `sha1` or `sha256`, and keeps it as the file of
  its home the part names. Where a part is not what the lock says the action
  fails and leaves nothing.

## Programs

An action may be a program to run, of the kind `Program`. Such
an action is no step of a build: no build runs it, and a run
(`RunService` of the build API) builds what it reads and then starts its
command where the build daemon runs (in the workspace's sandbox, for a
daemon in one), with the caller's arguments after its own. A plugin offers one for what its ecosystem's files
say is a program, as the Go plugin does for each directory that says
`package main`.

- **It is named `run/` and what it runs**, in letters, digits and
  `._-`: `run/greeter`.
- **Its program comes from preparation**: `arguments[0]` is a plain path
  beneath the project, `~/…` in the action's home, or a bare name resolved
  only within prepared mise tools. Its inputs and tools are brought from the
  grid before a test service starts. Daemon `RunService` stages declared
  source and generated inputs in a temporary directory. Worker-built
  inputs require the worker platform. Without them a program can use
  the daemon platform's installed versions of the same locked tools.
- **It leaves nothing.**
- **Refused by name**: dependency inputs. What runs is the command, and
  its environment is the command's; ports, readiness, endpoints and
  exports are a service's, said in the catalog
  (`spec.frontseat.service`).

## Tests in pieces

A project's tests may be several actions, and a command may say where it
runs.

- **A test may be named `test/` and what piece it is**, in letters, digits
  and `._~+@-/`, as its tool spells it: `test/internal/ledger`, `test/.`. A
  plugin says a piece for each thing its tool tests by itself, such as a
  package of a Go module. A run asked for `test` runs every piece, and the
  label that ends in `test` points at them all.
- **Only a test is named so**, and a project declares `test` or pieces of
  it, never both: either is refused by name.
- **A piece may be cut into shards**, each named its piece, `@`, which of
  them it is and of how many, from 1: `test/internal/ledger@2of4`. No
  piece's own name holds `@`, and a name that holds one and is no shard's
  is refused, as are shards that are not one cut of their piece: some of
  them missing, two counts, or the piece whole beside them. The label of a
  piece cut into shards points at its shards.
- **`Command.directory` is where a command runs**: a directory beneath the
  project, relative to it; empty is the project's own. One that is not a
  plain path beneath the project is refused. A Go package's test program
  runs in its package's directory, as the go command runs it.
- **A test may have nothing to do** (`Test.idle_without_inputs`):
  where an output of another action that it reads was not left, and that
  action may pass without leaving it (`Output.optional`), it is not run and
  ends idle, which fails nothing. A plugin whose tool decides on the worker
  what there is to do does not foretell it: the Go plugin's test of a
  package is idle where the go command built no test program for it. A
  test that says so and reads, by itself, no output another action may
  pass without leaving is refused, as is one that says it leaves something.
- **A test may say where its runner reports the run** (`Test.report`):
  a file it writes or its standard output (`TestReport.source`). The
  report, not the exit code alone, then says whether tests ran: see
  "A test's report", below.
- **Not served yet, and refused by name**: a `directory` said by a fix or
  by a program to run.

## A test's report

A test that says where its runner reports the run (`Test.report`) is
held to that report, read by its plugin's `Report` into a `TestResult`:
how many tests ran to an outcome (`executed`, a skipped one not among
them), and whether the run finished as it was asked to and said so
(`complete`). The plugin reads the runner's own report and nothing else:
a JUnit XML file, `go test -json` events, Cargo's libtest JSON. It never
counts tests from the repository's files.

- A report file is cleared before the command runs: the worker's
  confiner removes whatever is there and runs nothing where it cannot,
  so a report in the checkout, or one another action left, is never
  taken for this run's.
- A run that ended 0 with a complete report that says tests ran passed;
  one with a complete report that says none ran ends idle, and a
  `frontseat test` whose every test ended idle ends `NO_TESTS_FOUND`, 4.
- A run that ended 0 with no report, a report over 16 MiB, or a report
  that is not complete, failed, saying which.
- A runner that ends a run of no tests otherwise than 0, whatever it is
  told, as pytest ends 5, has that code said
  (`TestReport.no_tests_exit_code`, 1 to 255): the confiner then ends
  the run 0 and records the code, so that the grid keeps it, and the run
  is idle only where its report is complete and says none ran; with a
  report that says otherwise it fails. A test that says a code leaves
  nothing.
- A run that ended any other way failed, and its report is not read.
  Whether the tests that ran passed is the exit code's to say, never the
  report's.
- A test that says no report passes or fails by its exit code, and a run
  that passed is taken to have run tests.

## Exports

An action may export what others depend on by name before what it holds
is known (`Action.exports`): these are an action's exports, no export
of the module's. Only a build and a package export, and each is named
once in its project. An export is one of:

- `path`: a file, or a directory ending in a slash, that the command
  writes, relative to its project and never in its home. The plugin
  knows it because its command sets it or the repository declares it,
  never because it read the command's words. It is asked of the grid as
  an output, and is not also listed among the action's outputs; an
  action that passes without leaving it has failed.
- `reported`: the files the tool's own report names (Cargo's
  compiler-artifact messages), beneath a directory the action leaves
  (`within`, one of its required directory outputs). The plugin's
  `Report` reads the report into those paths. Each must be a file the
  grid holds beneath `within`, named once and through no link; a report
  that names anything else fails the action, naming it. A report that
  names nothing makes an export that holds nothing.

Another action of the project reads an export by `Input.export`; a
project hands one to what requires it by `Provision.exports`, by
digest, each file at its path beneath the provider's root under the
consumer's placement, as an artifact is. What the checkout holds at an
export's path, or beneath a reported export's directory, is given
neither to the action that exports it, nor to an action that reads the
export, nor with what a provider hands of its source beside the export:
a stale copy there is never read or handed as the export. Every other
action reads the checkout there as it is, as its tool would on its own
(a program that embeds what the repository commits there), and an
action given the whole repository is given no place an action leaves.
What it reads of the whole repository as its own source, which no
pattern of its project names (an image's layer of a directory beside its
own), it says (`WholeRepository.reads`, ABI 42): a file of the checkout
one selects where another action leaves what it makes, or in a generated
region not bound into it, is refused by name before it runs, as one its
own source selects there is. An evaluation given the whole repository is
held so too, its own source among it, at each place an action `Analyze`
declared leaves and in each generated region not bound into it.

## Artifacts

`Provision.artifacts` names exact outputs of the provider's own finite
actions, handed to consumers through their coordinates and dependency
placement. Outputs are worker-owned immutable artifacts; source patterns
never select them. Optionality is the producer's output's: an absent
optional output contributes no files, and a missing required output fails.
