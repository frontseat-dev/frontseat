# The command line

`frontseat --help` and each command's own `--help` say what each command
does. This page holds what a program that runs `frontseat` relies on:
how it ends.

## Running a program

Use `frontseat run //app` when the project at `app` has one program.
Programs in subdirectories belong to their own projects. When several
programs match, Frontseat lists the choices and starts none.

Use `frontseat run //app:server` to select a program by name. If two
plugins provide that name, use a full label such as `//app:custom.server`.
An exact full label always takes precedence. These shortcuts apply only
to `run`. Service references still use full action names.

## Exit codes

| Code | Meaning |
|---|---|
| 0 | done |
| 1 | the server refused it by name, or what was asked for did not succeed: a release that failed, was not pushed or was cancelled (`ship`), `query --why` that found no path, a program that was not run (`run`) |
| 2 | the command line was written wrongly (an unknown flag, an argument missing, flags that do not go together), what this machine keeps cannot be read, or the command line refused it of itself, asking no server: `build`, `test`, `generate`, `run`, `query` or `ship` run outside a sandbox while a workspace is selected, which says to run it in the workspace (`frontseat workspace ssh`) or to forget the selection (`frontseat workspace close`) |
| 3, 4, 8, … | a build's own exit code, as the build API names them (`build`, `test`, `generate`, `build events`): 3 a test failed (`test`, or a `build` that reads what a test left), 4 no tests were found (`NO_TESTS_FOUND`), or nothing that generates source was (`generate`, `NO_GENERATORS_FOUND`), 8 interrupted |
| 36 | the server refused who asked: no token, or a token it does not take (`UNAUTHENTICATED`, `PERMISSION_DENIED`) |
| 37 | the server did not answer (`UNAVAILABLE`, `DEADLINE_EXCEEDED`), or stopped answering before what was followed ended |
| 130 | interrupted (Ctrl-C, `SIGTERM`); nothing more is printed. `workspace forward` serves until it is interrupted, and so ends this way; so do `build --watch`, `test --watch` and `generate --watch`, which build until they are |
| 255 | `workspace ssh`: the SSH client could not get in |

`frontseat run` exits with its program's own exit code, so 1, 2, 36, 37
and 130 from it may be the program's.

What went wrong is said on standard error, after `frontseat:`: the
server's message, the reason it refused by (`[WORKSPACE_NOT_FOUND]`,
listed with each call in the API's contract), and what to do where the
command line knows.

## Following a build or test

`frontseat build` and `frontseat test` show progress in place on a terminal.
The display shows elapsed time, the fraction of actions complete and the
longest active actions first. Active time includes waiting for the grid
and checking its cache. The percentage counts actions, so a single slow
action can keep a build near 100% for some time.

A successful check can print a warning on the first line of standard
error. The display includes that line when it begins with `warning: `
and fits in 4096 bytes, including on a cache hit. The build still passes.
A check that exits unsuccessfully or reports a finding still fails.

Pending actions are split into those ready to start and those waiting
on dependencies. Once the whole plan is available, the wait before
dispatch runs from the last prerequisite finishing to the action
starting. The summary names the longest such wait of at least a second.
Dispatch can lead to a cache lookup or to work on the grid.

When workers report execution times, the summary shows their sum and
divides it by wall time to estimate the average number of workers
executing actions for this build. Missing timings contribute nothing.
This measures the work of this build. It does not measure the grid's
total capacity.

The grid queue line shows the average time from entering the queue to
a worker taking the action, the number of measurements and the longest
wait. These numbers arrive as actions finish. Cache hits and actions
with missing or out-of-order timestamps contribute no measurement.
A zero wait counts. If the grid combines requests for one execution,
the queue time starts with the first request. After a restart the
queue summary covers the last attempt. Use `frontseat build actions BUILD` for the wait
on each action or read `actionFinished.result.queueTime` in JSON.

