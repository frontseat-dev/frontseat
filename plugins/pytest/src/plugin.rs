use crate::collection::{collecting, Collection};
use frontseat_plugin::prelude::*;
use frontseat_plugin::python::{installation, workspace as named};
use frontseat_plugin::repository::{beneath, join, resolve};
use frontseat_plugin::toml::{Table, Value};
use serde::Deserialize;
use std::collections::BTreeMap;

pub(crate) struct PytestPlugin;

/// The kind of every action of a suite: its tests, which are what is
/// arranged, each a piece of it named for the project it runs in.
const TEST: &str = frontseat_plugin::kinds::TEST;

/// What the plugin reads of a workspace's `pyproject.toml`: its name, the
/// dependency groups uv installs by default, and pytest's configuration.
#[derive(Deserialize)]
struct Manifest {
    project: Option<Named>,
    tool: Option<Tool>,
}

#[derive(Deserialize)]
struct Named {
    name: Option<String>,
}

#[derive(Deserialize)]
struct Tool {
    uv: Option<Uv>,
    pytest: Option<Value>,
}

#[derive(Deserialize)]
struct Uv {
    #[serde(rename = "default-groups")]
    default_groups: Option<Value>,
}

/// What the plugin reads of a `uv.lock`: each package, where it comes
/// from, and what it depends on, by default, by an extra and by a group.
#[derive(Deserialize)]
struct Lock {
    #[serde(default, rename = "package")]
    packages: Vec<Locked>,
    manifest: Option<LockManifest>,
}

/// What a lock says of the workspace beyond its packages: its projects,
/// by name, which uv leaves out where the workspace is its root's project
/// alone, and the groups of a root that is no project, which uv installs
/// as a project's own.
#[derive(Deserialize)]
struct LockManifest {
    #[serde(default)]
    members: Vec<String>,
    #[serde(rename = "dependency-groups", default)]
    groups: BTreeMap<String, Vec<Dependency>>,
}

#[derive(Deserialize)]
struct Locked {
    name: String,
    source: Option<Table>,
    #[serde(default)]
    dependencies: Vec<Dependency>,
    #[serde(rename = "optional-dependencies", default)]
    extras: BTreeMap<String, Vec<Dependency>>,
    #[serde(rename = "dev-dependencies", default)]
    groups: BTreeMap<String, Vec<Dependency>>,
}

#[derive(Deserialize)]
struct Dependency {
    name: String,
    #[serde(default, alias = "extras")]
    extra: Vec<String>,
}

impl Locked {
    /// The directory of a package uv takes from the checkout, relative to
    /// the workspace's root: a project of the workspace's, or a path
    /// dependency.
    fn directory(&self) -> Option<String> {
        let source = self.source.as_ref()?;
        ["editable", "virtual", "directory"]
            .iter()
            .find_map(|key| source.get(*key).and_then(Value::as_str))
            .and_then(|directory| resolve("", directory))
    }
}

impl Lock {
    /// The projects of the workspace, with their directories: those its
    /// lock names its members, or, where it names none, its root's own
    /// project alone. A path dependency is none, though uv takes it from
    /// the checkout too.
    fn members(&self) -> impl Iterator<Item = (&Locked, String)> {
        let named = self
            .manifest
            .as_ref()
            .map_or(&[][..], |manifest| manifest.members.as_slice());
        self.packages.iter().filter_map(move |package| {
            let directory = package.directory()?;
            let member = if named.is_empty() {
                directory.is_empty()
            } else {
                named.contains(&package.name)
            };
            member.then_some((package, directory))
        })
    }
}

/// The dependency groups uv installs by default: `tool.uv.default-groups`,
/// a list of names or `"all"`, else `dev` alone.
enum Groups {
    Dev,
    All,
    Named(Vec<String>),
}

impl Groups {
    fn of(manifest: &Manifest) -> Self {
        match manifest
            .tool
            .as_ref()
            .and_then(|tool| tool.uv.as_ref())
            .and_then(|uv| uv.default_groups.as_ref())
        {
            Some(Value::String(all)) if all == "all" => Self::All,
            Some(Value::Array(names)) => Self::Named(
                names
                    .iter()
                    .filter_map(Value::as_str)
                    .map(String::from)
                    .collect(),
            ),
            _ => Self::Dev,
        }
    }

