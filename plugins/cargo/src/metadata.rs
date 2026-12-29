//! What cargo says a package is: `cargo metadata`, run as an evaluation
//! of the package and read here. Which workspace it is a member of, what
//! it depends on by path, and what its library and examples are built
//! as are cargo's to say; nothing here says them again.

use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{beneath, join, plain, up_from, Evaluation};
use serde::Deserialize;
use std::collections::BTreeSet;

use crate::actions::RUST;
use crate::plugin::CONFIGURATION;

/// The name of the evaluation of a package.
pub(super) const EVALUATION: &str = frontseat_plugin::kinds::EVALUATE;

/// The evaluation of a package: `cargo metadata` of its workspace, of
/// the workspace's members alone (`--no-deps`), so that it resolves
/// nothing and reads no crate. Keep directory membership and target
/// paths for Cargo's glob and target discovery, without source bodies.
/// It runs in the package's directory, so that cargo finds
/// its workspace as it does for every action.
pub(super) fn evaluate() -> Action {
    asking(EVALUATION.into(), &[])
}

/// An evaluation by `cargo metadata` of the members of a workspace,
/// with these arguments more.
fn asking(name: String, more: &[&str]) -> Action {
    let arguments = [
        &[
            "cargo",
            "metadata",
            "--no-deps",
            "--offline",
            "--format-version",
            "1",
        ],
        more,
    ]
    .concat();
    Action::new(name, Command::new(arguments))
        .tool(RUST)
        .evaluate(ResultSource::stdout())
        .inputs(
            [Input::repository_discovery(
                Vec::new(),
                // Cargo can include arbitrary TOML configuration files.
                [
                    "**",
                    "!**/*.toml",
                    "!**/.cargo/config",
                    "!**/Cargo.lock",
                    "!**/mise.lock",
                    "!**/rust-toolchain",
                ]
                .map(String::from)
                .to_vec(),
            )]
            .into_iter()
            .chain(CONFIGURATION.iter().copied().map(Input::source)),
        )
}

/// The further evaluation of a package depended on by path that is no
/// member of the package's workspace: `cargo metadata` of that package's
/// manifest, so that what the package requires was read by cargo, as the
/// host holds a Plan's requirements to be. With `--no-deps`, cargo reads
/// the manifest of what a package depends on by path only where the
/// package is in a workspace, and then not of one the workspace excludes
/// (`Workspace::find_members` and `find_path_deps`, cargo's
/// `src/workspace/workspace.rs` at 25a58ceed); what it prints does not
/// say which, so every one that is no member is asked of cargo.
fn asked_of(root: &str, name: &str, at: &str) -> Result<Action, Error> {
    let manifest = format!("{}{}", up_from(root)?, join(at, "Cargo.toml"));
    Ok(asking(
        format!("{EVALUATION}/path/{name}"),
        &["--manifest-path", &manifest],
    ))
}

/// What `cargo metadata` prints, of what is read here.
#[derive(Deserialize)]
struct Printed {
    packages: Vec<Package>,
    workspace_members: Vec<String>,
    workspace_root: String,
}

#[derive(Deserialize)]
struct Package {
    name: String,
    id: String,
    manifest_path: String,
    dependencies: Vec<Dependency>,
    targets: Vec<Target>,
    metadata: Option<Metadata>,
}

#[derive(Deserialize)]
struct Metadata {
    frontseat: Option<Bindings>,
}

#[derive(Deserialize)]
struct Bindings {
    #[serde(default)]
    artifacts: Vec<Artifact>,
}

#[derive(Deserialize)]
struct Artifact {
    manifest: String,
    path: String,
}

/// A dependency as the manifest declares it.
#[derive(Deserialize)]
struct Dependency {
    /// The package's own name.
    name: String,
    /// The key the manifest writes it under, where that is not its name.
    rename: Option<String>,
    /// Where it is, where it is found by path.
    path: Option<String>,
}

/// A target of a package: what cargo builds of it.
#[derive(Deserialize)]
pub(super) struct Target {
    pub(super) name: String,
    pub(super) kind: Vec<String>,
    pub(super) crate_types: Vec<String>,
    #[serde(rename = "required-features")]
    pub(super) required_features: Option<Vec<String>>,
}

/// A dependency of the package found by path, as cargo says it.
pub(super) struct ByPath {
    /// Its directory, in the repository.
    at: String,
    /// The package's name.
    pub(super) name: String,
    /// The key the manifest writes it under.
    pub(super) key: String,
}