| Option | Output |
|---|---|
| `--output auto` (default) | Live on a terminal at least 48 columns wide and 5 rows high. Plain in a pipe, a file or a smaller terminal. |
| `--output plain` | Planning, plan size and a progress line every 15 seconds, including the longest active action when there is one. Use this for CI jobs that allocate a terminal. |
| `--verbose` | Every completed action, including cache hits and reported grid queue times. |
| `--quiet` | Failures, diagnostics, changes, restart notices and the summary. |
| `--output json` | One protobuf JSON `BuildEvent` per line on stdout. Failed action logs and watch notices go to stderr. |

Choose at most one of `--verbose`, `--quiet` and `--output json`.
With `--watch`, each round has its own progress and result. In JSON,
the `finished` event ends a round. The command's exit codes stay the same.

Failures remain in the terminal history. The summary counts actions,
including for `test`. A worker executes an action, the grid can answer
from cache, or the daemon can perform a check itself. After a restart,
the execution cost includes earlier attempts. Use the build ID to
inspect the details, for example `frontseat build actions BUILD` and
`frontseat build logs BUILD LABEL`. An action with no result yet is
listed as pending. `frontseat build events BUILD` replays the full log.

## What a command that builds asks

`build`, `test`, `generate`, `run`, `query` and `ship` work on what is
where they are run, and ask a build daemon `frontseat` starts for itself (this
program again, `frontseat daemon`), on the loopback, with that daemon's
own token; no control plane is asked. A daemon serves one directory,
and ends itself once it has had nothing to do for long enough.

| Where the command is run | What it builds | What the daemon is told |
|---|---|---|
| inside a workspace's sandbox | the workspace: its directory, the nearest above that holds `.frontseat/workspace.yaml`. A workspace that was told nothing to hold yet has none, and the command says so | `/var/lib/frontseat/build.yaml`, which the sandbox's supervisor wrote from what the control plane told it |
| outside a sandbox, with no workspace selected | the directory it is run in: the workspace or repository it is part of | `build.yaml` in frontseat's configuration directory ([What a build daemon is told](build-settings.md)) |
| outside a sandbox, while a workspace is selected | nothing: it is refused, exit 2, and says to run it in the workspace, or to forget the selection | |

A workspace is built from inside it: nothing builds one from outside,
and a control plane neither serves nor forwards the build API.

## What `build` and `test` run

