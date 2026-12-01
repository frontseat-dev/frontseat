use frontseat_plugin::prelude::*;

pub(crate) struct PnpmPlugin;

impl Plugin for PnpmPlugin {
    fn describe(&self) -> Description {
        frontseat_plugin::javascript::description("pnpm")
    }

    fn analyze(&self, repo: &Repository, root: &str) -> Result<Analysis, Error> {
        // A directory that is no install's root is no project of pnpm's.
        let found = crate::manifest::read(repo, root)?;
        Ok(found.map_or_else(Analysis::default, |install| {
            frontseat_plugin::javascript::installs_workspace(
                root,
                &install.package,
                "pnpm-install",
                &crate::actions::installed(&install),
                crate::actions::of(&install),
            )
        }))
    }
}

#[cfg(test)]
mod tests {
    use frontseat_plugin::prelude::*;
    use frontseat_plugin_test::{fetch_and_install, said, sources, Files, TestHost, TestPlugin};

    const ROOT: &str = r#"{"name":"portal","private":true}"#;

    fn workspace() -> Files {
        Files::new()
            .with("js/package.json", ROOT)
            .with("js/pnpm-lock.yaml", crate::lock::tests::LOCK)
            .with("js/pnpm-workspace.yaml", "packages:\n  - packages/*\n")
            .with(
                "js/packages/app/package.json",
                r#"{"name":"app","dependencies":{"lib":"workspace:*","is-number":"7.0.0"}}"#,
            )
            .with(
                "js/packages/lib/package.json",
                r#"{"name":"lib","dependencies":{"is-number":"6.0.0"}}"#,
            )
    }

    /// What the plugin answers of these roots, pnpm pinned.
    fn analyzed(
        files: Files,
        roots: &[&str],
    ) -> frontseat_plugin_test::Answer<frontseat_plugin::AnalyzeResponse> {
        TestPlugin::new(crate::served()).analyze_pinning(files, &[("pnpm", "11.29.0")], roots)
    }

    /// An install is a project at its lock that fetches into pnpm's store
    /// and installs offline from it, started by the pinned Node, reading
    /// every manifest of the workspace and leaving each package's
    /// node_modules; a package of the workspace is no project of its own.
    #[test]
    fn a_workspace_is_fetched_and_installed_offline_at_its_lock() {
        let projects = analyzed(workspace(), &["js", "js/packages/app"]).projects();
        assert_eq!(projects.len(), 1, "{projects:?}");
        let project = &projects[0];
        assert_eq!(said(project), ("js", "portal", "pnpm-install"));
        let (fetch, install) = fetch_and_install(project);
        assert_eq!(
            fetch.command.as_ref().unwrap().arguments,
            [
                "pnpm",
                "fetch",
                "--store-dir",
                ".pnpm-store",
                "--cache-dir",
                ".pnpm-cache"
            ]
        );
        let command = install.command.as_ref().unwrap();
        assert_eq!(command.arguments[..2], ["node", "-e"]);
        assert_eq!(
            command.arguments[3..],
            [
                "pnpm",
                "install",
                "--offline",
                "--frozen-lockfile",
                "--store-dir",
                ".pnpm-store",
                "--cache-dir",
                ".pnpm-cache"
            ]
        );
        assert_eq!(
            command
                .environment
                .get("npm_config_build_from_source")
                .map(String::as_str),
            Some("true")
        );
        let outputs: Vec<&str> = install
            .outputs
            .iter()
            .map(|output| output.path.as_str())
            .collect();
        assert_eq!(
            outputs,
            [
                "node_modules/",
                "packages/app/node_modules/",
                "packages/lib/node_modules/"
            ]
        );
        let provided: Vec<&str> = project.provides[0]
            .artifacts
            .iter()
            .map(|a| a.output.as_str())
            .collect();
        assert_eq!(provided, outputs);
        let read = sources(fetch);
        assert_eq!(
            read,
            [
                "package.json",
                "pnpm-lock.yaml",
                "patches/**",
                "pnpm-workspace.yaml",
                "packages/app/package.json",
                "packages/lib/package.json"
            ]
        );
        assert_eq!(install.tools, ["node", "pnpm"]);
    }

