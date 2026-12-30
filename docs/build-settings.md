# What a build daemon is told

Frontseat starts a daemon for the nearest build root. The CLI looks for
`$XDG_CONFIG_HOME/frontseat/build.yaml` when XDG_CONFIG_HOME is absolute,
or `~/.config/frontseat/build.yaml` otherwise.

## Local execution

With no settings file, run `frontseat build` directly in a trusted checkout.
Actions run under your account with access to the host and network. Temporary
input directories provide clean working trees without sandboxing. No Frontseat
account, Docker daemon or remote grid is required.

The CLI loads the installed `plugins/*.wasm` alongside `bin/frontseat`.
Keep both directories together. Install mise on PATH for projects with
mise settings. Frontseat shares a private disk cache across your local
checkouts in `frontseat/storage` under the configuration directory.
The cache key includes the direct host executable. Pin and stage any tools
invoked by scripts.

On Linux, the embedded runner probes a private FUSE mount when the daemon
starts. Direct mounting requires access to `/dev/fuse` and the Linux
`CAP_SYS_ADMIN` capability. On macOS the runner probes a private NFSv4 mount
served by the daemon over a Unix socket. It needs no external NFS server.
When the probe succeeds, the runner records
file lookups and directory listings for staged offline build actions.
The command starts in a separate process so that the daemon can keep
serving filesystem requests during startup. A failed recorded action
reports its error and is never retried without recording.

If the probe fails or the host lacks a recorder, the runner uses ordinary temporary directories. Both modes reuse local
results by exact action key, including the host-specific salt. For recorded
actions, the daemon also remembers earlier results in memory. After an
input changes, it can reuse a result if the rest of the action matches,
the recorded observations still hold and the outputs are available.
Restarting the daemon clears these candidates. The storage service
flushes exact results to disk on clean shutdown. Abrupt termination can
lose recent entries. Actions with inputs overlapping their outputs use
only the exact cache locally. Fixed roots and in-place generators
require a compatible remote worker.

### Local container services

An embedded test can use [container Resources](configuration.md) with
digest-pinned images. Install the usual `frontseat` binary and plugins.
On a cache miss the embedded worker starts another instance of the same
executable to manage the service containers. Interrupting the CLI leaves
the daemon's build running. The child removes the containers when the
action ends or the daemon closes its pipe, including on daemon exit.
The worker copies a Linux bridge into each service container. The container CPU
architecture must match the build of Frontseat. Ordinary builds and
tests without services need no container engine.

The service process uses the Docker Engine API over a local Unix socket. It
resolves the current Docker context with `docker context inspect`, including
OrbStack contexts. An explicit `DOCKER_CONTEXT` takes precedence over
`DOCKER_HOST`. With only `DOCKER_HOST` set, the service process uses it directly,
so a compatible socket can be selected without installing the Docker CLI.
Without either a context client or an explicit host it uses the default
local socket. Restart the daemon after changing its environment. Pre-pull
private images into the selected engine using your registry credentials.
The service process can pull public images directly.

A service declared with `program` runs in a Linux container too. The
worker uses the pinned Debian base from the grid toolchain build. It
copies each program's prepared inputs to a separate volume and starts
the command in its declared working directory with the prepared environment.
Only the ports granted to a dependent are mounted there. The test does
not receive the programs' private input directories.

On macOS the test command runs on the Mac. Use a Linux service image or
prepare Linux executables for the container CPU, including any interpreters
and native dependencies. A local build does not automatically cross-compile
a program or replace macOS tools with Linux versions. If the service depends
on native macOS outputs, run the build on a compatible Linux worker.
Use `frontseat run` to start a development program directly on the Mac.

On a cache miss Buildbarn stages the test. Each service starts as a
non-root container with an isolated network namespace. The runner
connects dependencies through private socket volumes and checks readiness
in dependency order. The test runs as the local user and reaches its
declared ports on IPv4 loopback. Treat the machine as trusted. Other local
programs can reach these ports while the test runs. Tests sharing a port
wait up to a minute for it. An unrelated program occupying that port can
prevent the test from starting.

The runner removes containers and anonymous volumes when the test finishes
or is cancelled. Images remain in the engine. A cache hit starts no
containers. For browser tests, declare a browser Resource and connect to
the exported endpoint as in the [Playwright example](../plugins/playwright/README.md).
The runner does not install a browser into the test's home directory.

### Testing a native macOS application

