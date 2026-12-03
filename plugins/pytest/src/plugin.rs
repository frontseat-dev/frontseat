use frontseat_plugin::prelude::*;
use frontseat_plugin::python::{installation, workspace as named};
use frontseat_plugin::repository::{join, resolve};
use frontseat_plugin::toml::{Table, Value};
use serde::Deserialize;
use std::collections::BTreeMap;

pub(crate) struct PytestPlugin;

/// The one action of a suite: its tests, which are what is arranged.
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

/// Where pytest writes its JUnit XML report of the run, relative to the
/// project: cleared before each run, so only that run's is read.
const REPORT: &str = ".frontseat-pytest.xml";

impl Plugin for PytestPlugin {
    fn describe(&self) -> Description {
        Description {
            name: "pytest".into(),
            interests: vec!["**/uv.lock".into(), "!**/.venv/**".into()],
            ..Default::default()
        }
    }

    fn analyze(&self, repo: &Repository, root: &str) -> Result<Analysis, Error> {
        // A suite is a uv workspace whose install installs pytest: its tests are
        // run as a developer runs them, `uv run pytest` at its root, over
        // the environment the workspace's install leaves.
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
        // pytest locked where the install does not install it, for an
        // extra nothing asks for or a group not installed by default,
        // would leave a test that could not start.
        if !installs_pytest(&locked, &Groups::of(&manifest)) {
            return Ok(Analysis::default());
        }
        let manifest = join(root, "pyproject.toml");
        repo.pinned("uv", &manifest)?;
        repo.pinned("python", &manifest)?;
        // pytest finds the tests, reads its configuration and the
        // conftest files, decides the outcome by its exit status, and says
        // which tests ran in its own JUnit XML report, which is what says
        // whether it ran any.
        // uv runs it in the environment as it was installed, syncing
        // nothing, reaching no network, and with the Python the install
        // was made with, the pinned one, whatever `.python-version` says.
        let test = Action::new(
            TEST,
            Command::new([
                "uv",
                "run",
                "--frozen",
                "--no-sync",
                "--offline",
                "--no-python-downloads",
                "--python",
                "python",
                "pytest",
                &format!("--junitxml={REPORT}"),
            ]),
        )
        .tool("uv")
        .tool("python")
        .inputs([
            Input::whole_repository(),
            Input::dependency(installation(&name), "{root}"),
        ])
        // Held to pytest's own report of the run; pytest exits 5 where it
        // collected no test, whatever it is told. Kept, as every action
        // that reaches no network is, by what pytest is seen to read of
        // the workspace: it finds its tests, its conftest files and its
        // configuration itself, and a file it never reads runs nothing
        // again.
        .test_report(ResultSource::file(REPORT))
        .no_tests_exit_code(5);
        let installed = installation(&name);
        Ok(frontseat_plugin::suite::over(
            root,
            name,
            "pytest-suite",
            manifest,
            installed,
            test,
        ))
    }