    fn installs(&self, group: &str) -> bool {
        match self {
            Self::Dev => group == "dev",
            Self::All => true,
            Self::Named(names) => names.iter().any(|name| name == group),
        }
    }
}

/// Whether the workspace's install, `uv sync --all-packages`, installs
/// pytest: whether it is reached from a project of the workspace, or a
/// root that is none, by what it depends on, its default groups, and the
/// extras those name. pytest
/// locked only for an extra nothing asks for, or for a group not
/// installed by default, is not in the environment.
fn installs_pytest(lock: &Lock, groups: &Groups) -> bool {
    fn reach<'a>(dependencies: &'a [Dependency], next: &mut Vec<(&'a str, Option<&'a str>)>) {
        for dependency in dependencies {
            next.push((dependency.name.as_str(), None));
            for extra in &dependency.extra {
                next.push((dependency.name.as_str(), Some(extra.as_str())));
            }
        }
    }
    let mut next: Vec<(&str, Option<&str>)> = Vec::new();
    let mut seen: Vec<(&str, Option<&str>)> = Vec::new();
    for (group, dependencies) in lock.manifest.iter().flat_map(|manifest| &manifest.groups) {
        if groups.installs(group) {
            reach(dependencies, &mut next);
        }
    }
    for (package, _) in lock.members() {
        next.push((package.name.as_str(), None));
        for (group, dependencies) in &package.groups {
            if groups.installs(group) {
                reach(dependencies, &mut next);
            }
        }
    }
    while let Some((name, extra)) = next.pop() {
        if seen.contains(&(name, extra)) {
            continue;
        }
        seen.push((name, extra));
        if name == "pytest" {
            return true;
        }
        let Some(package) = lock.packages.iter().find(|package| package.name == name) else {
            continue;
        };
        match extra {
            None => reach(&package.dependencies, &mut next),
            Some(extra) => {
                if let Some(dependencies) = package.extras.get(extra) {
                    reach(dependencies, &mut next);
                }
            }
        }
    }
    false
}

/// The project of the workspace a path relative to its root is in: the
/// nearest of its projects that holds it, or the root, `""`.
fn owner<'a>(path: &str, members: &'a [String]) -> &'a str {
    members
        .iter()
        .filter(|member| *member == path || beneath(member, path).is_some())
        .max_by_key(|member| member.len())
        .map_or("", String::as_str)
}

/// The projects of the workspace that hold a module of tests pytest
/// collects where the whole workspace is run, sorted: the root, `""`,
/// and each project, each of which holds the modules nearest it.
fn suites(collection: &Collection, members: &[String]) -> Vec<String> {
    let mut suites: Vec<String> = Vec::new();
    for module in collection
        .modules
        .iter()
        .filter(|module| collection.collects(module))
    {
        let nearest = owner(module, members);
        if !suites.iter().any(|suite| suite == nearest) {
            suites.push(nearest.to_string());
        }
    }
    suites.sort();
    suites
}

/// What the workspace at `root` is named, as the uv plugin names it.
fn workspace(repo: &Repository, root: &str) -> Result<Option<(String, Manifest)>, Error> {
    let path = join(root, "pyproject.toml");
    let Some(manifest) = repo.toml::<Manifest>(&path)?.map(|document| document.value) else {
        return Ok(None);
    };
    let name = named(
        root,
        manifest
            .project
            .as_ref()
            .and_then(|project| project.name.as_deref()),
    );
    Ok(Some((name, manifest)))
}

/// pytest, run through uv in the workspace's install as it was installed
/// (syncing nothing, reaching no network, with the Python the install was
/// made with), at the workspace's root, writing no cache into the checkout
/// (`-pno:cacheprovider`, `-p`'s value given in the same argument, as
/// pytest reads it).
fn pytest() -> Vec<String> {
    [
        "uv",
        "run",
        "--frozen",
        "--no-sync",
        "--offline",
        "--no-python-downloads",
        "--python",
        "python",
        "pytest",
        "-pno:cacheprovider",
    ]
    .into_iter()
    .map(String::from)
    .collect()
}

/// A test named `piece`, which runs `arguments`.
fn test(piece: &str, arguments: Vec<String>, name: &str) -> Action {
    Action::new(piece, Command::new(arguments))
        .tool("uv")
        .tool("python")
        .inputs([
            Input::whole_repository(),
            Input::dependency(installation(name), "{root}"),
        ])
        .test()
        // pytest exits 5 where it collected no test: a run of none.
        .idle_exit_codes(&[5])
        // Kept by what pytest is seen to read of the workspace, and not by
        // all of it: pytest finds its tests, its conftest files and its
        // configuration itself, and a file it never reads runs nothing
        // again.
        .observed()
}

