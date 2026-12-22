use crate::lock::Member;
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{join, literal};

/// The action that resolves what the workspace's projects are built
/// with into a record, which the fetch reads.
const RESOLVE: &str = "fetch/build";
/// The action that fills uv's cache, which the install reads.
const FETCH: &str = "fetch/packages";
/// The action that installs the workspace, and the environment it
/// leaves: what the workspace provides.
pub(super) const INSTALL: &str = "install";
pub(super) const INSTALLED: &str = ".venv/";
/// uv's cache, where uv keeps it beneath the action's home.
const CACHE: &str = "~/.cache/uv/";
/// What the projects are built with, resolved: a record of each project's
/// requirements, each at one version with the sha256 of each of its
/// files, as `uv pip compile --generate-hashes` writes it.
const RECORDS: &str = ".frontseat-uv/records/";
/// Where the fetch installs each record, to bring it into the cache
/// checked: nothing of it is kept but the cache.
const CHECKED: &str = ".frontseat-uv/checked";

/// uv's sync of every project of the workspace, each with its default
/// groups, so that each project's tests find what they need
/// (`python::SYNC`), held to the lock (`--locked`: a lock the manifests
/// no longer match is refused) and to the Python the repository pins.
fn sync() -> impl Iterator<Item = &'static str> {
    ["uv", "sync", "--locked"]
        .into_iter()
        .chain(frontseat_plugin::python::SYNC)
}

/// The index build requirements are resolved and fetched from, held on
/// the command line, which wins over every file of settings uv reads.
const PYPI: &str = "--default-index=https://pypi.org/simple";

/// How `uv pip` is run over build requirements: from PyPI alone, for the
/// pinned Python, and reading no settings (`--no-config`): what of them
/// `uv sync` resolves build requirements by is given as options
/// (`resolving`, from the workspace's settings), so that the record is
/// what the install may build with, and nothing of `[tool.uv.pip]`, which
/// `uv sync` does not read, changes it. The resolve prints the record as
/// it writes it.
const PIP: [&str; 5] = [
    "--no-config",
    PYPI,
    "--python",
    "python",
    "--no-python-downloads",
];

/// How the resolve starts `uv pip compile`, which reads requirements and
/// constraints from files alone: by the pinned Python, which takes the
/// directory of the records, then the command, then after `--` the build
/// constraints, then each project's requirements, each group after a `--`
/// of its own; writes each into a file of the action's own temporary
/// directory, a line each, and, for each group, runs the command over its
/// file, held to the constraints' (`--constraints`) where there are any,
/// into a record of its own. A constraint is no requirement: what it names
/// that no build requires is neither resolved nor fetched.
const COMPILE: &str = r#"import os, subprocess, sys, tempfile
records = sys.argv[1]
words = sys.argv[2:]
at = words.index("--")
command, groups = words[:at], [[]]
for word in words[at + 1:]:
    if word == "--":
        groups.append([])
    else:
        groups[-1].append(word)
def written(lines):
    handle, path = tempfile.mkstemp(suffix=".in")
    os.write(handle, "".join(line + "\n" for line in lines).encode())
    os.close(handle)
    return path
constraints, groups = groups[0], groups[1:]
if constraints:
    command = command + ["--constraints", written(constraints)]
os.makedirs(records, exist_ok=True)
for n, group in enumerate(groups):
    ran = subprocess.run(command + ["--output-file", os.path.join(records, f"{n}.txt"), written(group)]).returncode
    if ran != 0:
        sys.exit(ran if ran > 0 else 128 - ran)
"#;

/// How the fetch starts its commands: by the pinned Python, which takes
/// the directory of the records and where to install each, then the
/// install before the first `--`, which it runs over each record into a
/// directory of its own, and, where each succeeded, the sync after it.
const THEN: &str = r#"import os, subprocess, sys
records, checked = sys.argv[1], sys.argv[2]
words = sys.argv[3:]
at = words.index("--")
for name in sorted(os.listdir(records)):
    ran = subprocess.run(words[:at] + ["--target", os.path.join(checked, name), "--requirements", os.path.join(records, name)]).returncode
    if ran != 0:
        sys.exit(ran if ran > 0 else 128 - ran)
os.execvp(words[at + 1], words[at + 1:])
"#;

/// A command the pinned Python starts by `launch`, with these arguments.
fn launched<'a>(launch: &'a str, arguments: impl IntoIterator<Item = &'a str>) -> Command {
    Command::new(
        ["python", "-c", launch]
            .into_iter()
            .chain(arguments)
            .map(String::from),
    )
}

