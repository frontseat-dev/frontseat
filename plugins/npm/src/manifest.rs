use frontseat_plugin::javascript::Package;
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::join;
use serde::Deserialize;
use std::collections::BTreeMap;

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct Lock {
    lockfile_version: u32,
    packages: BTreeMap<String, Locked>,
}

#[derive(Deserialize)]
struct Locked {
    resolved: Option<String>,
    integrity: Option<String>,
    #[serde(default)]
    link: bool,
    #[serde(default)]
    optional: bool,
}

pub(super) fn invalid(path: &str, message: impl Into<String>) -> Error {
    Error::invalid(
        "invalid-manifest",
        path,
        message,
        "Use a standalone npm package with a v3 package-lock.json and integrity-checked registry dependencies.",
    )
}

/// What a package says that npm reads and this plugin does not build yet.
fn not_served(what: &str, path: &str, message: &str) -> Error {
    Error::not_served(what, message).at(path).help(
        "Use a standalone npm package with a v3 package-lock.json and integrity-checked registry dependencies.",
    )
}

pub(super) fn read(
    repo: &Repository,
    root: &str,
) -> Result<Option<(Package, frontseat_plugin::javascript::Archives)>, Error> {
    // A package a Yarn or pnpm install serves, its root or one of its
    // workspaces, is that plugin's to install. A repository installs with
    // one of npm, Yarn and pnpm, and lists the one plugin.
    if let Some(install) = frontseat_plugin::javascript::install_of(repo, root)? {
        return Err(frontseat_plugin::javascript::installed_by_another(
            &install, "npm",
        ));
    }
    let path = join(root, "package.json");
    let Some(package) = repo
        .json::<Package>(&path)
        .map(|read| read.map(|document| document.value))?
    else {
        return Ok(None);
    };
    if package.workspaces.is_some() {
        return Err(not_served(
            "workspaces",
            &path,
            "npm workspaces are not built yet",
        ));
    }
    package.managed_by_npm(&path)?;
    // npm reads each of these differently. What a repository asks for is
    // not replaced with the layout this plugin builds.
    for (file, what) in [
        ("npm-shrinkwrap.json", "shrinkwrap"),
        (".npmrc", "npmrc"),
        ("binding.gyp", "native-addons"),
    ] {
        let file = join(root, file);
        if repo.read(&file)?.is_some() {
            return Err(not_served(
                what,
                &file,
                "this package is configured or prepared in a way the plugin does not build yet",
            ));
        }
    }
    let path = join(root, "package-lock.json");
    let lock = repo
        .json::<Lock>(&path)?
        .map(|document| document.value)
        .ok_or_else(|| invalid(&path, "a committed package-lock.json is required"))?;
    if lock.lockfile_version != 3 || !lock.packages.contains_key("") {
        return Err(invalid(&path, "the v3 lock must contain this package"));
    }
    let mut archives = frontseat_plugin::javascript::Archives::default();
    for (location, locked) in lock.packages {
        if location.is_empty() {
            continue;
        }
        // npm silently accepts some malformed SRI as no integrity at all.
        // Require the native SHA512 shape through the shared strict decoder;
        // npm still verifies the downloaded bytes against this value.
        let url = locked
            .resolved
            .as_deref()
            .and_then(|value| url::Url::parse(value).ok());
        let registry = url.is_some_and(|url| {
            url.scheme() == "https"
                && url.host_str() == Some("registry.npmjs.org")
                && url.port().is_none()
                && url.username().is_empty()
                && url.password().is_none()
                && url.query().is_none()
                && url.fragment().is_none()
        });
        let checked = locked
            .integrity
            .as_deref()
            .and_then(|value| frontseat_plugin::checksum::decode(value, "sha512", 64))
            .is_some();
        if locked.link || !registry || !checked {
            return Err(invalid(&path, "every dependency must be an npm registry archive with one valid SHA512 integrity value; local, linked, git, bundled and other checksum forms are not supported"));
        }
        if !locked.optional {
            if let (Some(url), Some(integrity)) = (locked.resolved, locked.integrity) {
                archives.add(&url, &integrity);
            }
        }
    }
    Ok(Some((package, archives)))
}

#[cfg(test)]
mod tests {
    use frontseat_plugin::prelude::*;
    use frontseat_plugin_test::{Files, TestHost, TestPlugin};

