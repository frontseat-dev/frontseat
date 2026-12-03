use crate::manifest::Manifest;
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{beneath, join, literal};
use frontseat_plugin::tool_version::Release;

pub(crate) struct UvPlugin;

/// The settings uv reads beside a workspace's manifest, where they are.
const SETTINGS: [&str; 2] = [".python-version", "uv.toml"];

impl Plugin for UvPlugin {
    fn describe(&self) -> Description {
        Description {
            name: "uv".into(),
            interests: vec![
                "**/pyproject.toml".into(),
                "!**/.venv/**".into(),
                "!**/node_modules/**".into(),
            ],
            ..Default::default()
        }
    }

    fn analyze(&self, repo: &Repository, root: &str) -> Result<Analysis, Error> {
        let path = join(root, "pyproject.toml");
        let Some(manifest) = repo.toml::<Manifest>(&path)?.map(|document| document.value) else {
            return Ok(Analysis::default());
        };
        // A manifest with no `uv.lock` beside it is a member of a workspace
        // above, which is that workspace's to install, or no project of
        // uv's at all: one another tool builds, a fixture, a member a
        // workspace excludes. It is left alone, as uv leaves it.
        let Some(crate::lock::Locked {
            members,
            wheels,
            by_path,
            constraints,
        }) = crate::lock::read(repo, root)?
        else {
            return Ok(Analysis::default());
        };
        repo.pinned("uv", &path)?;
        repo.pinned("python", &path)?;
        // Where the workspace depends by path on a project that is no
        // member of it, the fetch leaves it out by `--no-install-local`, and
        // a uv before that, which would build it as it fetches, is refused,
        // as is a pin that says no one release, which may be either.
        if by_path {
            let help = "Pin uv at an exact version, 0.8.14 or later, in mise.toml, or lock it with `mise lock`.";
            match repo.exact_version("uv").and_then(Release::exact) {
                None => {
                    return Err(Error::invalid(
                        "inexact-uv",
                        &path,
                        "the workspace depends by path on a project that is no member of it, and the repository pins uv by no exact version, in mise.toml or in mise.lock, which may be one before 0.8.14 that cannot leave that project out of the fetch",
                        help,
                    ))
                }
                Some(release) if !leaves_out_local(release) => {
                    return Err(Error::invalid(
                        "unsupported-uv",
                        &path,
                        "the workspace depends by path on a project that is no member of it, which a uv before 0.8.14 cannot leave out of the fetch",
                        help,
                    ))
                }
                Some(_) => {}
            }
        }
        // One look finds the settings beside the manifest and the
        // `setup.py`s and `setup.cfg`s of the projects uv builds.
        let setups: Vec<String> = members
            .iter()
            .filter(|member| member.built)
            .flat_map(|member| {
                ["setup.py", "setup.cfg"].map(|file| join(&literal(&member.directory), file))
            })
            .collect();
        let patterns: Vec<&str> = SETTINGS
            .into_iter()
            .chain(setups.iter().map(String::as_str))
            .collect();
        let (mut present, setups): (Vec<String>, Vec<String>) = repo
            .glob(root, &patterns)?
            .into_iter()
            .partition(|file| beneath(root, file).is_some_and(|file| SETTINGS.contains(&file)));
        for file in &mut present {
            *file = beneath(root, file).unwrap_or(file).to_string();
        }
        present.sort();
        let configured = present.iter().any(|file| file == "uv.toml");
        let held = crate::manifest::held(repo, root, &manifest, configured, &setups, &members)?;
        // A workspace's root that is no project of its own is named by its
        // directory, as Nx names a project with no name.
        let name = frontseat_plugin::python::workspace(
            root,
            manifest
                .project
                .as_ref()
                .and_then(|project| project.name.as_deref()),
        );
        let project = Project {
            root: root.into(),
            name: name.clone(),
            kind: "uv-workspace".into(),
            manifest: path,
            provides: vec![Provision {
                coordinate: Some(frontseat_plugin::python::installation(&name)),
                artifacts: vec![OutputRef {
                    action: crate::actions::INSTALL.into(),
                    output: crate::actions::INSTALLED.into(),
                }],
                ..Default::default()
            }],
            actions: crate::actions::of(
                crate::actions::read(&present, &wheels, &members, &held.beyond),
                &held.building,
                &held.resolving,
                &constraints,
                by_path,
            ),
            ..Default::default()
        };
        Ok(Analysis {
            projects: vec![project],
            ..Default::default()
        })
    }
}

/// Whether a uv of a release has `--no-install-local`, which leaves out
/// of a sync every package it takes from a path: 0.8.14 and later
/// (astral-sh/uv#15328). A pre-release comes before its release.
fn leaves_out_local(release: Release) -> bool {
    release.at_least(0, 8, 14)
}