`frontseat build` runs no test, as `bazel build` runs none: the actions
their plugins say run tests (the contract's action kind `Test`) are
left out, and what each needs is built: where a plugin builds a test's
program apart, as the Go plugin does, a test program that does not
compile or link still fails the build. `frontseat test` runs them,
and what they need, and nothing else. `--only` keeps the actions of a
name or kind of what each would run: `build --only test` builds what
the tests need and runs none. A release builds as `build` does, with
the production profile, and runs no test either. Two exceptions: a
test whose result an action the build keeps reads is run, and can end
the build `TESTS_FAILED`; and where a tool compiles and runs tests in
one step (`cargo test`, and Tycho's tests of a bundle in the Maven that
packages it), a build neither compiles those tests nor does that work.
A Maven project's tests are compiled, and its package made, by a
build of the project, with the goals that run tests left out (unless
Maven is told to skip compiling them; a build pointed at its test, or
`--only test`, builds that test's compile alone); a test runs what `mvn verify` runs after the compile,
in one Maven, compiling them again. Cargo's tests are compiled by `test`: plain cargo
cannot run over a target directory another action left, whose files are
kept read-only, and cargo-nextest's archive, opted into, is the known
way to compile them in a build.

## What `generate` runs

`frontseat generate` runs what generates source, and holds the
checkout's copy of what each generated to it; `--fix` writes what is
out of step, and deletes what is no longer generated, naming each file.
What generates source is an action that leaves source: one a plugin
declares from a generator's own configuration, or an entity's own action
that says what it generates (`generates`), whatever either is named, of
what it is pointed at, and, pointed at a path, the producer of what is
generated beneath it wherever that is. It is built as any build builds
it, with what it needs, and nothing else is built or checked. `build`
runs the same actions where what it builds reads what they generate,
and holds the copies the same way.

Every generator configuration a plugin's patterns select (a Buf
template, `buf.gen.yaml` or `buf.gen.*.yaml`) takes part, with nothing
said of it: it is run as its tool runs it in the directory that holds
it (`buf generate` there), and `.frontseatignore` is the one way to
leave one out. One meant to be run from another directory is held as
it runs in its own: move it beside where it is run. A generator its
plugin refuses, or the host refuses for what it claims, fails every
`build`, `test`, `generate` and release of its repository before anything
runs, naming its template, its line and why; another repository of the
workspace builds, and `.frontseatignore` naming the template builds its
own.

A generator that writes in place, among files written by hand, where
nobody says which are its own (`go generate`, a Buf template whose files
neither its plugin nor the directory's Component says, an entity's own
action that says what it `changes`), is run by `build` wherever a
project of what the build runs reads it: its own project, or one an
action of which selects a file of the checkout that the generator may
change (so `build //a` holds what `b` generates in place where `a`
compiles `b`); and by `generate`. `test`, and a `build` told `--only`,
run none, and a
release holds what it builds before it tags. Its result is what it
changed, a file it wrote with the bytes it already held among them, and
the checkout is held to that as it is now: a file written that holds
those bytes and that mode, a link that leads there and a path removed
that is not there are in step; a path version control ignores and does
not track is a byproduct, neither compared nor written; anything else is
out of step, which fails the build naming each file, and `--fix` writes
it, each over the file the build read. A file a generator no longer
writes and does not delete is not found. A grid whose workers cannot
give an action its root to write and keep what it changed (`changes=v1`)
refuses it by name. A generator that cannot run (a tool the grid cannot
install, a directive that reaches the network or a program nothing
pins) fails the build saying it was not run, and why, in its own words,
never as out of step; so does a directive the go command cannot read.
Two generators that could change one path are refused where one run
that writes (`--fix`) runs both; a run that writes nothing holds each.

The checkout keeps a copy of a generated directory where its version
control's index tracks a file of it, or the working tree holds one, or
where the Component that owns it says `checked-in: true`; one it says
`checked-in: false` of is not compared. Of a copy kept, a file the
working tree holds is compared; one it lacks that the index tracks is
missing, as after `rm -r gen`, unless it is marked skip-worktree; and
one it lacks that the index does not track is missing unless a sparse
checkout's rules leave it out. What the checkout leaves out on purpose
is neither compared nor written, and is said. A directory removed with
`git rm -r` is no longer kept. A build reads the index of each
repository a producer it runs generates into once, before it runs
anything, and a watch builds again when what the build read of it
changes: the entries of the regions it judged (`git add`, `git rm`),
and not the index written again with the same entries. A file
the repository's ignore file names is none of it, whatever the index
tracks.

Where what `generate` is pointed at holds nothing that generates
source, the build ends `NO_GENERATORS_FOUND`, exit 4. A project whose
evaluation failed fails `generate` only where a producer it keeps, or
what one needs, reaches it. `generate --fix --watch` is refused, exit 2,
as `build --fix --watch` is.

## Building again as files change

`frontseat build --watch` and `frontseat test --watch` build what they
were pointed at, and then again each time something a build reads
changed, until they are interrupted. They take what `build` and `test`
take (targets, `--only`, `--profile`), inside a workspace's sandbox and
outside one.

Each round is a build of its own, printed as `build` prints one. It
lists and reads the files itself, and runs what the change reaches: the
rest is answered from the cache. After a round, the command asks the
build daemon that built it to wait until anything that build listed or
read looks otherwise than the build held it to
(`BuildService.WaitSourceChanged`); the command looks at no file
itself. Before every round after the first, one line says which files
changed:

```
watching /work: it is built again each time a file of it changes, until interrupted
...
code/hello/main.go changed: building again
...
a.go, b.go, c.go and 4 more changed, 7 files: building again
```

| What | How |
|---|---|
| What is watched | what the round's build listed and read: the files of the directory as a build lists them (not what `.frontseatignore` names, nor what is in a directory whose name begins with a dot, as `.git`, but where a pattern of the build names it there, as `.yarn/patches/**`), the links the listing followed, every file the build read by name that no listing takes (a plugin's `.cargo/config.toml`), there or not, read or not, each repository's `.frontseatignore`, listed or not, the workspace's manifest, and what the build daemon is made of: its settings, the plugins they load and the directory they are in, where a plugin added or removed counts, the authorities they name and the program. A file in a directory whose name begins with a dot that no build read (`.git/index`, `.idea/workspace.xml`) starts no round |
| What counts as a change | a file that does not look as the build held it: its size, when it was written, when anything of it last changed, which file of the disk it is, and its mode; a file made, removed or moved. It is what the build daemon itself goes by to read a file again. Each link a build follows is looked at so too. A directory is not: a file made in one the build listed, or removed, counts by its name, and one `.frontseatignore` names does not, nor does a file made and removed again after the build listed its directory, which the build never read, nor a file the build itself rewrote (`--fix`). A file the build asked for by name and could not read (one it may not read, or one saved as it was read) counts once it looks otherwise than it did then; one it could not look at (a link out of the repository, a directory on the way that may not be looked in) or that was no file (a directory, a pipe) counts once it is anything else, not there among it. A file of the directory touched with nothing of it changed counts, since how it looks is all that is asked of it, and its round is answered from the cache; what the daemon is made of and the manifest do not (below). A file the build read within the moment its times are told in after it was written is read again once that moment has passed, and counts where it holds otherwise than the build read it |
| When a round starts | once two looks, a quarter of a second apart, are the same and every file and link was written longer ago than the moment its times are told in, which is the build daemon's own rule for a file read before it settled: a save or a checkout still under way is waited out. A file said to have changed at a time still to come (a mount whose clock is ahead) never settles by waiting: it keeps nothing else from starting a round, and where the build read it, it is read again each time the rest has settled |
| A change while a round is under way | the round is followed to its end, and one round follows it: each round's build holds every file to how it looked when the build began, or when it read it, so whatever is written from then on starts the round after. A round is never cancelled for a change: what it ran is in the cache for the next, a build reads a file that changed under it as a failure that names the file, never as the file from two moments, and a round cancelled at every keystroke would say nothing while someone types |
| A round that failed | waits for the next change, as one that passed does: a build that failed and a test that failed. A build that could not list a repository (a directory of it that may not be read) waits for a file of the others to change, or for that repository to be listed again. A build the daemon refused of the directory as it is (a workspace being filled) built nothing to wait on: it is said, and asked for again a second later, until it is built |
| The daemon replaced | each round asks the daemon there is then: where its settings, its plugins or the program were written, the wait answers naming them, and the round finds or starts the one there is, as any command does. Waiting keeps the daemon from ending itself for having nothing to do, and does not keep another command from replacing it: the wait then fails, and the round after asks the daemon there is then, with nothing written. A daemon found as it was ending refuses the build by name (`DAEMON_ENDING`) and builds nothing: the round is asked again at once, of the daemon there is by then, up to three times running. A daemon keeps what a build read for the four newest builds that ended, and no daemon started again keeps it: a wait it cannot answer (`BUILD_SOURCE_NOT_KEPT`) is a round, with nothing written |
| What waiting costs | the daemon looks again at what the build listed and read four times a second, and never for more than a tenth of the time: of this repository, 8 ms a look on an Apple M4 Max, about 3% of one core (`BenchmarkAnIdleWait`). It keeps what a build listed and read for each build under way and the four newest that ended, and each wait under way a copy to hold it against: of this repository's 1,273 files, 480 KB a build and 185 KB a wait (`BenchmarkWhatAWaitKeeps`) |
| How it ends | interrupted, exit 130, at once, whether a round is under way or the daemon is waiting; or with the code of what could not be asked: a daemon that did not answer, or was ending three times running (37), one that has a build in hand and is not the one this command would start (1); a wait that could not be answered twice running ends it with the code of why |
| What it does not go with | `--fix`, which writes the files a watch builds again for: refused, exit 2 |

