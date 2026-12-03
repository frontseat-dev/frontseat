use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{beneath, join, resolve, TomlTable};
use frontseat_plugin::toml::{self, Value};

use crate::actions::{actions, report, RUST, WASM};
use crate::inputs::input_sets;
use crate::lock::{Fetching, Lock};
use crate::manifest::{read, workspace_root};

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

impl Plugin for CargoPlugin {
    fn describe(&self) -> Description {
        Description {
            name: "cargo".into(),
            // What cargo reads, and not what it writes: a target
            // directory is cargo's, whatever it holds.
            interests: [
                "**/Cargo.toml",
                "**/Cargo.lock",
                "**/*.rs",
                "**/rustfmt.toml",
                "**/.rustfmt.toml",
                "**/clippy.toml",
                "**/.clippy.toml",
                "!**/target/**",
            ]
            .map(str::to_string)
            .to_vec(),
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
        let Some(mut own) = read(repo, root)? else {
            return Err(Error::invalid(
                "invalid-manifest",
                &join(root, "Cargo.toml"),
                "there is no Cargo.toml here",
                "Add a Cargo.toml with a [package] table.",
            ));
        };
        let Some(ws) = workspace_root(repo, root, &mut own)? else {
            return Ok(Vec::new());
        };
        if ws.dir == root {
            return Ok(Vec::new());
        }
        let manifest = join(&ws.dir, "Cargo.toml");
        let Some(table) = repo.toml_table(&manifest)? else {
            return Ok(Vec::new());
        };
        let lock = join(&ws.dir, "Cargo.lock");
        let Some(parsed) = Lock::read(repo, &lock)? else {
            return Err(missing_lock(&manifest, &join(root, "Cargo.toml")));
        };
        if in_place(&parsed) {
            return Ok(Vec::new());
        }
        let mut present: Vec<String> = handed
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
        let mut members: Vec<String> = handed
            .iter()
            .filter_map(|each| resolve(root, &each.into))
            .chain([root.to_string()])
            .map(|dir| beneath(&ws.dir, &dir).unwrap_or(&dir).to_string())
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
            Some(mut own) => {
                workspace_root(repo, root, &mut own)?.map_or(root.to_string(), |ws| ws.dir)
            }
            None => root.to_string(),
        };
        Ok(report(root, &workspace, action, printed))
    }

    fn analyze(&self, repo: &Repository, root: &str) -> Result<Analysis, Error> {
        let manifest = join(root, "Cargo.toml");
        let Some(mut own) = read(repo, root)? else {
            return Ok(Analysis::default());
        };
        // A manifest with no package is a workspace's root alone, which
        // is no project: its packages are.
        let Some(package) = own.manifest.package.take() else {
            return Ok(Analysis::default());
        };
        let lib = own.manifest.lib.take();
        let examples = std::mem::take(&mut own.manifest.example);
        let ws = workspace_root(repo, root, &mut own)?;
        if let Some(ws) = &ws {
            if ws.dir == root && !ws.workspace.members.is_empty() {
                return Err(Error::not_served(
                    "package-at-a-workspace-root",
                    "the package is also the root of a workspace with members, which is not built: its manifest would have to be both the package's and the workspace's narrowed to the packages present",
                )
                .at(manifest)
                .help("Make the root a workspace alone, with the package as a member, or a package alone."));
            }
        }
        let ws_dir = ws.as_ref().map_or(root, |ws| ws.dir.as_str());
        let lock_path = join(ws_dir, "Cargo.lock");
        let Some(lock) = Lock::read(repo, &lock_path)? else {
            return Err(missing_lock(&join(ws_dir, "Cargo.toml"), &manifest));
        };
        // What the package depends on from outside, and how it is
        // fetched: each crate on its own, or the whole lock at once. A
        // package built in place is built by cargo resolving the
        // workspace whole, which reads every crate the lock holds.
        let in_place = ws_dir != root && in_place(&lock);
        let fetching = if in_place {
            lock.fetching_all()
        } else {
            lock.fetching(std::slice::from_ref(&package.name))
        };
        let mut workspace_files = Vec::new();
        let mut asked = Vec::new();
        if ws_dir != root {
            asked.extend(AT_THE_ROOT.iter().map(|name| join(ws_dir, name)));
        }
        let mut above = root;
        while !above.is_empty() {
            above = above.rsplit_once('/').map_or("", |(parent, _)| parent);
            asked.extend(CONFIGURATION.iter().map(|name| join(above, name)));
        }
        for path in asked {
            if repo.read(&path)?.is_some() {
                workspace_files.push(path);
            }
        }
        let requires = own
            .path_dependencies(ws.as_ref().map(|ws| &ws.workspace))
            .into_iter()
            .map(|dependency| Requirement {
                outside: false,
                // The version the lock holds the package at, which is the
                // one built.
                version: lock
                    .workspace_version(&dependency.name)
                    .unwrap_or_default()
                    .into(),
                coordinate: Some(Coordinate {
                    ecosystem: "cargo".into(),
                    name: dependency.name,
                }),
                origin: Some(Origin {
                    path: manifest.clone(),
                    line: dependency.line,
                }),
            })
            .collect();
        let project = Project {
            root: root.into(),
            kind: "cargo-package".into(),
            name: package.name.clone(),
            provides: vec![Provision {
                coordinate: Some(Coordinate {
                    ecosystem: "cargo".into(),
                    name: package.name.clone(),
                }),
                sources: "package".into(),
                ..Default::default()
            }],
            requires,
            actions: actions(
                repo,
                &manifest,
                lib.as_ref(),
                &examples,
                &package.name,
                &fetching,
                in_place,
            )?,
            input_sets: input_sets(repo, root)?,
            manifest,
            workspace_files,
            // In a workspace not built in place, the manifest and lock
            // are written for every run, narrowed to the packages present.
            always_arranged: ws_dir != root && !in_place,
            ..Default::default()
        };
        Ok(Analysis {
            projects: vec![project],
            ..Default::default()
        })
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
