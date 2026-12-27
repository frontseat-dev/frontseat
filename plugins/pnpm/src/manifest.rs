use frontseat_plugin::javascript::{Manager, Package, PNPM_LOCK};
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{beneath, join, resolve};
use serde::de::IgnoredAny;
use serde::Deserialize;
use std::collections::BTreeMap;

/// What a pnpm install is: its root's package, the directories of the
/// workspace's packages beneath it that its lock installs, the
/// directories pnpm copies into the install and the tarballs it reads,
/// each relative to the root and sorted, whether it says how pnpm is configured, in its
/// `pnpm-workspace.yaml` and in an `.npmrc`, the patches its
/// `patchedDependencies` name and the pnpmfiles pnpm loads as it
/// installs, each relative to the root.
pub(super) struct Install {
    pub(super) archives: frontseat_plugin::javascript::Archives,
    pub(super) package: Package,
    pub(super) verify_workspace: bool,
    pub(super) importers: Vec<String>,
    pub(super) copied: Vec<String>,
    pub(super) tarballs: Vec<String>,
    pub(super) configured: bool,
    pub(super) npmrc: bool,
    pub(super) patches: Vec<String>,
    pub(super) pnpmfiles: Vec<String>,
    pub(super) hooked: Vec<String>,
}

/// What the plugin reads of `pnpm-workspace.yaml`: the settings whose
/// values it holds to what the actions keep and read, and the name of
/// every other.
#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct Settings {
    #[serde(default)]
    patched_dependencies: BTreeMap<String, String>,
    pnpmfile: Option<Pnpmfile>,
    node_linker: Option<String>,
    enable_global_virtual_store: Option<bool>,
    #[serde(flatten)]
    other: BTreeMap<String, IgnoredAny>,
}

/// The pnpmfile a workspace names: one, or several in order.
#[derive(Deserialize)]
#[serde(untagged)]
enum Pnpmfile {
    One(String),
    Many(Vec<String>),
}

/// The pnpmfiles pnpm loads where no setting names one.
const PNPMFILES: [&str; 2] = [".pnpmfile.cjs", ".pnpmfile.mjs"];

/// The settings of an `.npmrc`, beyond those `pnpm-workspace.yaml` may
/// hold too, that say who pnpm is to a registry or where its hooks are:
/// not served, since fetch uses the configured npm registry,
/// and the plugin gives pnpm the pnpmfile pnpm-workspace.yaml names.
const NPMRC_UNSERVED: [&str; 7] = [
    "username",
    "password",
    "email",
    "alwaysAuth",
    "otp",
    "pnpmfile",
    "globalPnpmfile",
];

/// Whether a setting, by its name in camel case and its value, says where
/// pnpm fetches from or how, or puts the store or what it installs
/// elsewhere than the actions keep: a Plug'n'Play install, whose loader
/// no action keeps, and the global virtual store, which links what is
/// installed into the store, among them.
fn unserved(name: &str, value: Option<&str>) -> bool {
    UNSERVED.contains(&name)
        || name.starts_with("nodeMirror")
        || (name == "nodeLinker" && value == Some("pnp"))
        || (name == "enableGlobalVirtualStore" && value == Some("true"))
}

/// A setting of an `.npmrc` by its name in camel case, as
/// `pnpm-workspace.yaml` names it.
fn camel(key: &str) -> String {
    let mut out = String::with_capacity(key.len());
    let mut upper = false;
    for c in key.chars() {
        if c == '-' {
            upper = true;
        } else if upper {
            out.push(c.to_ascii_uppercase());
            upper = false;
        } else {
            out.push(c);
        }
    }
    out
}

/// Holds an `.npmrc` to what the plugin serves: no registry, credential,
/// proxy, certificate or place of the store or of what is installed, and
/// no pnpmfile, by any setting's name, its value never repeated. It is
/// read as npm's `ini` reads it, after its byte-order mark: lines split
/// at any run of carriage returns and line feeds, a line that starts with
/// `;` or `#` a comment, a key and a value each unquoted, or cut at an
/// inline comment; a section's keys are held as any. A key that names a
/// variable may become any setting, and is refused.
fn npmrc(text: &[u8], path: &str) -> Result<(), Error> {
    let text = String::from_utf8_lossy(text);
    let text = text.strip_prefix('\u{feff}').unwrap_or(&text);
    for line in text.split(['\r', '\n']) {
        let line = line.trim();
        if line.is_empty()
            || line.starts_with('#')
            || line.starts_with(';')
            || line.starts_with('[')
        {
            continue;
        }
        let (key, value) = match line.split_once('=') {
            Some((key, value)) => (unquoted(key), unquoted(value)),
            None => (unquoted(line), "true".to_string()),
        };
        let key = key.strip_suffix("[]").unwrap_or(&key);
        let name = camel(key);
        if key.starts_with("//")
            || key.starts_with('@')
            || key.starts_with('_')
            || key.contains("${")
            || NPMRC_UNSERVED.contains(&name.as_str())
            || unserved(&name, Some(&value))
        {
            return Err(Error::not_served(
                "npmrc",
                "a setting of the .npmrc says where or how pnpm fetches, who it is, or where its store, what it installs or its hooks are, which is not served yet",
            )
            .at(path)
            .help("Leave registries, credentials, proxies, certificates, the store's and node_modules' places and pnpmfiles out of .npmrc."));
        }
    }
    Ok(())
}

