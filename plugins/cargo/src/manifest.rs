use std::collections::BTreeMap;

use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{join, line_of, resolve};
use frontseat_plugin::toml::{Spanned, Value};
use serde::Deserialize;

type Dependencies = BTreeMap<String, Spanned<Value>>;

/// Declares a struct of what a manifest table holds, given with its own
/// fields, and adds the three kinds of dependency cargo reads in it,
/// each by its key and with where it is written: only where, since what
/// a dependency is, is cargo's to say (`crate::metadata`). The top of a
/// manifest and a `[target.…]` table hold the same three, and are
/// declared through this so the three are written once; serde's
/// `flatten` would read them without their spans.
macro_rules! with_dependencies {
    (
        $(#[$meta:meta])*
        $vis:vis struct $name:ident {
            $($(#[$field_meta:meta])* $field_vis:vis $field:ident: $ty:ty,)*
        }
    ) => {
        $(#[$meta])*
        $vis struct $name {
            $($(#[$field_meta])* $field_vis $field: $ty,)*
            #[serde(default)]
            dependencies: Dependencies,
            dev_dependencies: Option<Dependencies>,
            #[serde(rename = "dev_dependencies")]
            old_dev_dependencies: Option<Dependencies>,
            build_dependencies: Option<Dependencies>,
            #[serde(rename = "build_dependencies")]
            old_build_dependencies: Option<Dependencies>,
        }

        impl $name {
            fn dependency_tables(&self) -> [Option<&Dependencies>; 3] {
                [
                    Some(&self.dependencies),
                    self.dev_dependencies.as_ref().or(self.old_dev_dependencies.as_ref()),
                    self.build_dependencies.as_ref().or(self.old_build_dependencies.as_ref()),
                ]
            }
        }
    };
}

with_dependencies! {
    /// What a Cargo.toml says that this plugin reads before cargo is
    /// asked: whether it is a package and its name, and whether it is,
    /// or names, a workspace's root, to find the lock its crates are
    /// fetched from. The rest is cargo's, which reads the same file.
    #[derive(Deserialize, Default)]
    #[serde(rename_all = "kebab-case")]
    pub(super) struct Manifest {
        pub(super) package: Option<Package>,
        pub(super) workspace: Option<Workspace>,
        #[serde(default)]
        target: BTreeMap<String, Target>,
    }
}

with_dependencies! {
    /// A `[target.…]` table's dependencies, as at the top of a manifest.
    #[derive(Deserialize, Default)]
    #[serde(rename_all = "kebab-case")]
    struct Target {}
}

#[derive(Deserialize, Default)]
pub(super) struct Package {
    pub(super) name: String,
    /// The workspace's root, where the package names it
    /// (`package.workspace`), relative to the package.
    workspace: Option<String>,
    metadata: Option<Metadata>,
}

#[derive(Deserialize)]
struct Metadata {
    frontseat: Option<Bindings>,
}

#[derive(Deserialize)]
struct Bindings {
    #[serde(default)]
    artifacts: Vec<Spanned<Value>>,
}

#[derive(Deserialize, Default)]
pub(super) struct Workspace {
    members: Option<Vec<String>>,
    #[serde(default)]
    exclude: Vec<String>,
}

/// A package's manifest as read, with its text for the lines things are on.
pub(super) struct Read {
    pub(super) manifest: Manifest,
    text: String,
}

/// Reads a Cargo.toml, or says it is not there.
pub(super) fn read(repo: &Repository, dir: &str) -> Result<Option<Read>, Error> {
    let Some(typed) = repo.toml::<Manifest>(&join(dir, "Cargo.toml"))? else {
        return Ok(None);
    };
    Ok(Some(Read {
        manifest: typed.value,
        text: typed.text,
    }))
}

impl Read {
    pub(super) fn artifact_line(&self, index: usize) -> Option<i32> {
        let artifact = self
            .manifest
            .package
            .as_ref()?
            .metadata
            .as_ref()?
            .frontseat
            .as_ref()?
            .artifacts
            .get(index)?;
        Some(line_of(&self.text, Some(artifact.span().start)))
    }

    /// The line a dependency is written on, by the key the manifest
    /// writes it under: at the top or for some targets, of any kind.
    /// Zero where it is written nowhere here.
    pub(super) fn line_of_dependency(&self, key: &str) -> i32 {
        // Cargo reads the older underscore spelling up through edition
        // 2021, preferring the hyphenated spelling if both are present
        // (cargo tests/testsuite/bad_config.rs).
        let at = self
            .manifest
            .dependency_tables()
            .into_iter()
            .chain(
                self.manifest
                    .target
                    .values()
                    .flat_map(Target::dependency_tables),
            )
            .flatten()
            .filter_map(|table| table.get(key))
            .map(|spanned| spanned.span().start)
            .min();
        at.map_or(0, |at| line_of(&self.text, Some(at)))
    }
}

/// The directory of the root of the workspace a package is in, as cargo
/// finds it (`Workspace::find_root` and `find_workspace_root_with_loader`
/// in cargo's `src/workspace/workspace.rs`, at 25a58ceed): the package's
/// own where it is a workspace's root; the root it names
/// (`package.workspace`); else, of each directory above it, the nearest
/// whose manifest is a workspace's root that does not exclude the
/// package, or names a root itself. None where there is none, within
/// the repository.
///
/// It finds only the lock the package's crates are fetched from, before
/// cargo is asked; whether the package is a member, cargo says when it
/// is asked, and the root cargo says is held to this one
/// (`crate::metadata`), so a package is never built from another lock.
pub(super) fn workspace_root(
    repo: &Repository,
    root: &str,
    own: &Read,
) -> Result<Option<String>, Error> {
    if own.manifest.workspace.is_some() {
        return Ok(Some(root.to_string()));
    }
    if let Some(pointer) = own.manifest.package.as_ref().and_then(pointer) {
        return Ok(pointed(root, pointer));
    }
    let manifest = join(root, "Cargo.toml");
    let mut dir = root;
    while !dir.is_empty() {
        dir = dir.rsplit_once('/').map_or("", |(parent, _)| parent);
        // cargo looks no further up than a package it unpacked.
        if dir == "target/package" || dir.ends_with("/target/package") {
            break;
        }
        let Some(above) = read(repo, dir)? else {
            continue;
        };
        if let Some(workspace) = &above.manifest.workspace {
            if !excluded(dir, workspace, &manifest) {
                return Ok(Some(dir.to_string()));
            }
        } else if let Some(pointer) = above.manifest.package.as_ref().and_then(pointer) {
            return Ok(pointed(dir, pointer));
        }
    }
    Ok(None)
}

/// The root a package names, where it names one.
fn pointer(package: &Package) -> Option<&str> {
    package.workspace.as_deref()
}

/// The directory a root named relative to `dir` is, where it is in the
/// repository: one outside it is none that can be built here, and cargo,
/// asked, says so.
fn pointed(dir: &str, pointer: &str) -> Option<String> {
    resolve(dir, pointer)
}

/// Whether a workspace's root excludes a manifest, as cargo has it
/// (`WorkspaceRootConfig::is_excluded`): an entry of `exclude` holds it,
/// and none of `members` does, each joined to the root and compared part
/// by part (`Path::starts_with`), as written: a `.` part is no part, and
/// one with a `..` part, which cargo does not resolve, holds nothing.
fn excluded(dir: &str, workspace: &Workspace, manifest: &str) -> bool {
    let holds = |entry: &String| {
        let parts: Vec<&str> = entry
            .split('/')
            .filter(|part| !part.is_empty() && *part != ".")
            .collect();
        if entry.starts_with('/') || parts.contains(&"..") {
            return false;
        }
        let held = join(dir, &parts.join("/"));
        held.is_empty() || manifest == held || manifest.starts_with(&format!("{held}/"))
    };
    let explicit = workspace
        .members
        .as_ref()
        .is_some_and(|members| members.iter().any(holds));
    !explicit && workspace.exclude.iter().any(holds)
}
