use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::join;
use serde::Deserialize;

pub(crate) struct PytestPlugin;

/// The one action of a suite: its tests, which are what is arranged.
const TEST: &str = frontseat_plugin::kinds::TEST;

/// What the plugin reads of a workspace's `pyproject.toml`: its name.
#[derive(Deserialize)]
struct Manifest {
    project: Option<Named>,
}

#[derive(Deserialize)]
struct Named {
    name: Option<String>,
}

/// What the plugin reads of a `uv.lock`: the names of what it locks.
#[derive(Deserialize)]
struct Lock {
    #[serde(default, rename = "package")]
    packages: Vec<Locked>,
}

#[derive(Deserialize)]
struct Locked {
    name: String,
}

/// The workspace's install, as the uv plugin provides it.
fn installation(name: &str) -> Coordinate {
    Coordinate {
        ecosystem: "python-install".into(),
        name: name.into(),
    }
}

/// What the workspace at `root` is named, as the uv plugin names it.
fn workspace(repo: &Repository, root: &str) -> Result<Option<String>, Error> {
    let manifest = join(root, "pyproject.toml");
    let Some(read) = repo
        .toml::<Manifest>(&manifest)?
        .map(|document| document.value)
    else {
        return Ok(None);
    };
    let name = read
        .project
        .as_ref()
        .and_then(|project| project.name.as_deref());
    Ok(Some(frontseat_plugin::repository::named(
        root,
        name.filter(|name| !name.trim().is_empty()),
    )))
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
        // A suite is a uv workspace whose lock locks pytest: its tests are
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
        let Some(name) = workspace(repo, root)? else {
            return Ok(Analysis::default());
        };
        let manifest = join(root, "pyproject.toml");
        repo.pinned("uv", &manifest)?;
        repo.pinned("python", &manifest)?;
        // pytest finds the tests, reads its configuration and the
        // conftest files, and decides the outcome by its exit status: one
        // that collected no test (5) fails, as it fails a developer's run.
        // uv runs it in the environment as it was installed, syncing
        // nothing and reaching no network.
        let test = Action::new(
            TEST,
            Command::new([
                "uv",
                "run",
                "--frozen",
                "--no-sync",
                "--offline",
                "--no-python-downloads",
                "pytest",
            ]),
        )
        .tool("uv")
        .tool("python")
        .inputs([
            Input::whole_repository(),
            Input::dependency(installation(&name), "{root}"),
        ])
        .test()
        // Kept by what pytest is seen to read of the workspace, and not by
        // all of it: pytest finds its tests, its conftest files and its
        // configuration itself, and a file it never reads runs nothing
        // again.
        .observed();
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

    fn arrange(
        &self,
        repo: &Repository,
        root: &str,
        arranged: &[String],
        given: &[Handoff],
    ) -> Result<Vec<File>, Error> {
        let name = workspace(repo, root)?.unwrap_or_default();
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

    const LOCK: &str = "version = 1\nrevision = 5\n\n[[package]]\nname = \"app\"\nversion = \"0.1.0\"\nsource = { virtual = \".\" }\n\n[[package]]\nname = \"pytest\"\nversion = \"8.4.2\"\nsource = { registry = \"https://pypi.org/simple\" }\n";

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
        assert!(test.as_test().is_some());
        assert_eq!(
            test.command.as_ref().unwrap().arguments,
            [
                "uv",
                "run",
                "--frozen",
                "--no-sync",
                "--offline",
                "--no-python-downloads",
                "pytest"
            ]
        );
        let read = sources(test);
        assert!(read.is_empty(), "{read:?}");
        assert!(test.observed);
        let without = workspace().with("py/uv.lock", LOCK.replace("pytest", "idna"));
        assert!(analyzed(without).projects().is_empty());
        let nameless = workspace().with("py/pyproject.toml", "[tool.uv.workspace]\nmembers = []\n");
        assert_eq!(analyzed(nameless).projects()[0].name, "py");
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