/// The test of the project in `directory` of the workspace: pytest run at
/// the workspace's root, leaving out each project beneath it, which runs
/// its own. The root's is told no path, and so takes the configuration
/// and looks where one run of the whole workspace does. A project's is
/// told the paths of it that run looks in, and the configuration it takes
/// (`--config-file`), which roots it at the workspace's root too and so
/// reaches every conftest between there and the tests: told a path alone,
/// pytest would take the project's own.
fn project(directory: &str, collection: &Collection, members: &[String], name: &str) -> Action {
    let mut arguments = pytest();
    if !directory.is_empty() {
        arguments.push(format!("--config-file={}", collection.file));
        let within = |a: &str, b: &str| a == b || beneath(a, b).is_some();
        match &collection.testpaths {
            None => arguments.push(directory.to_string()),
            Some(testpaths) => {
                for testpath in testpaths {
                    let path = if within(testpath, directory) {
                        directory
                    } else if within(directory, testpath) && owner(testpath, members) == directory {
                        testpath
                    } else {
                        continue;
                    };
                    if !arguments.iter().any(|argument| argument == path) {
                        arguments.push(path.to_string());
                    }
                }
            }
        }
    }
    for nested in members {
        if beneath(directory, nested).is_some() {
            arguments.push(format!("--ignore={nested}"));
        }
    }
    // A piece of the suite's tests, named for its project's directory:
    // the root's is `.`, as the Go plugin names a module's own package.
    let piece = format!(
        "{TEST}/{}",
        if directory.is_empty() { "." } else { directory }
    );
    test(&piece, arguments, name)
}

impl Plugin for PytestPlugin {
    fn describe(&self) -> Description {
        Description {
            name: "pytest".into(),
            interests: frontseat_plugin::python::interests("uv.lock"),
            ..Default::default()
        }
    }

    fn analyze(&self, repo: &Repository, root: &str) -> Result<Analysis, Error> {
        // A suite is a uv workspace whose install installs pytest: its
        // tests are run as a developer runs them, `uv run pytest` in each
        // of its projects that holds tests, over the environment the
        // workspace's install leaves.
        let lock = join(root, "uv.lock");
        let Some(locked) = repo.toml::<Lock>(&lock)?.map(|document| document.value) else {
            return Ok(Analysis::default());
        };
        if !locked
            .packages
            .iter()
            .any(|package| package.name == "pytest")
        {
            return Ok(Analysis::default());
        }
        let Some((name, manifest)) = workspace(repo, root)? else {
            return Ok(Analysis::default());
        };
        if !installs_pytest(&locked, &Groups::of(&manifest)) {
            return Ok(Analysis::default());
        }
        let path = join(root, "pyproject.toml");
        repo.pinned("uv", &path)?;
        repo.pinned("python", &path)?;
        // Each project of the workspace that holds a module of tests the
        // whole workspace's run collects is tested, and the root where it
        // holds one, each as that run would test it: one whose modules
        // collect no test is idle, pytest exiting 5. A workspace that
        // holds none is no suite. Where what pytest collects cannot be
        // read without running Python, the workspace is tested whole, by
        // one run, so that no test is left out.
        let pytest_settings = manifest.tool.as_ref().and_then(|tool| tool.pytest.as_ref());
        let collection = if collecting(locked.packages.iter().map(|package| package.name.as_str()))
        {
            None
        } else {
            Collection::read(repo, root, pytest_settings)?
        };
        let tests: Vec<Action> = match collection {
            None => vec![test(TEST, pytest(), &name)],
            Some(collection) => {
                let members: Vec<String> = locked
                    .members()
                    .map(|(_, directory)| directory)
                    .filter(|directory| !directory.is_empty())
                    .collect();
                suites(&collection, &members)
                    .iter()
                    .map(|directory| project(directory, &collection, &members, &name))
                    .collect()
            }
        };
        if tests.is_empty() {
            return Ok(Analysis::default());
        }
        Ok(frontseat_plugin::suite::over(
            root,
            name.clone(),
            "pytest-suite",
            path,
            installation(&name),
            tests,
        ))
    }

