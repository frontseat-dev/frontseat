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

The suite has one test for the workspace's root and one for each of its
projects that holds a test module by pytest's own names (`test_*.py`,
`*_test.py`), beneath no virtual environment, node_modules or fixture:
`//py:pytest.test/.` for the root's, `//py:pytest.test/packages/app` for
the project in `packages/app`. A module is its nearest project's, or the
root's. A project whose test modules are named otherwise
(`python_files`), and hold none by pytest's own names, is not found.
pytest decides what each collects, and one that collects none is idle.
Each runs, in its project's own directory,

```
uv run --frozen --no-sync --offline --no-python-downloads --python python pytest -pno:cacheprovider [--ignore=PROJECT]...
```

leaving out each project of the workspace beneath it, which runs its
own. So each project's tests are collected with its own configuration,
or the nearest above it, as a developer's `uv run pytest` in that
directory collects them, and two projects' test modules of one name do
not meet. pytest writes no cache into the checkout. Each is given the whole repository and the workspace's install,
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

pytest owns discovery within a project, its configuration
(`[tool.pytest.ini_options]`, `pytest.ini`), conftest files and
fixtures. Python runs only on the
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

A configuration file above the workspace's root is read as pytest finds
it, walking up from where it runs, since the test is given the whole
repository and is kept by what pytest is seen to read.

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
