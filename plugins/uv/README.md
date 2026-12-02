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
| `//py:uv.fetch` | `uv run --no-project --default-index=https://pypi.org/simple --python python --no-python-downloads --with=<each build requirement> -- uv sync --locked --all-packages --no-install-workspace --active [--no-install-local]`, with the network; retains only uv's cache, `~/.cache/uv/` |
| `//py:uv.install` | `uv sync --locked --all-packages --python python --no-python-downloads --offline --no-editable` from a copy of that cache; retains `.venv/` |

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
`uv sync --locked` does.

The fetch brings everything the install needs, and runs nothing of the
checkout. It syncs every package the lock names of PyPI, checking each
archive against the lock's sha256, and none of the workspace's own
projects (`--no-install-workspace`), which the install builds from
their sources. Where a project depends by path on a project beneath the
root that is no member of the workspace, which `--no-install-workspace`
leaves in, the fetch leaves out every package uv takes from a path
(`--no-install-local`, which uv knows by its source, so a package of
PyPI of the same name, under another marker, is fetched); what such a
project depends on of PyPI is fetched all the same. It syncs them into a throwaway environment that `uv run` makes
of what those projects are built with (`--with=`): each built project's
`[build-system].requires` (setuptools, as PEP 517 says, where it names
none), and what `extra-build-dependencies` adds and
`build-constraint-dependencies` holds them to. That brings the build
backends into the cache too. uv locks no build backend, so they are
resolved unlocked, at the newest version each requirement allows when
the fetch runs, as uv resolves them for a developer, and as Pants and
moon leave them. The fetch reads the workspace's manifest and lock, the
`.python-version` and `uv.toml` beside them where they are, each
project's `pyproject.toml`, and each wheel beneath the workspace's root
that a project depends on by path (`{ path = "vendor/….whl" }`), which
uv reads, and checks by the sha256 the lock holds where it installs it,
running nothing of it; and nothing else. So an edit of a project's
source installs again and fetches nothing; a change to the lock, a
manifest or a setting fetches again.

The install builds the workspace's projects from the cache alone, with
no network, into wheels (`--no-editable`), and installs them. A wheel's
build needs no more than its backend's static requirements: an editable
build of hatchling's would add `editables`, which only running the
backend reveals. So each project's tests import what the project ships,
not its source tree (pytest's README says when they do otherwise). The
install reads what the fetch reads and, of each project uv builds, its
whole directory and the files its manifest names beyond it, beneath the
workspace's root: its `readme`, its `license` file and its
`license-files`, a list or Hatch's table of `paths` and `globs`. A
`license` of a string is an SPDX expression, no file, and a readme or a
license that names a directory is refused as `invalid-manifest`.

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
address, a file beyond the workspace's root, or an sdist the workspace
holds, which uv would build as it fetches, with the network, by a
backend only its archive names; a source of git or an address, a build requirement of
an address (`name @ url`, in `[build-system]`,
`build-constraint-dependencies` or `extra-build-dependencies`) and a
project beyond the workspace's root (`resolution-not-served`); a file a
built project names beyond the workspace's root
(`files-beyond-workspace-not-served`); and a version a build backend
reads from version control (`setuptools-scm`, `hatch-vcs` and their
kind, and pdm-backend's `source = "scm"`), which no action is given (`version-control-not-served`); a
`setup_requires` in a built project's `setup.py` or `setup.cfg`, which
only running the build reveals, so no fetch brings it
(`setup-requires-not-served`); and a backend of the checkout's own
(`backend-path`), which would run the checkout's code
(`in-tree-backend-not-served`); a setting that moves uv's cache or sets
what a build runs with (`cache-dir`, `extra-build-variables`)
(`settings-not-served`); and a build requirement written as a table
(`match-runtime`), whose version is what is installed
(`resolution-not-served`).

The fetch resolves build requirements from PyPI, held on its command
line (`--default-index`), which wins over every file uv reads; the
settings refused by name are those that pinning cannot hold, another
index or `find-links` beside it among them, and those that change what
is installed or run. A setting the plugin does not know is let
through: refusing every one would refuse what uv serves. A
lock of another version than 1, a package with no source, an archive
with no address or no sha256, and a file of the workspace's locked as
other than one wheel with its sha256 are refused as `invalid-lock`; an unpinned
uv or Python as `unpinned-tool`. Where the workspace depends by path on
a project that is no member of it, a uv older than 0.8.14, which has no
`--no-install-local`, a pre-release of 0.8.14 among them, is refused as
`unsupported-uv`, and a pin of uv by no exact version (`0.8`, `latest`)
that `mise.lock` resolves to none either, which may be one, as
`inexact-uv`; a pin the lock resolves to one release is held to that
release.

Not held: two projects whose build requirements no one version
satisfies fail the fetch, by uv's own words, since the fetch resolves
them together; a backend whose wheel build asks for more than its
static requirements (scikit-build-core's cmake or ninja where the
worker has none, setuptools older than 70.1, which asks for `wheel`)
fails the offline install, naming what is not in the cache.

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