/// A key or a value of an `.npmrc` as npm's `ini` reads it (`unsafe`):
/// trimmed; quoted, its quotes dropped and a double-quoted one read as a
/// JSON string; else cut at the first `;` or `#` no backslash escapes.
fn unquoted(raw: &str) -> String {
    let raw = raw.trim();
    let quoted = |q: char| raw.len() >= 2 && raw.starts_with(q) && raw.ends_with(q);
    if quoted('\'') {
        return raw[1..raw.len() - 1].to_string();
    }
    if quoted('"') {
        return serde_json::from_str::<String>(raw).unwrap_or_else(|_| raw.to_string());
    }
    let mut out = String::with_capacity(raw.len());
    let mut escaped = false;
    for c in raw.chars() {
        if escaped {
            if !matches!(c, '\\' | ';' | '#') {
                out.push('\\');
            }
            out.push(c);
            escaped = false;
        } else if matches!(c, ';' | '#') {
            break;
        } else if c == '\\' {
            escaped = true;
        } else {
            out.push(c);
        }
    }
    if escaped {
        out.push('\\');
    }
    out.trim().to_string()
}

/// A file a setting names, relative to the workspace's root, refused
/// where it is beyond that root.
fn beneath_root(file: &str, path: &str) -> Result<String, Error> {
    resolve("", file).ok_or_else(|| {
        Error::not_served(
            "files-beyond-workspace",
            "a setting names a file beyond the workspace's root, which no action of the workspace is given",
        )
        .at(path)
        .help("Keep the patches and pnpmfiles pnpm reads beneath the workspace's root.")
    })
}

/// The settings of `pnpm-workspace.yaml` that change where pnpm fetches
/// from, how it is let through or who it says it is, or where the store
/// and what it installs are: not served, since fetch uses the configured npm
/// registry and the install leaves `node_modules`. The
/// registry is held on the command line too, which wins over every file;
/// these are what that cannot hold: what a proxy or an address of this
/// machine lets through, a Node pnpm would fetch and run itself
/// (`useNodeVersion`, `nodeMirror:*`, `executionEnv`), and what pnpm loads
/// or reads from a file or a package no action is given (`globalPnpmfile`,
/// `configDependencies`, `onlyBuiltDependenciesFile`). A setting the plugin
/// does not know is let through: refusing every one would refuse what
/// pnpm serves.
const UNSERVED: [&str; 21] = [
    "proxy",
    "localAddress",
    "useNodeVersion",
    "executionEnv",
    "globalPnpmfile",
    "configDependencies",
    "onlyBuiltDependenciesFile",
    "registry",
    "registries",
    "httpProxy",
    "httpsProxy",
    "noProxy",
    "ca",
    "cafile",
    "cert",
    "key",
    "strictSsl",
    "storeDir",
    "virtualStoreDir",
    "modulesDir",
    "cacheDir",
];

