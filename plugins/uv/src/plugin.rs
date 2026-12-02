use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{beneath, join};
use serde::Deserialize;

pub(crate) struct UvPlugin;

/// What a `pyproject.toml` says that the plugin reads: whether it is a
/// project, and its name.
#[derive(Deserialize)]
struct Manifest {
    project: Option<Named>,
}

#[derive(Deserialize)]
struct Named {
    name: Option<String>,
}

/// The settings uv reads beside a workspace's manifest, where they are.
const SETTINGS: [&str; 2] = [".python-version", "uv.toml"];

impl Plugin for UvPlugin {
    fn describe(&self) -> Description {
        Description {
            name: "uv".into(),
            interests: vec!["**/pyproject.toml".into(), "!**/.venv/**".into()],
            ..Default::default()
        }
    }

    fn analyze(&self, repo: &Repository, root: &str) -> Result<Analysis, Error> {
        let path = join(root, "pyproject.toml");
        let Some(manifest) = repo.toml::<Manifest>(&path)?.map(|document| document.value) else {
            return Ok(Analysis::default());
        };
        let Some(members) = crate::lock::members(repo, root)? else {
            return served_above(repo, root, &path, manifest.project.is_some());
        };
        repo.pinned("uv", &path)?;
        repo.pinned("python", &path)?;
        let patterns: Vec<&str> = SETTINGS.to_vec();
        let mut present: Vec<String> = repo
            .glob(root, &patterns)?
            .iter()
            .filter_map(|file| beneath(root, file).map(String::from))
            .collect();
        present.sort();
        // A workspace's root that is no project of its own is named by its
        // directory, as Nx names a project with no name.
        let name = frontseat_plugin::repository::named(
            root,
            manifest
                .project
                .as_ref()
                .and_then(|project| project.name.as_deref())
                .filter(|name| !name.trim().is_empty()),
        );
        let project = Project {
            root: root.into(),
            name: name.clone(),
            kind: "uv-workspace".into(),
            manifest: path,
            provides: vec![Provision {
                coordinate: Some(Coordinate {
                    ecosystem: "python-install".into(),
                    name,
                }),
                artifacts: vec![OutputRef {
                    action: crate::actions::INSTALL.into(),
                    output: crate::actions::INSTALLED.into(),
                }],
                ..Default::default()
            }],
            actions: crate::actions::of(crate::actions::read(&present, &members)),
            ..Default::default()
        };
        Ok(Analysis {
            projects: vec![project],
            ..Default::default()
        })
    }
}

/// A manifest with no `uv.lock` beside it: a project of the workspace
/// whose lock is the nearest above that names it, which is that
/// workspace's to install; else, where it is a project, one no lock
/// serves, which uv cannot install as locked; else no project at all, a
/// `pyproject.toml` that only configures tools.
fn served_above(
    repo: &Repository,
    root: &str,
    path: &str,
    project: bool,
) -> Result<Analysis, Error> {
    let mut above = root;
    while !above.is_empty() {
        above = above.rsplit_once('/').map_or("", |(parent, _)| parent);
        let Some(members) = crate::lock::members(repo, above)? else {
            continue;
        };
        let directory = beneath(above, root).unwrap_or(root);
        if members.iter().any(|member| member.directory == directory) {
            return Ok(Analysis::default());
        }
        break;
    }
    if !project {
        return Ok(Analysis::default());
    }
    Err(Error::invalid(
        "invalid-lock",
        path,
        "no uv.lock serves this project: none is beside it, and the nearest above does not name it",
        "Run `uv lock` where the project is, or make it a member of the workspace above.",
    ))
}

#[cfg(test)]
mod tests {
    use frontseat_plugin::prelude::*;
    use frontseat_plugin_test::{fetch_and_install, said, sources, Files, TestHost, TestPlugin};

