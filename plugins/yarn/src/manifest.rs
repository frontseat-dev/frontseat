use frontseat_plugin::javascript::{Package, YARN_LOCK};
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{beneath, join};
use serde::de::IgnoredAny;
use serde::Deserialize;

/// The registries Yarn may fetch an npm package from: npm's own, and
/// Yarn's name for it, which the fetch is told to reach as npm's.
const REGISTRIES: [&str; 2] = ["https://registry.npmjs.org", "https://registry.yarnpkg.com"];

/// What a Yarn install is: its root's package, and the directories of
/// its workspaces beneath it, each relative to the root and sorted.
pub(super) struct Install {
    pub(super) package: Package,
    pub(super) workspaces: Vec<String>,
    /// The patterns of its workspaces' manifests, which the install reads.
    pub(super) manifests: Vec<String>,
    /// Whether it says how Yarn is configured, in its `.yarnrc.yml`.
    pub(super) configured: bool,
}

/// A version exactly as Yarn releases it: its major, minor and patch,
/// and whether it is a pre-release. A version that says no patch, or is
/// no version (`4`, `latest`), is none.
fn exact(version: &str) -> Option<((u64, u64, u64), bool)> {
    let (core, pre) = match version.split_once(['-', '+']) {
        Some((core, rest)) => (
            core,
            version[core.len()..].starts_with('-') && !rest.is_empty(),
        ),
        None => (version, false),
    };
    let parts: Vec<u64> = core
        .split('.')
        .map(str::parse)
        .collect::<Result<_, _>>()
        .ok()?;
    let [major, minor, patch] = parts[..] else {
        return None;
    };
    Some(((major, minor, patch), pre))
}

/// Whether a Yarn of a release retries a request safely (4.18.1 and
/// later): the got that Yarn bundled before may retry a request already
/// settled, and crash ("The `onCancel` handler was attached after the
/// promise settled", Yarn's #7249). A pre-release comes before its
/// release.
fn retries_safely((release, pre): ((u64, u64, u64), bool)) -> bool {
    release > (4, 18, 1) || (release == (4, 18, 1) && !pre)
}

/// The settings of `.yarnrc.yml` this plugin holds to what it builds;
/// Yarn reads the rest.
#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct Settings {
    node_linker: Option<String>,
    plugins: Option<IgnoredAny>,
    npm_registry_server: Option<String>,
    npm_scopes: Option<IgnoredAny>,
    #[serde(flatten)]
    rest: std::collections::BTreeMap<String, IgnoredAny>,
}

/// The settings of `.yarnrc.yml` that change where Yarn fetches from, how
/// it is let through or who it says it is: not served, since a fetch
/// reaches npm's registry alone, as itself.
const FETCHING: [&str; 13] = [
    "httpProxy",
    "httpsProxy",
    "caFilePath",
    "httpsCaFilePath",
    "httpsCertFilePath",
    "httpsKeyFilePath",
    "networkSettings",
    "unsafeHttpWhitelist",
    "npmAuthToken",
    "npmAuthIdent",
    "npmAlwaysAuth",
    "npmPublishRegistry",
    "npmRegistries",
];

fn not_served(what: &str, path: &str, message: &str, help: &str) -> Error {
    Error::not_served(what, message).at(path).help(help)
}

