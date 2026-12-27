use frontseat_plugin::javascript;
use frontseat_plugin::prelude::*;

pub(crate) struct YarnPlugin;

impl Plugin for YarnPlugin {
    fn describe(&self) -> Description {
        frontseat_plugin::javascript::description("yarn")
    }

    fn analyze(&self, repo: &Repository, root: &str) -> Result<Analysis, Error> {
        let Some(install) = crate::manifest::read(repo, root)? else {
            return Ok(Analysis::default());
        };
        let mut analysis = javascript::installs_workspace(
            root,
            &install.package,
            "yarn-install",
            &crate::actions::installed(&install),
            crate::actions::of(repo, &install),
        );
        // What the install reads, for another plugin's action that runs
        // Yarn over the workspace's manifests alone.
        for project in &mut analysis.projects {
            project.input_sets.push(InputSet {
                name: "manifests".into(),
                inputs: crate::actions::read(&install),
                ..Default::default()
            });
            project.provides.push(Provision {
                coordinate: Some(javascript::manifests(&project.name)),
                sources: "manifests".into(),
                ..Default::default()
            });
        }
        Ok(javascript::with_install_manifests(
            analysis,
            &install.hooked,
        ))
    }

    frontseat_plugin::arrange_javascript_install!("yarn", |repo, root| {
        Ok(crate::manifest::read(repo, root)?.map_or_else(Vec::new, |install| install.hooked))
    });
}

#[cfg(test)]
pub(crate) mod tests {
    use frontseat_plugin::prelude::*;
    use frontseat_plugin_test::{named, outputs, Files, TestHost, TestPlugin};

    const ROOT: &str = r#"{"name":"portal","private":true,"workspaces":["packages/*"]}"#;
    const APP: &str = r#"{"name":"app","dependencies":{"@scope/is-number":"7.0.0"}}"#;
    const RC: &str = "nodeLinker: node-modules\n";