/// The resolve: uv resolves what each project uv builds is built with
/// (`building`), ranges and all, from PyPI, as uv gives each project a
/// build environment of its own, and records each requirement at the
/// version it chose with the sha256 of its files (`uv pip compile
/// --generate-hashes`): uv's lock locks no build backend, and uv takes
/// build constraints of a file from no command of a project's
/// (`--build-constraint` is `uv pip`'s, `uv build`'s and `uv tool`'s
/// alone), so the records are what the fetch brings, by the versions and
/// hashes they hold. Its command says all it resolves, and it reads no
/// file: so it is kept by what it resolves, and the fetch, and so the
/// install, by its records. It is held to the build constraints the lock
/// records (`constraints`), as the sync's builds are.
fn resolve(building: &[Vec<String>], resolving: &[String], constraints: &[String]) -> Command {
    let mut arguments: Vec<&str> = vec![RECORDS, "uv", "pip", "compile"];
    arguments.extend(PIP);
    arguments.extend(resolving.iter().map(String::as_str));
    arguments.extend(["--generate-hashes", "--no-header", "--no-annotate", "--"]);
    arguments.extend(constraints.iter().map(String::as_str));
    for group in building {
        arguments.push("--");
        arguments.extend(group.iter().map(String::as_str));
    }
    launched(COMPILE, arguments)
}

/// The fetch: uv brings each record into its cache, each file checked
/// against the sha256 the record holds (`uv pip install --require-hashes`,
/// into a directory nothing keeps), and then syncs what the lock names of
/// PyPI alone (`--no-install-workspace`: none of the workspace's own
/// projects, and, where the workspace depends by path on a project that is
/// no member of it, `--no-install-local`, `local`: nothing uv takes from a
/// path, which uv knows by its source and not its name, so that nothing of
/// the checkout is built or run; what that depends on of PyPI is fetched
/// all the same). Where uv builds none of the workspace's projects there
/// is no record, and the fetch is the sync alone.
fn fetch(recorded: bool, resolving: &[String], local: bool) -> Command {
    let mut sync: Vec<&str> = sync().collect();
    sync.push("--no-install-workspace");
    if local {
        sync.push("--no-install-local");
    }
    if !recorded {
        return Command::new(sync);
    }
    let mut arguments: Vec<&str> = vec![RECORDS, CHECKED, "uv", "pip", "install"];
    arguments.extend(PIP);
    arguments.extend(resolving.iter().map(String::as_str));
    arguments.extend(["--require-hashes", "--"]);
    arguments.extend(sync);
    launched(THEN, arguments)
}

/// What the fetch reads: the workspace's manifest and lock, the settings
/// beside them that are there (`present`), the wheels of the workspace a
/// project depends on by path, which uv checks by their sha256 as it
/// fetches and installs each (where `--no-install-local` leaves it out,
/// uv opens it for its metadata and does not check it, which the install
/// does), and each project's
/// manifest, and nothing of any project's sources, so that an edit of one
/// fetches nothing again. The install reads, beside that, the whole
/// directory of each project uv builds, and the files a built project's
/// manifest names beyond its directory (`beyond`).
pub(super) fn read(
    present: &[String],
    wheels: &[String],
    members: &[Member],
    beyond: &[String],
) -> Read {
    let mut fetched: Vec<String> = ["pyproject.toml", "uv.lock"]
        .into_iter()
        .map(String::from)
        .chain(present.iter().cloned())
        .chain(wheels.iter().map(String::as_str).map(literal))
        .collect();
    let mut installed = fetched.clone();
    for member in members {
        let directory = literal(&member.directory);
        let manifest = join(&directory, "pyproject.toml");
        let file = if member.built {
            join(&directory, "**")
        } else {
            manifest.clone()
        };
        for (read, pattern) in [(&mut fetched, manifest), (&mut installed, file)] {
            if !read.contains(&pattern) {
                read.push(pattern);
            }
        }
    }
    for file in beyond {
        if !installed.contains(file) {
            installed.push(file.clone());
        }
    }
    let inputs = |read: Vec<String>| read.into_iter().map(Input::source).collect();
    Read {
        fetched: inputs(fetched),
        installed: inputs(installed),
    }
}

/// What each action reads of the repository.
pub(super) struct Read {
    fetched: Vec<Input>,
    installed: Vec<Input>,
}

/// How the install starts uv: by the Python `mise.toml` pins, which copies
/// the cache the fetch kept, handed to the action to read and not to
/// write, into the action's own temporary directory, each file writable,
/// and runs uv over the copy (`--cache-dir`), since uv takes a lock in its
/// cache and writes to it as it reads it.
const COPY_CACHE: &str = r#"import os, shutil, subprocess, sys, tempfile
from pathlib import Path
def copied(source, target):
    shutil.copy2(source, target)
    os.chmod(target, os.stat(target).st_mode | 0o200)
