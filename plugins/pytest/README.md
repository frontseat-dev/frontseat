# pytest

The `pytest` plugin runs a uv workspace's tests with pytest, over the
environment the uv plugin's install leaves, as the jest plugin runs a
package's over what npm, Yarn or pnpm installs. uv and Python come from
the repository's `mise.toml` and checked `mise.lock`; pytest comes from
`uv.lock`.

```yaml
# frontseat.yaml
plugins:
  uv: {}
  pytest: {}
```

A suite is a uv workspace, a `uv.lock` beside a `pyproject.toml`, whose
install installs pytest: a project of the workspace depends on it, or
it or a root that is no project names it in a dependency group uv
installs by default (`dev`, as `uv
add --dev pytest` writes it, or those the root's `default-groups`
names), or in an extra one of those asks for. pytest locked only for an
extra nothing asks for, or for another group, is not installed, and is
no suite. A marker on what locks pytest is not read: a suite declared
where pytest is locked only for another platform fails loudly, uv
finding no pytest to run, and never passes wrongly.

The suite tests what one run of the whole workspace, `uv run pytest` at
its root, collects, cut by project: one test for the root and one for
each project of the workspace (a member its lock names; a path
dependency is none, and its tests are the root's) that holds a test
module that run collects, `//py:pytest.test/.` for the root's,
`//py:pytest.test/packages/app` for the project in `packages/app`. A
module is its nearest project's, or the root's. Which modules that run
collects is read from the configuration pytest takes at the root, as
pytest finds it there (`pytest.toml`, `pytest.ini`, `pyproject.toml`'s
`[tool.pytest]` or `[tool.pytest.ini_options]`, `tox.ini`'s `[pytest]`,
`setup.cfg`'s `[tool:pytest]`), without running Python: the names of a
test module (`python_files`, by default `test_*.py` and `*_test.py`)
and of a text of doctests (`test*.txt`), where it looks (`testpaths`),
the directories it does not look into (`norecursedirs`) and the paths
`addopts` leaves out (`--ignore`). A module beneath a virtual
environment, node_modules or a fixture is no one's. A project the
configuration leaves out has no test, and one whose modules collect no
test is idle. Each test runs at the workspace's root,

```
uv run --frozen --no-sync --offline --no-python-downloads --python python pytest -pno:cacheprovider [--config-file=FILE PATH...] [--ignore=PROJECT]...
```

the root's told no path, a project's told the configuration the root's
run takes (`--config-file`) and the paths of the project that run looks
in, each leaving out every project beneath it, which runs its own. So
every test is rooted where the whole workspace's run is, with its
configuration and every conftest between the root and the tests, as
that run collects them: a project's own configuration is not pytest's.
pytest writes no cache into the checkout.

Where what that run collects cannot be read without running Python,
the workspace is tested whole, by one test, `//py:pytest.test`, which
runs pytest at the root told nothing, so that no test is left out: a
plugin of pytest locked that may collect other files (one other than
those known to leave collection alone, as `pytest-cov`, `pytest-xdist`
or `pytest-asyncio`), a conftest that changes what is collected or
loads a plugin (`pytest_ignore_collect`, `collect_ignore`, a collection
hook, `pytest_plugins`), an `addopts` that names a path, loads a plugin,
roots or configures pytest otherwise or collects otherwise
(`--doctest-modules`, `--ignore-glob`), or names an option not known to
leave collection alone with a value of its own, a value quoted, a
`testpaths` of a pattern, a `python_files` of a path, a configuration
pytest would refuse, and one above the workspace's root, which pytest
takes where the root has none.

Each test is given the whole repository and the workspace's install,
`python-install:<name>`, which the uv plugin provides, at its own root.
uv runs pytest in that environment as it was installed: it syncs nothing,
reaches no network, and runs the Python the install was made with, the
first `python` on the path, which is the pinned one, as the uv plugin's
install does, whatever `.python-version` says. The test is observed: it is kept by what pytest
is seen to read, and a change to a file it never touches does not run it again. What
pytest walks as it collects is what it touches, so a workspace whose
tests are beneath a few directories says so (`testpaths`), and a change
elsewhere runs nothing again.

The install builds the workspace's projects into wheels, so a test
imports what a project ships, from the environment, and not its source
tree, under pytest's default import mode (`prepend`), wherever the
project keeps its package (`src/` or beside its manifest), when its
tests are in a directory of their own with no `__init__.py`, as
`tests/`. A test inside the package, in a directory with an
`__init__.py` up to the package's, imports the source tree instead,
since pytest puts the directory above the package first on the path,
as it does for a developer.

pytest owns discovery within what each test is told, conftest files
and fixtures. Python runs only on the
worker. pytest's exit status decides the outcome: one that collected no
test (5) ran none, and the test ends idle, which fails nothing
(`Test.idle_exit_codes`); a `frontseat test` whose every test ended so
ends `NO_TESTS_FOUND`, exit 4. Reports are not
normalized.

The install must be the workspace's own, at its own root: one of another
workspace, or none, is refused (`missing-installation`); an unpinned uv
or Python as `unpinned-tool`. An observed test runs beside no services,
since nothing is recorded where it runs beside them: a suite whose
Component is given services is refused when it is staged.

Not served yet: a test framework other than pytest.

## Options

None. The plugin is listed with nothing set, and an option written for
it is refused by name. A suite's own options are in its native pytest
configuration.

```yaml
# frontseat.yaml
plugins:
  pytest: {}
```

## Catalog keys

| Key | Read by | What it does |
|---|---|---|
| `spec.frontseat.test` | the host | What the Component's tests are given beyond what the plugin gives them: `inputs` (files, each relative to the catalog file, or from the repository's root written `/…`), `tools` (pinned tools) and `environment` (variables). |
