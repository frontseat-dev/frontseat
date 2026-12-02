use frontseat_plugin::prelude::*;
use frontseat_plugin::python::{installation, workspace as named};
use frontseat_plugin::repository::{beneath, join, resolve, NOT_FIXTURES};
use frontseat_plugin::toml::{Table, Value};
use serde::Deserialize;
use std::collections::BTreeMap;

pub(crate) struct PytestPlugin;

/// The kind of every action of a suite: its tests, which are what is
/// arranged, each a piece of it named for the project it runs in.
const TEST: &str = frontseat_plugin::kinds::TEST;

/// What the plugin reads of a workspace's `pyproject.toml`: its name, and
/// the dependency groups uv installs by default.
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

/// What a lock says of the workspace beyond its packages: the groups of
/// a root that is no project, which uv installs as a project's own.
#[derive(Deserialize)]
struct LockManifest {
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
    /// The directory of a project of the workspace, relative to its
    /// root: one uv takes from the checkout.
    fn member(&self) -> Option<String> {
        let source = self.source.as_ref()?;
        ["editable", "virtual", "directory"]
            .iter()
            .find_map(|key| source.get(*key).and_then(Value::as_str))
            .and_then(|directory| resolve("", directory))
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
    for package in lock
        .packages
        .iter()
        .filter(|package| package.member().is_some())
    {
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

/// The names pytest collects a test module by, where nothing configures
/// another, `test_*.py` and `*_test.py`, beneath no fixture; one beneath
/// a virtual environment or node_modules is left out as it is listed
/// (`suites`).
const MODULES: [&str; 3] = ["**/test_*.py", "**/*_test.py", NOT_FIXTURES];

/// The directories of the workspace at `root`, relative to it, that
/// hold a test module, sorted: the root's, `""`, and each project's. A
/// module is its nearest project's, or the root's where no project holds
/// it; one beneath a virtual environment or node_modules is no one's.
fn suites(repo: &Repository, root: &str, members: &[String]) -> Result<Vec<String>, Error> {
    let mut suites: Vec<String> = Vec::new();
    for file in repo.glob(root, &MODULES)? {
        let Some(file) = beneath(root, &file) else {
            continue;
        };
        if file
            .split('/')
            .any(|part| part == ".venv" || part == "node_modules")
        {
            continue;
        }
        let nearest = members
            .iter()
            .filter(|member| beneath(member, file).is_some())
            .max_by_key(|member| member.len())
            .map_or("", String::as_str);
        if !suites.iter().any(|suite| suite == nearest) {
            suites.push(nearest.to_string());
        }
    }
    suites.sort();
    Ok(suites)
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

/// The test of the project in `directory` of the workspace: pytest, run
/// through uv in the workspace's install as it was installed (syncing
/// nothing, reaching no network, with the Python the install was made
/// with), in the project's own directory, so that pytest reads its own
/// configuration and finds its own tests, leaving out each project of the
/// workspace beneath it, which runs its own. pytest writes no cache into
/// the checkout (`-pno:cacheprovider`, `-p`'s value given in the same
/// argument, as pytest reads it, and each `--ignore=` so).
fn test(directory: &str, members: &[String], name: &str) -> Action {
    let mut arguments: Vec<String> = [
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
    .collect();
    for nested in members {
        if let Some(inner) = beneath(directory, nested).filter(|inner| !inner.is_empty()) {
            arguments.push(format!("--ignore={inner}"));
        }
    }
    // A piece of the suite's tests, named for its project's directory:
    // the root's is `.`, as the Go plugin names a module's own package.
    let piece = format!(
        "{TEST}/{}",
        if directory.is_empty() { "." } else { directory }
    );
    Action::new(&piece, Command::new(arguments).directory(directory))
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
        let members: Vec<String> = locked.packages.iter().filter_map(Locked::member).collect();
        // Each project of the workspace that holds a test module is
        // tested, and the root where it holds one, leaving out the
        // projects beneath it: one whose modules collect no test is idle,
        // pytest exiting 5. A workspace that holds none is no suite.
        let tests: Vec<Action> = suites(repo, root, &members)?
            .iter()
            .map(|directory| test(directory, &members, &name))
            .collect();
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
    const LOCK: &str = "version = 1\nrevision = 5\n\n[[package]]\nname = \"app\"\nversion = \"0.1.0\"\nsource = { virtual = \".\" }\ndependencies = [\n    { name = \"lib\" },\n]\n\n[package.dev-dependencies]\ndev = [\n    { name = \"pytest\" },\n]\n\n[[package]]\nname = \"lib\"\nversion = \"0.1.0\"\nsource = { editable = \"packages/lib\" }\n\n[[package]]\nname = \"pytest\"\nversion = \"8.4.2\"\nsource = { registry = \"https://pypi.org/simple\" }\n";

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

    /// The tests of the workspace's suite, by name.
    fn tests(files: Files) -> Vec<String> {
        analyzed(files)
            .projects()
            .iter()
            .flat_map(|project| project.actions.iter().map(|action| action.name.clone()))
            .collect()
    }

    /// A workspace whose install installs pytest is a suite, with one test
    /// for its root and each of its projects, run in that project's
    /// directory through uv in the workspace's install, with the pinned
    /// Python, leaving out the projects beneath it, which run their own,
    /// and idle where pytest collects no test (5), each that holds a test
    /// module.
    #[test]
    fn each_project_of_the_workspace_that_holds_tests_is_tested_in_its_own_directory() {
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
        let run = [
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
        let said: Vec<(&str, &str, Vec<&str>)> = project
            .actions
            .iter()
            .map(|action| {
                let command = action.command.as_ref().unwrap();
                (
                    action.name.as_str(),
                    command.directory.as_str(),
                    command.arguments.iter().map(String::as_str).collect(),
                )
            })
            .collect();
        let root: Vec<&str> = run
            .iter()
            .copied()
            .chain(["--ignore=packages/lib"])
            .collect();
        assert_eq!(
            said,
            [
                ("test/.", "", root),
                ("test/packages/lib", "packages/lib", run.to_vec())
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