#[cfg(test)]
mod tests {
    use frontseat_plugin::prelude::*;
    use frontseat_plugin_test::{
        fetch_and_install, named, said, sources, Files, TestHost, TestPlugin,
    };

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
        analyzed_by("0.13.10", files, roots)
    }

    /// What the plugin answers of these roots, the uv given and Python
    /// pinned.
    fn analyzed_by(
        uv: &str,
        files: Files,
        roots: &[&str],
    ) -> frontseat_plugin_test::Answer<frontseat_plugin::AnalyzeResponse> {
        TestPlugin::new(crate::served()).analyze_pinning(
            files,
            &[("uv", uv), ("python", "3.13.18")],
            roots,
        )
    }

    /// A project the workspace depends on by path, which is no member of
    /// it, which `--no-install-workspace` leaves in, is left out of the
    /// fetch by uv's `--no-install-local`: the fetch builds nothing of
    /// the checkout, and reads its manifest alone. The install builds it,
    /// reading its whole directory. A uv before 0.8.14, which has no
    /// `--no-install-local`, a pre-release of 0.8.14 among them, is refused
    /// by name, and so is a pin of no one release (`0.8`, `latest`); its
    /// control, a workspace of members alone, is fetched with it as it
    /// was. A lock that names no
    /// member is of its root's project alone.
    #[test]
    fn a_path_dependency_is_built_by_the_install_and_not_the_fetch() {
        let lock = crate::lock::tests::LOCK.replace(
            "source = { editable = \"packages/lib\" }\n",
            "source = { editable = \"packages/lib\" }\n\n[[package]]\nname = \"vendored\"\nversion = \"0.1.0\"\nsource = { editable = \"vendored\" }\n",
        );
        let files = || {
            workspace().with("py/uv.lock", lock.clone()).with(
                "py/vendored/pyproject.toml",
                "[project]\nname = \"vendored\"\nversion = \"0.1.0\"\n",
            )
        };
        let projects = analyzed(files(), &["py"]).projects();
        let (fetch, install) = fetch_and_install(&projects[0]);
        assert_eq!(
            fetched_last(fetch),
            [
                "--no-python-downloads",
                "--no-install-workspace",
                "--no-install-local"
            ]
        );
        assert!(sources(fetch).contains(&"vendored/pyproject.toml"));
        assert!(!sources(fetch).contains(&"vendored/**"));
        assert!(sources(install).contains(&"vendored/**"));
        for (uv, reason) in [
            ("0.8.13", "unsupported-uv"),
            ("0.8.14rc1", "unsupported-uv"),
            ("0.8.14-rc.1", "unsupported-uv"),
            ("0.8", "inexact-uv"),
            ("latest", "inexact-uv"),
        ] {
            let refused = analyzed_by(uv, files(), &["py"]).refused(reason);
            assert!(refused.help.contains("0.8.14"), "{refused:?}");
            // What was pinned is not repeated: a refusal says the same of
            // every pin it refuses.
            let other = if reason == "inexact-uv" { "*" } else { "0.0.1" };
            let said = analyzed_by(other, files(), &["py"]).refused(reason);
            assert_eq!(refused.message, said.message);
        }
        for uv in ["0.8.14", "0.9.0rc1", "0.8.14+local"] {
            let projects = analyzed_by(uv, files(), &["py"]).projects();
            assert_eq!(
                fetched_last(fetch_and_install(&projects[0]).0)[2],
                "--no-install-local",
                "{uv}"
            );
        }
        // A pin that selects uv by less than one release is held to the
        // release mise.lock resolves it to, which a worker runs: refused
        // only where neither names one; the control, locked at one that
        // leaves the project out, is fetched so.
        let plugin = TestPlugin::new(crate::served());
        let locked = |locked: &str| {
            let context = plugin
                .context(Profile::Development)
                .tool("python", "3.13.18")
                .tool("uv", "0.8")
                .locked("uv", locked);
            plugin.analyze(&TestHost::new(files()), &context, &["py"])
        };
        locked("0.8").refused("inexact-uv");
        locked("0.8.13").refused("unsupported-uv");
        let projects = locked("0.8.14").projects();
        assert_eq!(
            fetched_last(fetch_and_install(&projects[0]).0)[2],
            "--no-install-local"
        );
        for uv in ["0.8.13", "0.8", "latest"] {
            let projects = analyzed_by(uv, workspace(), &["py"]).projects();
            assert_eq!(
                fetched_last(fetch_and_install(&projects[0]).0),
                ["python", "--no-python-downloads", "--no-install-workspace"],
                "{uv}"
            );
        }
        let alone = crate::lock::tests::LOCK.replace(
            "[manifest]\nmembers = [\n    \"app\",\n    \"lib\",\n]\n\n",
            "",
        );
        let projects = analyzed(workspace().with("py/uv.lock", alone), &["py"]).projects();
        assert_eq!(
            fetched_last(fetch_and_install(&projects[0]).0)[2],
            "--no-install-local"
        );
    }

    /// A lock may take one name from PyPI under one marker and from a path
    /// under another. The fetch leaves out what uv takes from the path, by
    /// its source and not its name, so the package of PyPI is fetched.
    #[test]
    fn a_name_taken_from_pypi_and_from_a_path_is_fetched_from_pypi() {
        let lock = crate::lock::tests::LOCK.replace(
            "source = { editable = \"packages/lib\" }\n",
            "source = { editable = \"packages/lib\" }\n\n[[package]]\nname = \"idna\"\nversion = \"3.10\"\nsource = { editable = \"localidna\" }\n",
        );
        let files = workspace().with("py/uv.lock", lock).with(
            "py/localidna/pyproject.toml",
            "[project]\nname = \"idna\"\nversion = \"3.10\"\n",
        );
        let projects = analyzed(files, &["py"]).projects();
        let arguments = &fetch_and_install(&projects[0])
            .0
            .command
            .as_ref()
            .unwrap()
            .arguments;
        assert!(
            arguments.iter().any(|a| a == "--no-install-local"),
            "{arguments:?}"
        );
        assert!(
            !arguments.iter().any(|a| a.contains("idna")),
            "{arguments:?}"
        );
    }

    /// The last three arguments of the fetch's command.
    fn fetched_last(fetch: &Action) -> Vec<&str> {
        let arguments = &fetch.command.as_ref().unwrap().arguments;
        arguments[arguments.len() - 3..]
            .iter()
            .map(String::as_str)
            .collect()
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
        // What lib is built with, setuptools, as PEP 517 says, since it
        // names none, is resolved by uv into a record of each requirement
        // at one version with its files' sha256, reading no file; the fetch
        // reads the record, brings what it names into the cache checked, and syncs
        // what the lock names of PyPI, and none of the workspace's own
        // projects.
        let resolve = named(&project.actions, "fetch/build");
        assert!(resolve.is_fetch());
        let arguments = &resolve.command.as_ref().unwrap().arguments;
        assert_eq!(arguments[..2], ["python", "-c"]);
        assert_eq!(
            arguments[3..],
            [
                ".frontseat-uv/records/",
                "uv",
                "pip",
                "compile",
                "--no-config",
                "--default-index=https://pypi.org/simple",
                "--python",
                "python",
                "--no-python-downloads",
                "--generate-hashes",
                "--no-header",
                "--no-annotate",
                "--",
                "--",
                "setuptools>=40.8.0"
            ]
        );
        assert!(resolve.inputs.is_empty(), "{:?}", resolve.inputs);
        assert_eq!(
            resolve.outputs,
            [Output::required(".frontseat-uv/records/")]
        );
        assert_eq!(resolve.tools, ["uv", "python"]);
        let arguments = &fetch.command.as_ref().unwrap().arguments;
        assert_eq!(arguments[..2], ["python", "-c"]);
        assert_eq!(
            arguments[3..],
            [
                ".frontseat-uv/records/",
                ".frontseat-uv/checked",
                "uv",
                "pip",
                "install",
                "--no-config",
                "--default-index=https://pypi.org/simple",
                "--python",
                "python",
                "--no-python-downloads",
                "--require-hashes",
                "--",
                "uv",
                "sync",
                "--locked",
                "--all-packages",
                "--python",
                "python",
                "--no-python-downloads",
                "--no-install-workspace"
            ]
        );
        assert!(fetch.inputs.contains(&Input::output("fetch/build")));
        assert_eq!(
            project
                .actions
                .iter()
                .map(|a| a.name.as_str())
                .collect::<Vec<_>>(),
            ["fetch/build", "fetch/packages", "install"]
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
                "--python",
                "python",
                "--no-python-downloads",
                "--offline",
                "--no-editable"
            ]
        );
        // The fetch reads the manifests, the lock and the settings, and
        // nothing of a project's sources; the install reads those too.
        assert_eq!(
            sources(fetch),
            [
                "pyproject.toml",
                "uv.lock",
                ".python-version",
                "packages/lib/pyproject.toml"
            ]
        );
        assert_eq!(
            sources(install),
            [
                "pyproject.toml",
                "uv.lock",
                ".python-version",
                "packages/lib/**"
            ]
        );
        assert_eq!(fetch.tools, ["uv", "python"]);
        assert_eq!(install.outputs[0].path, ".venv/");
        assert!(!install.outputs[0].optional);
        assert!(fetch.command.as_ref().unwrap().environment.is_empty());
    }

    /// A project whose directory holds what a pattern reads (`[`, `*`) is
    /// given by its name, and so is its setup.py: each matches that
    /// directory alone, and no other beside it.
    #[test]
    fn a_projects_directory_is_given_by_its_name_and_not_as_a_pattern() {
        let files = workspace()
            .with(
                "py/uv.lock",
                crate::lock::tests::LOCK.replace("packages/lib", "packages/l[i]b*"),
            )
            .with("py/packages/l[i]b*/pyproject.toml", LIB)
            .with(
                "py/packages/l[i]b*/setup.py",
                "setup(setup_requires=[\"x\"])\n",
            );
        let answer = analyzed(files.clone(), &["py"]);
        answer.refused("setup-requires-not-served");
        let files = files.with("py/packages/l[i]b*/setup.py", "setup()\n");
        let project = &analyzed(files, &["py"]).projects()[0];
        let (fetch, install) = fetch_and_install(project);
        assert!(
            sources(fetch).contains(&"packages/l\\[i\\]b\\*/pyproject.toml"),
            "{fetch:?}"
        );
        assert!(
            sources(install).contains(&"packages/l\\[i\\]b\\*/**"),
            "{install:?}"
        );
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
    /// beyond the workspace's root; an archive with no sha256 and a lock
    /// of another version are refused as invalid, and so are a package that says no source and an archive
    /// with no address; an unpinned uv or Python as unpinned. The control:
    /// a manifest that configures tools alone is no project, and the
    /// workspace is built.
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
            // uv reads a source of two keys as git, its first; the
            // plugin would have read an editable project.
            (
                locked(
                    r#"{ editable = "packages/lib" }"#,
                    r#"{ editable = "packages/lib", git = "https://example.com/lib" }"#,
                ),
                "invalid-lock",
            ),
            // A package's name is not repeated where it is no name.
            (
                workspace().with(
                    "py/uv.lock",
                    lock.replacen("\nname = \"idna\"\n", "\nname = \"idna example.com\"\n", 1)
                        .replacen(
                            r#"{ registry = "https://pypi.org/simple" }"#,
                            r#"{ git = "https://github.com/kjd/idna" }"#,
                            1,
                        ),
                ),
                "resolution-not-served",
            ),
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
        // A project the workspace names is its member, and no project.
        assert!(analyzed(workspace(), &["py/packages/lib"])
            .projects()
            .is_empty());
    }

    /// A wheel beneath the workspace's root that a project depends on by
    /// path, its sha256 in the lock, is given to the fetch and the install,
    /// which each check it by that. One beyond the root and an sdist, which
    /// uv would build as it fetches, are refused by name, and so is a wheel
    /// the lock holds no sha256 of.
    #[test]
    fn a_wheel_of_the_workspace_is_given_to_the_actions_that_check_it() {
        let wheel = r#"[[package]]
name = "thing"
version = "1.0.0"
source = { path = "vendor/thing-1.0.0-py3-none-any.whl" }
wheels = [
    { filename = "thing-1.0.0-py3-none-any.whl", hash = "sha256:0ad069606dd2c22aa4f51596ab4a0050cf18d15ad08b77c072a4d13f437f613c" },
]
"#;
        let locked = |package: &str| {
            workspace().with(
                "py/uv.lock",
                format!("{}\n{package}", crate::lock::tests::LOCK),
            )
        };
        let project = &analyzed(locked(wheel), &["py"]).projects()[0];
        let (fetch, install) = fetch_and_install(project);
        for action in [fetch, install] {
            assert!(
                sources(action).contains(&"vendor/thing-1.0.0-py3-none-any.whl"),
                "{action:?}"
            );
        }
        for (from, to, reason) in [
            (
                "path = \"vendor/",
                "path = \"../example.com/",
                "resolution-not-served",
            ),
            (
                "wheels = [",
                "sdist = { hash = \"sha256:2eafd351f28b9a2aedd4743135706569958a86084fad0ca1a7933ea06c4907b5\" }\nwheels = [",
                "resolution-not-served",
            ),
            ("hash = \"sha256:0ad0", "hash = \"md5:0ad0", "invalid-lock"),
            (
                "{ filename",
                "{ url = \"https://example.com/thing.whl\", filename",
                "invalid-lock",
            ),
        ] {
            let refused = analyzed(locked(&wheel.replacen(from, to, 1)), &["py"]).refused(reason);
            assert!(!refused.message.contains("example.com"), "{refused:?}");
        }
    }

    /// A `pyproject.toml` no uv lock claims is not uv's, and is left alone
    /// rather than refused: gyp's beneath node_modules, a project another
    /// tool builds beside the workspace, a fixture, a member the workspace
    /// excludes and one in a virtual environment not named `.venv`. The
    /// control: the workspace beside them is built.
    #[test]
    fn a_pyproject_no_uv_lock_claims_is_left_alone() {
        let project = "[project]\nname = \"x\"\nversion = \"0.1.0\"\n";
        let excluding = ROOT.replace(
            "members = [\"packages/*\"]",
            "members = [\"packages/*\"]\nexclude = [\"packages/old\"]",
        );
        let files = workspace()
            .with("py/pyproject.toml", excluding)
            .with("py/node_modules/node-gyp/gyp/pyproject.toml", project)
            .with(
                "py/tools/poetry/pyproject.toml",
                "[tool.poetry]\nname = \"x\"\n\n[project]\nname = \"x\"\n",
            )
            .with("py/tests/fixtures/one/pyproject.toml", project)
            .with("py/packages/old/pyproject.toml", project)
            .with("py/venv/lib/x/pyproject.toml", project);
        let roots = [
            "py/node_modules/node-gyp/gyp",
            "py/tools/poetry",
            "py/tests/fixtures/one",
            "py/packages/old",
            "py/venv/lib/x",
        ];
        for root in roots {
            assert!(
                analyzed(files.clone(), &[root]).projects().is_empty(),
                "{root}"
            );
        }
        assert_eq!(analyzed(files, &["py"]).projects().len(), 1);
        let interests = TestPlugin::new(crate::served()).describe().interests;
        assert!(
            interests.iter().any(|i| i == "!**/node_modules/**"),
            "{interests:?}"
        );
    }

    /// What the checkout names that the networked fetch would reach is
    /// refused by name before uv sees it, and the refusal never repeats
    /// it: an index of uv's settings, at the root, in uv.toml or in a
    /// member; a source of git, an address or an index; a build
    /// requirement of an address; an archive the lock locks from a host
    /// other than PyPI's files, or over another scheme. The control: a
    /// source of the workspace, a build requirement of PyPI and an archive
    /// of PyPI's files are built.
    #[test]
    fn what_the_fetch_would_reach_beyond_pypi_is_refused_by_name() {
        let lib =
            |more: &str| workspace().with("py/packages/lib/pyproject.toml", format!("{LIB}{more}"));
        let rooted = |more: &str| workspace().with("py/pyproject.toml", format!("{ROOT}{more}"));
        let locked = |from: &str, to: &str| {
            workspace().with("py/uv.lock", crate::lock::tests::LOCK.replacen(from, to, 1))
        };
        let wheel = "https://files.pythonhosted.org/packages/76/";
        for (files, reason) in [
            (rooted("\n[tool.uv]\nindex-url = \"https://example.com/simple\"\n"), "registry-not-served"),
            (rooted("\n[[tool.uv.index]]\nurl = \"https://example.com/simple\"\n"), "registry-not-served"),
            (workspace().with("py/uv.toml", "find-links = [\"https://example.com/w\"]\n"), "registry-not-served"),
            (lib("\n[tool.uv]\nextra-index-url = [\"https://example.com/simple\"]\n"), "registry-not-served"),
            (rooted("idna = { index = \"example\" }\n").with("py/pyproject.toml", ROOT.replace("lib = { workspace = true }", "lib = { workspace = true }\nidna = { index = \"example\" }")), "registry-not-served"),
            (lib("\n[tool.uv.sources]\nidna = { git = \"https://example.com/idna\" }\n"), "resolution-not-served"),
            (workspace().with("py/pyproject.toml", ROOT.replace("lib = { workspace = true }", "lib = { workspace = true }\nidna = { url = \"https://example.com/idna.whl\" }")), "resolution-not-served"),
            (lib("\n[build-system]\nrequires = [\"hatchling @ https://example.com/h.whl\"]\nbuild-backend = \"hatchling.build\"\n"), "resolution-not-served"),
            (rooted("\n[tool.uv.extra-build-dependencies]\nlib = [\"x @ https://example.com/x.whl\"]\n"), "resolution-not-served"),
            (locked(wheel, "http://files.pythonhosted.org/packages/76/"), "registry-not-served"),
            (locked(wheel, "file:///tmp/example.com/"), "registry-not-served"),
            (locked(wheel, "https://example.com/packages/76/"), "registry-not-served"),
            (rooted("\n[tool.uv]\ncache-dir = \"/tmp/example\"\n"), "settings-not-served"),
            (workspace().with("py/uv.toml", "cache-dir = \"/tmp/example\"\n"), "settings-not-served"),
            (rooted("\n[tool.uv.extra-build-variables]\nlib = { EXAMPLE = \"1\" }\n"), "settings-not-served"),
            (rooted("\n[tool.uv.extra-build-dependencies]\nlib = [{ requirement = \"example\", match-runtime = true }]\n"), "resolution-not-served"),
        ] {
            let refused = analyzed(files, &["py"]).refused(reason);
            assert!(!refused.message.contains("example"), "{refused:?}");
        }
        let control = lib("\n[build-system]\nrequires = [\"hatchling>=1.27\"]\nbuild-backend = \"hatchling.build\"\n")
            .with("py/uv.toml", "no-cache = false\n");
        analyzed(control, &["py"]).answered();
    }

    /// A project uv builds is given the files its manifest names beyond
    /// its directory, beneath the workspace's root; one beyond that root,
    /// and a version read from version control, which no action is given,
    /// are refused by name. The control: the files beneath the project's
    /// own directory add nothing, and a dynamic version a backend reads
    /// from a file is built.
    #[test]
    fn a_built_project_is_given_the_files_it_names_beyond_its_directory() {
        let lib = |more: &str| {
            workspace().with(
                "py/packages/lib/pyproject.toml",
                LIB.replace("version = \"0.1.0\"\n", more),
            )
        };
        let named = lib("version = \"0.1.0\"\nreadme = \"../../README.md\"\nlicense = { file = \"../../LICENSE\" }\nlicense-files = [\"../../NOTICE*\"]\n");
        let project = &analyzed(named, &["py"]).projects()[0];
        let (fetch, install) = fetch_and_install(project);
        for file in ["README.md", "LICENSE", "NOTICE*"] {
            assert!(sources(install).contains(&file), "{file} in {install:?}");
            assert!(!sources(fetch).contains(&file), "{file} in {fetch:?}");
        }
        // Hatch's table of license files is read as its paths and globs,
        // a name is a name and not a pattern, and a license of SPDX's is
        // no file.
        let tabled = lib("version = \"0.1.0\"\nreadme = \"../../READ[ME].md\"\nlicense = \"MIT\"\nlicense-files = { paths = [\"../../COPYING\"], globs = [\"../../AUTHORS*\"] }\n");
        let projects = analyzed(tabled, &["py"]).projects();
        let installed = sources(fetch_and_install(&projects[0]).1);
        for file in ["READ\\[ME\\].md", "COPYING", "AUTHORS*"] {
            assert!(installed.contains(&file), "{file} in {installed:?}");
        }
        assert!(!installed.contains(&"packages/lib/MIT"), "{installed:?}");
        // A readme that is the workspace's root or a directory is refused.
        for readme in ["../..", "../../docs/"] {
            analyzed(
                lib(&format!("version = \"0.1.0\"\nreadme = \"{readme}\"\n")),
                &["py"],
            )
            .refused("invalid-manifest");
        }
        let own = lib(
            "version = \"0.1.0\"\nreadme = \"README.md\"\nlicense = { file = \"./LICENSE\" }\n",
        );
        let project = &analyzed(own, &["py"]).projects()[0];
        assert_eq!(sources(fetch_and_install(project).1).len(), 4);
        analyzed(
            lib("version = \"0.1.0\"\nreadme = \"../../../README.md\"\n"),
            &["py"],
        )
        .refused("files-beyond-workspace-not-served");
        let backend = |requires: &str| {
            lib(&format!("dynamic = [\"version\"]\n\n[build-system]\nrequires = [{requires}]\nbuild-backend = \"hatchling.build\"\n"))
        };
        for scm in [
            "\"hatchling\", \"hatch-vcs\"",
            "\"setuptools>=64\", \"setuptools_scm[toml]>=8\"",
        ] {
            analyzed(backend(scm), &["py"]).refused("version-control-not-served");
        }
        // pdm-backend reads it from version control where its version's
        // source says so; the control: a version pdm-backend reads from a
        // file.
        let pdm = |source: &str| {
            lib(&format!("dynamic = [\"version\"]\n\n[build-system]\nrequires = [\"pdm-backend\"]\nbuild-backend = \"pdm.backend\"\n\n[tool.pdm.version]\nsource = \"{source}\"\n"))
        };
        analyzed(pdm("scm"), &["py"]).refused("version-control-not-served");
        analyzed(pdm("file"), &["py"]).answered();
        analyzed(backend("\"hatchling\""), &["py"]).answered();
    }

    /// The resolve records what the projects uv builds are built with,
    /// which the fetch brings: each one's `[build-system].requires` and
    /// what uv's settings add to them, once each, ranges as they are
    /// written, held to the build constraints the lock records. A `setup_requires`, which only a build
    /// reveals, is refused by name, in a `setup.py` or a `setup.cfg`, and
    /// so is a backend of the checkout's own (`backend-path`); the
    /// control: a `setup.py` that names none is built.
    #[test]
    fn the_fetch_brings_what_the_projects_are_built_with() {
        let backend = "\n[build-system]\nrequires = [\"hatchling>=1.27\", \"hatch-fancy-pypi-readme\"]\nbuild-backend = \"hatchling.build\"\n";
        let files = workspace()
            .with("py/packages/lib/pyproject.toml", format!("{LIB}{backend}"))
            .with(
                "py/pyproject.toml",
                format!("{ROOT}\n[tool.uv]\nbuild-constraint-dependencies = [\"hatchling<2\"]\n\n[tool.uv.extra-build-dependencies]\nlib = [\"hatchling>=1.27\"]\n"),
            )
            .with(
                "py/uv.lock",
                crate::lock::tests::LOCK.replace(
                    "[manifest]\n",
                    "[manifest]\nbuild-constraints = [{ name = \"hatchling\", specifier = \"<2\" }]\n",
                ),
            );
        let project = &analyzed(files.clone(), &["py"]).projects()[0];
        let arguments = &named(&project.actions, "fetch/build")
            .command
            .as_ref()
            .unwrap()
            .arguments;
        // Ranges are uv's to resolve: each requirement is given as it is
        // written, after the command, and the record holds what uv chose.
        let given = arguments.iter().position(|a| a == "--").unwrap();
        assert_eq!(
            arguments[given + 1..],
            [
                "hatchling<2",
                "--",
                "hatch-fancy-pypi-readme",
                "hatchling>=1.27"
            ]
        );
        // What is no requirement, which the resolve would read as an
        // option of its file or as more than one line, is refused by
        // name; the control, a requirement after white space, as PEP 508
        // allows one, is resolved.
        for written in [
            "--extra-index-url=https://example.invalid/simple",
            "-r other.txt",
            "six\n--find-links=x",
        ] {
            let requires = format!(
                "\n[build-system]\nrequires = [{written:?}]\nbuild-backend = \"hatchling.build\"\n"
            );
            let refused = analyzed(
                workspace().with("py/packages/lib/pyproject.toml", format!("{LIB}{requires}")),
                &["py"],
            )
            .refused("invalid-manifest");
            assert!(!refused.message.contains("example"), "{refused:?}");
        }
        analyzed(
            workspace().with(
                "py/packages/lib/pyproject.toml",
                format!("{LIB}\n[build-system]\nrequires = [\" hatchling\"]\nbuild-backend = \"hatchling.build\"\n"),
            ),
            &["py"],
        )
        .answered();
        // The control: a workspace of which uv builds no project resolves
        // nothing, and its fetch is the sync alone, reading no record.
        let virtual_ = workspace().with(
            "py/uv.lock",
            crate::lock::tests::LOCK.replace(
                "source = { editable = \"packages/lib\" }",
                "source = { virtual = \"packages/lib\" }",
            ),
        );
        let project = &analyzed(virtual_, &["py"]).projects()[0];
        assert_eq!(
            project
                .actions
                .iter()
                .map(|a| a.name.as_str())
                .collect::<Vec<_>>(),
            ["fetch/packages", "install"]
        );
        let (fetch, _) = fetch_and_install(project);
        assert_eq!(
            fetch.command.as_ref().unwrap().arguments[..2],
            ["uv", "sync"]
        );
        assert!(!fetch.inputs.contains(&Input::output("fetch/build")));
        for setup in ["setup.py", "setup.cfg"] {
            let refused = analyzed(
                files.clone().with(
                    &format!("py/packages/lib/{setup}"),
                    "from setuptools import setup\nsetup(setup_requires=[\"cffi\"])\n",
                ),
                &["py"],
            )
            .refused("setup-requires-not-served");
            assert!(!refused.message.contains("cffi"), "{refused:?}");
        }
        analyzed(
            files.clone().with(
                "py/packages/lib/pyproject.toml",
                format!("{LIB}{backend}backend-path = [\"_build\"]\n"),
            ),
            &["py"],
        )
        .refused("in-tree-backend-not-served");
        analyzed(
            files.with(
                "py/packages/lib/setup.py",
                "from setuptools import setup\nsetup()\n",
            ),
            &["py"],
        )
        .answered();
    }

    /// What uv's settings at the workspace's root say of how `uv sync`
    /// resolves build requirements is given to the resolve and the fetch
    /// as options, and nothing of `[tool.uv.pip]`, which `uv sync` does
    /// not read, is: they read no settings of their own. Where there is a
    /// uv.toml, uv reads it and not the manifest's `[tool.uv]`.
    #[test]
    fn the_resolve_is_given_what_the_sync_resolves_build_requirements_by() {
        let settings = "\n[tool.uv]\nexclude-newer = \"2026-10-20T00:00:00Z\"\nno-build-package = [\"lib\"]\nno-binary-package = [\"setuptools\"]\n\n[tool.uv.exclude-newer-package]\nsetuptools = \"1 week\"\nidna = false\n\n[tool.uv.pip]\nno-index = true\nno-emit-package = [\"setuptools\"]\nextra-index-url = [\"https://example.invalid/simple\"]\n";
        let given = [
            "--exclude-newer=2026-10-20T00:00:00Z",
            "--exclude-newer-package=idna=false",
            "--exclude-newer-package=setuptools=1 week",
            "--only-binary=lib",
            "--no-binary=setuptools",
        ];
        let options = |files: Files| {
            let projects = analyzed(files, &["py"]).projects();
            let project = &projects[0];
            [
                named(&project.actions, "fetch/build"),
                named(&project.actions, "fetch/packages"),
            ]
            .map(|action| {
                let arguments = &action.command.as_ref().unwrap().arguments;
                let at = arguments
                    .iter()
                    .position(|a| a == "--no-python-downloads")
                    .unwrap();
                let end = arguments
                    .iter()
                    .position(|a| a == "--generate-hashes" || a == "--require-hashes")
                    .unwrap();
                arguments[at + 1..end].to_vec()
            })
        };
        for found in options(workspace().with("py/pyproject.toml", format!("{ROOT}{settings}"))) {
            assert_eq!(found, given);
        }
        // uv.toml is read in the manifest's place, and an exclusion of
        // every build says so alone.
        let configured = workspace()
            .with("py/pyproject.toml", format!("{ROOT}{settings}"))
            .with("py/uv.toml", "no-build = true\nno-binary = true\n");
        for found in options(configured) {
            assert_eq!(found, ["--no-build"]);
        }
        // The control: settings that say none of it give nothing.
        for found in options(workspace()) {
            assert!(found.is_empty(), "{found:?}");
        }
    }

    /// A workspace whose root names an `other` project beside `lib`, each
    /// built, `other` by `requires` and holding `more` beside them.
    fn two_built(requires: &str, more: &str) -> Files {
        constrained(requires, more, "")
    }

    /// `two_built`, of a lock that records the build constraints written
    /// (`[manifest] build-constraints`), as uv writes them.
    fn constrained(requires: &str, more: &str, constraints: &str) -> Files {
        let recorded = match constraints {
            "" => String::new(),
            constraints => format!("build-constraints = [{constraints}]\n"),
        };
        let lock = crate::lock::tests::LOCK
            .replace("[manifest]\n", &format!("[manifest]\n{recorded}"))
            .replace("    \"lib\",\n]", "    \"lib\",\n    \"other\",\n]")
            .replace(
                "source = { editable = \"packages/lib\" }\n",
                "source = { editable = \"packages/lib\" }\n\n[[package]]\nname = \"other\"\nversion = \"0.1.0\"\nsource = { editable = \"packages/other\" }\n",
            );
        workspace().with("py/uv.lock", lock).with(
            "py/packages/other/pyproject.toml",
            format!("[project]\nname = \"other\"\nversion = \"0.1.0\"\n\n[build-system]\nrequires = {requires}\nbuild-backend = \"hatchling.build\"\n{more}"),
        )
    }

    /// The requirements the resolve is given, each project's apart.
    fn resolved(files: Files) -> Vec<Vec<String>> {
        given(files).1
    }

    /// The build constraints the resolve is given, and the requirements,
    /// each project's apart.
    fn given(files: Files) -> (Vec<String>, Vec<Vec<String>>) {
        let projects = analyzed(files, &["py"]).projects();
        let resolve = named(&projects[0].actions, "fetch/build");
        // Its command is all it reads: no file of the repository.
        assert!(sources(resolve).is_empty(), "{:?}", resolve.inputs);
        let arguments = &resolve.command.as_ref().unwrap().arguments;
        let given = arguments.iter().position(|a| a == "--").unwrap();
        let mut groups = arguments[given + 1..]
            .split(|a| a == "--")
            .map(<[String]>::to_vec);
        let constraints = groups.next().unwrap();
        (constraints, groups.collect())
    }

    /// Every build is held to the build constraints where `uv sync` takes
    /// them, the lock (`[manifest] build-constraints`), which uv records
    /// of the root's manifest whether a uv.toml is there or not; given to
    /// the resolve as constraints, and no requirement, so that one of a
    /// package no build requires is neither resolved nor fetched. A
    /// member's `build-constraint-dependencies` and a uv.toml's, which uv
    /// records nowhere and holds no build to, hold none; the control: the
    /// same constraint the lock records holds each.
    #[test]
    fn the_builds_are_held_to_the_build_constraints_the_lock_records() {
        let recorded = constrained(
            "[\"hatchling\"]",
            "",
            "{ name = \"hatchling\", specifier = \"<1.20\" }, { name = \"cffi\", specifier = \"<2\" }",
        )
        .with("py/uv.toml", "# settings of uv\n");
        assert_eq!(
            given(recorded),
            (
                vec!["cffi<2".to_string(), "hatchling<1.20".to_string()],
                vec![
                    vec!["hatchling".to_string()],
                    vec!["setuptools>=40.8.0".to_string()]
                ]
            )
        );
        let unrecorded = two_built(
            "[\"hatchling\"]",
            "\n[tool.uv]\nbuild-constraint-dependencies = [\"setuptools<60\"]\n",
        )
        .with(
            "py/uv.toml",
            "build-constraint-dependencies = [\"setuptools<60\"]\n",
        );
        assert_eq!(
            given(unrecorded),
            (
                vec![],
                vec![
                    vec!["hatchling".to_string()],
                    vec!["setuptools>=40.8.0".to_string()]
                ]
            )
        );
        let marked = constrained(
            "[\"hatchling\"]",
            "",
            "{ name = \"setuptools\", extras = [\"core\"], specifier = \"<60\", marker = \"python_full_version >= '3.12'\" }",
        );
        assert_eq!(
            given(marked).0,
            ["setuptools[core]<60 ; python_full_version >= '3.12'"]
        );
    }

    /// A build constraint the lock records with hashes, or of a source
    /// other than PyPI, is refused by name, each saying which; the
    /// control: the same constraint by its version alone is resolved. One
    /// uv does not write is refused as such, and nothing of what it holds
    /// is repeated.
    #[test]
    fn a_build_constraint_the_resolve_cannot_hold_is_refused() {
        let hashed = analyzed(
            constrained(
                "[\"hatchling\"]",
                "",
                "{ name = \"hatchling\", specifier = \"==1.19.1\", hashes = [\"sha256:0000000000000000000000000000000000000000000000000000000000000000\"] }",
            ),
            &["py"],
        )
        .refused("resolution-not-served");
        assert!(hashed.message.contains("hashes"), "{hashed:?}");
        let indexed = analyzed(
            constrained(
                "[\"hatchling\"]",
                "",
                "{ name = \"hatchling\", index = \"https://example.invalid/simple\" }",
            ),
            &["py"],
        )
        .refused("resolution-not-served");
        assert!(!indexed.message.contains("example"), "{indexed:?}");
        assert!(!indexed.message.contains("hashes"), "{indexed:?}");
        analyzed(
            constrained(
                "[\"hatchling\"]",
                "",
                "{ name = \"hatchling\", specifier = \"==1.19.1\" }",
            ),
            &["py"],
        )
        .answered();
        for written in [
            "{ name = \"hatchling\", specifier = \"<2\\n--index-url=https://example.invalid\" }",
            "{ name = \"--index-url\" }",
            "\"hatchling<2\"",
        ] {
            let refused = analyzed(constrained("[\"hatchling\"]", "", written), &["py"])
                .refused("invalid-lock");
            assert!(!refused.message.contains("example"), "{refused:?}");
        }
    }

    /// A build requirement uv takes from a path is built by the install
    /// where the lock holds uv builds a project from that directory, as one
    /// of a source of `workspace = true` is, and is no requirement of the
    /// resolve; a path is read from the directory of the manifest whose
    /// source names it. One of a path the lock holds no project of, or of a
    /// file, is refused by name.
    #[test]
    fn a_build_requirement_from_a_project_the_lock_builds_is_no_requirement() {
        for (requires, more, root) in [
            (
                "[\"hatchling\", \"lib\"]",
                "\n[tool.uv.sources]\nlib = { path = \"../lib\" }\n",
                ROOT.to_string(),
            ),
            (
                "[\"hatchling\", \"lib\"]",
                "",
                ROOT.replace(
                    "lib = { workspace = true }",
                    "lib = { path = \"packages/lib\" }",
                ),
            ),
        ] {
            assert_eq!(
                resolved(two_built(requires, more).with("py/pyproject.toml", root)),
                [vec!["hatchling"], vec!["setuptools>=40.8.0"]]
            );
        }
        for path in [
            "../near",
            "../lib/dist/lib-0.1.0-py3-none-any.whl",
            "../../../lib",
        ] {
            analyzed(
                two_built(
                    "[\"hatchling\", \"lib\"]",
                    &format!("\n[tool.uv.sources]\nlib = {{ path = \"{path}\" }}\n"),
                ),
                &["py"],
            )
            .refused("resolution-not-served");
        }
    }

    /// What uv's settings add to a build's requirements is the root's
    /// alone, as uv reads its settings: a member's
    /// `extra-build-dependencies` adds nothing; the control: the root's
    /// adds what it names.
    #[test]
    fn what_a_build_requires_is_added_by_the_roots_settings_alone() {
        let added = "\n[tool.uv.extra-build-dependencies]\nother = [\"cffi\"]\n";
        assert_eq!(
            resolved(two_built("[\"hatchling\"]", added)),
            [vec!["hatchling"], vec!["setuptools>=40.8.0"]]
        );
        assert_eq!(
            resolved(
                two_built("[\"hatchling\"]", "")
                    .with("py/pyproject.toml", format!("{ROOT}\n[tool.uv]{added}"))
            ),
            [vec!["cffi", "hatchling"], vec!["setuptools>=40.8.0"]]
        );
    }

    /// A name is matched as PEP 503 normalizes it, a run of `-`, `_` and
    /// `.` one `-`: a package `dependency-metadata` describes that a build
    /// requires, written otherwise, is refused all the same; the control:
    /// one no build requires is resolved.
    #[test]
    fn a_name_is_matched_as_pep_503_normalizes_it() {
        let described = |name: &str| {
            two_built("[\"hatchling\", \"zope__interface\"]", "").with(
                "py/pyproject.toml",
                format!("{ROOT}\n[[tool.uv.dependency-metadata]]\nname = \"{name}\"\nversion = \"1.0\"\n"),
            )
        };
        analyzed(described("Zope.Interface"), &["py"]).refused("settings-not-served");
        analyzed(described("zope-interfaces"), &["py"]).answered();
    }

    /// The resolve reads no file: its command says all it resolves. Each
    /// project's build requirements are resolved apart, as uv gives each
    /// project a build environment of its own, so that backends that
    /// conflict across projects are each resolved, and projects built with
    /// the same are resolved once. A build requirement uv takes from the
    /// workspace (a source of `workspace = true`) is built by the install
    /// with the workspace's project, and is no requirement of the resolve:
    /// that project's own build requirements are. One uv would take from a
    /// path, or from a project of the workspace uv does not build, is
    /// refused by name, as is a package `dependency-metadata` describes that
    /// a build requires; their controls are resolved. Where nothing is to
    /// be built with anything, nothing is resolved.
    #[test]
    fn each_projects_build_requirements_are_resolved_as_uv_builds_it() {
        assert_eq!(
            resolved(two_built("[\"hatchling<1.20\"]", "")),
            [vec!["hatchling<1.20"], vec!["setuptools>=40.8.0"]]
        );
        let lib = "\n[build-system]\nrequires = [\"hatchling>=1.27\"]\nbuild-backend = \"hatchling.build\"\n";
        let conflicting = two_built("[\"hatchling<1.20\"]", "")
            .with("py/packages/lib/pyproject.toml", format!("{LIB}{lib}"));
        assert_eq!(
            resolved(conflicting),
            [vec!["hatchling<1.20"], vec!["hatchling>=1.27"]]
        );
        let alike = two_built("[\"hatchling>=1.27\"]", "")
            .with("py/packages/lib/pyproject.toml", format!("{LIB}{lib}"));
        assert_eq!(resolved(alike), [vec!["hatchling>=1.27"]]);
        // lib is the workspace's, by the root's source.
        assert_eq!(
            resolved(two_built("[\"hatchling\", \"lib\"]", "")),
            [vec!["hatchling"], vec!["setuptools>=40.8.0"]]
        );
        assert_eq!(
            resolved(two_built("[\"hatchling\", \"idna\"]", "")),
            [vec!["hatchling", "idna"], vec!["setuptools>=40.8.0"]]
        );
        for (requires, more) in [
            (
                "[\"hatchling\", \"near\"]",
                "\n[tool.uv.sources]\nnear = { path = \"../near\" }\n",
            ),
            (
                "[\"hatchling\", \"app\"]",
                "\n[tool.uv.sources]\napp = { workspace = true }\n",
            ),
        ] {
            analyzed(two_built(requires, more), &["py"]).refused("resolution-not-served");
        }
        let described = |name: &str| {
            two_built("[\"hatchling\"]", "").with(
                "py/pyproject.toml",
                format!("{ROOT}\n[[tool.uv.dependency-metadata]]\nname = \"{name}\"\nversion = \"1.0\"\n"),
            )
        };
        analyzed(described("hatchling"), &["py"]).refused("settings-not-served");
        analyzed(described("idna"), &["py"]).answered();
        let nothing = workspace().with(
            "py/packages/lib/pyproject.toml",
            format!("{LIB}\n[build-system]\nrequires = []\nbuild-backend = \"build\"\n"),
        );
        let projects = analyzed(nothing, &["py"]).projects();
        assert!(projects[0].actions.iter().all(|a| a.name != "fetch/build"));
    }

    /// A build requirement is a name and what PEP 508 writes after one:
    /// extras, a specifier, a marker. One of no name, an address or a
    /// path, is refused by name; the controls are resolved.
    #[test]
    fn a_build_requirement_of_no_name_is_refused() {
        let built = |requires: &str| {
            workspace().with(
                "py/packages/lib/pyproject.toml",
                format!("{LIB}\n[build-system]\nrequires = [{requires:?}]\nbuild-backend = \"hatchling.build\"\n"),
            )
        };
        for written in [
            "https://example.invalid/pkg.whl",
            "vendor/thing",
            "./thing",
            "thing.whl ; x",
        ] {
            let refused = analyzed(built(written), &["py"]).refused("invalid-manifest");
            assert!(!refused.message.contains("example"), "{refused:?}");
        }
        for written in [
            "hatchling",
            "hatchling[x]>=1; python_version>'3'",
            "Hatch.Ling (>=1)",
            "hatchling~=1.2",
        ] {
            analyzed(built(written), &["py"]).answered();
        }
    }

    /// Where there is a uv.toml, uv reads its settings and not the
    /// manifest's `[tool.uv]`, which is not held: a setting there that
    /// would be refused is not. Sources are the manifest's alike.
    #[test]
    fn the_settings_uv_toml_masks_are_not_read() {
        let manifest = format!("{ROOT}\n[tool.uv]\ncache-dir = \"elsewhere\"\n");
        analyzed(
            workspace().with("py/pyproject.toml", manifest.clone()),
            &["py"],
        )
        .refused("settings-not-served");
        analyzed(
            workspace()
                .with("py/pyproject.toml", manifest.clone())
                .with("py/uv.toml", "exclude-newer = \"2026-10-20T00:00:00Z\"\n"),
            &["py"],
        )
        .answered();
        analyzed(
            workspace()
                .with(
                    "py/pyproject.toml",
                    manifest.replace("lib = { workspace = true }", "lib = { index = \"other\" }"),
                )
                .with("py/uv.toml", ""),
            &["py"],
        )
        .refused("registry-not-served");
    }
}
