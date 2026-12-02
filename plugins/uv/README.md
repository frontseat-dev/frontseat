# uv

The `uv` plugin installs a uv workspace from its lock. uv and Python come
from the repository's `mise.toml` and checked `mise.lock`:

```toml
# mise.toml
[tools]
python = "3.13.18"

[tools."http:uv"]
version = "0.13.10"
url = 'https://github.com/astral-sh/uv/releases/download/{{ version }}/uv-{{ arch(arm64="aarch64", x64="x86_64") }}-{{ os(macos="apple-darwin", linux="unknown-linux-gnu") }}.tar.gz'
strip_components = 1
bin_path = "."
```

uv is pinned as its own release archive, where its program is said for
every platform, as the worker installs it without asking a registry.

A workspace is a directory whose `pyproject.toml` has a `uv.lock` beside
it. Its projects are the ones the lock takes from the checkout (an
editable, a directory or a virtual project); they are no projects of
their own. A `pyproject.toml` that no `uv.lock` is beside is no project
of uv's: a member of a workspace above, one another tool builds, a
fixture, a member a workspace excludes. It is left alone, as is
everything beneath `node_modules` and `.venv`. The actions of a workspace in `py/` are:

| Action | What it does |
|---|---|
| `//py:uv.fetch` | `uv sync --locked --all-packages --python python --no-python-downloads`, with the network; retains only uv's cache, `~/.cache/uv/` |
| `//py:uv.install` | `uv sync --locked --all-packages --offline --python python --no-python-downloads` from a copy of that cache; retains `.venv/` |

The workspace provides `python-install:<name>` with `.venv/`, named by its
root's `[project]`, or, where the root is no project, by its directory
(`.` at the repository's root), as Nx names a project with no name.

## How uv is run

Each action runs the uv `mise.toml` pins, with the Python it pins: the
first `python` on the path, never another uv would find or download.
Every project of the workspace is installed, each with its default
dependency groups (`--all-packages`), so that each project's tests find
what they need in the one environment.
`--locked` refuses a lock the manifests no longer match, as a developer's
`uv sync --locked` does. The fetch is uv's own sync: it downloads every
archive the lock names, checking each against the lock's sha256, and
builds what uv builds, the workspace's own projects among them, with the
build backends their `[build-system]` names. uv locks no build backend,
so the fetch resolves each when it runs, with the network, as uv does
for a developer; the install builds again from the cache alone, with no
network. An action reads the workspace's manifest and lock, the
`.python-version` and `uv.toml` beside them where they are, and each
project of the workspace: the whole directory of one uv builds, the
manifest of a virtual one, and the files a built project's manifest
names beyond its directory, beneath the workspace's root: its `readme`,
its `license` file and its `license-files`. So a change to a project's source fetches and
installs again. The environment it leaves may differ then: uv records,
beside an editable project, a key of its `src` directory's creation time
or inode (`uv_cache.json`), which differs each time a worker lays the
directory out.

uv takes a lock in its cache and writes to it as it reads it, and an
action is handed what another left to read, not to write. So the install
is started by the pinned Python, as the Yarn plugin starts Yarn by the
pinned Node: a `python -c` that copies the cache the fetch kept into the
action's own temporary directory, each file writable, and runs uv over
the copy (`--cache-dir`). The copy costs the cache's size on every
install.

## What is refused

What uv reads and the fetch cannot bring as the lock says, or that it
would reach beyond PyPI, is refused `UNIMPLEMENTED` before uv sees it,
each by its own reason, and the refusal never repeats what is written
there: a package of an index other than PyPI's, an archive the lock
names anywhere but PyPI's files over https, a setting of uv's that says
where it fetches from or how (`index`, `index-url`, `extra-index-url`,
`find-links`, `allow-insecure-host`, `keyring-provider` and the mirrors
of Python, in the root's or a project's `[tool.uv]` or in `uv.toml`), and a
source that names an index (`registry-not-served`); a package of git, an
address or a file, a source of git or an address, a build requirement of
an address (`name @ url`, in `[build-system]`,
`build-constraint-dependencies` or `extra-build-dependencies`) and a
project beyond the workspace's root (`resolution-not-served`); a file a
built project names beyond the workspace's root
(`files-beyond-workspace-not-served`); and a version a build backend
reads from version control (`setuptools-scm`, `hatch-vcs` and their
kind), which no action is given (`version-control-not-served`). A
lock of another version than 1, a package with no source, and an archive
with no address or no sha256 are refused as `invalid-lock`; an unpinned
uv or Python as `unpinned-tool`.

Not served yet: private indexes. Tests are run by a framework's plugin
over the install, as pytest's runs them.

## Options

None. The plugin is listed with nothing set, and an option written for
it is refused by name.

```yaml
# frontseat.yaml
plugins:
  uv: {}
```

## Catalog keys

None: nothing a catalog file says reaches the plugin.
