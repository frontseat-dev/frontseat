use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{beneath, join, resolve, Evaluation, TomlTable};
use frontseat_plugin::toml::{self, Value};
use frontseat_plugin::Plan;

use crate::actions::{fetches, report, RUST, WASM};
use crate::inputs::input_sets;
use crate::lock::{Fetching, Lock};
use crate::manifest::{read, workspace_root, Read};
use crate::metadata::{self, Dependencies};

pub(super) struct CargoPlugin;

/// What cargo reads of a workspace besides a package's own files, each
/// at the workspace's root: the configuration of rustfmt and clippy.
/// The workspace's manifest and lock are the repository's where the
/// package is built in place, and are otherwise written for each run,
/// narrowed to the packages present (`arrange`).
const AT_THE_ROOT: &[&str] = &[
    "rustfmt.toml",
    ".rustfmt.toml",
    "clippy.toml",
    ".clippy.toml",
];

/// cargo's configuration, as cargo reads it in the directory it runs in
/// and in each above it: the package's own, and, for the workspace, of
/// each directory above the package up to the repository's root.
pub(crate) const CONFIGURATION: &[&str] = &[".cargo/config.toml", ".cargo/config"];

fn configurations(root: &str) -> impl Iterator<Item = String> + '_ {
    std::iter::successors(Some(root), |dir| {
        (!dir.is_empty()).then(|| dir.rsplit_once('/').map_or("", |(parent, _)| parent))
    })
    .flat_map(|dir| CONFIGURATION.iter().map(move |name| join(dir, name)))
}

/// Cargo metadata --no-deps lists declared paths even when Cargo will
/// substitute a different crate at build time. Check for overrides only
/// when the reported graph would otherwise allow a separate build.
fn unmodified_paths(repo: &Repository, root: &str, workspace: &str) -> Result<bool, Error> {
    for path in configurations(root) {
        if repo.read(&path)?.is_some() {
            return Ok(false);
        }
    }
    Ok(repo
        .toml_table(&join(workspace, "Cargo.toml"))?
        .is_some_and(|table| !table.contains_key("patch") && !table.contains_key("replace")))
}

impl Plugin for CargoPlugin {
    fn describe(&self) -> Description {
        Description {
            name: "cargo".into(),
            // Discover package and workspace manifests outside Cargo's output tree.
            interests: vec!["**/Cargo.toml".into(), "!**/target/**".into()],
            options: vec![
                PluginOption::new(WASM, frontseat_plugin::Value::Bool(false)).entity_settable(),
            ],
            ..Default::default()
        }
    }