/// What cargo says of a package.
pub(super) struct Said {
    /// The directory of its workspace's root, in the repository.
    pub(super) workspace: String,
    /// Whether the workspace has members besides the package.
    pub(super) others: bool,
    /// What it depends on by path, each once, in the order cargo says.
    pub(super) by_path: Vec<ByPath>,
    /// Its targets.
    pub(super) targets: Vec<Target>,
    pub(super) artifacts: Vec<Requirement>,
    /// The further evaluations of what it depends on by path that is no
    /// member of its workspace (`asked_of`).
    pub(super) further: Vec<Action>,
    /// Whether every further evaluation has run.
    pub(super) complete: bool,
}

/// An evaluation whose answer is not as cargo writes one.
fn unread(manifest: &str, why: &str) -> Error {
    Error::invalid(
        "unread-evaluation",
        manifest,
        format!("what cargo metadata left could not be read: {why}"),
        "Run `cargo metadata --no-deps` in the package, and fix what it says.",
    )
}

// Cargo prints canonical paths. Do not normalize a path across a boundary.
fn canonical_relative(path: &str) -> bool {
    !path.contains('\0') && plain(path) && !path.split('/').any(|part| part == ".")
}

// Cargo rejects duplicate member names (workspace/workspace.rs at 25a58ceed).
// On a worker with a private directory, the requested member's manifest
// locates the repository even when the workspace itself is nested.
fn worker_root(printed: &Printed, name: &str, manifest: &str) -> Result<String, Error> {
    let mut members = printed.packages.iter().filter(|p| p.name == name);
    let Some(member) = members.next() else {
        return Err(unread(manifest, "it names no package of this manifest"));
    };
    if members.next().is_some() {
        return Err(unread(manifest, "it repeats the package name"));
    }
    member
        .manifest_path
        .strip_suffix(manifest)
        .and_then(|prefix| prefix.strip_suffix('/'))
        .filter(|dir| dir.strip_prefix('/').is_some_and(canonical_relative))
        .map(str::to_owned)
        .ok_or_else(|| {
            unread(
                manifest,
                "the package manifest is not at its repository path",
            )
        })
}

fn within(at_root: &str, manifest: &str, path: &str) -> Result<String, Error> {
    if path == at_root {
        return Ok(String::new());
    }
    beneath(at_root, path)
        .filter(|relative| canonical_relative(relative))
        .map(str::to_string)
        .ok_or_else(|| {
            unread(
                manifest,
                &format!("it names {path}, outside the repository"),
            )
        })
}

