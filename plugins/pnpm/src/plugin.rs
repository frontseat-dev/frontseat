use frontseat_plugin::javascript;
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
            let analysis = javascript::installs_workspace(
                root,
                &install.package,
                "pnpm-install",
                &crate::actions::installed(&install),
                crate::actions::of(repo, &install),
            );
            javascript::with_install_manifests(analysis, &install.hooked)
        }))
    }

    frontseat_plugin::arrange_javascript_install!("pnpm", |repo, root| {
        Ok(crate::manifest::read(repo, root)?.map_or_else(Vec::new, |install| install.hooked))
    });
}

#[cfg(test)]
mod tests {
    use frontseat_plugin::prelude::*;
    use frontseat_plugin_test::{
        fetch_and_install, outputs, said, sources, Files, TestHost, TestPlugin,
    };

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
            project
                .actions
                .iter()
                .filter(|a| a.as_shared_fetch().is_some())
                .count(),
            2
        );
        assert_eq!(
            fetch.command.as_ref().unwrap().arguments,
            [
                "node",
                "--input-type=commonjs",
                "-e",
                include_str!("registry.cjs"),
                "install",
                "--frozen-lockfile",
                "--ignore-pnpmfile",
                "--ignore-scripts",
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
                "node",
                "--input-type=commonjs",
                "-e",
                include_str!("registry.cjs"),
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
        let outputs = outputs(install);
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
                "pnpm-workspace.yaml",
                "packages/app/package.json",
                "packages/lib/package.json"
            ]
        );
        assert_eq!(install.tools, ["node", "pnpm"]);
    }

    #[test]
    fn lock_only_fetch_is_kept_when_workspace_verification_is_unavailable() {
        for (version, files) in [
            ("9.0.0", workspace()),
            ("10.0.0", workspace()),
            (
                "11.29.0",
                workspace()
                    .with("js/pnpm-lock.yaml", crate::lock::tests::COPIED)
                    .with("js/packages/peer/package.json", r#"{"name":"peer"}"#),
            ),
            (
                "11.29.0",
                workspace().with("js/.pnpmfile.cjs", "throw Error()"),
            ),
            (
                "11.29.0",
                workspace().with(
                    "js/pnpm-lock.yaml",
                    "lockfileVersion: '9.0'\nimporters:\n  .: {}\n",
                ),
            ),
        ] {
            let projects = TestPlugin::new(crate::served())
                .analyze_pinning(files, &[("pnpm", version)], &["js"])
                .projects();
            let (fetch, install) = fetch_and_install(&projects[0]);
            assert!(projects[0]
                .actions
                .iter()
                .all(|a| a.as_shared_fetch().is_none()));
            assert!(!sources(fetch)
                .iter()
                .any(|path| path.ends_with("/package.json")));
            if version == "10.0.0" {
                assert!(sources(install).contains(&"packages/app/package.json"));
            }
            assert_eq!(
                &fetch.command.as_ref().unwrap().arguments[4..7],
                ["fetch", "--ignore-pnpmfile", "--ignore-scripts"]
            );
        }
    }

    /// A workspace's root that says no name is named by its directory as
    /// no package can be named (`./js`), and the repository's root by
    /// `.`; the control: a root with a name is named by it.
    #[test]
    fn a_root_with_no_name_is_named_by_its_directory() {
        let nameless = workspace().with("js/package.json", r#"{"private":true}"#);
        let project = &analyzed(nameless, &["js"]).projects()[0];
        assert_eq!(project.name, "./js");
        assert_eq!(
            project.provides[0]
                .coordinate
                .as_ref()
                .map(|c| c.name.as_str()),
            Some("./js")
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

    /// What pnpm reads beyond the manifests, the lock and its settings is
    /// given to the action that reads it: the patches its
    /// `patchedDependencies` name, wherever they are, in
    /// `pnpm-workspace.yaml` or the root's `"pnpm"` (pnpm 9 and 10), to
    /// both, since the fetch reads them; an `.npmrc` that says nothing
    /// unserved to both; a pnpmfile (`.pnpmfile.cjs`, `.pnpmfile.mjs`, or
    /// the one its `pnpmfile` setting names) to the install alone, since
    /// the fetch is told not to run it with the network. A patch beyond
    /// the workspace's root is refused by name. The control: a workspace
    /// that names none reads none.
    #[test]
    fn what_pnpm_reads_beyond_its_manifests_is_given_to_the_action_that_reads_it() {
        let read = |files: Files| {
            let project = &analyzed(files, &["js"]).projects()[0];
            let (fetch, install) = fetch_and_install(project);
            let fetched: Vec<String> = sources(fetch).into_iter().map(String::from).collect();
            let installed: Vec<String> = sources(install).into_iter().map(String::from).collect();
            (
                fetch.command.as_ref().unwrap().arguments.clone(),
                fetched,
                installed,
            )
        };
        let settings = "packages:\n  - packages/*\n";
        let patched = workspace()
            .with(
                "js/pnpm-workspace.yaml",
                format!(
                    "{settings}patchedDependencies:\n  is-number@7.0.0: fixes/is-number.patch\n"
                ),
            )
            .with("js/fixes/is-number.patch", "");
        let (arguments, fetched, installed) = read(patched);
        assert!(
            arguments.contains(&"--ignore-pnpmfile".to_string()),
            "{arguments:?}"
        );
        for read in [&fetched, &installed] {
            assert!(
                read.contains(&"fixes/is-number.patch".to_string()),
                "{read:?}"
            );
            assert!(!read.contains(&"patches/**".to_string()), "{read:?}");
        }
        let in_package = workspace()
            .with("js/package.json", r#"{"name":"portal","pnpm":{"patchedDependencies":{"is-number@7.0.0":"fixes/is-number.patch"}}}"#);
        assert!(read(in_package)
            .1
            .contains(&"fixes/is-number.patch".to_string()));
        // The install is given the pnpmfile and what beside it a
        // pnpmfile may require: its directory's files, or, at the root,
        // the root's own, and the fetch neither.
        for (files, pnpmfile, beside) in [
            (
                workspace().with("js/.pnpmfile.cjs", "module.exports = {}\n"),
                ".pnpmfile.cjs",
                "*",
            ),
            (
                workspace().with("js/.pnpmfile.mjs", "export const hooks = {}\n"),
                ".pnpmfile.mjs",
                "*",
            ),
            (
                workspace().with(
                    "js/pnpm-workspace.yaml",
                    format!("{settings}pnpmfile: config/hooks.cjs\n"),
                ),
                "config/hooks.cjs",
                "config/**",
            ),
        ] {
            let (_, fetched, installed) = read(files);
            for file in [pnpmfile, beside] {
                assert!(installed.contains(&file.to_string()), "{installed:?}");
                assert!(!fetched.contains(&file.to_string()), "{fetched:?}");
            }
            assert!(installed.contains(&"!binding.gyp".to_string()));
            assert!(installed.contains(&"!packages/app/binding.gyp".to_string()));
        }
        // The install is given every file of what pnpm copies into it, a
        // workspace package it copies and a directory a package depends
        // on by `file:`, and the fetch none; a tarball a package depends
        // on by `file:` is given to both. The control: a workspace
        // package injected and deduped to a link is given whole to
        // neither.
        let copying = workspace()
            .with("js/pnpm-lock.yaml", crate::lock::tests::COPIED)
            .with("js/packages/peer/package.json", r#"{"name":"peer"}"#);
        let (_, fetched, installed) = read(copying);
        for directory in ["packages/peer/**", "vendor/a,b/**", "vendor/tool/**"] {
            assert!(installed.contains(&directory.to_string()), "{installed:?}");
            assert!(!fetched.contains(&directory.to_string()), "{fetched:?}");
        }
        assert!(!installed.contains(&"packages/lib/**".to_string()));
        for read in [&fetched, &installed] {
            assert!(
                read.contains(&"vendor/thing-1.0.0.tgz".to_string()),
                "{read:?}"
            );
        }
        // A patch, a pnpmfile and a package whose names hold what a
        // pattern reads (`[`, `*`) are given by their names, and so is
        // what is copied: each matches itself alone.
        let named = workspace()
            .with(
                "js/pnpm-workspace.yaml",
                "packages:\n  - packages/*\npatchedDependencies:\n  is-number@7.0.0: fixes/is-number[1].patch\npnpmfile: con*fig/hooks.cjs\n",
            )
            .with("js/fixes/is-number[1].patch", "")
            .with("js/con*fig/hooks.cjs", "module.exports = {}\n")
            .with(
                "js/pnpm-lock.yaml",
                crate::lock::tests::COPIED.replace("packages/peer", "packages/p[e]er"),
            )
            .with("js/packages/p[e]er/package.json", r#"{"name":"peer"}"#);
        let (_, fetched, installed) = read(named);
        assert!(fetched.contains(&"fixes/is-number\\[1\\].patch".to_string()));
        let member = "packages/p\\[e\\]er/package.json".to_string();
        assert!(!fetched.contains(&member), "{fetched:?}");
        assert!(installed.contains(&member), "{installed:?}");
        for file in [
            "fixes/is-number\\[1\\].patch",
            "con\\*fig/hooks.cjs",
            "con\\*fig/**",
            "packages/p\\[e\\]er/**",
        ] {
            assert!(installed.contains(&file.to_string()), "{installed:?}");
        }
        let (_, fetched, installed) =
            read(workspace().with("js/.npmrc", "auto-install-peers=false\n"));
        assert!(
            fetched.contains(&".npmrc".to_string()) && installed.contains(&".npmrc".to_string())
        );
        let (_, fetched, _) = read(workspace());
        assert_eq!(
            fetched,
            [
                "package.json",
                "pnpm-lock.yaml",
                "pnpm-workspace.yaml",
                "packages/app/package.json",
                "packages/lib/package.json"
            ]
        );
        let beyond = workspace().with(
            "js/pnpm-workspace.yaml",
            format!("{settings}patchedDependencies:\n  is-number@7.0.0: ../is-number.patch\n"),
        );
        analyzed(beyond, &["js"]).refused("files-beyond-workspace-not-served");
    }

    /// Each setting of pnpm-workspace.yaml, and of an .npmrc, that says
    /// where pnpm fetches from or how, or puts the store or what it
    /// installs elsewhere than the actions keep, is refused by name: a
    /// Plug'n'Play install and the global virtual store among them. The
    /// controls: a hoisted install, the global virtual store off, every
    /// build allowed, and an .npmrc that says how pnpm resolves.
    #[test]
    fn each_setting_that_moves_what_pnpm_fetches_or_installs_is_refused_by_name() {
        let settings = |more: &str| {
            workspace().with(
                "js/pnpm-workspace.yaml",
                format!("packages:\n  - packages/*\n{more}\n"),
            )
        };
        for setting in [
            "registry: https://example.com/",
            "registries: {}",
            "httpProxy: http://example.com",
            "httpsProxy: http://example.com",
            "noProxy: example.com",
            "ca: x",
            "cafile: x",
            "cert: x",
            "key: x",
            "strictSsl: false",
            "storeDir: /tmp/store",
            "virtualStoreDir: x",
            "modulesDir: x",
            "cacheDir: x",
            "nodeLinker: pnp",
            "enableGlobalVirtualStore: true",
            "proxy: http://example.com",
            "localAddress: 10.0.0.1",
            "useNodeVersion: 20.0.0",
            "nodeMirror:release: https://example.com/",
            "executionEnv: {}",
            "globalPnpmfile: x.cjs",
            "configDependencies: {}",
            "onlyBuiltDependenciesFile: x.json",
        ] {
            let refused = analyzed(settings(setting), &["js"]).refused("settings-not-served");
            assert!(!refused.message.contains("example"), "{refused:?}");
        }
        for setting in [
            "nodeLinker: hoisted",
            "enableGlobalVirtualStore: false",
            "dangerouslyAllowAllBuilds: true",
        ] {
            analyzed(settings(setting), &["js"]).answered();
        }
        for npmrc in [
            "registry=https://example.com/\n",
            "@scope:registry=https://example.com/\n",
            "//registry.npmjs.org/:_authToken=${TOKEN}\n",
            "_auth=x\n",
            "https-proxy=http://example.com\n",
            "strict-ssl=false\n",
            "store-dir=/tmp/store\n",
            "node-linker=pnp\n",
            "enable-global-virtual-store=true\n",
            "pnpmfile=config/hooks.cjs\n",
            "proxy=http://example.com\n",
            "local-address=10.0.0.1\n",
            "use-node-version=20.0.0\n",
            "node-mirror:release=https://example.com/\n",
            "only-built-dependencies-file=x.json\n",
            // As npm's ini reads it: a lone carriage return ends a line,
            // a key's quotes are dropped, as are a byte-order mark and a
            // value's inline comment; a key of a variable may be any.
            "auto-install-peers=false\rregistry=https://example.com/\n",
            "\"registry\"=https://example.com/\n",
            "\"\\u0072egistry\"=https://example.com/\n",
            "'registry'=https://example.com/\n",
            "\u{feff}registry=https://example.com/\n",
            "node-linker=pnp ; plug'n'play\n",
            "node-linker=pnp#\n",
            "${KEY}=https://example.com/\n",
        ] {
            let refused =
                analyzed(workspace().with("js/.npmrc", npmrc), &["js"]).refused("npmrc-not-served");
            assert!(!refused.message.contains("example"), "{refused:?}");
        }
        analyzed(
            workspace().with(
                "js/.npmrc",
                "\u{feff}# resolving\r\nauto-install-peers=false\n; and\nnode-linker = hoisted ; flat\n",
            ),
            &["js"],
        )
        .answered();
    }

    /// pnpm accepts the workspace and its members when they declare hooks.
    #[test]
    fn a_native_install_accepts_a_manifest_with_lifecycle_scripts() {
        let root = workspace()
            .with("js/package.json", r#"{"name":"portal","scripts":{"pnpm:devPreinstall":"exit 73","preprepare":"exit 73"}}"#)
            .with("js/packages/lib/package.json", r#"{"name":"lib","scripts":{"postprepare":"exit 73","postinstall":"exit 73"}}"#);
        let answer = analyzed(root, &["js"]).projects();
        assert_eq!(
            answer[0]
                .actions
                .iter()
                .filter(|a| a.as_shared_fetch().is_none())
                .count(),
            2
        );
    }
}