/// The install whose root is `root`, where its directory holds a
/// `pnpm-lock.yaml`; none elsewhere, a workspace package's directory
/// among them.
pub(super) fn read(repo: &Repository, root: &str) -> Result<Option<Install>, Error> {
    // A package of an install above is that install's, and no project of
    // its own. A package no pnpm install serves is Yarn's, npm's, or no
    // one's: a repository installs with one of npm, Yarn and pnpm, and
    // lists the one plugin.
    let Some((package, pnpm)) =
        frontseat_plugin::javascript::install_root(repo, root, Manager::Pnpm)?
    else {
        return Ok(None);
    };
    let path = join(root, "package.json");
    // pnpm 12's fetch fails on the grid, taking a lock in its store where
    // it may not (`pnpm-store-operation-locks`), which is not understood
    // yet; a store of pnpm before 9 is not of the lock this reads.
    match pnpm.split('.').next().and_then(|major| major.parse::<u64>().ok()) {
        Some(9..=11) => {}
        Some(_) => {
            return Err(Error::invalid(
                "unsupported-pnpm",
                &path,
                "the repository pins a pnpm other than 9, 10 or 11: pnpm 12's fetch fails taking a lock in its store, and a store before pnpm 9 is not of the lock this reads",
                "Pin pnpm 11 in mise.toml.",
            ))
        }
        None => {
            return Err(Error::invalid(
                "inexact-pnpm",
                &path,
                "the repository pins pnpm by no version whose major can be read",
                "Pin pnpm at an exact version, 11.x, in mise.toml.",
            ))
        }
    }
    frontseat_plugin::javascript::held_to_pin(&package, Manager::Pnpm, pnpm, &path)?;
    let lock = join(root, PNPM_LOCK);
    let Some(text) = repo.read(&lock)? else {
        return Ok(None);
    };
    let present = repo.glob(root, &[".npmrc", PNPMFILES[0], PNPMFILES[1]])?;
    let is_present = |name: &str| present.iter().any(|file| beneath(root, file) == Some(name));
    let rc = join(root, ".npmrc");
    let has_npmrc = is_present(".npmrc");
    if has_npmrc {
        if let Some(text) = repo.read(&rc)? {
            npmrc(&text, &rc)?;
        }
    }
    let workspace = join(root, "pnpm-workspace.yaml");
    let settings = repo
        .yaml::<Settings>(&workspace)?
        .map(|document| document.value);
    let configured = settings.is_some();
    if let Some(settings) = &settings {
        let linker = settings.node_linker.as_deref();
        let global = settings
            .enable_global_virtual_store
            .map(|on| if on { "true" } else { "false" });
        for (name, value) in settings
            .other
            .keys()
            .map(|name| (name.as_str(), None))
            .chain([("nodeLinker", linker), ("enableGlobalVirtualStore", global)])
        {
            if unserved(name, value) {
                return Err(Error::not_served("settings", format!("{name} changes where pnpm fetches from or what it installs where, which is not served yet")).at(&workspace).help("Leave registries, proxies, certificates, the store's and node_modules' places, Plug'n'Play and the global virtual store out of pnpm-workspace.yaml."));
            }
        }
    }
    let mut patches = Vec::new();
    for patch in settings
        .iter()
        .flat_map(|settings| settings.patched_dependencies.values())
    {
        patches.push(beneath_root(patch, &workspace)?);
    }
    for patch in package
        .pnpm
        .iter()
        .flat_map(|pnpm| pnpm.patched_dependencies.values())
    {
        patches.push(beneath_root(patch, &path)?);
    }
    patches.sort();
    patches.dedup();
    let pnpmfiles = match settings
        .as_ref()
        .and_then(|settings| settings.pnpmfile.as_ref())
    {
        Some(Pnpmfile::One(file)) => vec![beneath_root(file, &workspace)?],
        Some(Pnpmfile::Many(files)) => files
            .iter()
            .map(|file| beneath_root(file, &workspace))
            .collect::<Result<_, _>>()?,
        None => PNPMFILES
            .iter()
            .filter(|name| is_present(name))
            .map(|name| (*name).to_string())
            .collect(),
    };
    let text = String::from_utf8(text).map_err(|_| {
        Error::invalid(
            "invalid-lock",
            &lock,
            "the lock is not UTF-8",
            "Write the lock with `pnpm install`.",
        )
    })?;
    let crate::lock::Lock {
        archives,
        importers,
        copied,
        tarballs,
    } = crate::lock::read(&lock, &text)?;
    let mut hooked = Vec::new();
    if frontseat_plugin::javascript::has_install_hooks(&package, "pnpm") {
        hooked.push("package.json".into());
    }
    for importer in &importers {
        let relative = join(importer, "package.json");
        if let Some(member) = repo.json::<Package>(&join(root, &relative))? {
            if frontseat_plugin::javascript::has_install_hooks(&member.value, "pnpm") {
                hooked.push(relative);
            }
        }
    }
    // The native fetcher delegation was verified with pnpm 11.21.
    // Never enable hooks in a project with a user pnpmfile.
    let delegate = pnpm
        .strip_prefix("11.")
        .and_then(|v| v.split('.').next()?.parse::<u32>().ok())
        .is_some_and(|minor| minor >= 21)
        && pnpmfiles.is_empty()
        && copied.is_empty()
        && tarballs.is_empty();
    Ok(Some(Install {
        archives: if delegate {
            archives
        } else {
            Default::default()
        },
        verify_workspace: pnpm.starts_with("11.")
            && !importers.is_empty()
            && pnpmfiles.is_empty()
            && copied.is_empty(),
        package,
        importers,
        copied,
        tarballs,
        configured,
        npmrc: has_npmrc,
        patches,
        pnpmfiles,
        hooked,
    }))
}