    // A package of a workspace whose lock holds crates of crates.io alone
    // is built in place (`in_place`), and nothing is written for it.
    //
    // Every action of a package of any other workspace is run under the
    // one manifest and lock narrowed to the packages present: the package
    // and what it was handed, so the answer is the same whichever actions
    // were named. cargo loads every member a workspace names, so one that
    // is not there would stop the build; the rest of the root manifest,
    // what the members inherit and how they are built, is kept as it is.
    // The lock is cargo's own text with only the packages present and what
    // the lock says they depend on. That is what cargo would write for the
    // narrowed workspace only where no member left out turns on a feature
    // of a crate kept that brings a crate of its own: cargo then refuses
    // it under `--locked`, and nothing here can tell. A package in no
    // workspace needs nothing written.
    fn arrange(
        &self,
        repo: &Repository,
        root: &str,
        _actions: &[String],
        handed: &[Handoff],
    ) -> Result<Vec<File>, Error> {
        repo.pinned(RUST, &join(root, "Cargo.toml"))?;
        let Some(own) = read(repo, root)? else {
            return Err(Error::invalid(
                "invalid-manifest",
                &join(root, "Cargo.toml"),
                "there is no Cargo.toml here",
                "Add a Cargo.toml with a [package] table.",
            ));
        };
        let Some(ws) = workspace_root(repo, root, &own)? else {
            return Ok(Vec::new());
        };
        if ws == root {
            return Ok(Vec::new());
        }
        let manifest = join(&ws, "Cargo.toml");
        let Some(table) = repo.toml_table(&manifest)? else {
            return Ok(Vec::new());
        };
        let lock = join(&ws, "Cargo.lock");
        let Some(parsed) = Lock::read(repo, &lock)? else {
            return Err(missing_lock(&manifest, &join(root, "Cargo.toml")));
        };
        if in_place(&parsed) {
            return Ok(Vec::new());
        }
        let crates: Vec<_> = handed
            .iter()
            .filter(|h| {
                h.coordinate
                    .as_ref()
                    .is_some_and(|c| c.ecosystem == "cargo")
            })
            .collect();
        let mut present: Vec<String> = crates
            .iter()
            .filter_map(|each| each.coordinate.as_ref().map(|c| c.name.clone()))
            .collect();
        if let Some(package) = own.manifest.package.as_ref() {
            present.push(package.name.clone());
        }
        // Of the root manifest, what is the workspace's: not a package that
        // may be declared beside it, whose files are not here.
        let mut narrowed = TomlTable::new();
        for key in ["workspace", "profile", "patch", "replace"] {
            if let Some(value) = table.get(key) {
                narrowed.insert(key.into(), value.clone());
            }
        }
        let mut members: Vec<String> = crates
            .iter()
            .filter_map(|each| resolve(root, &each.into))
            .chain([root.to_string()])
            .map(|dir| beneath(&ws, &dir).unwrap_or(&dir).to_string())
            .collect();
        members.sort();
        members.dedup();
        let Some(Value::Table(workspace)) = narrowed.get_mut("workspace") else {
            return Ok(Vec::new());
        };
        for key in ["members", "default-members", "exclude"] {
            workspace.remove(key);
        }
        workspace.insert(
            "members".into(),
            Value::Array(members.into_iter().map(Value::String).collect()),
        );
        let content = toml::to_string(&narrowed).map_err(|error| {
            Error::invalid(
                "invalid-manifest",
                &manifest,
                format!("the workspace manifest cannot be written back: {error}"),
                "Keep the workspace manifest to what cargo documents.",
            )
        })?;
        let narrowed = parsed.narrowed(&present);
        Ok(vec![
            File {
                path: manifest,
                content: content.into_bytes(),
                executable: false,
            },
            File {
                path: lock,
                content: narrowed.into_bytes(),
                executable: false,
            },
        ])
    }

    fn report(
        &self,
        repo: &Repository,
        root: &str,
        action: &str,
        printed: &Printed,
    ) -> Result<Vec<Diagnostic>, Error> {
        let workspace = match read(repo, root)? {
            Some(own) => workspace_root(repo, root, &own)?.unwrap_or_else(|| root.to_string()),
            None => root.to_string(),
        };
        Ok(report(root, &workspace, action, printed))
    }