Declare the application under test in the Component's `catalog-info.yaml`.
The embedded or native grid worker starts its service containers, gives their exported
endpoints to the application, and waits for the application to be ready
before starting the test. It stops the application and removes the containers
when the attempt ends. A standalone application needs no container engine.

This Playwright project uses a Swift executable built for the Mac at
`bin/native-app`. The executable reads `BASE_URL`, fetches a greeting from
the backend and serves it on loopback port 18184. The Component owns the
program action. Its inputs are staged separately and contribute to the test
cache key. Enable the Backstage, container and Playwright plugins.

```yaml
apiVersion: backstage.io/v1alpha1
kind: Component
metadata: {name: native-client}
spec:
  type: service
  lifecycle: production
  owner: team
  dependsOn: [resource:backend]
  frontseat:
    actions:
      serve:
        kind: program
        command: [bin/native-app]
        inputs: [bin/native-app]
    test:
      application:
        program: ":custom.serve"
        ports: {http: 18184}
        ready-timeout: 10s
        ready: [{http: {port: http, path: /health, body: hello}}]
---
apiVersion: backstage.io/v1alpha1
kind: Resource
metadata: {name: backend}
spec:
  type: service
  owner: team
  frontseat:
    service:
      as: container
      image: docker.io/library/busybox:1.37@sha256:a7dbc319b1438115a207e11930dc4bb3e643dcb3ec0bdd694bb36cd8fad289ec
      arguments: [sh, -ec, "echo hello > /tmp/index.html && exec httpd -f -p 18185 -h /tmp"]
      ports: {http: 18185}
      ready: [{http: {port: http, path: /, body: hello}}]
      exports: {BASE_URL: "http://{host}:{port.http}"}
      writable: [/tmp]
```

The test in `tests/greeter.spec.ts` can call the application directly.

```typescript
import { test, expect } from '@playwright/test';
test('the worker started the native app', async ({ request }) => {
 const response = await request.get("http://127.0.0.1:18184/");
 expect(await response.text()).toContain('native: hello');
});
```