    const ROOT: &str = "[project]\nname = \"app\"\nversion = \"0.1.0\"\ndependencies = [\"lib\", \"idna==3.10\"]\n\n[tool.uv.sources]\nlib = { workspace = true }\n\n[tool.uv.workspace]\nmembers = [\"packages/*\"]\n";
    const LIB: &str = "[project]\nname = \"lib\"\nversion = \"0.1.0\"\n";

    fn workspace() -> Files {
        Files::new()
            .with("py/pyproject.toml", ROOT)
            .with("py/uv.lock", crate::lock::tests::LOCK)
            .with("py/.python-version", "3.13\n")
            .with("py/packages/lib/pyproject.toml", LIB)
    }

    /// What the plugin answers of these roots, uv and Python pinned.
    fn analyzed(
        files: Files,
        roots: &[&str],
    ) -> frontseat_plugin_test::Answer<frontseat_plugin::AnalyzeResponse> {
        TestPlugin::new(crate::served()).analyze_pinning(
            files,
            &[("uv", "0.13.10"), ("python", "3.13.18")],
            roots,
        )
    }

    /// A workspace is one project at its lock, which fetches with uv's own
    /// sync and installs offline from what the fetch kept, held to the
    /// lock and to the pinned Python, reading the manifest, the lock, the
    /// settings beside them and each project of the workspace: the whole
    /// directory of one uv builds. A member is no project of its own.
    #[test]
    fn a_workspace_is_fetched_and_installed_offline_at_its_lock() {
        let projects = analyzed(workspace(), &["py", "py/packages/lib"]).projects();
        assert_eq!(projects.len(), 1, "{projects:?}");
        let project = &projects[0];
        assert_eq!(said(project), ("py", "app", "uv-workspace"));
        let provided = &project.provides[0];
        assert_eq!(
            provided
                .coordinate
                .as_ref()
                .map(|c| (c.ecosystem.as_str(), c.name.as_str())),
            Some(("python-install", "app"))
        );
        assert_eq!(provided.artifacts[0].output, ".venv/");
        let (fetch, install) = fetch_and_install(project);
        assert_eq!(
            fetch.command.as_ref().unwrap().arguments,
            [
                "uv",
                "sync",
                "--locked",
                "--all-packages",
                "--python",
                "python",
                "--no-python-downloads"
            ]
        );
        // uv is started by the pinned Python, which copies the handed cache
        // into the action's own temporary directory and runs uv over it.
        let arguments = &install.command.as_ref().unwrap().arguments;
        assert_eq!(arguments[..2], ["python", "-c"]);
        assert!(arguments[2].contains("--cache-dir"), "{arguments:?}");
        assert_eq!(
            arguments[3..],
            [
                "uv",
                "sync",
                "--locked",
                "--all-packages",
                "--offline",
                "--python",
                "python",
                "--no-python-downloads"
            ]
        );
        let read = [
            "pyproject.toml",
            "uv.lock",
            ".python-version",
            "pyproject.toml",
            "packages/lib/**",
        ];
        // The root is virtual: only its manifest, read already.
        assert_eq!(sources(fetch), [read[0], read[1], read[2], read[4]]);
        assert_eq!(sources(install), sources(fetch));
        assert_eq!(fetch.tools, ["uv", "python"]);
        assert_eq!(install.outputs[0].path, ".venv/");
        assert!(!install.outputs[0].optional);
        assert!(fetch.command.as_ref().unwrap().environment.is_empty());
    }

    /// A workspace's root that is no project is named by its directory, as
    /// Nx names a project with no name, and the repository's root by `.`;
    /// the control is a root with a name, named by it.
    #[test]
    fn a_root_with_no_name_is_named_by_its_directory() {
        let nameless = workspace().with(
            "py/pyproject.toml",
            "[tool.uv.workspace]\nmembers = [\"packages/*\"]\n",
        );
        assert_eq!(analyzed(nameless, &["py"]).projects()[0].name, "py");
        let at_root = Files::new()
            .with(
                "pyproject.toml",
                "[tool.uv.workspace]\nmembers = [\"packages/*\"]\n",
            )
            .with("uv.lock", crate::lock::tests::LOCK)
            .with("packages/lib/pyproject.toml", LIB);
        assert_eq!(analyzed(at_root, &[""]).projects()[0].name, ".");
        assert_eq!(analyzed(workspace(), &["py"]).projects()[0].name, "app");
    }