    /// A package npm installs: it names what it depends on, and runs
    /// nothing of its own.
    const PACKAGE: &str = r#"{"name":"web","devDependencies":{"jest":"30.5.2"}}"#;
    const LOCK: &str = r#"{"lockfileVersion":3,"packages":{"":{},"node_modules/jest":{"resolved":"https://registry.npmjs.org/jest/-/jest-30.5.2.tgz","integrity":"sha512-41Cifkg6e8TylSpdtTpeLVMqvSBEVzTttHvERD741+pnZ8ANv0004MRL43QKPDlK9cGvNp6NZWZUBlbGXYxxng=="}}}"#;

    /// The projects found of a package that says `manifest`, with its lock.
    fn projects(manifest: &str) -> Vec<Project> {
        let files = Files::new()
            .with("app/package.json", manifest)
            .with("app/package-lock.json", LOCK);
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        plugin
            .analyze(&TestHost::new(files), &context, &["app"])
            .projects()
    }

    /// The fetch is npm's own `ci`, run by the pinned Node through the
    /// check that fails it where what npm left is short of what the lock
    /// says this platform installs; the install is npm alone.
    #[test]
    fn the_fetch_fails_where_npm_could_not_bring_an_optional_dependency() {
        let projects = projects(PACKAGE);
        let command = |name: &str| {
            let action = projects[0]
                .actions
                .iter()
                .find(|action| action.name == name)
                .unwrap();
            action.command.clone().unwrap().arguments
        };
        let fetch = command("fetch");
        assert_eq!(
            projects[0]
                .actions
                .iter()
                .filter(|a| a.as_shared_fetch().is_some())
                .count(),
            1
        );
        assert_eq!(fetch[..3], ["node", "--input-type=commonjs", "-e"]);
        assert!(fetch[3].contains("npm-install-checks"), "{fetch:?}");
        assert_eq!(
            fetch[4..],
            ["ci", "--ignore-scripts", "--no-audit", "--no-fund"]
        );
        assert_eq!(command("install")[0], "npm");
    }

    #[test]
    fn only_the_offline_install_uses_the_pinned_python() {
        let plugin = TestPlugin::new(crate::served());
        let host = TestHost::new(
            Files::new()
                .with("app/package.json", PACKAGE)
                .with("app/package-lock.json", LOCK),
        );
        let context = plugin
            .context(Profile::Development)
            .tool("python", "3.13.18");
        let projects = plugin.analyze(&host, &context, &["app"]).projects();
        for action in &projects[0].actions {
            assert_eq!(
                action.tools.iter().any(|tool| tool == "python"),
                action.name == "install"
            );
        }
    }

    #[test]
    fn a_native_install_accepts_a_manifest_with_lifecycle_scripts() {
        let projects = projects(
            r#"{"name":"web","scripts":{"preinstall":"exit 73","preprepare":"exit 73","postinstall":"exit 73"}}"#,
        );
        assert_eq!(
            projects[0]
                .actions
                .iter()
                .filter(|a| a.as_shared_fetch().is_none())
                .count(),
            2
        );
    }

