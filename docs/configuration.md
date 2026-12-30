# Configuration reference

Everything a repository writes for Frontseat is in two places:

| File | Where | What it says |
|---|---|---|
| `frontseat.yaml` | the repository's root | plugins, their options and rule policy |
| `catalog-info.yaml` | any directory, any number | the Backstage entities of the repository; under `spec.frontseat`, what Frontseat is told of one entity |

Two more files are read where they are: `mise.toml` pins the tools that
`tools` name, and `.frontseatignore`, in gitignore syntax, names what
Frontseat does not see.

Both files are read strictly. A key that is not listed here, a key
written twice or a value of another type is a mistake, and so is an
anchor, an alias or a merge key in `frontseat.yaml` or under
`spec.frontseat`: it names the file and the line, nothing is built, and
nothing is guessed. Text is written as text: a value that YAML reads as
a number or a switch, such as `70` or `true`, is quoted where text is
asked for.

Every example on this page is read by Frontseat's own reader in its
tests, beside a `frontseat.yaml` that lists `go` and `backstage`, so
each is one that reader accepts. What a plugin's option takes is held
to what the plugin declares when the repository is built, which those
tests do not do; the tables of options and defaults are prose.

## `frontseat.yaml`

One YAML document with optional `plugins` and `rules` keys. A file that is empty, or `{}`, lists
no plugin.

| Key | Type | Default | Meaning |
|---|---|---|---|
| `rules` | map of rule ID to policy | compliance fail | How to evaluate each check. |
| `plugins` | map of plugin name to its options | none | The plugins that build the repository, in the order written. A plugin with no options is written `name: {}`, or `name:` with nothing after it. |
| `plugins.<name>.<option>` | as the plugin declares it | the plugin's | An option of that plugin, for the whole repository. |

```yaml
# frontseat.yaml
plugins:
  go:
    test-timeout: 5m
    test-shards: 4
    tags: [integration]
    version:
      - main.version=version
      - main.commit=commit
  cargo:
    wasm: true
  backstage: {}
rules:
  go/format: {conformance: bronze}
  go/lint: {compliance: warn}
  catalog/depends-on: {compliance: fail}
```

A plugin that is not listed does nothing in the repository. An option a
plugin does not take is refused with the options it takes.

### Rule policy

Use `fs query rules` to find rule IDs. Each rule takes exactly one policy.
A conformance rule has a level of `bronze`, `silver` or `gold`. Its findings
are optional. Compliance accepts `announce`, `warn` or `fail`. Only `fail`
blocks on a confirmed violation. An omitted policy defaults to compliance
with status `fail`. The same policy applies to all packages of the rule
in this repository.

To promote a rule, replace its conformance entry with a compliance entry
under the same ID. Frontseat applies current policy to the available
evidence, including cached results. A tool error or incomplete report
still fails the build. A nonzero tool exit without confirmed findings
is a tool failure. No repository policy suppresses execution errors.

For example, with `go/lint: {compliance: warn}`, a mismatched `Printf`
argument produces a warning. An undefined function still fails the check
because Go could not analyze the package.

### What a plugin turns on

Some of what this page describes is read only where the plugin that
reads it is listed:

| Plugin | What listing it turns on |
|---|---|
| `backstage` | Catalog files: without it no `catalog-info.yaml` is read into entities. |
| `container` | A service written `as: container`. |
| `postgres` | A service written `as: postgres`. |
| `release` | Releases: a repository that does not list it releases nothing, and says so. Its strategies are the defaults of `versioning` and `branching`. |
| `go`, `cargo`, `npm`, `yarn`, `jest`, `buf`, `helm`, `apko`, `crossplane`, `dotnet`, `maven`, `github` | The projects and actions of their ecosystems, as each plugin's README says. |

### Plugin options

An option is text, a switch (`true` or `false`), a whole number or a
list of text. A list replaces the whole list it overrides.

