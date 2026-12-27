use frontseat_plugin::prelude::*;
use frontseat_plugin::python::{installation, workspace as named};
use frontseat_plugin::repository::{join, literal, resolve, Evaluation};
use frontseat_plugin::Plan;
use serde::Deserialize;

pub(crate) struct PytestPlugin;

/// The one action of a suite: its tests, which are what is arranged.
const TEST: &str = frontseat_plugin::kinds::TEST;
/// What a suite's test is planned from.
const EVALUATE: &str = frontseat_plugin::kinds::EVALUATE;

/// What the plugin reads of a workspace's `pyproject.toml`: its name and whether uv must discover workspace members.
#[derive(Deserialize)]
struct Manifest {
    project: Option<Named>,
    tool: Option<Tools>,
}

#[derive(Deserialize)]
struct Tools {
    uv: Option<Uv>,
}

#[derive(Deserialize)]
struct Uv {
    workspace: Option<serde::de::IgnoredAny>,
}

#[derive(Deserialize)]
struct Named {
    name: Option<String>,
}

/// What the plugin reads of a `uv.lock`: the name of each package, so
/// that a workspace that locks no pytest is asked nothing.
#[derive(Deserialize)]
struct Lock {
    #[serde(default, rename = "package")]
    packages: Vec<Locked>,
}

#[derive(Deserialize)]
struct Locked {
    name: String,
    #[serde(default)]
    source: frontseat_plugin::python::LockedSource,
}

/// The first release of uv whose report of a sync made dry says what it
/// installs (`changes`): astral-sh/uv c2e1983cd (#16981), first in 0.9.19.
/// uv writes such a report from 0.7.21, saying no changes before it.
const REPORTS_CHANGES: (u64, u64, u64) = (0, 9, 19);

/// The version of the schema of uv's report the plugin reads, as uv
/// writes it from 0.9.19 to 0.13.10 at least.
const SCHEMA: &str = "preview";

/// The schema uv's report is written in, which is read before the rest.
#[derive(Deserialize)]
struct Schemed {
    schema: Schema,
}

#[derive(Deserialize)]
struct Schema {
    version: String,
}

/// What uv answers of a sync made dry (`uv sync --dry-run --output-format
/// json`), in the schema read: what the sync would change in the
/// environment, which is none before.
#[derive(Deserialize)]
struct Synced {
    sync: Changes,
}

#[derive(Deserialize)]
struct Changes {
    changes: Vec<Change>,
}

/// A package the sync changes, and what it does to it: `installed`,
/// `reinstalled` or `uninstalled` (uv-install-operations' report.rs).
#[derive(Deserialize)]
struct Change {
    name: String,
    action: String,
}

/// Whether uv's sync, as uv answered it, installs pytest.
fn installs_pytest(evaluations: &[Evaluation], manifest: &str) -> Result<bool, Error> {
    let unread = |why: String| {
        Error::invalid(
            "unread-evaluation",
            manifest,
            format!("what uv said of the workspace's sync could not be read: {why}"),
            "Run `uv sync --dry-run --output-format json` in the workspace, and fix what it says.",
        )
    };
    let Some(evaluation) = evaluations
        .iter()
        .find(|evaluation| evaluation.action == EVALUATE)
    else {
        return Err(unread("uv was not asked".into()));
    };
    // The schema is read first, so that a report of another is refused
    // by what it is, and never read as this one.
    let schemed: Schemed =
        serde_json::from_slice(&evaluation.content).map_err(|error| unread(error.to_string()))?;
    if schemed.schema.version != SCHEMA {
        return Err(Error::invalid(
            "unsupported-uv",
            manifest,
            format!(
                "uv said what the workspace's sync installs in a schema the plugin does not read; it reads the schema {SCHEMA}"
            ),
            "Pin a uv whose `uv sync --output-format json` writes the schema the plugin reads, as 0.9.19 to 0.13.10 do.",
        ));
    }
    let synced: Synced =
        serde_json::from_slice(&evaluation.content).map_err(|error| unread(error.to_string()))?;
    Ok(synced.sync.changes.iter().any(|change| {
        change.name == "pytest" && matches!(change.action.as_str(), "installed" | "reinstalled")
    }))
}

