use crate::lock::Member;
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::join;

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
fn sync(offline: bool) -> Command {
    let mut arguments = vec!["uv", "sync", "--locked", "--all-packages"];
    if offline {
        arguments.push("--offline");
    }
    arguments.extend(["--python", "python", "--no-python-downloads"]);
    Command::new(arguments)
}

/// What uv reads to sync the workspace at a root: its manifest and lock,
/// the settings beside them that are there (`present`), each project of
/// the workspace (the whole directory of one uv builds, the manifest of
/// one it does not) and the files a built project's manifest names
/// beyond its directory (`above`).
pub(super) fn read(present: &[String], members: &[Member], above: &[String]) -> Vec<Input> {
    let mut read: Vec<String> = ["pyproject.toml", "uv.lock"]
        .into_iter()
        .map(String::from)
        .chain(present.iter().cloned())
        .collect();
    for member in members {
        let file = if member.built { "**" } else { "pyproject.toml" };
        let pattern = join(&member.directory, file);
        if !read.contains(&pattern) {
            read.push(pattern);
        }
    }
    for file in above {
        if !read.contains(file) {
            read.push(file.clone());
        }
    }
    read.into_iter().map(Input::source).collect()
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

pub(super) fn of(read: Vec<Input>) -> Vec<Action> {
    // uv syncs the workspace as a developer's `uv sync --locked` does,
    // with the network: it downloads each package the lock names,
    // checking each archive against the lock's sha256, and builds what
    // it builds, the workspace's own projects among them, with their
    // build backends, which no lock pins. Only the cache is kept.
    let fetch = Action::new(FETCH, sync(false))
        .tool("uv")
        .tool("python")
        .inputs(read.clone())
        .output(Output::optional(CACHE))
        .fetch();
    // The install syncs again from a copy of that cache alone, with no
    // network, and keeps the environment it made.
    let mut offline = sync(true);
    offline.arguments = ["python", "-c", LAUNCH]
        .into_iter()
        .map(String::from)
        .chain(offline.arguments)
        .collect();
    let install = Action::new(INSTALL, offline)
        .tool("uv")
        .tool("python")
        .inputs(read.into_iter().chain([Input::output(FETCH)]))
        .output(Output::required(INSTALLED));
    vec![fetch, install]
}