| Plugin | Option | Type | Default | Meaning |
|---|---|---|---|---|
| `go` | `test-timeout` | text, a Go duration | `"10m"` | How long each test action may run, as the go command's `-timeout` reads it. |
| `go` | `test-shards` | whole number, 1 or more | `1` | Into how many actions a package's tests are cut at most. |
| `go` | `tags` | list of text | `[]` | The build tags a module is linted, compiled and tested with. |
| `go` | `version` | list of `<package>.<variable>=<what>` | `[]` | The string variables a program says its version by. `<what>` is `version` (its Component's, flavour included), `tag`, `commit` or `unit`, of the release the program is linked for. A release of Go is its programs: a module released for the go command to fetch is not served. |
| `gib` | `repository` | text | `""` | Image destination such as `ghcr.io/example/app`. The release version supplies the tag. |
| `helm` | `repository` | text | `""` | Chart destination such as `oci://ghcr.io/example/charts`. Helm appends the chart name and packaged version. |
| `helm` | `release-app-version` | switch | `false` | Set the packaged chart's appVersion to the release version. The default preserves the value from Chart.yaml. |
| `cargo` | `wasm` | switch | `false` | Builds each `cdylib` library and example to a `wasm32-wasip1` module too. |

The plugins `apko`, `backstage`, `buf`, `container`, `crossplane`,
`github`, `jest`, `npm`, `postgres`, `release` and `yarn` take no
option. Each plugin's README
says what it builds.

## `catalog-info.yaml`

A catalog file holds Backstage entities, one per YAML document. Every
`catalog-info.yaml` of the repository is read, at any depth, except
beneath a `testdata` directory. Backstage's own fields are Backstage's:
Frontseat reads the ones below and leaves the rest alone.

| Backstage field | What Frontseat does with it |
|---|---|
| `kind`, `metadata.name`, `metadata.namespace` | The entity's reference, read one way for every key of `spec.frontseat`. A kind Backstage defines is spelled as Backstage spells it (`Component`, `API`, `Resource`, `System`, `Domain`, `Group`, `User`, `Location`): `component` is refused. An entity that says `spec.frontseat` has a name. The namespace is `default` where none is written. |
| a Component's directory | A Component owns the projects beneath the directory of its catalog file. |
| `spec.system`, `spec.domain` | What an entity is released with (see `release`). |
| `spec.providesApis`, `spec.consumesApis` | A Component that consumes an API is given the Component that provides it as a service for its tests, where the provider has a `service`. |
| `spec.dependsOn` | Each entry names its kind: `component:<name>` or `resource:<name>`. A Component's dependencies on Components are kept in step with its source by Frontseat. A `resource:` entry, written by hand, gives the Component's tests that Resource's `service`. |

A reference is written as Backstage writes one,
`[<kind>:][<namespace>/]<name>`, and is read in the namespace of the
entity that writes it.

### `spec.frontseat`

A map of the keys below, written directly: not through an anchor, an
alias or a merge key.

| Key | Said by | Type | What it says |
|---|---|---|---|
| `plugins` | Component, System, Domain | map | Plugin options for member projects. |
| `platforms` | Component, System, Domain | list | Target platforms for member projects. |
| `test` | Component | map | What the Component's tests are given beyond their own package. |
| `generated` | Component | list | What is said of a generated directory of this one: which Component generates it, which of its files are generated, whether the checkout keeps a copy. |
| `actions` | any entity | map | Actions written by hand, for the catalog file's directory. |
| `service` | Resource, Component | map | How the entity is started beside a test that depends on it. |
| `release` | Domain, System, Component | map | How the entity is versioned and tagged. |

### What a value reaches

A project's directory identifies its owning Component. The catalog provider supplies the governed roots and membership before project analysis. Backstage derives membership from the Component's `spec.system` and the System's `spec.domain`. A build that reaches a member with a missing System or Domain fails and identifies the manifest that declares the missing parent. A catalog query retains that relationship as unresolved. A Component that omits its System can build with its own settings and defaults. A repository using only a language plugin can still set options or platforms directly on its own Component.

| Rule | Keys | How it holds |
|---|---|---|
| By membership | `plugins`, `platforms` | The Component overrides its System, which overrides its Domain. Each plugin option resolves independently and falls back to the project's repository settings and plugin defaults. An explicit platforms list replaces the entire inherited list. |
| By group | `release`, except `grouping` | A Component takes each setting it does not say from its System, then from the System's Domain, then the default. `grouping` is each entity's own; `flavour` is each entity's own too, inherited where it says none. |
| Not inherited | `test`, `generated`, `actions`, `service`, `release.grouping` | The value is the entity's alone. |

### `plugins`

A Component, System or Domain can set options that a plugin declares as entity-settable. A project uses the plugins its repository enables.

```yaml
# gateway/catalog-info.yaml
apiVersion: backstage.io/v1alpha1
kind: Component
metadata:
  name: gateway
spec:
  type: service
  lifecycle: production
  owner: team
  frontseat:
    plugins:
      go:
        test-shards: 8
        tags: [integration, e2e]
```

### `platforms`

A list of `<os>/<arch>`, in small letters and digits, each once.
Default: none. An empty list is a value: the member ships for no
platform, overriding a list from its group. A normal development build and a
production build both package Go programs for the declared platforms.

```yaml
# ctl/catalog-info.yaml
apiVersion: backstage.io/v1alpha1
kind: Component
metadata:
  name: ctl
spec:
  type: tool
  lifecycle: production
  owner: team
  frontseat:
    platforms: [linux/amd64, linux/arm64, darwin/arm64]
```

### `test`

A test is given its package's directory and what its project depends
on. This adds to it, for every test of the Component.

| Key | Type | Default | Meaning |
|---|---|---|---|
| `inputs` | list of text | `[]` | What the tests read besides. Each entry is one of the forms below. |
| `tools` | list of text | `[]` | Tools the tests run with, each by the name `mise.toml` pins it under. |
| `environment` | map of name to text | `{}` | Variables the tests are started with. A name is letters, digits and underscores, beginning with no digit. A variable the test's own command sets is refused. |

An entry of `inputs`, and of an action's `inputs`:

| Written | Meaning |
|---|---|
| `fixtures/**` | Files matching the pattern, from the catalog file's directory. |
| `/api/**` | Files matching the pattern, from the repository's root. |
| `!fixtures/tmp/**`, `!/api/tmp/**` | Files that are left out again. |
| `:go.compile` | What an action of this directory left, by its name. |
| `//plugins/go:cargo.package/wasm32-wasip1` | What an action of another directory left: the directory from the repository's root, then the action's name. |

An action a plugin's Plan declares, once an evaluation has said what the project is made of (`:vite.compile`), and what it leaves, by its place (`:dist`), are named as any other: each is found once that project is planned, and refused by name then where its Plan declares none. What is declared already, an action of another plugin's or of the catalog file's own and what one leaves, is found before. A query lists a project whose evaluation failed with why, refuses nothing that names what its Plan would have declared, and lists the entity that names it as depending on that project's.

```yaml
# ledger/catalog-info.yaml
apiVersion: backstage.io/v1alpha1
kind: Component
metadata:
  name: ledger
spec:
  type: service
  lifecycle: production
  owner: team
  frontseat:
    test:
      inputs:
        - fixtures/**
        - /api/**
        - "!/api/tmp/**"
        - //plugins/go:cargo.package/wasm32-wasip1
      inputsByAction:
        go.test/config:
          - /docs/configuration.md
      tools: [buf]
      environment:
        LOG_LEVEL: debug
        RETRIES: "3"
```

Use `inputs` for data shared by every test in the component. Use
`inputsByAction` for additional files and outputs needed by a particular
test action. Use the plugin and action name after the colon in its label.
For example, `go.test/config` applies to every shard of the config package
and leaves the other packages independent of the reference document.
Each list follows the same path and output rules as `inputs`. Shared inputs
come first. An entry only applies when the named test is present.

A test, as every action, runs with its repository at the top of its
root, as in a checkout of its own, whichever directory a workspace
holds the repository in: `FRONTSEAT_TEST_SRCDIR` is that top, from the
directory the test runs in. An action is so the same action whether a
workspace or a checkout of the same commit builds it, and is answered
from what the grid kept. What an action of another repository of the
workspace left, which it reads whole or which builds a service of its
test, is beneath `.frontseat/external/<name>`, by the workspace's name
for that repository. The files of another repository's project it is
handed, and an artifact or a generated source given to it, are in its
own project, where its tool looks for them.

On embedded and native grid workers, `test.application` selects one native `program`
owned by the Component. Declare its TCP or HTTP ports and checks, or use a command to check a window.
You can set `ready-timeout` and additional `environment` values. The program
receives the service endpoints exported to the test. Its environment cannot
override those exports. See [Testing a native macOS application](build-settings.md#testing-a-native-macos-application).

### `generated`

What the Component that owns a generated directory says of it. A
generator writes into a directory outside its own project only where
that Component says so (`by`). Where a generator's plugin does not know
which of the files it writes there are the generator's, the Component
says (`files`): only those are hidden from other actions, compared,
written and deleted. A generated directory of the generator's own project
whose files neither says, which the generator writes as it is in the
checkout, is generated in place instead, among what is written by hand
there, which `frontseat build` holds and `--fix` writes; any other is
refused (`ownership-not-said`). Whether the checkout keeps a copy is
read of its version control ([What `generate` runs](command-line.md));
`checked-in` says it where version control cannot. A list, never empty,
of:

| Key | Type | Meaning |
|---|---|---|
| `directory` | text, required | A directory beneath the catalog file, written plainly: no `..`, no leading or trailing slash. Each directory is said once. |
| `by` | reference | The Component whose project generates it, where that is not this one. The kind is `component` where none is written. |
| `files` | list of patterns | Which of the directory's files are generated, relative to it; added to what the generator's plugin knows. |
| `checked-in` | switch | `true`: the checkout's copy is always compared, though nothing of it is tracked or there (a first copy, or a checkout of no version control). `false`: what the checkout holds there is not compared. |

An entry says `by`, `files` or `checked-in`, one at least.

```yaml
# library/catalog-info.yaml
apiVersion: backstage.io/v1alpha1
kind: Component
metadata:
  name: library
spec:
  type: library
  lifecycle: production
  owner: team
  frontseat:
    generated:
      - directory: api
        by: component:contracts
```

### `actions`

The one place a command is written by hand. A map of action name to
action; a name is lower-case letters, digits and dashes. An action
`lint` in `handbook/` is `//handbook:custom.lint`, whatever its kind:
the name written is the name printed.

| Key | Type | Default | Meaning |
|---|---|---|---|
| `command` | list of text, required | | The program and its arguments, run in the catalog file's directory. |
| `description` | text | | What the action does, for whoever reads the file. |
| `tools` | list of text | `[]` | Tools it runs with, each by the name `mise.toml` pins it under. |
| `inputs` | list of text | `[]` | What it reads, in the forms `test.inputs` takes. |
| `outputs` | list of text | `[]` | What it writes, relative to the directory. A directory ends in `/`. |
| `kind` | one of the kinds below | `build` | What the action is to a build. |
| `fix` | list of text | | The command that puts right what the check finds. Only of kind `check`, and with `rewrites`. |
| `rewrites` | list of text | `[]` | Patterns of the inputs `fix` may change. Only of kind `check`, and with `fix`. |
| `versioned` | switch | `false` | It is given the version of the release it is built for, where its command names it. Only of kind `build` or `package`. |
| `inherit-environment` | list of text | `[]` | Names of variables of where the daemon runs that the action is given, their values as the daemon has them. Only of kind `publish`. |
| `generates` | list of maps | | What of its outputs goes into the source: each a directory output (`output`), where it goes (`into`, `.` or a directory beneath the catalog file) and which files there are the generator's (`files`, required). What it leaves there is given to whatever reads that directory, in place of the checkout's copy, which is held to it as a plugin's generated source is (`frontseat generate`). Only of kind `build`. |
| `changes` | list of text | | Patterns, relative to the directory, of what it changes in place: it generates source among the files written by hand there, and its result is what it changed. It says no `outputs`; no build runs it, `frontseat generate` does, and holds the checkout to what it changed. Two actions whose patterns could name one path are refused where one `frontseat generate` runs both, and patterns that name `.git` or `.frontseat` are refused; what they select of a generated directory or another Component's is not theirs, and changing it fails the action. Only of kind `build`. |

| Kind | What it is |
|---|---|
| `build` | An ordinary step of a build: it makes what other actions read, and fails the build where it fails. |
| `check` | It checks the source, and may have a `fix`. |
| `program` | A program that keeps running, started by `frontseat run`, and no step of a build. |
| `package` | It makes what the entity ships: each file it leaves, and each file within a directory it leaves (an output that ends `/`), is an artifact of a release, the entity's own. It says its `outputs`. |
| `publish` | It publishes what a release shipped, where the daemon runs, in the directory of its entity's artifacts, each at its name there; the others' are at `../../<namespace>/<name>/`. It says no `inputs` and no `outputs`. |

```yaml
# handbook/catalog-info.yaml
apiVersion: backstage.io/v1alpha1
kind: Component
metadata:
  name: handbook
spec:
  type: documentation
  lifecycle: production
  owner: team
  frontseat:
    actions:
      lint:
        description: Checks the Markdown.
        kind: check
        command: [markdownlint, "**/*.md"]
        tools: [markdownlint]
        inputs: ["**/*.md"]
        fix: [markdownlint, --fix, "**/*.md"]
        rewrites: ["**/*.md"]
      queries:
        command: [sqlc, generate]
        tools: [sqlc]
        inputs: [sqlc.yaml, "schema/**", "queries/**"]
        outputs: [.gen/]
        generates:
          - output: .gen/
            into: internal/db
            files: ["*.sql.go", models.go, db.go]
      site:
        command: [mkdocs, build, --site-dir, site]
        tools: [mkdocs]
        inputs: ["**/*.md", mkdocs.yml]
        outputs: [site/]
      preview:
        kind: program
        command: [mkdocs, serve]
        tools: [mkdocs]
      announce:
        kind: publish
        command: [gh, release, create]
        tools: [gh]
        inherit-environment: [GH_TOKEN]
```

#### Running a program locally

A plugin and a custom action can both offer a program. For example,
with Node pinned in `mise.toml` and `mise.lock`, add this action to a
Component in `app/catalog-info.yaml`.

```yaml
# app/catalog-info.yaml
apiVersion: backstage.io/v1alpha1
kind: Component
metadata: {name: app}
spec:
  frontseat:
    actions:
      serve:
        kind: program
        command: [node, main.js]
        tools: [node]
        inputs: [main.js, "src/**"]
```

Run `frontseat run //app -- --port 8080`. If the project has several
programs, use `frontseat run //app:serve -- --port 8080`. The full
label `//app:custom.serve` always selects this action. The daemon starts
the command in a temporary copy of the declared inputs and appends
`--port 8080` as separate arguments. Interrupting the command stops the
program. Start another run to pick up edits to the checkout.

A bare command must come from the declared tools. A path such as
`bin/serve` must name an executable in the staged files. An executable
script can also declare tools for its interpreter. A .NET project can
use `command: [dotnet, run, --project, Greeter.csproj]`, `tools: [dotnet]`
and inputs for its project, source, lock and configuration files.

The daemon runs the program with its own user's permissions. The
temporary directory keeps writes to staged files out of the checkout.
It provides no security isolation. Run only trusted programs and tools.

- With matching platforms, the daemon brings the tools from the grid.
- With different platforms, a program that reads worker outputs is
  refused. For a source or tool command, run `mise install` in the
  repository on the daemon host first. The grid still prepares the
  environment. Both platforms need lock entries and the tool must have
  the same version and compatible installation layout on each. Frontseat
  checks the host pin and uses that exact version directory in the
  local mise installation. It trusts the installed files and does not
  reverify their contents against the archive checksum.
- A program used as a test service still runs on the grid with its own
  readiness checks and service bindings. A local run starts only the
  requested program.

### `service`

How an entity is started beside the tests of the Components that
depend on it. A Resource is started as what a plugin starts (`as`); a
Component is started as one of its own programs (`program`). Exactly
one of the two is written.

| Key | Said by | Type | Default | Meaning |
|---|---|---|---|---|
| `as` | Resource | text | | What starts it, a name a listed plugin claims: `container` for the image written here, or `postgres`. The plugin says every key that is left out. |
| `program` | Component, Resource | text | | The program action that is the service, as `:go.run/orders`. It takes no `image` and no `arguments`. |
| `image` | Resource | text | the plugin's | The image, named with its registry and digest. |
| `arguments` | Resource | list of text | the plugin's | The image's arguments. `{host}`, `{port.<name>}` (a port of its own) and `{<resource>.port.<name>}` (a port of a Resource it depends on, by that Resource's name) are filled in. |
| `environment` | both | map of name to text | `{}` | Variables it is started with, filled in as `arguments` is. |
| `ports` | both | map of name to whole number | the plugin's | The ports it listens on, 1 to 65535, each under a name of lower-case letters, digits and dashes. At least one. |
| `ready` | both | list of checks | the plugin's | When it is ready. At least one check, each one of `port: <name>`, `http: {port, path, body}` (`body` a regular expression) or `command: [...]`, whose arguments are filled in as `arguments` is. |
| `setup` | both | one command or container | absent | Runs once after readiness, before consumers start. See [service setup](build-settings.md#service-setup). |
| `readiness` | both | probe block | absent | Require all checks in one startup round. Replaces `ready` and `ready-timeout`. |
| `liveness` | both | probe block | absent | Stop a running test on consecutive failed rounds. See [probe timing and examples](build-settings.md#readiness-and-liveness). |
| `ready-timeout` | both | a length of time, as Go writes one (`90s`, `2m`, `1h`) | `2m` | How long it is given to be ready. In whole seconds, more than zero, at most `1h`. |
| `exports` | Resource | map of name to text | the plugin's | Variables each test given the service is told, with `{host}` and `{port.<name>}` filled in. |
| `apis` | Component | map of API to `{port, exports}` | | For each API the Component provides, written as a reference is (`orders-api`, `api:orders-api` or `api:<namespace>/orders-api`; the kind is `api` where none is written): the port it is served on, and the variables a test that consumes that API is told. |
| `endpoints` | both | map of name to text | `{}` | Addresses a test reads from `FRONTSEAT_ENDPOINTS`, each `{host}` with one `{port.<name>}`. That variable is a JSON object of each service the test is given, by its entity reference, holding its endpoints filled in: `{"resource:default/cache": {"redis": "127.0.0.1:41001"}}`. |
| `user` | both | text | the sandbox's own | The user it runs as, by number and quoted, never `"0"`. Where the grid makes its sandboxes over Kubernetes (`frontseat-runner --compute kubernetes`), a sandbox runs as one user, the runner's `--sandbox-user`, whatever this says, and the runner logs that it does. |
| `writable` | both | list of text | `[]` | The directories of its image it writes, each an absolute path, at most 32. Over Kubernetes each is a directory of its own that starts empty, the sandbox's user's; a service whose image holds anything beneath one is refused, by the entry's place in this list. |

A key is written with a value or left out: an empty value and a null
are refused. The image below is named as an image must be, by its
registry and digest; the digest is an example's, and a copy names its
own image.

```yaml
# cache/catalog-info.yaml
apiVersion: backstage.io/v1alpha1
kind: Resource
metadata:
  name: cache
spec:
  type: database
  owner: team
  frontseat:
    service:
      as: container
      image: registry.example.com/team/redis@sha256:a7dbc319b1438115a207e11930dc4bb3e643dcb3ec0bdd694bb36cd8fad289ec
      arguments: [--port, "{port.redis}"]
      environment: {MODE: test}
      ports: {redis: 6379}
      ready:
        - port: redis
        - command: [redis-cli, ping]
      ready-timeout: 1m
      exports: {REDIS_ADDR: "{host}:{port.redis}"}
      endpoints: {redis: "{host}:{port.redis}"}
      user: "999"
      writable: [/data]
---
apiVersion: backstage.io/v1alpha1
kind: Resource
metadata:
  name: db
spec:
  type: database
  owner: team
  frontseat:
    service:
      as: postgres
```

```yaml
# orders/catalog-info.yaml
apiVersion: backstage.io/v1alpha1
kind: Component
metadata:
  name: orders
spec:
  type: service
  lifecycle: production
  owner: team
  providesApis: [orders-api]
  dependsOn: [resource:db]
  frontseat:
    service:
      program: ":go.run/orders"
      ports: {http: 8080}
      ready:
        - http: {port: http, path: /healthz, body: ok}
      apis:
        orders-api:
          port: http
          exports: {ORDERS_URL: "http://{host}:{port.http}"}
```

### `release`

A unit gets one version and one tag, where the repository lists the
`release` plugin. A Component is a unit alone, or
is released with its System or its Domain where that group is synced.

| Key | Type | Default | Meaning |
|---|---|---|---|
| `grouping` | `synced` or `independent` | a System is synced; a Domain is not; a Component follows its System | Whether the members of a group release at one version (`synced`) or each alone. A Component of a synced System says `independent` to release alone. |
| `tag` | text | `{unit}/v{version}` | How the tag is spelled: `{version}` once, and `{unit}` where the unit's name is wanted. |
| `initial` | text, numbers as `scheme` writes them | `0.1.0`, `0.1` or `1`, by `scheme` | The version a unit with no release starts from. Not said under `calendar`, whose first release is `<year>.0.0`. |
| `scheme` | `semver`, `major-minor`, `number` or `calendar` | `semver` | How the unit's versions are written and moved (below). |
| `marker` | text, a dot, a letter, then letters and digits | none | What each release's version ends with, as `.Final`: in its tag and its plan. A prerelease has none. |
| `flavour` | text, a dash, a letter, then letters and digits | none | What the entity's own version ends with, after its unit's, as `-jre`: what its actions are told is its version. No part of its unit's version or tag. |
| `history` | list of writings, each of `tag`, `scheme` and `marker` | none | How the unit's releases were tagged before: each read, never written. What an entry leaves out is the unit's own `tag` and `scheme`, and no marker. |
| `versioning` | text, `<plugin>:<name>` | `release:conventional-commits` | The strategy that says how far the next version moves; the host moves it, by `scheme`. |
| `branching` | text, `<plugin>:<name>` | `release:release-flow` | The strategy that says which branches release what: `release:release-flow`, where release branches release and the default branch a prerelease, or `release:trunk`, where the default branch releases too. |
| `prerelease` | text | `{branch}-{timestamp}` | How a prerelease is spelled after the version's dash, from `{branch}`, `{timestamp}`, `{epoch}` and `{sha}`. |
| `prerelease-tag` | switch | `false` | Whether a prerelease is tagged. |

A member of a synced group says nothing but `grouping` and its own
`flavour`: the rest is the group's to say.

How each scheme moves a version, by the bump the versioning strategy
answers:

| `scheme` | Written | A fix | A feature | A breaking change | A line (`release/<line>`) |
|---|---|---|---|---|---|
| `semver` | `1.4.2` | `1.4.3` | `1.5.0` | `2.0.0` | two numbers, `1.26`: `1.26.x` |
| `major-minor` | `2.596` | `2.597` | `2.597` | `3.0` | one number, `2`: `2.x`; or two, `2.541`: `2.541`, then `2.541.1`, `2.541.2` |
| `number` | `108` | `109` | `109` | `109` | one number, `109`: that version alone |
| `calendar` | `2026.0.1` | `2026.0.2` | `2026.0.2` | `2026.0.2` | two numbers, `2026.1`: `2026.1.0`, then `2026.1.1` |

Under `calendar` a release off a line of a later year than the last,
by when the commit planned at was made (UTC) and never by the clock, is
`<year>.0.0`. A unit that changes scheme continues above what it was
released as, and lists the scheme it leaves in `history`; a tag is a
release only where the unit's writing, or one of its `history`, reads
it whole, so a floating `v1` beside `v1.4.2` is none under `semver`.
A release comes after the highest release, wherever its tag is, of
what it is held to: on a line, the line's; off one, the unit's. Under
`release:trunk` a maintenance line and the default branch may therefore
release one line in turn, each after the other's last release.
Not served: four numbers, a named train, a calendar period other than
a year, a maintenance line of `number`, and under `release:trunk` a
maintenance branch named otherwise than `release/<line>`.

```yaml
# catalog-info.yaml
# Netty's tags, its marker dropped from now on
apiVersion: backstage.io/v1alpha1
kind: Component
metadata:
  name: netty
spec:
  owner: team
  frontseat:
    release:
      tag: "netty-{version}"
      history:
        - marker: .Final          # netty-4.2.23.Final is a release
```

```yaml
# catalog-info.yaml
apiVersion: backstage.io/v1alpha1
kind: Domain
metadata:
  name: shop
spec:
  owner: team
  frontseat:
    release:
      grouping: synced
      tag: "{unit}@{version}"
      initial: 1.0.0
      versioning: release:conventional-commits
      branching: release:release-flow
      prerelease: "{branch}-{sha}"
      prerelease-tag: true
---
apiVersion: backstage.io/v1alpha1
kind: System
metadata:
  name: tools
spec:
  owner: team
  frontseat:
    release:
      grouping: independent
```

## Choosing release files

`frontseat release` collects the files of each selected entity's package actions.
A publisher receives those files. Adding a package can therefore change what
an existing publisher uploads. Inspect the production outputs before shipping.

Backstage packages all roles. Go and Cargo package programs, Maven packages
its artifacts, packable .NET projects produce NuGet packages and uv produces
wheels. Angular applications, Vite and tsdown produce archives. Helm packages
charts and apko packages OCI layouts. See the plugin READMEs for conditions.

To ship a generated schema, give the package action the output of the
action that generates it. This Component lives in `contracts/`.

```yaml
# contracts/catalog-info.yaml
apiVersion: backstage.io/v1alpha1
kind: Component
metadata:
  name: contracts
spec:
  type: library
  lifecycle: production
  owner: team
  frontseat:
    actions:
      generate:
        command: [sh, generate-schema.sh]
        inputs: [generate-schema.sh, schema.yaml]
        outputs: [generated/schema.json]
      schema:
        kind: package
        inputs: ["//contracts:custom.generate"]
        command: [cp, generated/schema.json, schema.json]
        outputs: [schema.json]
```

The script writes `generated/schema.json`. Only `schema.json` becomes a
release artifact. Installation directories, test reports and compiler caches
stay outside the artifact set unless a package action explicitly includes them.