    fn arrange(
        &self,
        repo: &Repository,
        root: &str,
        arranged: &[String],
        given: &[Handoff],
    ) -> Result<Vec<File>, Error> {
        let name = workspace(repo, root)?
            .map(|(name, _)| name)
            .unwrap_or_default();
        let manifest = join(root, "pyproject.toml");
        // The install must be the workspace's own, at its own root: one of
        // another workspace, or placed elsewhere, is another environment.
        if !frontseat_plugin::suite::handed_its_own(arranged, given, &installation(&name)) {
            return Err(Error::invalid(
                "missing-installation",
                &manifest,
                "pytest requires the environment the workspace's own install leaves, at its root",
                "List the uv plugin beside pytest.",
            ));
        }
        Ok(Vec::new())
    }
}

#[cfg(test)]
mod tests {
    use frontseat_plugin::prelude::*;
    use frontseat_plugin_test::{sources, Files, TestHost, TestPlugin};

    /// A workspace's lock: a virtual root whose dev group holds pytest, a
    /// project uv builds, and pytest.
    const LOCK: &str = "version = 1\nrevision = 5\n\n[manifest]\nmembers = [\n    \"app\",\n    \"lib\",\n]\n\n[[package]]\nname = \"app\"\nversion = \"0.1.0\"\nsource = { virtual = \".\" }\ndependencies = [\n    { name = \"lib\" },\n]\n\n[package.dev-dependencies]\ndev = [\n    { name = \"pytest\" },\n]\n\n[[package]]\nname = \"lib\"\nversion = \"0.1.0\"\nsource = { editable = \"packages/lib\" }\n\n[[package]]\nname = \"pytest\"\nversion = \"8.4.2\"\nsource = { registry = \"https://pypi.org/simple\" }\n";

    fn workspace() -> Files {
        Files::new()
            .with("py/pyproject.toml", "[project]\nname = \"app\"\n")
            .with("py/uv.lock", LOCK)
            .with("py/tests/test_root.py", "def test_root(): pass\n")
            .with(
                "py/packages/lib/pyproject.toml",
                "[project]\nname = \"lib\"\n",
            )
            .with(
                "py/packages/lib/tests/test_lib.py",
                "def test_lib(): pass\n",
            )
    }

    /// What the plugin answers of the workspace at py, uv and Python
    /// pinned.
    fn analyzed(files: Files) -> frontseat_plugin_test::Answer<frontseat_plugin::AnalyzeResponse> {
        TestPlugin::new(crate::served()).analyze_pinning(
            files,
            &[("uv", "0.13.10"), ("python", "3.13.18")],
            &["py"],
        )
    }

    /// What each test of the workspace's suite runs: its name, the
    /// directory it runs in and its command.
    fn said(files: Files) -> Vec<(String, String, Vec<String>)> {
        analyzed(files)
            .projects()
            .iter()
            .flat_map(|project| project.actions.iter())
            .map(|action| {
                let command = action.command.as_ref().unwrap();
                (
                    action.name.clone(),
                    command.directory.clone(),
                    command.arguments.clone(),
                )
            })
            .collect()
    }

    /// What runs pytest in the workspace's install.
    const RUN: [&str; 10] = [
        "uv",
        "run",
        "--frozen",
        "--no-sync",
        "--offline",
        "--no-python-downloads",
        "--python",
        "python",
        "pytest",
        "-pno:cacheprovider",
    ];

    /// `RUN` and `more` after it.
    fn with(more: &[&str]) -> Vec<String> {
        RUN.iter()
            .chain(more)
            .map(|argument| (*argument).to_string())
            .collect()
    }

    /// The test of the project at `piece`, told `more`, and, a project's,
    /// the configuration `file` of the root's.
    fn told(file: &str, piece: &str, more: &[&str]) -> (String, String, Vec<String>) {
        let file = format!("--config-file={file}");
        let configured: &[&str] = if piece == "." { &[] } else { &[file.as_str()] };
        (
            format!("test/{piece}"),
            String::new(),
            with(&[configured, more].concat()),
        )
    }

    /// The test of the project at `piece`, told `more`, of a root
    /// configured in its pyproject.toml, or not at all.
    fn test(piece: &str, more: &[&str]) -> (String, String, Vec<String>) {
        told("pyproject.toml", piece, more)
    }