    /// What a package says that npm reads and this plugin does not build
    /// yet is refused as not served, each by its own reason; a lock that
    /// is wrong, and a name that is blank, are refused as invalid; the
    /// control is a standalone
    /// package with its v3 lock, which is built.
    #[test]
    fn what_npm_reads_and_is_not_built_yet_is_refused_as_not_served() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        let package = Files::new()
            .with("app/package.json", PACKAGE)
            .with("app/package-lock.json", LOCK);
        let analyze = |files: Files| plugin.analyze(&TestHost::new(files), &context, &["app"]);
        analyze(package.clone()).answered();
        // The package, saying this beside its name.
        let saying = |what: &str| {
            let named = format!(r#""name":"web",{what}"#);
            package.clone().with(
                "app/package.json",
                PACKAGE.replace(r#""name":"web""#, &named),
            )
        };
        for (files, reason, at) in [
            (
                saying(r#""workspaces":["packages/*"]"#),
                "workspaces-not-served",
                "app/package.json",
            ),
            (
                saying(r#""packageManager":"pnpm@11""#),
                "package-manager-not-served",
                "app/package.json",
            ),
            (
                package.clone().with("app/npm-shrinkwrap.json", LOCK),
                "shrinkwrap-not-served",
                "app/npm-shrinkwrap.json",
            ),
            (
                package
                    .clone()
                    .with("app/pnpm-lock.yaml", "lockfileVersion: 9.0"),
                "pnpm-not-served",
                "app/pnpm-lock.yaml",
            ),
            (
                package.clone().with("app/.npmrc", "ignore-scripts=true"),
                "npmrc-not-served",
                "app/.npmrc",
            ),
            (
                package.clone().with("app/binding.gyp", "{}"),
                "native-addons-not-served",
                "app/binding.gyp",
            ),
        ] {
            let refused = analyze(files).refused(reason);
            assert_eq!(
                (refused.code, refused.path.as_str()),
                (Code::Unimplemented, at),
                "{reason}"
            );
        }
        analyze(package.clone().without("app/package-lock.json")).refused("invalid-manifest");
        // npm named in packageManager, as ng new names it, is npm's, at
        // whatever version: npm reads nothing of it; yarn and pnpm, the
        // other managers, are refused above.
        for npm in ["npm@11.19.1", "npm@10.9.2+sha512.abc", "npm"] {
            analyze(saying(&format!(r#""packageManager":"{npm}""#))).answered();
        }
        let unnamed = PACKAGE.replace(r#""name":"web""#, r#""name":" ""#);
        analyze(package.with("app/package.json", unnamed)).refused("invalid-json");
    }

    /// A package that says no name, or an empty one, is installed, its
    /// installation and project named by its directory as no package can
    /// be named (`./app`), so a package named `app` is another, as npm
    /// takes a package named as a folder is for another than one of no
    /// name in that folder; the control is a package that says its name,
    /// named by it.
    #[test]
    fn a_package_of_no_name_is_installed_named_by_its_directory() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        for (manifest, name) in [
            (PACKAGE.replace(r#""name":"web","#, ""), "./app"),
            (PACKAGE.replace(r#""name":"web""#, r#""name":"""#), "./app"),
            (PACKAGE.replace(r#""name":"web""#, r#""name":"app""#), "app"),
            (PACKAGE.into(), "web"),
        ] {
            let files = Files::new()
                .with("app/package.json", manifest)
                .with("app/package-lock.json", LOCK);
            let projects = plugin
                .analyze(&TestHost::new(files), &context, &["app"])
                .projects();
            assert_eq!(projects[0].name, name);
            let provided = projects[0].provides[0].coordinate.as_ref().unwrap();
            assert_eq!(provided.name, name);
        }
    }

    /// A package a Yarn install serves, its root or one of its
    /// workspaces, is refused by name, saying to list the yarn plugin; the
    /// control is a package beneath a yarn.lock that none of its
    /// workspaces names, which is npm's.
    #[test]
    fn a_package_yarn_installs_is_refused_by_name() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        let files = Files::new()
            .with(
                "package.json",
                r#"{"name":"root","workspaces":["packages/*"]}"#,
            )
            .with("yarn.lock", "__metadata:\n  version: 8\n")
            .with("packages/app/package.json", PACKAGE)
            .with("tools/web/package.json", PACKAGE)
            .with("tools/web/package-lock.json", LOCK);
        let projects = |root: &str| -> Vec<String> {
            plugin
                .analyze(&TestHost::new(files.clone()), &context, &[root])
                .projects()
                .into_iter()
                .map(|project| project.root)
                .collect()
        };
        for root in ["", "packages/app"] {
            let refused = plugin
                .analyze(&TestHost::new(files.clone()), &context, &[root])
                .refused("yarn-not-served");
            assert_eq!(refused.path, "yarn.lock", "{root}");
            assert!(refused.help.contains("yarn plugin"), "{refused:?}");
        }
        assert_eq!(projects("tools/web"), ["tools/web"]);
        // Every package beneath a pnpm lockfile is pnpm's; the control is
        // one beside it, which is npm's.
        let pnpm = Files::new()
            .with("js/package.json", r#"{"name":"root"}"#)
            .with("js/pnpm-lock.yaml", "lockfileVersion: '9.0'\n")
            .with("js/packages/app/package.json", PACKAGE)
            .with("tools/web/package.json", PACKAGE)
            .with("tools/web/package-lock.json", LOCK);
        for root in ["js", "js/packages/app"] {
            let refused = plugin
                .analyze(&TestHost::new(pnpm.clone()), &context, &[root])
                .refused("pnpm-not-served");
            assert_eq!(refused.path, "js/pnpm-lock.yaml", "{root}");
            assert!(refused.help.contains("pnpm plugin"), "{refused:?}");
        }
        plugin
            .analyze(&TestHost::new(pnpm), &context, &["tools/web"])
            .answered();
        // Yarn takes a root of no name; its manifest is not npm's to read
        // as a package's.
        let nameless = files.with("package.json", r#"{"workspaces":["packages/*"]}"#);
        let answered = plugin
            .analyze(&TestHost::new(nameless), &context, &["tools/web"])
            .answered();
        let roots: Vec<String> = answered
            .analyses
            .into_iter()
            .flat_map(|analysis| analysis.projects)
            .map(|project| project.root)
            .collect();
        assert_eq!(roots, ["tools/web"]);
    }
}