Run `frontseat test //:playwright.test` on the Mac. The application runs as
the worker's user, with the same access to the host as the test. Use trusted
programs. The worker expects an executable for its own OS and CPU. This
example assumes you have already compiled it. For remote execution, attach a [native worker](../grid/buildbarn/README.md#native-test-workers)
of the matching OS and CPU. Supporting services still run in Linux containers.

### Readiness and liveness

An HTTP server might accept connections before it can serve requests.
Use a readiness check to delay the test and dependent services. Add
liveness checks when a running process might stop serving during the test.

```yaml
# Under spec.frontseat.service or spec.frontseat.test.application
ports: {http: 8080}
readiness:
  checks:
    - http: {port: http, path: /ready}
  periodSeconds: 2
  timeoutSeconds: 1
  failureThreshold: 30
liveness:
  checks:
    - http: {port: http, path: /live}
  periodSeconds: 5
  timeoutSeconds: 2
  failureThreshold: 3
```

The first readiness round starts immediately. Liveness starts one period
after the test is released. A round runs its checks in order under one
deadline. All must pass in that round. A successful round clears the
failure count. A failed readiness threshold prevents startup. A failed
liveness threshold stops the attempt and names the service and check.
Frontseat never restarts a dependency during a test.

Each block needs a nonempty `checks` list. The defaults for
`periodSeconds`, `timeoutSeconds` and `failureThreshold` are 10, 10 and 3.
Each takes a whole number from 1 to 3600. Periods are measured between
round starts. A slow round finishes before the next starts. Existing
`ready` and `ready-timeout` remain available together or with `liveness`.
Choose either that startup syntax or `readiness`.

### Service setup

Use `spec.frontseat.service.setup` for a one-time operation such as seeding
a database. The worker runs setup once per service in an uncached test
attempt, after the service is ready and before starting its consumers.
A cache hit starts nothing. A new attempt starts with a fresh service.
Keep probes free of side effects because they run repeatedly.

If the service image includes the tool and fixtures, give it an argument
list. The executable runs inside the service container as the service user.
This example assumes the database image contains the SQL file.

```yaml
setup:
  command: [psql, -v, ON_ERROR_STOP=1, -f, /fixtures/users.sql]
  timeoutSeconds: 30
```

For a separate tool, specify a digest-pinned image and the names of
the service ports it needs. This example reads a page from a service
whose port is named `http`. Replace the image and arguments with your
migration tool when seeding data.

```yaml
setup:
  container:
    image: docker.io/library/busybox:1.37@sha256:a7dbc319b1438115a207e11930dc4bb3e643dcb3ec0bdd694bb36cd8fad289ec
    ports: [http]
    arguments: [wget, -qO-, "http://{host}:{port.http}/"]
  timeoutSeconds: 30
```

The setup container keeps its image entrypoint. Optional `arguments`
replace the image's default arguments. It receives only the named service
ports on loopback and has its own temporary directory at `/tmp`. It runs
as UID 10001 with a read-only root and does not inherit the service's
environment, files or dependency routes. It must exit successfully before
the test proceeds. The worker removes it and its private volumes.

Choose exactly one mode. The timeout defaults to 30 seconds and accepts
whole seconds from 1 to 3600. A nonzero exit or timeout fails the attempt
without retrying setup. The error identifies the service and mode and
omits arguments and output. The worker removes containers on failure and
cancellation. Changes to external systems need their own cleanup strategy.
On the grid, setup requires a [native-v2 worker](../grid/buildbarn/README.md#native-test-workers).

### Testing a window

A GUI application can use a command without opening a port. Here the
program stages its own executable, which also accepts a mode that checks
a window in the running app. The check exits zero once the window is
visible. Supply the check with the program's inputs. The test framework
drives the UI after readiness.

```yaml
# Under spec.frontseat
actions:
  serve:
    kind: program
    command: [bin/native-app]
    inputs: [bin/native-app]
test:
  application:
    program: ":custom.serve"
    readiness:
      checks: [{command: [bin/native-app, --check]}]
      periodSeconds: 1
      timeoutSeconds: 3
      failureThreshold: 5
```

Use an interactive desktop session with the permissions your automation
needs. Keep the app in the foreground process group. Launching through
a desktop opener that exits immediately ends the attempt. The worker
does not install a GUI driver or grant accessibility permissions.

### Local worker resources

With no settings file, the embedded worker reserves one Go execution slot
for other work, with at least one slot available for builds. It budgets
three quarters of physical memory. On Linux it also checks the limit in
`/sys/fs/cgroup/memory.max` before calculating that share.

To set the local budget explicitly, put both limits in `build.yaml`.
This file selects the installed plugins and embedded execution. Combining
`worker` with remote settings is an error.

```yaml
version: 1
worker:
  resources:
    cpu: 12
    memory: 32GiB
```

Use a positive whole number of CPUs and a positive whole number of MiB
or GiB. Checkouts sharing the private storage socket share this budget.
When limits change, actions using the previous budget finish before the
new budget takes effect. Waiting actions enter in request order.

These limits guide scheduling. They do not enforce process memory or
thread limits. On a cache miss, the worker reserves the plugin's estimate
for the whole action, defaulting to one CPU and 1 GiB. An action whose
estimate exceeds the budget runs alone. Changing capacity alone preserves
action cache keys.

Go compilation and vet use `GOMAXPROCS=4` and request four CPUs and
4 GiB. Cargo build, test and Clippy use `CARGO_BUILD_JOBS=4` and request
four CPUs and 8 GiB. These tool settings are part of the command on
both local and remote workers. A smaller local budget can reduce how
many actions run together, but the tool settings stay the same.

## Remote execution

Configure `grid` to select a remote grid. Its operator controls runner
concurrency. The [Compose grid](../grid/buildbarn/README.md#worker-capacity)
calculates its own capacity independently of local settings.
The next command replaces
an idle local daemon. A busy daemon must finish first. Invalid settings,
inaccessible plugins and connection failures stop the command. Frontseat
never retries a failed remote build on your machine. Removing the file
selects local execution on the next command.

When you request output files or logs stored by digest, Frontseat keeps
verified bytes in the same private disk cache as local builds. The grid
still decides whether it can serve the file. Each disk hit requires a
remote read of the final byte and verification of the full local digest.
A provider without range support serves the full file. A refused read
fails. If the local cache is unavailable, the daemon reads from the grid.
Remote builds never publish locally executed action results.

The cache persists across daemon restarts. Credentials and trust roots
separate reuse, but changing them does not erase existing bytes from disk.
Use a separate OS account for each independent trust boundary.

For example, configure a remote grid with this file.

```yaml
version: 1
# A directory: every <name>.wasm in it is loaded.
plugins: /opt/frontseat/plugins
grid:
  address: grid.example:8980
  # The grid's instance an action is looked up in first and run under.
  instance: frontseat/p
  # Other instances an action is looked up in, in this order, before
  # it is run: what one of them kept is used, and nothing is run.
  reads: [frontseat/b]
  # The grid's asset service, which fetches what a build downloads.
  assets: assets.example:8983
  # A PEM file of the authorities the grid is known by; with it the
  # grid is asked over TLS. `tls: true` asks over TLS by the system's.
  authorities: /etc/fleet-ca/ca.crt
  # A file holding the token the grid admits the daemon by, read again
  # for every call. It is given with authorities.
  token: /run/secrets/grid-token
  # Which proxy of the grid's stands in for a public site a download
  # names: the first that matches, in the order given.
  rewrites:
    - from: '^https://static\.crates\.io/crates/([^/]+)/([^/]+)/download$'
      to: 'http://mirror:8080/cargo/$1/$2/download'
# What the grid's workers are: every action asks for these.
platform:
  OSFamily: linux
  ISA: x86-64
  container-image: docker://frontseat.dev/workers/v1
# What the grid's workers of each platform an action may say it runs on
# are: such an action asks for these in place of `platform`.
platforms:
  linux/arm64:
    OSFamily: linux
    ISA: aarch64
    container-image: docker://frontseat.dev/workers/v1
publish:
  # Variables of where the daemon runs that what publishes a release
  # may be given, by name.
  environment: [GH_TOKEN]
```

Only `version`, `plugins` and `grid.address` must be said. Told no
platform, the daemon asks for Linux on its machine's architecture; told
nothing of TLS, it uses plaintext. The optional Compose grid uses those
defaults. An explicit platform is sent as configured. Set `observe: v1`
only for workers supporting the fixed execution root and input observation.
All named platforms must use the same observation setting.

An action whose tool makes what it ships only for the machine it runs
on, as a package manager builds a native module for its own, says the
platform it runs on, one its project is shipped for
(`spec.frontseat.platforms`), as `linux/amd64`. It asks the grid for the
properties `platforms` names for that platform, in place of `platform`'s,
with its tools installed for it, and its result is kept apart from the
same action's on another platform. The names of the properties are
the grid's: the settings say them, as they say `platform`'s. A build
that would run an action of a platform `platforms` does not name is
refused before any action it builds runs (`PLATFORM_NOT_SERVED`), though
an evaluation that plans the workspace may have run, and never runs it
on the workers of `platform` in its place. Each name under `platforms`
is an operating system and an architecture, and says at least one
property. Settings that name no `platforms` serve no such action, even
of the platform the grid's workers are: where `platform` is of
`linux/arm64`, name `linux/arm64` under `platforms` with the same
properties.

The file is read strictly, by every command and when the daemon starts:
a key that is not listed here, another version, a rewrite that is no
regular expression or plugins that are not there is a mistake, and
nothing is built. It is one document of no more than a mebibyte, written
plainly: an anchor, an alias, a merge key (`<<`) and a tag are refused,
`version` is the integer `1`, `grid.tls` is `true` or `false`, and every
other value is a text on one line, so one that would be read as a number,
a truth or nothing is written in quotes. `grid.address` and `grid.assets`
are each a host and a port. `grid.instance` and each instance
`grid.reads` lists are named in one word, of what is printed, their
parts parted by one slash, none of them a word the Remote Execution API
keeps (`blobs`, `uploads`, `actions`, `actionResults`, `operations`,
`capabilities`, `compressed-blobs`); `grid.reads` names each instance
once, by a name, and never the daemon's own `grid.instance`; neither is
said without `grid.address`. A refusal says which entry of `grid.reads`
it is, and never the name. A box's supervisor is refused at its start
what its daemon would refuse here.
In the directory of plugins a `<name>.wasm`
is a file: a link or a directory of that name is refused. A path is from
the file's own directory. The file holds no secret: a token is the path
of its file.

An action is looked up in the grid's cache under `grid.instance`, then
under each instance `grid.reads` names, in order, and is run only where
none of them kept it, and then always under `grid.instance`. A daemon
that reads another instance takes what was run there as what was run
under its own: what it reads it trusts as it trusts the workers of its
own instance, since only a worker writes the grid's cache. An instance
read is a shortcut, since running an action is always right: what one
answers other than a result is taken for nothing kept, and so is a
result that names a file the grid does not hold under `grid.instance`
(where an instance's files are kept apart from another's, every result
read from it is so: the instances a daemon reads are of value where
they keep files by their digest alone, as Buildbarn's storage does).
When the daemon starts it asks the grid once of each instance it reads,
and is refused one the grid answers InvalidArgument, as Buildbarn
answers a name it rejects or an instance it serves no one. Every other
answer is no refusal: PermissionDenied among it, since Buildbarn answers
it too while its authorizer cannot be reached or a token has run out;
each action then meets that instance as one that kept nothing.

A mistyped instance in `grid.reads` is not caught where the grid neither
serves instances apart nor lets each be read apart, as the local stack's
grid, of one cache that anyone may read: it answers that the instance
kept nothing, and the build runs, for ever, what it would have read.
Nothing tells an instance that kept nothing yet from one mistyped:
check the name against the grid's configuration.

A release's build runs fresh the actions of a unit it moves that carry
its version or package it: the daemon looks for them neither in what it
remembers nor in the grid's cache, under any instance. Fresh is no
guarantee of where what ships was made: what those actions read is
answered as any action's is, so a package made fresh may wrap a compile
result read from an instance in `grid.reads`. It tells the grid
so too (`skip_cache_lookup`), and refuses one that answers from its
cache all the same; Buildbarn, which looks in no cache when it runs an
action, may join one to a run of the same action under the same
instance that is under way, which is a run of it all the same.

The file controls where a token is sent. It
and its parent directory must both belong to you. The CLI rejects a
symlinked file and any group or world write permissions on either path
(`chmod 600` the file, `chmod 700` its directory).

A daemon is replaced by the next command when the content of what it is
made of has changed: its program, its plugins, its settings, the
authorities its grid is known by, or what a publish may be given, the
variables `publish.environment` names as they are where the command is
run. Each is compared by content, read whole by every command, never by
a file's time or size. The daemon that was there is asked to stop and
another is started, unless it has something in hand, a build, a run or a
release: that one is left, and the command ends, saying in what the
daemon differs. Wait for what it has in hand, or cancel it from where it
was started. A daemon with nothing to do for three hours ends itself.

What a daemon keeps, its builds, what it knew of the directory's files
when it ended (`files`, so that the daemon started after it reads only
the files that have changed since) and what it says of where it serves
(`daemon.json`: its address on the loopback and the token it is asked
with, its user's alone to read), is in a directory named for the
directory it builds: beneath `build/` beside the file. The file is
believed only while the daemon holds that directory's lock
(`daemon.lock`): what a daemon that died left there is removed by the
next command, which starts one. What a daemon printed is beside it
(`daemon.log`), begun anew once it is over four mebibytes.

The daemon can reuse a settled file's hash across builds and restarts
when the file is on the repository's device and the filesystem tracks
change times reliably. These filesystems include APFS and HFS+ on macOS
and ext4, XFS, Btrfs, tmpfs, F2FS, bcachefs and ZFS on Linux.

On OverlayFS, VirtioFS, FUSE, network mounts and unknown filesystems,
the daemon checks the contents of previously read inputs before reuse.
The same applies to files on a different device under the repository.
Metadata can still help the daemon decide which inputs to check first.
Watch mode keeps checking those inputs even when their timestamps stay
the same. The daemon logs each repository whose hashes it cannot save.

The directory a command builds is the nearest above where it is run that
holds a workspace's manifest or a repository's `frontseat.yaml`, and is
yours: one that another user owns is passed over, as git passes over a
repository that is not its user's.

## Verified dependency downloads

By default a network-enabled worker fetches public npm tarballs pinned
with SHA-512, crates.io archives pinned with SHA-256 and the Maven
plugin’s pinned mojo-io release. The worker checks the bytes before
publishing its sole output. Anyone running an external grid needs
`/bin/sh`, `curl`, `wc`, `mv` and either `sha256sum` and `sha512sum` or
`shasum` on the worker. npm, pnpm and Cargo keep their native lock checks.

For a private mirror, set `grid.rewrites` as shown above. Use a fixed
HTTP or HTTPS host and put captures only in the path. Choose HTTPS for
traffic outside an isolated network. The worker uses only the first
matching route. Registry redirects are refused, and a failed mirror
request never falls back to the public site. The public mojo-io release
can redirect once to GitHub’s release asset host. Keep authentication at
the mirror or network boundary. URLs containing credentials, queries or
fragments cannot be worker inputs.

When you configure `grid.assets`, the grid’s Remote Asset service fetches
and verifies archives instead. It is required for downloads pinned only
by byte ranges, including apko packages. The worker still verifies each
locked range before keeping it.

For a custom registry, set `npm_config_registry` or `PNPM_CONFIG_REGISTRY`
in the repository's mise environment as appropriate for the package
manager. Frontseat leaves acquisition to the native fetch in that case.