    /// A workspace's root that says no name is named by its directory, as
    /// Nx names a project that says none, and the repository's root by
    /// `.`; the control: a root with a name is named by it.
    #[test]
    fn a_root_with_no_name_is_named_by_its_directory() {
        let nameless = workspace().with("js/package.json", r#"{"private":true}"#);
        let project = &analyzed(nameless, &["js"]).projects()[0];
        assert_eq!(project.name, "js");
        assert_eq!(
            project.provides[0]
                .coordinate
                .as_ref()
                .map(|c| c.name.as_str()),
            Some("js")
        );
        let at_root = Files::new()
            .with("package.json", r#"{"private":true}"#)
            .with(
                "pnpm-lock.yaml",
                "lockfileVersion: '9.0'\n\nimporters:\n\n  .: {}\n",
            );
        assert_eq!(analyzed(at_root, &[""]).projects()[0].name, ".");
        assert_eq!(analyzed(workspace(), &["js"]).projects()[0].name, "portal");
    }

    /// What pnpm reads and the plugin does not build yet is refused by its
    /// own reason; a package another manager installs is refused by that
    /// manager's name; the control is the workspace, which is built.
    #[test]
    fn what_pnpm_reads_and_is_not_built_yet_is_refused_by_name() {
        analyzed(workspace(), &["js"]).answered();
        for (files, reason, at) in [
            (
                workspace().with("js/.npmrc", "registry=https://example.com/\n"),
                "npmrc-not-served",
                "js/.npmrc",
            ),
            (
                workspace().with(
                    "js/pnpm-workspace.yaml",
                    "packages:\n  - packages/*\nstoreDir: /tmp/store\n",
                ),
                "settings-not-served",
                "js/pnpm-workspace.yaml",
            ),
            (
                workspace().with(
                    "js/packages/lib/package.json",
                    r#"{"name":"lib","scripts":{"postinstall":"node build.js"}}"#,
                ),
                "install-hooks-not-served",
                "js/packages/lib/package.json",
            ),
            (
                workspace().with(
                    "js/package.json",
                    r#"{"name":"portal","packageManager":"pnpm@9.0.0"}"#,
                ),
                "invalid-package-manager",
                "js/package.json",
            ),
            (
                workspace().with("js/yarn.lock", "__metadata:\n  version: 8\n"),
                "yarn-not-served",
                "js/yarn.lock",
            ),
            (
                Files::new()
                    .with("js/package.json", ROOT)
                    .with("js/package-lock.json", "{}"),
                "npm-not-served",
                "js/package-lock.json",
            ),
            (
                Files::new().with("js/package.json", ROOT),
                "invalid-lock",
                "js/package.json",
            ),
        ] {
            let refused = analyzed(files, &["js"]).refused(reason);
            assert_eq!(refused.path, at, "{reason}");
        }
        let plugin = TestPlugin::new(crate::served());
        plugin
            .analyze(
                &TestHost::new(workspace()),
                &plugin.context(Profile::Development),
                &["js"],
            )
            .refused("unpinned-tool");
        // pnpm 12's fetch fails taking a lock in its store, and a pin that
        // says no major is no version; the control is pnpm 11, 10 and 9.
        for (pnpm, reason) in [
            ("12.25.1", "unsupported-pnpm"),
            ("8.15.9", "unsupported-pnpm"),
            ("latest", "inexact-pnpm"),
        ] {
            TestPlugin::new(crate::served())
                .analyze_pinning(workspace(), &[("pnpm", pnpm)], &["js"])
                .refused(reason);
        }
        for pnpm in ["9.15.9", "10.34.9", "11.29.0"] {
            TestPlugin::new(crate::served())
                .analyze_pinning(workspace(), &[("pnpm", pnpm)], &["js"])
                .answered();
        }
        let named = workspace().with(
            "js/package.json",
            r#"{"name":"portal","packageManager":"pnpm@11.29.0"}"#,
        );
        analyzed(named, &["js"]).answered();
    }
}