    /// The one test of the whole workspace.
    fn whole() -> (String, String, Vec<String>) {
        ("test".into(), String::new(), with(&[]))
    }

    /// The tests of the workspace's suite, by name.
    fn tests(files: Files) -> Vec<String> {
        analyzed(files)
            .projects()
            .iter()
            .flat_map(|project| project.actions.iter().map(|action| action.name.clone()))
            .collect()
    }

    /// A workspace whose install installs pytest is a suite, with one test
    /// for its root and each of its projects, each run at the workspace's
    /// root with the root's configuration, through uv in the workspace's
    /// install, with the pinned Python, a project's told its own path and
    /// each leaving out the projects beneath it, which run their own, and
    /// idle where pytest collects no test (5), each that holds a test
    /// module.
    #[test]
    fn each_project_of_the_workspace_that_holds_tests_is_tested_from_its_root() {
        let projects = analyzed(workspace()).projects();
        let project = &projects[0];
        assert_eq!(
            (project.name.as_str(), project.kind.as_str()),
            ("app", "pytest-suite")
        );
        assert_eq!(
            project.requires[0]
                .coordinate
                .as_ref()
                .map(|c| (c.ecosystem.as_str(), c.name.as_str())),
            Some(("python-install", "app"))
        );
        assert_eq!(
            said(workspace()),
            [
                test(".", &["--ignore=packages/lib"]),
                test("packages/lib", &["packages/lib"])
            ]
        );
        for test in &project.actions {
            assert_eq!(
                test.as_test().map(|test| test.idle_exit_codes.as_slice()),
                Some(&[5][..])
            );
            assert!(test.observed);
            assert!(sources(test).is_empty());
        }
        // A project is tested where it holds a test module by pytest's own
        // names, test_*.py or *_test.py, and not otherwise: one beneath a
        // virtual environment, node_modules or a fixture is no one's, and
        // one beneath no project is the root's. A workspace that holds
        // none is no suite.
        let elsewhere = workspace()
            .without("py/tests/test_root.py")
            .with("py/.venv/lib/python3.13/site-packages/x/test_x.py", "")
            .with("py/node_modules/y/test_y.py", "")
            .with("py/testdata/z/test_z.py", "");
        assert_eq!(tests(elsewhere.clone()), ["test/packages/lib"]);
        assert_eq!(
            tests(elsewhere.clone().with("py/scripts/check_test.py", "")),
            ["test/.", "test/packages/lib"]
        );
        let untested = elsewhere.without("py/packages/lib/tests/test_lib.py");
        assert!(tests(untested).is_empty());
        let nameless = workspace().with("py/pyproject.toml", "[tool.uv.workspace]\nmembers = []\n");
        assert_eq!(analyzed(nameless).projects()[0].name, "py");
    }

    /// A path dependency the workspace takes from the checkout is no
    /// project of it: its tests are the root's, which leaves nothing of
    /// it out. A workspace whose lock names no member is its root's
    /// project alone.
    #[test]
    fn a_path_dependency_is_no_project_of_the_workspace() {
        let lock = LOCK.replace("    \"lib\",\n", "");
        assert_eq!(said(workspace().with("py/uv.lock", lock)), [test(".", &[])]);
        let alone = LOCK.replace(
            "[manifest]\nmembers = [\n    \"app\",\n    \"lib\",\n]\n\n",
            "",
        );
        assert_eq!(
            said(workspace().with("py/uv.lock", alone)),
            [test(".", &[])]
        );
    }

