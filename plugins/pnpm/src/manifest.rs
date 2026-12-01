use frontseat_plugin::javascript::{Manager, Package, PNPM_LOCK};
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::join;
use serde::de::IgnoredAny;
use std::collections::BTreeMap;

/// What a pnpm install is: its root's package, the directories of the
/// workspace's packages beneath it that its lock installs, each relative
/// to the root and sorted, and whether it says how pnpm is configured, in
/// its `pnpm-workspace.yaml`.
pub(super) struct Install {
    pub(super) package: Package,
    pub(super) importers: Vec<String>,
    pub(super) configured: bool,
}

/// The settings of `pnpm-workspace.yaml` that change where pnpm fetches
/// from, how it is let through or who it says it is, or where the store
/// and what it installs are: not served, since a fetch reaches npm's
/// registry alone, as itself, and the install leaves `node_modules`.
const UNSERVED: [&str; 14] = [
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
    let rc = join(root, ".npmrc");
    if repo.read(&rc)?.is_some() {
        return Err(Error::not_served("npmrc", "an .npmrc says where or how pnpm fetches, which is not read yet").at(&rc).help("Move pnpm's settings to pnpm-workspace.yaml, and leave registries and credentials out."));
    }
    let workspace = join(root, "pnpm-workspace.yaml");
    let settings = repo
        .yaml::<BTreeMap<String, IgnoredAny>>(&workspace)?
        .map(|document| document.value);
    let configured = settings.is_some();
    if let Some(setting) = settings
        .iter()
        .flat_map(|settings| UNSERVED.iter().filter(|name| settings.contains_key(**name)))
        .next()
    {
        return Err(Error::not_served("settings", format!("{setting} changes where pnpm fetches from or what it installs where, which is not served yet")).at(&workspace).help("Leave registries, proxies, certificates and the store's and node_modules' places out of pnpm-workspace.yaml."));
    }
    let text = String::from_utf8(text).map_err(|_| {
        Error::invalid(
            "invalid-lock",
            &lock,
            "the lock is not UTF-8",
            "Write the lock with `pnpm install`.",
        )
    })?;
    let importers = crate::lock::importers(&lock, &text)?;
    for manifest in std::iter::once(path.clone()).chain(
        importers
            .iter()
            .map(|importer| join(&join(root, importer), "package.json")),
    ) {
        if let Some(member) = repo.json::<Package>(&manifest)? {
            hooks(&member.value, &manifest)?;
        }
    }
    Ok(Some(Install {
        package,
        importers,
        configured,
    }))
}

/// Refuses a package whose scripts pnpm runs as it installs the
/// workspace: what they write, and need, would have to be declared first.
fn hooks(package: &Package, manifest: &str) -> Result<(), Error> {
    for hook in ["preinstall", "install", "postinstall", "prepare"] {
        if package.scripts.contains_key(hook) {
            return Err(Error::not_served(
                "install-hooks",
                format!("the package's {hook} hook is not run yet: its outputs and lifecycle must be declared before it can run"),
            )
            .at(manifest)
            .help("Run it as a script of its own, or leave it out."));
        }
    }
    Ok(())
}