    #[test]
    fn a_native_install_accepts_a_manifest_with_lifecycle_scripts() {
        let files = workspace()
            .with(
                "js/package.json",
                ROOT.replace(
                    r#""name":"portal""#,
                    r#""name":"portal","scripts":{"preinstall":"exit 73"}"#,
                ),
            )
            .with(
                "js/packages/app/package.json",
                r#"{"name":"app","scripts":{"postinstall":"exit 73"}}"#,
            );
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development).tool("yarn", "4.19.0");
        let projects = plugin
            .analyze(&TestHost::new(files), &context, &["js"])
            .projects();
        assert_eq!(projects[0].actions.len(), 2);
    }

    pub(crate) fn workspace() -> Files {
        Files::new()
            .with("js/package.json", ROOT)
            .with("js/yarn.lock", crate::lock::tests::LOCK)
            .with("js/.yarnrc.yml", RC)
            .with("js/packages/app/package.json", APP)
            .with("js/packages/backend/package.json", r#"{"name":"backend"}"#)
            .with(
                "js/packages/app/testdata/fixture/package.json",
                r#"{"name":"fixture"}"#,
            )
    }

    /// An install is a project at its root that fetches and then installs
    /// offline the Yarn mise.toml pins, reading every workspace's manifest
    /// and leaving each workspace's node_modules; a workspace is no project
    /// of its own, and a fixture beneath one is no workspace.
    #[test]
    fn a_workspace_is_installed_at_its_root_and_its_members_are_no_projects() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development).tool("yarn", "4.19.0");
        let host = TestHost::new(workspace());
        let projects: Vec<Project> = plugin
            .analyze(
                &host,
                &context,
                &["js", "js/packages/app", "js/packages/backend"],
            )
            .projects()
            .into_iter()
            .collect();
        assert_eq!(projects.len(), 1, "{projects:?}");
        let project = &projects[0];
        assert_eq!(
            (
                project.root.as_str(),
                project.name.as_str(),
                project.kind.as_str()
            ),
            ("js", "portal", "yarn-install")
        );
        let install = named(&project.actions, "install");
        let outputs = outputs(install);
        assert_eq!(
            outputs,
            [
                "node_modules/",
                "packages/app/node_modules/",
                "packages/backend/node_modules/"
            ]
        );
        let command = install.command.as_ref().expect("a command");
        // Yarn, started by the pinned Node, which tells node-gyp where its
        // headers are, so that a native module is built offline.
        assert_eq!(command.arguments[..2], ["node", "-e"]);
        assert!(command.arguments[2].contains("renameSync"));
        assert_eq!(
            command.arguments[3..7],
            [
                "3",
                "package.json",
                "packages/app/package.json",
                "packages/backend/package.json"
            ]
        );
        assert_eq!(command.arguments[7..9], ["node", "-e"]);
        assert!(command.arguments[9].contains("npm_config_nodedir"));
        assert_eq!(
            command.arguments[10..],
            ["yarn", "install", "--immutable", "--immutable-cache"]
        );
        for (name, value) in [
            ("YARN_ENABLE_NETWORK", "false"),
            ("npm_config_build_from_source", "true"),
        ] {
            assert_eq!(
                command.environment.get(name).map(String::as_str),
                Some(value),
                "{name}"
            );
        }
        let provided: Vec<&str> = project.provides[0]
            .artifacts
            .iter()
            .map(|artifact| artifact.output.as_str())
            .collect();
        assert_eq!(provided, outputs);
        // What the install reads, provided for another plugin that runs
        // Yarn over the manifests alone.
        let manifests = project
            .provides
            .iter()
            .find(|provision| {
                provision
                    .coordinate
                    .as_ref()
                    .map(|c| (c.ecosystem.as_str(), c.name.as_str()))
                    == Some(("javascript-manifests", "portal"))
            })
            .expect("the install's manifests are provided");
        assert_eq!(manifests.sources, "manifests");
        assert_eq!(install.tools, ["node", "yarn"]);
        let pinned = context.clone().tool("python", "3.13.18");
        let native = plugin.analyze(&host, &pinned, &["js"]).projects();
        let actions = &native[0].actions;
        assert_eq!(named(actions, "install").tools, ["node", "yarn", "python"]);
        assert_eq!(named(actions, "fetch").tools, ["node", "yarn"]);
        let fetch = project
            .actions
            .iter()
            .find(|action| action.name == "fetch")
            .expect("a fetch");
        assert!(fetch.is_fetch());
        let read: Vec<&str> = fetch
            .inputs
            .iter()
            .filter_map(|input| match input.kind.as_ref() {
                Some(frontseat_plugin::wire::input::Kind::Source(pattern)) => {
                    Some(pattern.as_str())
                }
                _ => None,
            })
            .collect();
        assert_eq!(
            read,
            [
                "package.json",
                "yarn.lock",
                ".yarn/patches/**",
                ".yarnrc.yml",
                "packages/*/package.json"
            ]
        );
    }

    /// A Yarn whose fetch can crash retrying a request that has already
    /// settled (before 4.18.1, a pre-release of it among them) is refused
    /// by name, and so is one pinned by no exact version, neither
    /// repeating the pin; the control: one that retries safely is
    /// installed, and its fetch keeps Yarn's own retries.
    #[test]
    fn a_yarn_whose_fetch_crashes_retrying_is_refused_by_name() {
        let plugin = TestPlugin::new(crate::served());
        let analyzed = |yarn: &str| {
            let context = plugin.context(Profile::Development).tool("yarn", yarn);
            plugin.analyze(&TestHost::new(workspace()), &context, &["js"])
        };
        for (yarn, reason) in [
            ("4.13.0", "old-yarn-not-served"),
            ("4.18.0", "old-yarn-not-served"),
            ("4.18.1-rc.1", "old-yarn-not-served"),
            ("4.19", "inexact-yarn"),
            ("latest", "inexact-yarn"),
            ("v4.19.0", "inexact-yarn"),
        ] {
            let refusal = analyzed(yarn).refused(reason);
            assert!(
                !refusal.message.contains(yarn),
                "{yarn}: {}",
                refusal.message
            );
        }
        for yarn in ["4.18.1", "4.19.0", "5.0.0"] {
            let projects: Vec<Project> = analyzed(yarn).projects().into_iter().collect();
            let fetch = projects[0]
                .actions
                .iter()
                .find(|action| action.name == "fetch")
                .expect("a fetch");
            let environment = &fetch.command.as_ref().unwrap().environment;
            assert!(!environment.contains_key("YARN_HTTP_RETRY"), "{yarn}");
        }
    }

    /// A pin that selects Yarn by less than one release is held to the
    /// release mise.lock resolves it to, which a worker runs: refused only
    /// where neither names one, and refused as that release would be.
    /// The control: the same pin, locked at a release that retries
    /// safely, is installed.
    #[test]
    fn a_yarn_pinned_by_less_than_a_release_is_held_to_the_one_its_lock_resolves() {
        let plugin = TestPlugin::new(crate::served());
        let analyzed = |locked: Option<&str>| {
            let mut context = plugin.context(Profile::Development).tool("yarn", "4");
            if let Some(locked) = locked {
                context = context.locked("yarn", locked);
            }
            plugin.analyze(&TestHost::new(workspace()), &context, &["js"])
        };
        analyzed(None).refused("inexact-yarn");
        analyzed(Some("4.19")).refused("inexact-yarn");
        analyzed(Some("4.13.0")).refused("old-yarn-not-served");
        assert_eq!(analyzed(Some("4.19.0")).projects().len(), 1);
    }

    /// Which registry a fetch reaches is the worker's to say, as it says
    /// its mirror (Buildbarn sets a worker's variables first, and an
    /// action's own over them): no action names one. The control: what
    /// keeps a fetch checked and to itself is still named by the action.
    #[test]
    fn a_fetch_leaves_its_registry_to_the_worker() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development).tool("yarn", "4.19.0");
        let projects: Vec<Project> = plugin
            .analyze(&TestHost::new(workspace()), &context, &["js"])
            .projects()
            .into_iter()
            .collect();
        for action in &projects[0].actions {
            let environment = &action.command.as_ref().unwrap().environment;
            assert!(
                !environment.contains_key("YARN_NPM_REGISTRY_SERVER"),
                "{}",
                action.name
            );
            assert_eq!(
                environment
                    .get("YARN_CHECKSUM_BEHAVIOR")
                    .map(String::as_str),
                Some("throw"),
                "{}",
                action.name
            );
        }
    }

    /// What Yarn reads and the plugin does not build yet is refused as not
    /// served, each by its own reason; what is wrong, as invalid; the
    /// control is the workspace, which is built, and its refusals' help is
    /// followed and built.
    #[test]
    fn what_yarn_reads_and_is_not_built_yet_is_refused_by_name() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development).tool("yarn", "4.19.0");
        let analyze = |files: Files, context: &frontseat_plugin_test::TestContext| {
            plugin.analyze(&TestHost::new(files), context, &["js"])
        };
        analyze(workspace(), &context).answered();
        let named = |what: &str| ROOT.replace(r#""private":true"#, what);
        for (files, reason, at) in [
            (
                workspace().without("js/.yarnrc.yml"),
                "linker-not-served",
                "js/.yarnrc.yml",
            ),
            (
                workspace().with("js/.yarnrc.yml", "nodeLinker: pnp\n"),
                "linker-not-served",
                "js/.yarnrc.yml",
            ),
            (
                workspace().with(
                    "js/.yarnrc.yml",
                    format!("{RC}plugins:\n  - path: .yarn/plugins/x.cjs\n"),
                ),
                "yarn-plugins-not-served",
                "js/.yarnrc.yml",
            ),
            (
                workspace().with(
                    "js/.yarnrc.yml",
                    format!("{RC}npmRegistryServer: https://npm.example.com\n"),
                ),
                "registry-not-served",
                "js/.yarnrc.yml",
            ),
            (
                workspace().with(
                    "js/package.json",
                    named(r#""packageManager":"yarn@4.12.0""#),
                ),
                "invalid-package-manager",
                "js/package.json",
            ),
            (
                workspace().with(
                    "js/package.json",
                    named(r#""packageManager":"pnpm@11.0.0""#),
                ),
                "invalid-package-manager",
                "js/package.json",
            ),
        ] {
            let refused = analyze(files, &context).refused(reason);
            assert_eq!(refused.path, at, "{reason}");
        }
        for setting in [
            "httpsProxy: http://proxy.example.com",
            "caFilePath: ca.pem",
            "unsafeHttpWhitelist: [example.com]",
            "npmAuthToken: secret",
            "networkSettings: {}",
        ] {
            let refused = analyze(
                workspace().with("js/.yarnrc.yml", format!("{RC}{setting}\n")),
                &context,
            )
            .refused("fetch-settings-not-served");
            assert!(
                !format!("{refused:?}").contains("example.com")
                    && !format!("{refused:?}").contains("secret"),
                "{refused:?}"
            );
        }
        analyze(workspace(), &plugin.context(Profile::Development)).refused("unpinned-tool");
        analyze(
            workspace(),
            &plugin.context(Profile::Development).tool("yarn", "1.22.22"),
        )
        .refused("yarn-classic-not-served");
        // The help followed: the pinned Yarn named, with its hash, and npm's
        // registry named as Yarn names it.
        analyze(
            workspace().with(
                "js/package.json",
                named(r#""packageManager":"yarn@4.19.0+sha512.abc""#),
            ),
            &context,
        )
        .answered();
        analyze(
            workspace().with(
                "js/.yarnrc.yml",
                format!("{RC}npmRegistryServer: \"https://registry.yarnpkg.com\"\n"),
            ),
            &context,
        )
        .answered();
    }

    /// A package no Yarn install serves is refused by name: npm's, saying
    /// to list the npm plugin, or one no lock serves; the control is a
    /// workspace of an install above, which is no project of its own.
    #[test]
    fn a_package_no_yarn_install_serves_is_refused_by_name() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development).tool("yarn", "4.19.0");
        let web = Files::new().with("web/package.json", r#"{"name":"web"}"#);
        let analyze =
            |files: Files, root: &str| plugin.analyze(&TestHost::new(files), &context, &[root]);
        let refused = analyze(web.clone().with("web/package-lock.json", "{}"), "web")
            .refused("npm-not-served");
        assert_eq!(refused.path, "web/package-lock.json");
        assert!(refused.help.contains("npm plugin"), "{refused:?}");
        assert_eq!(
            analyze(web, "web").refused("invalid-lock").path,
            "web/package.json"
        );
        let answered = analyze(workspace(), "js/packages/app").answered();
        assert!(answered
            .analyses
            .iter()
            .all(|analysis| analysis.projects.is_empty()));
    }
}