What the daemon is made of, and the workspace's manifest, are held by
one rule: such a file counts exactly when what it holds now differs
from bytes the daemon or a build used of it. Each is looked at as it
is opened to be read, and nothing is waited for; what is kept of it is
the SHA-256 of exactly the bytes read, whatever was done to the file
as it was read. It is read again where it looks otherwise, where it
was written within the moment before it was read (once that moment has
passed), where two readings used different bytes of it (which always
counts), and, on a disk whose clock is ahead, whenever the rest has
settled. Written again with what was read (touched, its mode changed,
copied over, a file of the same bytes moved over it, a plugin installed
again), during the read or after, it is read again once, by the wait
that finds it, and starts no round; removed, made unreadable, no
longer a file or holding otherwise, it does. One that could not be
opened counts once it looks otherwise. One whose reading failed used
no bytes that are known: it counts once it looks otherwise, or once
it has settled where it was read before it had, and the round after
reads it again, so it starts one round, not one after another. What the daemon is made
of is what it read when it started, once each: the directory of
plugins as it listed it, so a plugin added after it started counts.

What it costs: a file a build read whose disk says it changed at a
time still to come (a disk whose clock is ahead) is read again whole
about twice a second while a wait lasts; the daemon's own program is
tens of megabytes.

Not held: on a file system that does not date a file's changes itself
(FAT, exFAT, some network mounts) a file written again at its size with
its times set back looks as it did; and the daemon's program is held
as the daemon read its file, while what runs is what the system loaded
when it started.