cache = os.path.expanduser("~/.cache/uv")
copy = os.path.join(tempfile.mkdtemp(), "uv")
if os.path.isdir(cache):
    shutil.copytree(cache, copy, symlinks=True, copy_function=copied)
"#;

const INSTALL_ENVIRONMENT: &str = r#"subprocess.run(["uv", "venv", "--relocatable", "--python", "python", "--no-python-downloads", "--offline", "--cache-dir", copy, ".venv"], check=True)
subprocess.run(sys.argv[1:] + ["--cache-dir", copy], check=True)
# uv makes the scripts relocatable. The staged interpreter moves with
# the action root too, so keep its path relative to the environment.
python = Path(".venv/bin/python")
target = python.resolve(strict=True)
python.unlink()
python.symlink_to(os.path.relpath(target, python.parent))
# With no fixed base home CPython follows the interpreter symlink.
config = Path(".venv/pyvenv.cfg")
config.write_text("".join(line for line in config.read_text().splitlines(keepends=True) if not line.startswith("home = ")))
"#;

pub(super) fn of(
    Read { fetched, installed }: Read,
    building: &[Vec<String>],
    resolving: &[String],
    constraints: &[String],
    local: bool,
    ship: bool,
) -> Vec<Action> {
    let mut actions = Vec::new();
    // The resolve reaches PyPI for what the projects are built with, and
    // keeps its records alone. Where nothing is built with anything,
    // nothing is resolved.
    let recorded = !building.is_empty();
    if recorded {
        actions.push(
            Action::new(RESOLVE, resolve(building, resolving, constraints))
                .tool("uv")
                .tool("python")
                .output(Output::required(RECORDS))
                .fetch(),
        );
    }
    // The fetch downloads each package the lock names, checking each
    // archive against the lock's sha256, and each the record names,
    // checking each against the record's. Only the cache is kept.
    let mut fetch = Action::new(FETCH, fetch(recorded, resolving, local))
        .tool("uv")
        .tool("python")
        .inputs(fetched);
    if recorded {
        fetch = fetch.inputs([Input::output(RESOLVE)]);
    }
    actions.push(fetch.output(Output::optional(CACHE)).fetch());
    // The install syncs again from a copy of that cache alone, with no
    // network, building the workspace's own projects into wheels
    // (`--no-editable`), whose builds find in it what the record names
    // and nothing an editable build of hatchling's would add
    // (`editables`), and keeps the environment it made: what each
    // project ships.
    let launch = [COPY_CACHE, INSTALL_ENVIRONMENT].concat();
    let offline = ["python", "-I", "-S", "-c", &launch]
        .into_iter()
        .map(String::from)
        .chain(sync().map(String::from))
        // The installed environment outlives the action's scratch cache.
        // Use uv's Linux default so its package files survive that cache.
        .chain(["--offline", "--no-editable", "--link-mode", "hardlink"].map(String::from));
    if ship {
        // Let uv select the buildable workspace members. Build outside
        // the tree and move only wheels, excluding uv's .gitignore.
        let wheels = ".frontseat-uv/wheels/";
        let build = [
            COPY_CACHE,
            r#"
out = Path(tempfile.mkdtemp())
subprocess.run(sys.argv[2:] + ["--cache-dir", copy, "--out-dir", str(out)], check=True)
destination = Path(sys.argv[1])
destination.mkdir(parents=True, exist_ok=True)
for wheel in out.glob("*.whl"):
    shutil.copyfile(wheel, destination / wheel.name)
"#,
        ]
        .concat();
        let command = Command::new([
            "python",
            "-I",
            "-S",
            "-c",
            &build,
            wheels,
            "uv",
            "build",
            "--wheel",
            "--all-packages",
            "--python",
            "python",
            "--no-python-downloads",
            "--offline",
        ]);
        actions.push(
            Action::new(frontseat_plugin::kinds::PACKAGE, command)
                .tool("uv")
                .tool("python")
                .inputs(installed.iter().cloned().chain([Input::output(FETCH)]))
                .output(Output::required(wheels))
                .package(),
        );
    }
    actions.push(
        Action::new(INSTALL, Command::new(offline))
            .tool("uv")
            .tool("python")
            .inputs(installed.into_iter().chain([Input::output(FETCH)]))
            .output(Output::required(INSTALLED)),
    );
    actions
}
