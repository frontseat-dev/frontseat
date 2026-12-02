use crate::lock::Member;
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{join, literal};

/// The action that fills uv's cache, which the install reads.
const FETCH: &str = frontseat_plugin::kinds::FETCH;
/// The action that installs the workspace, and the environment it
/// leaves: what the workspace provides.
pub(super) const INSTALL: &str = "install";
pub(super) const INSTALLED: &str = ".venv/";
/// uv's cache, where uv keeps it beneath the action's home.
const CACHE: &str = "~/.cache/uv/";

/// uv's sync of every project of the workspace (`--all-packages`), each
/// with its default groups, so that each project's tests find what they
/// need; held to the lock (`--locked`: a lock the manifests no longer
/// match is refused) and to the Python the repository pins: the first
/// `python` on the path, which is the pinned one, never another uv would
/// find or download.
const SYNC: [&str; 7] = [
    "uv",
    "sync",
    "--locked",
    "--all-packages",
    "--python",
    "python",
    "--no-python-downloads",
];

/// The index the fetch resolves build requirements from, held on its
/// command line, which wins over every file of settings uv reads.
const PYPI: &str = "--default-index=https://pypi.org/simple";

/// The fetch: uv's sync of what the lock names of PyPI alone, with the
/// network (`--no-install-workspace`: none of the workspace's own
/// projects, and, where the workspace depends by path on a project that is
/// no member of it, `--no-install-local`, `local`: nothing uv takes from a
/// path, which uv knows by its source and not its name, so that nothing of
/// the checkout is built or run; what that depends on of PyPI is fetched
/// all the same), run by
/// `uv run` in a throwaway environment of what those projects are built
/// with (`--with=`), which brings that into the cache too: uv's lock
/// locks no build backend, and has no command of its own that fetches
/// one. The sync is of that environment (`--active`), whose Python is the
/// pinned one `uv run` made it with; nothing of it is kept but the cache.
fn fetch(building: &[String], local: bool) -> Command {
    let mut arguments: Vec<String> = ["uv", "run", "--no-project", PYPI]
        .into_iter()
        .chain(SYNC[4..].iter().copied())
        .map(String::from)
        .collect();
    arguments.extend(
        building
            .iter()
            .map(|requirement| format!("--with={requirement}")),
    );
    arguments.push("--".into());
    arguments.extend(SYNC[..4].iter().map(|argument| argument.to_string()));
    arguments.extend(["--no-install-workspace".into(), "--active".into()]);
    if local {
        arguments.push("--no-install-local".into());
    }
    Command::new(arguments)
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
) -> (Vec<Input>, Vec<Input>) {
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
    (inputs(fetched), inputs(installed))
}

/// How the install starts uv: by the Python `mise.toml` pins, which copies
/// the cache the fetch kept, handed to the action to read and not to
/// write, into the action's own temporary directory, each file writable,
/// and runs uv over the copy (`--cache-dir`), since uv takes a lock in its
/// cache and writes to it as it reads it.
const LAUNCH: &str = r#"import os, shutil, sys, tempfile
def copied(source, target):
    shutil.copy2(source, target)
    os.chmod(target, os.stat(target).st_mode | 0o200)
cache = os.path.expanduser("~/.cache/uv")
copy = os.path.join(tempfile.mkdtemp(), "uv")
if os.path.isdir(cache):
    shutil.copytree(cache, copy, symlinks=True, copy_function=copied)
os.execvp(sys.argv[1], sys.argv[1:] + ["--cache-dir", copy])
"#;

pub(super) fn of(
    (fetched, installed): (Vec<Input>, Vec<Input>),
    building: &[String],
    local: bool,
) -> Vec<Action> {
    // The fetch downloads each package the lock names, checking each
    // archive against the lock's sha256, and what the workspace's
    // projects are built with, which no lock pins. Only the cache is kept.
    let fetch = Action::new(FETCH, fetch(building, local))
        .tool("uv")
        .tool("python")
        .inputs(fetched)
        .output(Output::optional(CACHE))
        .fetch();
    // The install syncs again from a copy of that cache alone, with no
    // network, building the workspace's own projects into wheels
    // (`--no-editable`), whose builds need what the fetch brought and
    // nothing an editable build of hatchling's would add (`editables`),
    // and keeps the environment it made: what each project ships.
    let offline = ["python", "-c", LAUNCH]
        .into_iter()
        .chain(SYNC)
        .chain(["--offline", "--no-editable"])
        .map(String::from);
    let install = Action::new(INSTALL, Command::new(offline))
        .tool("uv")
        .tool("python")
        .inputs(installed.into_iter().chain([Input::output(FETCH)]))
        .output(Output::required(INSTALLED));
    vec![fetch, install]
}