/// What the workspace at `root` is named, as the uv plugin names it.
fn workspace(repo: &Repository, root: &str) -> Result<Option<(String, bool)>, Error> {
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
    let members = manifest
        .tool
        .and_then(|tool| tool.uv)
        .and_then(|uv| uv.workspace)
        .is_some();
    Ok(Some((name, members)))
}

/// Where pytest writes its JUnit XML report of the run, relative to the
/// project: cleared before each run, so only that run's is read.
const REPORT: &str = ".frontseat-pytest.xml";

/// What a suite is planned from: uv asked what the workspace's install
/// installs, on the worker, as the uv plugin's install syncs it
/// (`python::SYNC`, offline and building nothing editable), made dry and
/// keeping nothing and checking that the manifests still match the lock.
fn evaluation(root: &str, members: bool, lock: Lock, path: &str) -> Result<Action, Error> {
    let arguments = ["uv", "sync", "--locked"]
        .into_iter()
        .chain(frontseat_plugin::python::SYNC)
        .chain([
            "--offline",
            "--no-editable",
            "--dry-run",
            "--no-cache",
            "--output-format",
            "json",
        ]);
    // uv discovers settings above the workspace. Include new member
    // manifests too, so --locked can reject an out-of-date lock.
    let mut settings = Vec::new();
    let mut directory = root;
    loop {
        for file in ["pyproject.toml", "uv.toml", ".python-version"] {
            settings.push(literal(&join(directory, file)));
        }
        if members && directory != root {
            for file in [".ignore", ".gitignore"] {
                settings.push(literal(&join(directory, file)));
            }
        }
        if directory.is_empty() {
            break;
        }
        directory = directory.rsplit_once('/').map_or("", |(parent, _)| parent);
    }
    // A matching directory without a manifest can invalidate the workspace.
    // Give uv the tree to apply its own globs and ignore rules.
    if members {
        settings.push(join(&literal(root), "**"));
    }
    let mut inputs = vec![Input::source("uv.lock"), Input::source("**/pyproject.toml")];
    for (index, package) in lock.packages.into_iter().enumerate() {
        let source = package.source;
        source.validate(path, &format!("package {} of the lock", index + 1))?;
        let manifest = source
            .project()
            .map(|(directory, _)| join(directory, "pyproject.toml"));
        let distribution = source.path.is_some();
        if let Some(file) = source.path.or(manifest) {
            if let Some(local) = resolve("", &file) {
                if distribution || local.split('/').any(|part| part.starts_with('.')) {
                    inputs.push(Input::source(literal(&local)));
                }
            } else if let Some(file) = resolve(root, &file) {
                settings.push(literal(&file));
            }
        }
    }
    inputs.push(Input::repository_sources(settings));
    Ok(Action::new(EVALUATE, Command::new(arguments))
        .tool("uv")
        .tool("python")
        .evaluate(ResultSource::stdout())
        .inputs(inputs))
}

/// Activate the installed environment for pytest and the commands its tests
/// start. Execute the installed entry point with its original arguments.
const ACTIVATE: &str = r#"import os, sys
environment = os.path.abspath(".venv")
os.environ["VIRTUAL_ENV"] = environment
os.environ["PATH"] = os.path.join(environment, "bin") + os.pathsep + os.environ["PATH"]
os.execv(sys.argv[1], sys.argv[1:])
"#;

fn test(name: &str) -> Action {
    Action::new(
        TEST,
        Command::new([
            "python",
            "-I",
            "-S",
            "-c",
            ACTIVATE,
            ".venv/bin/pytest",
            &format!("--junitxml={REPORT}"),
        ]),
    )
    .tool("python")
    .inputs([
        Input::whole_repository(),
        Input::dependency(installation(name), "{root}"),
    ])
    // Held to pytest's own report of the run; pytest exits 5 where it
    // collected no test, whatever it is told. Kept, as every action that
    // reaches no network is, by what pytest is seen to read of the
    // workspace: it finds its tests, its conftest files and its
    // configuration itself, and a file it never reads runs nothing again.
    .test_report(ResultSource::file(REPORT))
    .no_tests_exit_code(5)
}

impl Plugin for PytestPlugin {
    fn describe(&self) -> Description {
        Description {
            name: "pytest".into(),
            interests: vec!["**/uv.lock".into(), "!**/.venv/**".into()],
            ..Default::default()
        }
    }