/// The install whose root is `root`, where its directory holds a
/// `yarn.lock`; none elsewhere, a workspace's directory among them.
pub(super) fn read(repo: &Repository, root: &str) -> Result<Option<Install>, Error> {
    // A workspace of an install above is that install's, and no project
    // of its own. A package no Yarn install serves is pnpm's, npm's, or no
    // one's: a repository installs with one of npm, Yarn and pnpm, and
    // lists the one plugin.
    let Some((package, yarn)) = frontseat_plugin::javascript::install_root(
        repo,
        root,
        frontseat_plugin::javascript::Manager::Yarn,
    )?
    else {
        return Ok(None);
    };
    let path = join(root, "package.json");
    let lock = join(root, YARN_LOCK);
    let Some(text) = repo.read(&lock)? else {
        return Ok(None);
    };
    if yarn.starts_with("1.") {
        return Err(not_served(
            "yarn-classic",
            &path,
            "the repository pins Yarn 1, which installs nothing offline as Yarn 2 and later do",
            "Pin Yarn 4 in mise.toml and run `yarn install` to write its lock.",
        ));
    }
    let Some(release) = exact(yarn) else {
        return Err(Error::invalid(
            "inexact-yarn",
            &path,
            "the repository pins Yarn by no exact version, which the archive of Yarn it fetches is named by",
            "Pin Yarn at an exact version, 4.18.1 or later, in mise.toml.",
        ));
    };
    if !retries_safely(release) {
        return Err(Error::invalid(
            "unsupported-yarn",
            &path,
            "the repository pins a Yarn before 4.18.1, whose fetch can crash retrying a request that has already settled",
            "Pin Yarn 4.18.1 or later in mise.toml.",
        ));
    }
    frontseat_plugin::javascript::held_to_pin(
        &package,
        frontseat_plugin::javascript::Manager::Yarn,
        yarn,
        &path,
    )?;
    let text = String::from_utf8(text).map_err(|_| {
        Error::invalid(
            "invalid-lock",
            &lock,
            "the lock is not UTF-8",
            "Write the lock with `yarn install`.",
        )
    })?;
    crate::lock::check(&lock, &text)?;
    let rc = join(root, ".yarnrc.yml");
    let settings = repo.yaml::<Settings>(&rc)?.map(|document| document.value);
    let configured = settings.is_some();
    let settings = settings.unwrap_or(Settings {
        node_linker: None,
        plugins: None,
        npm_registry_server: None,
        npm_scopes: None,
        rest: std::collections::BTreeMap::new(),
    });
    if let Some(setting) = FETCHING
        .iter()
        .find(|setting| settings.rest.contains_key(**setting))
    {
        return Err(not_served(
            "fetch-settings",
            &rc,
            &format!("{setting} changes where or how Yarn fetches, and a fetch reaches npm's registry alone, as itself"),
            "Leave proxies, certificates, credentials and registries out of .yarnrc.yml.",
        ));
    }
    if settings.node_linker.as_deref() != Some("node-modules") {
        return Err(not_served(
            "linker",
            &rc,
            "Yarn's linker is not node-modules, so the install would write no node_modules for a build to read",
            "Write `nodeLinker: node-modules` in .yarnrc.yml.",
        ));
    }
    if settings.plugins.is_some() {
        return Err(not_served(
            "yarn-plugins",
            &rc,
            "Yarn plugins the repository loads are not run yet",
            "Leave plugins out of .yarnrc.yml.",
        ));
    }
    let registry = settings
        .npm_registry_server
        .as_deref()
        .map(|server| server.trim_end_matches('/'));
    if settings.npm_scopes.is_some() || registry.is_some_and(|server| !REGISTRIES.contains(&server))
    {
        return Err(not_served(
            "registry",
            &rc,
            "a registry other than npm's is not reached yet",
            "Leave npmRegistryServer and npmScopes out of .yarnrc.yml.",
        ));
    }
    let manifests = package
        .workspaces
        .as_ref()
        .map(frontseat_plugin::javascript::Workspaces::manifests)
        .unwrap_or_default();
    let mut workspaces = Vec::new();
    if !manifests.is_empty() {
        let patterns: Vec<&str> = manifests
            .iter()
            .map(String::as_str)
            .chain(["!**/node_modules/**"])
            .collect();
        for manifest in repo.glob(root, &patterns)? {
            let Some(directory) =
                beneath(root, &manifest).and_then(|file| file.strip_suffix("/package.json"))
            else {
                continue;
            };
            if let Some(member) = repo.json::<Package>(&manifest)? {
                hooks(&member.value, &manifest)?;
                if member.value.workspaces.is_some() {
                    return Err(not_served(
                        "nested-workspaces",
                        &manifest,
                        "a workspace with workspaces of its own is not installed yet",
                        "List every workspace in the root's package.json.",
                    ));
                }
            }
            workspaces.push(directory.to_string());
        }
        workspaces.sort();
    }
    hooks(&package, &path)?;
    Ok(Some(Install {
        package,
        workspaces,
        manifests,
        configured,
    }))
}

/// Refuses a workspace whose scripts Yarn runs as it installs: what they
/// write, and need, would have to be declared first.
fn hooks(package: &Package, manifest: &str) -> Result<(), Error> {
    for hook in ["preinstall", "install", "postinstall"] {
        if package.scripts.contains_key(hook) {
            return Err(not_served(
                "install-hooks",
                manifest,
                &format!("the workspace's {hook} hook is not run yet: its outputs and lifecycle must be declared before it can run"),
                "Run it as a script of its own, or leave it out.",
            ));
        }
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use crate::plugin::tests::workspace;
    use frontseat_plugin::prelude::*;
    use frontseat_plugin_test::{Files, TestHost, TestPlugin};

    /// A workspace's root that says no name is installed all the same,
    /// named by its directory as no package can be named (`./js`); the
    /// control: a root with a name is named by it.
    #[test]
    fn a_root_with_no_name_is_named_by_its_directory() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development).tool("yarn", "4.19.0");
        let name = |files: Files| {
            let projects = plugin
                .analyze(&TestHost::new(files), &context, &["js"])
                .projects();
            let provided = projects[0].provides[0]
                .coordinate
                .clone()
                .expect("a coordinate");
            (projects[0].name.clone(), provided.name)
        };
        let nameless = workspace().with(
            "js/package.json",
            r#"{"private":true,"workspaces":["packages/*"]}"#,
        );
        assert_eq!(name(nameless), ("./js".to_string(), "./js".to_string()));
        assert_eq!(
            name(workspace()),
            ("portal".to_string(), "portal".to_string())
        );
    }
}