    /// What pytest's JUnit XML report says of the run: how many tests ran
    /// to an outcome, and whether it finished.
    fn test_result(&self, report: &ToolReport, _exit_code: i32) -> Result<TestResult, Error> {
        frontseat_plugin::reports::junit(report.content)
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

    /// A workspace's lock: a virtual root whose dev group holds pytest,
    /// which uv installs by default, and pytest.
    const LOCK: &str = "version = 1\nrevision = 5\n\n[[package]]\nname = \"app\"\nversion = \"0.1.0\"\nsource = { virtual = \".\" }\n\n[package.dev-dependencies]\ndev = [\n    { name = \"pytest\" },\n]\n\n[[package]]\nname = \"lib\"\nversion = \"0.1.0\"\nsource = { editable = \"packages/lib\" }\n\n[[package]]\nname = \"pytest\"\nversion = \"8.4.2\"\nsource = { registry = \"https://pypi.org/simple\" }\n";

    fn workspace() -> Files {
        Files::new()
            .with("py/pyproject.toml", "[project]\nname = \"app\"\n")
            .with("py/uv.lock", LOCK)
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

    /// A workspace whose lock locks pytest is a suite, whose one test runs
    /// pytest through uv in the workspace's install, at its root, with
    /// every file of the workspace but its environment; the control: one
    /// whose lock locks no pytest is no suite.
    #[test]
    fn a_workspace_whose_lock_locks_pytest_is_a_suite() {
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
        let test = &project.actions[0];
        assert_eq!(
            test.as_test().and_then(|test| test.report.as_ref()),
            Some(&frontseat_plugin::TestReport {
                source: Some(ResultSource::file(".frontseat-pytest.xml")),
                no_tests_exit_code: 5,
            })
        );
        assert_eq!(
            test.command.as_ref().unwrap().arguments,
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
                "--junitxml=.frontseat-pytest.xml"
            ]
        );
        let read = sources(test);
        assert!(read.is_empty(), "{read:?}");
        assert!(test.inputs.contains(&Input::whole_repository()));
        let without = workspace().with("py/uv.lock", LOCK.replace("pytest", "idna"));
        assert!(analyzed(without).projects().is_empty());
        let nameless = workspace().with("py/pyproject.toml", "[tool.uv.workspace]\nmembers = []\n");
        assert_eq!(analyzed(nameless).projects()[0].name, "py");
    }

    /// Whether pytest ran tests is what its JUnit XML report says: a run
    /// whose every test was skipped ran none; a report cut short did not
    /// finish. The control is a report of tests that ran, which says so.
    #[test]
    fn whether_tests_ran_is_what_pytests_report_says() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin
            .context(Profile::Development)
            .tool("uv", "0.13.10")
            .tool("python", "3.13.18");
        let ran = |report: &str, code: i32| {
            plugin
                .test_result(&context, "py", "test", code, report.as_bytes())
                .answered()
                .test
                .unwrap()
        };
        let passed = r#"<testsuites><testsuite name="pytest" tests="2"><testcase name="a"/><testcase name="b"/></testsuite></testsuites>"#;
        assert_eq!(
            ran(passed, 0),
            TestResult {
                executed: 2,
                complete: true
            }
        );
        let none = r#"<testsuites><testsuite name="pytest" tests="0"/></testsuites>"#;
        assert_eq!(
            ran(none, 5),
            TestResult {
                executed: 0,
                complete: true
            }
        );
        let skipped = r#"<testsuites><testsuite name="pytest"><testcase name="a"><skipped/></testcase></testsuite></testsuites>"#;
        assert_eq!(
            ran(skipped, 0),
            TestResult {
                executed: 0,
                complete: true
            }
        );
        assert!(!ran(&passed[..60], 0).complete);
    }

    /// The suite is arranged only with the workspace's own install at its
    /// root; another, or none, is refused by name; and an unpinned uv or
    /// Python.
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
        let test = ["test"];
        plugin
            .arrange(&host, &context, "py", &test, &[handed("app", ".")])
            .answered();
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
            .analyze(
                &host,
                &plugin
                    .context(Profile::Development)
                    .tool("python", "3.13.18"),
                &["py"],
            )
            .refused("unpinned-tool");
        plugin
            .analyze(
                &host,
                &plugin.context(Profile::Development).tool("uv", "0.13.10"),
                &["py"],
            )
            .refused("unpinned-tool");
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
        let tests = |lock: String, manifest: String| {
            analyzed(
                workspace()
                    .with("py/uv.lock", lock)
                    .with("py/pyproject.toml", manifest),
            )
            .projects()
            .len()
        };
        for (lock, manifest) in [
            (extra.clone(), root("")),
            (lint.clone(), root("")),
            (
                lint.clone(),
                root("\n[tool.uv]\ndefault-groups = [\"dev\"]\n"),
            ),
        ] {
            assert_eq!(tests(lock, manifest), 0);
        }
        let asked = extra.replace(
            "source = { editable = \"packages/lib\" }\n",
            "source = { editable = \"packages/lib\" }\ndependencies = [\n    { name = \"app\", extra = [\"test\"] },\n]\n",
        );
        let dependency = LOCK
            .replace(
                "source = { virtual = \".\" }\n",
                "source = { virtual = \".\" }\ndependencies = [\n    { name = \"pytest\" },\n]\n",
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
            assert_eq!(tests(lock, manifest), 1);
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
        assert_eq!(tests(virtual_root("dev"), members.clone()), 1);
        assert_eq!(tests(virtual_root("lint"), members), 0);
    }
}