## Which workspace is selected

Opening a workspace (`workspace open`, `workspace create`) selects it
on this machine: a `workspace` command told no name asks it, and
`build`, `test`, `run`, `query` and `ship` are run in it, and refused
outside it. The selection is this machine's alone, kept in
`context.json` in frontseat's configuration directory.

| What forgets it | What it does besides |
|---|---|
| `frontseat workspace close` | nothing: no control plane is asked, and the workspace goes on. `workspace open NAME` selects it again. A `context.json` the command line cannot read is removed |
| `frontseat workspace delete NAME`, of the workspace selected | ends the workspace; the selection is forgotten too where the control plane answers that there is no such workspace |
| opening another workspace | selects that one |

A workspace last opened of another control plane than the one the
command line asks now is none selected here: `build` and the rest work
on the directory, and a `workspace` command told no name says whose it
is. Two addresses are one control plane where they are one origin: the
scheme and the host in whatever case, with or without a scheme's own
port (80 of `http`, 443 of `https`). Nothing is resolved: `localhost`
and `127.0.0.1` are two.

A command that builds this machine's directory reads neither the
control plane's address nor its token. Where a server did not answer
(37) or refused who asked (36), the command says which it asked: the
control plane, or the build daemon of the directory, with the file that
holds what that daemon printed.

Inside a sandbox is where the sandbox's supervisor runs: the command
line knows it by the sandbox's lock (`/var/lib/frontseat/box.lock`),
which names the workspace and which the supervisor holds for as long as
it runs. A file of that name that no one holds, left by an earlier
program, is not a sandbox.

## What a carried port is open to

`workspace forward` listens on this machine's loopback and nowhere
else, so nothing on another machine reaches it. Every program of this
machine does, whoever runs it: while the command runs, any of them
reaches the workspace's port through it, and is asked nothing. What the
port serves is what decides who may use it.

A workspace is carried 64 connections at once, its shells among them;
one more is refused (`TUNNELS_EXHAUSTED`) until one has ended. A port
nothing listens on in the sandbox is refused too (`PORT_UNREACHED`),
and a workspace that is in no sandbox yet (`WORKSPACE_NOT_READY`).