    /// What is tested is what one run of the whole workspace collects, as
    /// the root's configuration says, in whichever file pytest takes it
    /// from there: the names of a module (`python_files`), where it looks
    /// (`testpaths`), what it does not look into (`norecursedirs`, by
    /// default build directories among others) and what it leaves out
    /// (`--ignore` in `addopts`).
    #[test]
    fn what_is_tested_is_what_the_roots_configuration_collects() {
        let configured = |file: &str, text: &str| workspace().with(&format!("py/{file}"), text);
        let pyproject = |text: &str| {
            configured(
                "pyproject.toml",
                &format!("[project]\nname = \"app\"\n\n{text}"),
            )
        };
        assert_eq!(
            said(
                configured("pytest.ini", "[pytest]\npython_files = tests.py\n")
                    .with("py/packages/lib/tests.py", "")
            ),
            [told("pytest.ini", "packages/lib", &["packages/lib"])]
        );
        assert_eq!(
            said(pyproject(
                "[tool.pytest.ini_options]\ntestpaths = [\"tests\"]\n"
            )),
            [test(".", &["--ignore=packages/lib"])]
        );
        assert_eq!(
            said(pyproject(
                "[tool.pytest]\ntestpaths = [\"packages/lib/tests\"]\n"
            )),
            [test("packages/lib", &["packages/lib/tests"])]
        );
        assert_eq!(
            tests(configured(
                "tox.ini",
                "[pytest]\nnorecursedirs = packages\n"
            )),
            ["test/."]
        );
        assert_eq!(
            tests(configured(
                "setup.cfg",
                "[metadata]\nname = app\n\n[tool:pytest]\naddopts = -q --ignore=packages/lib\n"
            )),
            ["test/."]
        );
        assert_eq!(
            tests(
                workspace()
                    .without("py/tests/test_root.py")
                    .with("py/build/test_built.py", "")
            ),
            ["test/packages/lib"]
        );
        // pytest takes pytest.ini before pyproject.toml, though it says
        // nothing, and pyproject.toml before tox.ini.
        assert_eq!(
            tests(
                pyproject("[tool.pytest.ini_options]\ntestpaths = [\"tests\"]\n")
                    .with("py/pytest.ini", "")
            ),
            ["test/.", "test/packages/lib"]
        );
        assert_eq!(
            tests(
                pyproject("[tool.pytest.ini_options]\naddopts = \"-q\"\n")
                    .with("py/tox.ini", "[pytest]\ntestpaths = tests\n")
            ),
            ["test/.", "test/packages/lib"]
        );
    }

    /// Where what pytest collects cannot be read without running Python,
    /// the workspace is tested whole, by one run of it, so that no test is
    /// left out: a conftest that changes what is collected or loads a
    /// plugin, a plugin locked that may collect other files, options or
    /// values not read here, a configuration pytest would refuse, and one
    /// above the root, which pytest takes there. The controls: a conftest
    /// of fixtures, a plugin known to leave collection alone, options
    /// that change nothing collected, and a file above the root that
    /// holds no configuration.
    #[test]
    fn a_workspace_whose_collection_is_not_read_is_tested_whole() {
        let ini = |text: &str| workspace().with("py/pytest.ini", format!("[pytest]\n{text}\n"));
        let plugin = |name: &str| {
            workspace().with(
                "py/uv.lock",
                format!("{LOCK}\n[[package]]\nname = \"{name}\"\nversion = \"1.0\"\nsource = {{ registry = \"https://pypi.org/simple\" }}\n"),
            )
        };
        for files in [
            workspace().with(
                "py/packages/lib/conftest.py",
                "def pytest_ignore_collect(collection_path):\n    return None\n",
            ),
            workspace().with("py/conftest.py", "collect_ignore = [\"setup.py\"]\n"),
            workspace().with("py/conftest.py", "pytest_plugins = [\"pytester\"]\n"),
            plugin("pytest-ruff"),
            plugin("nbval"),
            ini("addopts = -p xdist"),
            ini("addopts = tests"),
            ini("addopts = --doctest-modules"),
            ini("addopts = -k \"a or b\""),
            ini("testpaths = packages/*"),
            ini("python_files = tests/*.py"),
            workspace().with("py/pytest.ini", "[pytest]\n[pytest]\n"),
            workspace().with("py/setup.cfg", "[pytest]\ntestpaths = tests\n"),
            workspace().with("pytest.ini", ""),
            workspace().with("pyproject.toml", "[tool.pytest.ini_options]\n"),
        ] {
            assert_eq!(said(files), [whole()]);
        }
        for files in [
            workspace().with(
                "py/conftest.py",
                "import pytest\n\n\n@pytest.fixture(autouse=True)\ndef greeted():\n    pass\n",
            ),
            plugin("pytest-cov"),
            ini("addopts = -q -m slow -pno:randomly --tb short"),
            workspace().with("tox.ini", "[tox]\nenvlist = py\n"),
        ] {
            assert_eq!(tests(files), ["test/.", "test/packages/lib"]);
        }
    }