    /// What the fetch cannot bring as the lock says is refused by name: a
    /// package of another index, of git, an address or a file, a project
    /// beyond the workspace's root; an archive with no sha256, a lock of
    /// another version and a project no lock serves are refused as
    /// invalid, and so are a package that says no source and an archive
    /// with no address; an unpinned uv or Python as unpinned. The control: a manifest that
    /// configures tools alone is no project, and the workspace is built.
    #[test]
    fn what_the_fetch_cannot_bring_is_refused_by_name() {
        let lock = crate::lock::tests::LOCK;
        let locked =
            |from: &str, to: &str| workspace().with("py/uv.lock", lock.replacen(from, to, 1));
        for (files, reason) in [
            (
                locked("https://pypi.org/simple", "https://example.com/simple"),
                "registry-not-served",
            ),
            (
                locked(
                    r#"{ registry = "https://pypi.org/simple" }"#,
                    r#"{ git = "https://github.com/kjd/idna?tag=v3.10" }"#,
                ),
                "resolution-not-served",
            ),
            (
                locked(
                    r#"{ editable = "packages/lib" }"#,
                    r#"{ editable = "../lib" }"#,
                ),
                "resolution-not-served",
            ),
            (
                locked(
                    r#"{ registry = "https://pypi.org/simple" }"#,
                    r#"{ url = "https://example.com/idna-3.10.tar.gz" }"#,
                ),
                "resolution-not-served",
            ),
            (
                locked(
                    r#"{ registry = "https://pypi.org/simple" }"#,
                    r#"{ path = "vendor/idna-3.10.tar.gz" }"#,
                ),
                "resolution-not-served",
            ),
            (
                locked(r#"{ registry = "https://pypi.org/simple" }"#, "{}"),
                "invalid-lock",
            ),
            (
                locked(
                    r#"{ url = "https://files.pythonhosted.org/packages/76/"#,
                    r#"{ at = "https://files.pythonhosted.org/packages/76/"#,
                ),
                "invalid-lock",
            ),
            (
                locked("hash = \"sha256:946d", "hash = \"md5:946d"),
                "invalid-lock",
            ),
            (locked("version = 1\n", "version = 2\n"), "invalid-lock"),
            (Files::new().with("py/pyproject.toml", LIB), "invalid-lock"),
        ] {
            let refused = analyzed(files, &["py"]).refused(reason);
            assert!(!refused.message.contains("example.com"), "{refused:?}");
        }
        let plugin = TestPlugin::new(crate::served());
        plugin
            .analyze(
                &TestHost::new(workspace()),
                &plugin
                    .context(Profile::Development)
                    .tool("python", "3.13.18"),
                &["py"],
            )
            .refused("unpinned-tool");
        plugin
            .analyze(
                &TestHost::new(workspace()),
                &plugin.context(Profile::Development).tool("uv", "0.13.10"),
                &["py"],
            )
            .refused("unpinned-tool");
        assert!(analyzed(
            Files::new().with("py/pyproject.toml", "[tool.ruff]\n"),
            &["py"]
        )
        .projects()
        .is_empty());
        // A project beside a workspace that does not name it is refused;
        // one it names is its member, and no project.
        let beside = workspace().with("py/tools/x/pyproject.toml", "[project]\nname = \"x\"\n");
        analyzed(beside, &["py/tools/x"]).refused("invalid-lock");
        assert!(analyzed(workspace(), &["py/packages/lib"])
            .projects()
            .is_empty());
    }
}