    // What a package is, of what it depends on by path and what its
    // targets are, is cargo's to say: its evaluation asks it, and the
    // package is planned from what it left.
    fn plan(
        &self,
        repo: &Repository,
        root: &str,
        evaluations: &[Evaluation],
    ) -> Result<Plan, Error> {
        let manifest = join(root, "Cargo.toml");
        let Some(found) = Found::of(repo, root)? else {
            return Ok(Plan::keep(Vec::new()));
        };
        let Some(mut said) = crate::metadata::read(repo, root, &found.name, evaluations)? else {
            return Ok(Plan::keep(Vec::new()));
        };
        if !said.complete {
            return Ok(Plan::keep(said.further));
        }
        // The lock the package's crates were fetched from is its
        // workspace's as cargo says it, or it is not built.
        if said.workspace != found.workspace {
            return Err(Error::invalid(
                "workspace-unlike-cargo",
                &manifest,
                format!(
                    "cargo says the package's workspace is at {}, and its crates were fetched from the lock of {}",
                    shown(&said.workspace),
                    shown(&found.workspace),
                ),
                "Say where the workspace's root is as cargo documents it: a [workspace] table above the package, or `package.workspace`.",
            ));
        }
        if said.workspace == root && said.others {
            return Err(Error::not_served(
                "package-at-a-workspace-root",
                "the package is also the root of a workspace with members, which is not built: its manifest would have to be both the package's and the workspace's narrowed to the packages present",
            )
            .at(manifest)
            .help("Make the root a workspace alone, with the package as a member, or a package alone."));
        }
        let mut requires: Vec<Requirement> = said
            .by_path
            .iter()
            .map(|dependency| Requirement {
                outside: false,
                // The version the lock holds the package at, which is the
                // one built.
                version: found
                    .lock
                    .workspace_version(&dependency.name)
                    .unwrap_or_default()
                    .into(),
                coordinate: Some(coordinate(&dependency.name)),
                origin: Some(Origin {
                    path: manifest.clone(),
                    line: found.own.line_of_dependency(&dependency.key),
                }),
            })
            .collect();
        for (index, artifact) in said.artifacts.iter_mut().enumerate() {
            let line = found.own.artifact_line(index).ok_or_else(|| {
                Error::invalid(
                    "unread-evaluation",
                    &manifest,
                    "cargo named an undeclared artifact",
                    "Check package.metadata.frontseat.artifacts.",
                )
            })?;
            artifact.origin = Some(Origin {
                path: manifest.clone(),
                line,
            });
        }
        requires.append(&mut said.artifacts);
        let mut actions = std::mem::take(&mut said.further);
        let mut dependencies = said.dependencies;
        if dependencies == Dependencies::Resolve
            && !(matches!(&found.fetching, Fetching::Crates(crates) if !crates.is_empty())
                && (found.in_place || found.workspace == root))
        {
            dependencies = Dependencies::Together;
        }
        if dependencies != Dependencies::Together
            && !unmodified_paths(repo, root, &found.workspace)?
        {
            dependencies = Dependencies::Together;
        }
        if dependencies == Dependencies::Resolve {
            if let Some(graph) = evaluations
                .iter()
                .find(|e| e.root == root && e.action == metadata::RESOLVED)
            {
                let absolute = join(repo.root().trim_end_matches('/'), &manifest);
                dependencies = if metadata::resolved_dependencies(&graph.content, &absolute)? {
                    Dependencies::Separate
                } else {
                    Dependencies::Together
                };
            }
        }
        actions.extend(crate::actions::actions(
            repo,
            &manifest,
            &said.targets,
            &found.fetching,
            found.in_place,
            dependencies,
        )?);
        Ok(Plan::replace(
            actions,
            requires,
            vec![provision(&found.name)],
        ))
    }

    fn analyze(&self, repo: &Repository, root: &str) -> Result<Analysis, Error> {
        let manifest = join(root, "Cargo.toml");
        let Some(found) = Found::of(repo, root)? else {
            return Ok(Analysis::default());
        };
        let ws_dir = found.workspace.as_str();
        let mut workspace_files = Vec::new();
        let mut asked = Vec::new();
        if ws_dir != root {
            asked.extend(AT_THE_ROOT.iter().map(|name| join(ws_dir, name)));
        }
        // The package's own configuration is already in its input set.
        asked.extend(configurations(root).skip(CONFIGURATION.len()));
        for path in asked {
            if repo.read(&path)?.is_some() {
                workspace_files.push(path);
            }
        }
        let mut actions = fetches(&found.fetching);
        actions.push(crate::metadata::evaluate());
        let project = Project {
            root: root.into(),
            kind: "cargo-package".into(),
            name: found.name.clone(),
            // What it requires is what cargo says (`plan`).
            provides: vec![provision(&found.name)],
            actions,
            input_sets: input_sets(repo, root)?,
            manifest,
            workspace_files,
            // In a workspace not built in place, the manifest and lock
            // are written for every run, narrowed to the packages present.
            always_arranged: ws_dir != root && !found.in_place,
            ..Default::default()
        };
        Ok(Analysis {
            projects: vec![project],
            ..Default::default()
        })
    }
}