    /// pytest is tested only where the workspace's install installs it:
    /// not where only an extra nothing asks for, or a group uv does not
    /// install by default, locks it, whose test could not start. The
    /// controls: an extra a project asks for, a group the root installs
    /// by default (`default-groups`, or `"all"`), and a dependency.
    #[test]
    fn pytest_the_install_does_not_install_is_no_suite() {
        let extra = LOCK.replace(
            "[package.dev-dependencies]\ndev = [",
            "[package.optional-dependencies]\ntest = [",
        );
        let lint = LOCK.replace("dev = [", "lint = [");
        let root = |more: &str| format!("[project]\nname = \"app\"\n{more}");
        for (lock, manifest) in [
            (extra.clone(), root("")),
            (lint.clone(), root("")),
            (
                lint.clone(),
                root("\n[tool.uv]\ndefault-groups = [\"dev\"]\n"),
            ),
        ] {
            let files = workspace()
                .with("py/uv.lock", lock)
                .with("py/pyproject.toml", manifest);
            assert!(tests(files).is_empty());
        }
        let asked = extra
            .replace(
                "name = \"lib\"\nversion = \"0.1.0\"\nsource = { editable = \"packages/lib\" }\n",
                "name = \"lib\"\nversion = \"0.1.0\"\nsource = { editable = \"packages/lib\" }\ndependencies = [\n    { name = \"app\", extra = [\"test\"] },\n]\n",
            );
        let dependency = LOCK
            .replace(
                "dependencies = [\n    { name = \"lib\" },\n]",
                "dependencies = [\n    { name = \"lib\" },\n    { name = \"pytest\" },\n]",
            )
            .replace("dev = [\n    { name = \"pytest\" },\n]", "dev = []");
        for (lock, manifest) in [
            (LOCK.to_string(), root("")),
            (asked, root("")),
            (
                lint.clone(),
                root("\n[tool.uv]\ndefault-groups = [\"lint\"]\n"),
            ),
            (lint, root("\n[tool.uv]\ndefault-groups = \"all\"\n")),
            (dependency, root("")),
        ] {
            let files = workspace()
                .with("py/uv.lock", lock)
                .with("py/pyproject.toml", manifest);
            assert_eq!(tests(files).len(), 2);
        }
        // A virtual root's own groups are the lock's manifest's, as uv
        // writes them for a root that is no project; a group of them not
        // installed by default is the control.
        let virtual_root = |group: &str| {
            LOCK.replace(
                "revision = 5\n",
                &format!("revision = 5\n\n[manifest.dependency-groups]\n{group} = [\n    {{ name = \"pytest\", specifier = \"==8.4.2\" }},\n]\n"),
            )
            .replace("[package.dev-dependencies]\ndev = [\n    { name = \"pytest\" },\n]\n", "")
        };
        let members = "[tool.uv.workspace]\nmembers = [\"packages/*\"]\n".to_string();
        let suite = |group: &str| {
            tests(
                workspace()
                    .with("py/uv.lock", virtual_root(group))
                    .with("py/pyproject.toml", members.clone()),
            )
        };
        assert_eq!(suite("dev").len(), 2);
        assert!(suite("lint").is_empty());
    }

    /// The suite is arranged only with the workspace's own install at its
    /// root, whichever of its tests is arranged; another, or none, is
    /// refused by name; and an unpinned uv or Python.
    #[test]
    fn a_suite_needs_its_workspaces_own_install() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin
            .context(Profile::Development)
            .tool("uv", "0.13.10")
            .tool("python", "3.13.18");
        let host = TestHost::new(workspace());
        let handed = |name: &str, into: &str| Handoff {
            coordinate: Some(Coordinate {
                ecosystem: "python-install".into(),
                name: name.into(),
            }),
            into: into.into(),
        };
        for test in [vec!["test/."], vec!["test/.", "test/packages/lib"]] {
            plugin
                .arrange(&host, &context, "py", &test, &[handed("app", ".")])
                .answered();
        }
        let test = ["test/."];
        for given in [
            vec![handed("other", ".")],
            vec![handed("app", "lib")],
            vec![],
        ] {
            plugin
                .arrange(&host, &context, "py", &test, &given)
                .refused("missing-installation");
        }
        plugin
            .arrange(&host, &context, "py", &["testing"], &[handed("app", ".")])
            .refused("missing-installation");
        for context in [
            plugin
                .context(Profile::Development)
                .tool("python", "3.13.18"),
            plugin.context(Profile::Development).tool("uv", "0.13.10"),
        ] {
            plugin
                .analyze(&host, &context, &["py"])
                .refused("unpinned-tool");
        }
    }
}