    fn analyze(&self, repo: &Repository, root: &str) -> Result<Analysis, Error> {
        // A suite is a uv workspace whose install installs pytest. One
        // whose lock locks no pytest is asked nothing.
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
        let Some((name, members)) = workspace(repo, root)? else {
            return Ok(Analysis::default());
        };
        let manifest = join(root, "pyproject.toml");
        repo.pinned("uv", &manifest)?;
        repo.pinned("python", &manifest)?;
        // Whether the install installs pytest is uv's to say: the sync the
        // install makes, made dry where the tests run, as uv answers it,
        // which a uv before 0.9.19 does not say.
        frontseat_plugin::python::uv_from(
            repo,
            &manifest,
            REPORTS_CHANGES,
            "uv's report of what a sync installs (`uv sync --dry-run --output-format json`), which says whether its install installs pytest",
        )?;
        let installed = installation(&name);
        Ok(frontseat_plugin::suite::over(
            root,
            name,
            "pytest-suite",
            manifest,
            installed,
            evaluation(root, members, locked, &lock)?,
        ))
    }

    // The suite's test is planned where uv says the install installs
    // pytest, and nothing where it does not, whose test could not start.
    fn plan(
        &self,
        repo: &Repository,
        root: &str,
        evaluations: &[Evaluation],
    ) -> Result<Plan, Error> {
        let Some((name, _)) = workspace(repo, root)? else {
            return Ok(Plan::keep(Vec::new()));
        };
        if !installs_pytest(evaluations, &join(root, "pyproject.toml"))? {
            return Ok(Plan::keep(Vec::new()));
        }
        Ok(Plan::keep(vec![test(&name)]))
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
        let (name, _) = workspace(repo, root)?.unwrap_or_default();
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
    use frontseat_plugin::repository::Evaluation;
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

    #[test]
    fn a_local_source_has_one_meaning_for_install_and_test() {
        let source = |value: &str| {
            workspace().with(
                "py/uv.lock",
                LOCK.replace(r#"editable = "packages/lib""#, value),
            )
        };
        let local = analyzed(source(r#"directory = ".local/lib""#)).projects();
        assert!(local[0].actions[0]
            .inputs
            .contains(&Input::source(".local/lib/pyproject.toml")));
        analyzed(source(r#"directory = ".local/lib", editable = "other""#)).refused("invalid-lock");
    }

    #[test]
    fn discovery_selects_ancestor_settings_and_workspace_metadata_without_test_sources() {
        let wheel = "dist/pytest.whl";
        let files = workspace()
            .with(
                "py/uv.lock",
                LOCK.replace(
                    r#"registry = "https://pypi.org/simple""#,
                    &format!("path = {wheel:?}"),
                ),
            )
            .with("py/dist/pytest.whl", "")
            .with("uv.toml", "")
            .with("py/packages/lib/pyproject.toml", "")
            .with("py/packages/new/pyproject.toml", "")
            .with("other/pyproject.toml", "")
            .with("py/test_suite.py", "")
            .with("docs/plugin-discovery.md", "");
        let project = &analyzed(files.clone()).projects()[0];
        assert_eq!(
            files.selected(project, &project.actions[0]),
            [
                "py/dist/pytest.whl",
                "py/packages/lib/pyproject.toml",
                "py/packages/new/pyproject.toml",
                "py/pyproject.toml",
                "py/uv.lock",
                "uv.toml"
            ]
        );
    }

    #[test]
    fn discovery_keeps_missing_member_directories_for_uv_to_validate() {
        let files = workspace()
            .with(
                "py/pyproject.toml",
                "[tool.uv.workspace]\nmembers = ['packages/*']\n",
            )
            .with("py/packages/broken/src.py", "")
            .with("py/packages/lib/pyproject.toml", "")
            .with(".ignore", "py/packages/scratch/*")
            .with(".gitignore", "")
            .with("py/packages/.ignore", "")
            .with("py/.gitignore", "")
            .with("other/src.py", "");
        let project = &analyzed(files.clone()).projects()[0];
        assert_eq!(
            files.selected(project, &project.actions[0]),
            [
                ".gitignore",
                ".ignore",
                "py/.gitignore",
                "py/packages/.ignore",
                "py/packages/broken/src.py",
                "py/packages/lib/pyproject.toml",
                "py/pyproject.toml",
                "py/uv.lock"
            ]
        );
    }

    #[test]
    fn evaluation_reads_a_locked_wheel_in_a_hidden_directory() {
        let wheel = ".wheelhouse/pytest-8.4.2-py3-none-any.whl";
        let lock = LOCK.replace(
            r#"registry = "https://pypi.org/simple""#,
            &format!("path = {wheel:?}"),
        );
        let projects = analyzed(workspace().with("py/uv.lock", lock)).projects();
        assert!(projects[0].actions[0]
            .inputs
            .contains(&Input::source(wheel)));
    }

    /// What uv answers of the sync the workspace's install makes, dry
    /// (`uv sync --dry-run --output-format json`), as uv 0.13.10 writes
    /// it, where it would install these.
    fn synced(installed: &[&str]) -> Evaluation {
        let changes: Vec<(&str, &str)> =
            installed.iter().map(|name| (*name, "installed")).collect();
        reported("preview", &changes)
    }

    /// uv's report of a schema's version, of these changes, each a
    /// package and what the sync does to it.
    fn reported(schema: &str, changes: &[(&str, &str)]) -> Evaluation {
        let changes: Vec<String> = changes
            .iter()
            .map(|(name, action)| {
                format!(r#"{{"name": "{name}", "version": "1.0", "action": "{action}"}}"#)
            })
            .collect();
        said(format!(
            r#"{{"schema": {{"version": "{schema}"}}, "target": "project", "sync": {{"environment": {{"path": "/root/py/.venv"}}, "action": "create", "changes": [{}]}}, "lock": {{"path": "/root/py/uv.lock", "action": "use"}}, "dry_run": true}}"#,
            changes.join(", ")
        ))
    }

    /// An evaluation of the workspace that printed this.
    fn said(content: impl Into<Vec<u8>>) -> Evaluation {
        let content = content.into();
        Evaluation {
            root: "py".into(),
            action: "evaluate".into(),
            sha256: "0".repeat(64),
            size: content.len() as u64,
            content,
            path: String::new(),
        }
    }

    /// What the plugin plans of the workspace at py, given what uv said.
    fn planned(
        evaluation: Evaluation,
    ) -> frontseat_plugin_test::Answer<frontseat_plugin::wire::PlanResponse> {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin
            .context(Profile::Development)
            .tool("uv", "0.13.10")
            .tool("python", "3.13.18");
        plugin.plan(&TestHost::new(workspace()), &context, "py", &[evaluation])
    }

    /// A workspace whose lock locks pytest is a suite, which asks uv
    /// whether its install installs pytest on the worker: the sync the uv
    /// plugin's install makes, dry, offline, reading the lock as it is
    /// and keeping nothing, including ancestor settings since uv looks
    /// above the workspace for its settings. Where uv says pytest is
    /// installed, its one test runs pytest directly in the workspace's
    /// install, at its root, with every file of the workspace but its
    /// environment; the control: one whose lock locks no pytest is no
    /// suite.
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
        assert_eq!(project.actions.len(), 1, "{:?}", project.actions);
        let evaluation = &project.actions[0];
        assert_eq!(evaluation.name, "evaluate");
        assert_eq!(
            evaluation.as_evaluation().and_then(|e| e.result.clone()),
            Some(ResultSource::stdout())
        );
        assert_eq!(
            evaluation.command.as_ref().unwrap().arguments,
            [
                "uv",
                "sync",
                "--locked",
                "--all-packages",
                "--python",
                "python",
                "--no-python-downloads",
                "--offline",
                "--no-editable",
                "--dry-run",
                "--no-cache",
                "--output-format",
                "json"
            ]
        );
        assert!(!evaluation.inputs.contains(&Input::whole_repository()));
        assert_eq!(evaluation.tools, ["uv", "python"]);
        let answered = planned(synced(&["app", "iniconfig", "pytest"])).answered();
        assert_eq!(answered.actions.len(), 1);
        let test = &answered.actions[0];
        assert_eq!(
            test.as_test().and_then(|test| test.report.as_ref()),
            Some(&frontseat_plugin::TestReport {
                source: Some(ResultSource::file(".frontseat-pytest.xml")),
                no_tests_exit_code: 5,
            })
        );
        let arguments = &test.command.as_ref().unwrap().arguments;
        assert_eq!(arguments[0], "python");
        assert_eq!(
            &arguments[5..],
            [".venv/bin/pytest", "--junitxml=.frontseat-pytest.xml"]
        );
        assert_eq!(test.tools, ["python"]);
        let read = sources(test);
        assert!(read.is_empty(), "{read:?}");
        assert!(test.inputs.contains(&Input::whole_repository()));
        assert!(test.inputs.contains(&Input::dependency(
            frontseat_plugin::python::installation("app"),
            "{root}"
        )));
        let without = workspace().with("py/uv.lock", LOCK.replace("pytest", "idna"));
        assert!(analyzed(without).projects().is_empty());
        let nameless = workspace().with("py/pyproject.toml", "[tool.uv.workspace]\nmembers = []\n");
        assert_eq!(analyzed(nameless).projects()[0].name, "py");
    }

    /// Whether the install installs pytest is uv's to say, on the worker:
    /// where its sync would install no pytest (locked for another
    /// platform alone, for an extra nothing asks for, for a group not
    /// installed by default), the suite has no test, which could not
    /// start. The control: where uv would install it, the suite has its
    /// test. What is not uv's answer is refused by name.
    #[test]
    fn whether_the_install_installs_pytest_is_what_uv_says() {
        assert!(planned(synced(&["app"])).answered().actions.is_empty());
        assert_eq!(
            planned(synced(&["app", "pytest"])).answered().actions[0].name,
            "test"
        );
        // A sync that reinstalls pytest installs it; one that uninstalls
        // it does not.
        assert_eq!(
            planned(reported("preview", &[("pytest", "reinstalled")]))
                .answered()
                .actions[0]
                .name,
            "test"
        );
        assert!(planned(reported("preview", &[("pytest", "uninstalled")]))
            .answered()
            .actions
            .is_empty());
        planned(said("Would install 1 package\n + pytest==8.4.2\n")).refused("unread-evaluation");
        // A report of uv 0.8.0 to 0.9.18, which says no changes, is not
        // read as one of none.
        planned(said(
            r#"{"schema": {"version": "preview"}, "target": "project", "sync": {"action": "create"}, "dry_run": true}"#,
        ))
        .refused("unread-evaluation");
        // A report of another schema than the one read is refused by
        // name, and never guessed at; its control, the schema read, above.
        let refused = planned(reported("1", &[("pytest", "installed")])).refused("unsupported-uv");
        assert!(refused.message.contains("preview"), "{refused:?}");
    }

    /// uv says what a sync installs, made dry, from 0.9.19 (astral-sh/uv
    /// c2e1983cd, #16981): a uv before it, a pre-release of it among
    /// them, is refused by name before it is asked, and so is a pin that
    /// says no one release, which may be either; each refusal names the
    /// release. The control: the same suite at 0.9.19, and at a pin that
    /// mise.lock resolves to it, asks uv.
    #[test]
    fn a_uv_that_cannot_say_what_its_sync_installs_is_refused_by_name() {
        let plugin = TestPlugin::new(crate::served());
        let pinned = |uv: &str| {
            TestPlugin::new(crate::served()).analyze_pinning(
                workspace(),
                &[("uv", uv), ("python", "3.13.18")],
                &["py"],
            )
        };
        for (uv, reason) in [
            ("0.8.14", "unsupported-uv"),
            ("0.9.18", "unsupported-uv"),
            ("0.9.19rc1", "unsupported-uv"),
            ("0.9", "inexact-uv"),
            ("latest", "inexact-uv"),
        ] {
            let refused = pinned(uv).refused(reason);
            assert!(refused.help.contains("0.9.19"), "{uv}: {refused:?}");
        }
        for uv in ["0.9.19", "0.13.10"] {
            assert_eq!(pinned(uv).projects()[0].actions[0].name, "evaluate", "{uv}");
        }
        let context = plugin
            .context(Profile::Development)
            .tool("python", "3.13.18")
            .tool("uv", "0.9")
            .locked("uv", "0.9.19");
        let projects = plugin
            .analyze(&TestHost::new(workspace()), &context, &["py"])
            .projects();
        assert_eq!(projects[0].actions[0].name, "evaluate");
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
}