/// Reads what the package's evaluation left; none where it has not run.
pub(super) fn read(
    repo: &Repository,
    root: &str,
    name: &str,
    evaluations: &[Evaluation],
) -> Result<Option<Said>, Error> {
    let manifest = join(root, "Cargo.toml");
    let Some(evaluation) = evaluations
        .iter()
        .find(|evaluation| evaluation.root == root && evaluation.action == EVALUATION)
    else {
        return Ok(None);
    };
    let printed: Printed = serde_json::from_slice(&evaluation.content)
        .map_err(|error| unread(&manifest, &error.to_string()))?;
    let dynamic;
    let at_root = if repo.root().is_empty() {
        dynamic = worker_root(&printed, name, &manifest)?;
        &dynamic
    } else {
        repo.root().trim_end_matches('/')
    };
    let workspace = within(at_root, &manifest, &printed.workspace_root)?;
    // The directory of every member, and the package's own.
    let mut members = BTreeSet::new();
    let mut remaining = BTreeSet::new();
    for id in printed.workspace_members {
        if !remaining.insert(id) {
            return Err(unread(&manifest, "it repeats a workspace member ID"));
        }
    }
    let mut own = None;
    for package in printed.packages {
        if !remaining.remove(&package.id) {
            return Err(unread(
                &manifest,
                "the package is not a unique workspace member",
            ));
        }
        let at = within(at_root, &manifest, &package.manifest_path)?;
        let (directory, file) = at.rsplit_once('/').unwrap_or(("", &at));
        if file != "Cargo.toml" {
            return Err(unread(
                &manifest,
                "it names a manifest that is no Cargo.toml",
            ));
        }
        if !members.insert(directory.to_string()) {
            return Err(unread(&manifest, "it repeats a member manifest"));
        }
        if at == manifest && package.name == name {
            own = Some(package);
        }
    }
    let Some(own) = own else {
        return Err(unread(&manifest, "it names no package of this manifest"));
    };
    if !remaining.is_empty() {
        return Err(unread(&manifest, "a workspace member has no package"));
    }
    let others = members.len() > 1;
    let mut by_path: Vec<ByPath> = Vec::new();
    for dependency in own.dependencies {
        let Some(path) = dependency.path else {
            continue;
        };
        let at = within(at_root, &manifest, &path).map_err(|_| {
            Error::invalid(
                "dependency-outside-repository",
                &manifest,
                format!(
                    "the package depends on {} by a path outside the repository, {path}, which no action is given",
                    dependency.name
                ),
                "Keep what a package depends on by path within its repository.",
            )
        })?;
        if let Some(previous) = by_path.iter().find(|each| each.name == dependency.name) {
            if previous.at != at {
                return Err(Error::not_served(
                    "ambiguous-path-dependency",
                    format!(
                        "two path dependencies named {} point to {} and {}; Frontseat identifies Cargo packages in one repository by crate name",
                        dependency.name, previous.at, at
                    ),
                )
                .at(&manifest)
                .help("Use a single path for that crate, or distinct package names for the two paths."));
            }
            continue;
        }
        if repo.root().is_empty() {
            // The host tracks this exact read, including on a cached Plan.
            let provider = crate::manifest::read(repo, &at)?.and_then(|read| read.manifest.package);
            if provider.as_ref().map(|package| &package.name) != Some(&dependency.name) {
                return Err(unread(
                    &manifest,
                    &format!(
                        "{} does not declare package {}",
                        join(&at, "Cargo.toml"),
                        dependency.name
                    ),
                ));
            }
        }
        by_path.push(ByPath {
            at,
            key: dependency.rename.unwrap_or_else(|| dependency.name.clone()),
            name: dependency.name,
        });
    }
    let mut further = Vec::new();
    let mut complete = true;
    for dependency in &by_path {
        if members.contains(&dependency.at) {
            continue;
        }
        let action = asked_of(root, &dependency.name, &dependency.at)?;
        if !evaluations
            .iter()
            .any(|evaluation| evaluation.root == root && evaluation.action == action.name)
        {
            complete = false;
        }
        further.push(action);
    }
    // Cargo reports file dependencies in package metadata but never opens
    // their producers. Verify each named manifest on the worker as well as
    // in Plan so an artifact dependency has the same evidence on plain REAPI.
    let mut artifacts = Vec::new();
    let mut seen = BTreeSet::new();
    if let Some(bindings) = own.metadata.and_then(|m| m.frontseat) {
        for artifact in bindings.artifacts {
            if !canonical_relative(&artifact.manifest) || !canonical_relative(&artifact.path) {
                return Err(unread(
                    &manifest,
                    "artifact paths must be relative to the package",
                ));
            }
            let provider = join(root, &artifact.manifest);
            let path = join(root, &artifact.path);
            if !seen.insert(path.clone()) || repo.read(&path)?.is_some() {
                return Err(unread(
                    &manifest,
                    &format!("artifact {path} is duplicated or present in the checkout"),
                ));
            }
            let bytes = repo.read(&provider)?.ok_or_else(|| {
                unread(&manifest, &format!("missing artifact manifest {provider}"))
            })?;
            let name = format!("{EVALUATION}/artifact/{}", artifacts.len());
            if let Some(e) = evaluations
                .iter()
                .find(|e| e.root == root && e.action == name)
            {
                if e.content != bytes {
                    return Err(unread(
                        &manifest,
                        &format!("artifact manifest {provider} changed during evaluation"),
                    ));
                }
            } else {
                complete = false;
            }
            further.push(
                Action::new(
                    name,
                    Command::new(["cat".to_string(), format!("./{}", artifact.manifest)]),
                )
                .evaluate(ResultSource::stdout())
                .inputs([Input::source(frontseat_plugin::repository::literal(
                    &artifact.manifest,
                ))]),
            );
            artifacts.push(Requirement {
                coordinate: Some(Coordinate::file(path)),
                ..Default::default()
            });
        }
    }
    Ok(Some(Said {
        artifacts,
        workspace,
        others,
        by_path,
        targets: own.targets,
        further,
        complete,
    }))
}