/// A workspace's directory as a message says it.
fn shown(directory: &str) -> &str {
    if directory.is_empty() {
        "the repository's root"
    } else {
        directory
    }
}

/// A package's coordinate: its name.
fn coordinate(name: &str) -> Coordinate {
    Coordinate {
        ecosystem: "cargo".into(),
        name: name.into(),
    }
}

/// What a package provides: itself, by its name, with its files.
fn provision(name: &str) -> Provision {
    Provision {
        coordinate: Some(coordinate(name)),
        sources: "package".into(),
        ..Default::default()
    }
}

/// What is read of a package before cargo is asked, and again when it
/// is planned: its name, the lock of its workspace, and how its crates
/// are fetched from it.
struct Found {
    own: Read,
    name: String,
    /// The directory of its workspace's root, or its own where it is in
    /// none.
    workspace: String,
    lock: Lock,
    fetching: Fetching,
    in_place: bool,
}

impl Found {
    /// A package's, or none where the directory holds none: a manifest
    /// with no package is a workspace's root alone, which is no project.
    fn of(repo: &Repository, root: &str) -> Result<Option<Self>, Error> {
        let manifest = join(root, "Cargo.toml");
        let Some(own) = read(repo, root)? else {
            return Ok(None);
        };
        let Some(name) = own.manifest.package.as_ref().map(|p| p.name.clone()) else {
            return Ok(None);
        };
        let workspace = workspace_root(repo, root, &own)?.unwrap_or_else(|| root.to_string());
        let lock_path = join(&workspace, "Cargo.lock");
        let Some(lock) = Lock::read(repo, &lock_path)? else {
            return Err(missing_lock(&join(&workspace, "Cargo.toml"), &manifest));
        };
        // What the package depends on from outside, and how it is
        // fetched: each crate on its own, or the whole lock at once. A
        // package built in place is built by cargo resolving the
        // workspace whole, which reads every crate the lock holds.
        let in_place = workspace != root && in_place(&lock);
        let fetching = if in_place {
            lock.fetching_all()
        } else {
            lock.fetching(std::slice::from_ref(&name))
        };
        Ok(Some(Self {
            own,
            name,
            workspace,
            lock,
            fetching,
            in_place,
        }))
    }
}

/// Whether a package of a workspace of this lock is built in place: by
/// cargo, in the workspace as the repository holds it, every member and
/// the lock as they are, the package chosen by the directory cargo runs
/// in, and every action given the whole repository and kept by what it
/// was seen to read of it. cargo resolves the workspace whole, as it
/// does to write the lock, so the lock holds under `--locked` whatever
/// the package. It needs every crate the lock
/// holds, so it is done where each is fetched on its own: where the lock
/// holds crates of crates.io alone, with their checksums. A lock that
/// holds one cargo alone can fetch (a git repository's, another
/// registry's) is fetched by cargo, which loads every member of the
/// workspace, and a fetch is given nothing but the package: such a
/// workspace is still narrowed (`arrange`).
///
/// This is how Bazel's rules_rust (crate_universe, `cargo tree
/// --workspace` per platform over the workspace spliced whole) and
/// Buck2's reindeer (`cargo metadata` over one manifest of all) have
/// cargo resolve: once, over everything, never over a part.
fn in_place(lock: &Lock) -> bool {
    matches!(lock.fetching_all(), Fetching::Crates(_))
}

/// A workspace with no lock, refused about the package's own manifest.
fn missing_lock(workspace: &str, manifest: &str) -> Error {
    Error::invalid(
        "missing-lock",
        manifest,
        format!("the workspace at {workspace} has no Cargo.lock, and a package is built from its lock alone"),
        "Run `cargo generate-lockfile` and commit Cargo.lock.",
    )
}
