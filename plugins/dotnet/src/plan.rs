//! What MSBuild said of a project, read where the project is planned:
//! the restore graph its first evaluation wrote, which says every project
//! it references and what restoring each brings, and what its second said
//! of it once restored. Normalize each report against its own worker root.
use std::collections::{BTreeMap, BTreeSet};

use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{beneath, join, up_from};
use serde::Deserialize;

use crate::actions::{self, Built, Download, Fetched, Runner};
use crate::project::{self, directory_of, package_word};

/// The coordinate of a package NuGet serves, by its id.
pub(crate) fn coordinate(name: &str) -> Coordinate {
    Coordinate {
        ecosystem: "nuget".into(),
        name: name.into(),
    }
}

/// The coordinate of a project of the repository, by its file: what a
/// ProjectReference names. Two projects of one package id are two.
pub(crate) fn project_coordinate(manifest: &str) -> Coordinate {
    Coordinate {
        ecosystem: "msbuild".into(),
        name: manifest.into(),
    }
}

/// NuGet's restore graph (dgspec), as `GenerateRestoreGraphFile` writes
/// it: what this plugin reads of it.
#[derive(Debug, Deserialize)]
struct RestoreGraph {
    format: Option<u32>,
    restore: Option<BTreeMap<String, serde_json::Value>>,
    projects: BTreeMap<String, GraphProject>,
}

#[derive(Debug, Deserialize)]
struct GraphProject {
    restore: GraphRestore,
    #[serde(default)]
    frameworks: BTreeMap<String, GraphFramework>,
}

#[derive(Debug, Deserialize)]
struct GraphRestore {
    #[serde(rename = "projectName")]
    project_name: String,
    #[serde(rename = "projectPath")]
    project_path: String,
    #[serde(rename = "configFilePaths", default)]
    config_file_paths: Vec<String>,
    #[serde(rename = "restoreLockProperties", default)]
    lock: LockProperties,
    /// The sources NuGet restores the project from, as its configuration
    /// files and properties say them.
    #[serde(default)]
    sources: BTreeMap<String, serde_json::Value>,
    #[serde(default)]
    frameworks: BTreeMap<String, GraphReferences>,
    /// How NuGet reads the project's warnings: which it makes errors and
    /// which it leaves out (TreatWarningsAsErrors, WarningsAsErrors,
    /// WarningsNotAsErrors, NoWarn), as it read them: `allWarningsAsErrors`,
    /// `noWarn`, `warnAsError` and `warnNotAsError`.
    #[serde(rename = "warningProperties", default)]
    warnings: serde_json::Value,
    /// The project's NuGet audit (NuGetAudit, NuGetAuditLevel), as
    /// `enableAudit` and `auditLevel`.
    #[serde(rename = "restoreAuditProperties", default)]
    audit: serde_json::Value,
}

#[derive(Debug, Default, Deserialize)]
struct LockProperties {
    #[serde(rename = "nuGetLockFilePath", default)]
    path: Option<String>,
}

#[derive(Debug, Default, Deserialize)]
struct GraphReferences {
    #[serde(rename = "projectReferences", default)]
    project_references: Option<BTreeMap<String, serde_json::Value>>,
}

#[derive(Debug, Default, Deserialize)]
struct GraphFramework {
    #[serde(rename = "frameworkReferences", default)]
    references: BTreeMap<String, serde_json::Value>,
    #[serde(default)]
    dependencies: BTreeMap<String, serde_json::Value>,
    #[serde(rename = "downloadDependencies", default)]
    downloads: Vec<Downloaded>,
}

#[derive(Debug, Deserialize)]
struct Downloaded {
    name: String,
    version: String,
}

/// A lock NuGet writes (packages.lock.json): every package of each
/// framework, with the version it resolved.
#[derive(Debug, Deserialize)]
struct Lock {
    dependencies: BTreeMap<String, BTreeMap<String, Locked>>,
}

#[derive(Debug, Deserialize)]
struct Locked {
    #[serde(rename = "contentHash", default)]
    hash: Option<String>,
    #[serde(rename = "type")]
    kind: String,
    #[serde(default)]
    resolved: Option<String>,
}

/// What MSBuild said of the project once restored
/// (`-getResultOutputFile`).
#[derive(Debug, Deserialize)]
#[serde(rename_all = "PascalCase")]
struct Evaluated {
    properties: BTreeMap<String, String>,
    #[serde(default)]
    items: BTreeMap<String, Vec<Item>>,
}

#[derive(Debug, Deserialize)]
struct Item {
    #[serde(rename = "Identity", default)]
    identity: String,
    #[serde(rename = "FullPath", default)]
    full_path: String,
}

/// A project of the restore graph: where its file is, by the
/// repository's name for it, and its package id.
struct Member<'a> {
    top: &'a str,
    manifest: String,
    graph: &'a GraphProject,
}

/// The restore graph a project's first evaluation left, read: each
/// project it holds, the project itself among them.
struct Graph<'a> {
    top: &'a str,
    complete: bool,
    members: Vec<Member<'a>>,
}

/// Each evaluation can run in a different directory. Match the project
/// the tool names against the entire manifest path, at a component boundary.
fn worker_root<'a>(
    repo: &'a Repository,
    manifest: &str,
    project: &'a str,
) -> Result<&'a str, Error> {
    if !repo.root().is_empty() {
        return Ok(repo.root());
    }
    project
        .strip_suffix(manifest)
        .and_then(|dir| dir.strip_suffix('/'))
        .filter(|dir| {
            dir.starts_with('/')
                && dir
                    .split('/')
                    .skip(1)
                    .all(|part| !matches!(part, "" | "." | ".."))
        })
        .ok_or_else(|| outside(manifest, project))
}

/// A file MSBuild named by its path beneath the grid's root, as the
/// repository names it; a file outside the repository is refused by
/// name, since a project evaluates nothing of another repository.
fn of_repository(top: &str, manifest: &str, path: &str) -> Result<String, Error> {
    let root = top.trim_end_matches('/');
    path.strip_prefix(root)
        .and_then(|rest| rest.strip_prefix('/'))
        .filter(|rest| frontseat_plugin::repository::plain(rest))
        .map(String::from)
        .ok_or_else(|| outside(manifest, path))
}

fn outside(manifest: &str, path: &str) -> Error {
    Error::not_served(
        "outside-the-repository",
        format!("MSBuild reads {path} for this project, outside its repository: a project is built from its own repository alone"),
    )
    .at(manifest)
    .help("Keep every file a project imports, references and compiles within its repository.")
}

/// A path relative to a project's directory, for an input of its action:
/// beneath it as it is, above it by "../".
fn from_project(root: &str, path: &str) -> Result<String, Error> {
    if let Some(rest) = beneath(root, path) {
        return Ok(rest.to_string());
    }
    Ok(format!("{}{path}", up_from(root)?))
}

fn graph_of<'a>(top: &'a str, manifest: &str, graph: &'a RestoreGraph) -> Result<Graph<'a>, Error> {
    let mut members = Vec::new();
    // Every project NuGet would restore: the project and each it
    // references, however deep.
    for project in graph.projects.values() {
        members.push(Member {
            top,
            manifest: of_repository(top, manifest, &project.restore.project_path)?,
            graph: project,
        });
    }
    // NuGet format 1 names the roots and references by unique name.
    // A missing references table is different from an explicit empty one.
    let complete = graph.format == Some(1)
        && graph.restore.as_ref().is_some_and(|roots| {
            roots.keys().all(|key| graph.projects.contains_key(key))
                && roots.keys().any(|key| {
                    graph.projects.get(key).is_some_and(|p| {
                        of_repository(top, manifest, &p.restore.project_path)
                            .ok()
                            .as_deref()
                            == Some(manifest)
                    })
                })
        })
        && graph.projects.values().all(|project| {
            !project.frameworks.is_empty()
                && project
                    .frameworks
                    .keys()
                    .eq(project.restore.frameworks.keys())
                && project.restore.frameworks.values().all(|framework| {
                    framework.project_references.as_ref().is_some_and(|refs| {
                        refs.iter().all(|(key, reference)| {
                            graph.projects.get(key).is_some_and(|target| {
                                reference.get("projectPath").and_then(|v| v.as_str())
                                    == Some(target.restore.project_path.as_str())
                            })
                        })
                    })
                })
        });
    Ok(Graph {
        top,
        members,
        complete,
    })
}

/// Where NuGet keeps a project's lock: where the project says, or
/// `packages.<project name>.lock.json` beside it where that is there,
/// else `packages.lock.json` beside it.
fn lock_of(repo: &Repository, member: &Member) -> Result<String, Error> {
    let directory = directory_of(&member.manifest);
    if let Some(said) = member.graph.restore.lock.path.as_deref() {
        if said.starts_with('/') {
            return of_repository(member.top, &member.manifest, said);
        }
        return frontseat_plugin::repository::resolve(directory, &said.replace('\\', "/"))
            .ok_or_else(|| outside(&member.manifest, said));
    }
    let named = join(
        directory,
        &format!(
            "packages.{}.lock.json",
            member.graph.restore.project_name.replace(' ', "_")
        ),
    );
    if repo.read(&named)?.is_some() {
        return Ok(named);
    }
    Ok(join(directory, "packages.lock.json"))
}

/// The packages a lock pins, each `(id, version)` once: each of every
/// framework that is no project's, so a package one framework locks at
/// one version and another at another is pinned at both.
fn locked(repo: &Repository, lock: &str) -> Result<Option<BTreeSet<(String, String)>>, Error> {
    let Some(read) = repo.json::<Lock>(lock)? else {
        return Ok(None);
    };
    Ok(Some(versions(&read.value, lock)?))
}

fn versions(read: &Lock, lock: &str) -> Result<BTreeSet<(String, String)>, Error> {
    let mut pinned = BTreeSet::new();
    for packages in read.dependencies.values() {
        for (id, entry) in packages {
            if entry.kind == "Project" {
                continue;
            }
            let version = entry.resolved.clone().unwrap_or_default();
            if !package_word(id) || !package_word(&version) {
                return Err(Error::invalid(
                    "invalid-lock",
                    lock,
                    format!(
                        "the lock pins {id} at {version:?}, which is no package's name and version"
                    ),
                    "Restore the project again to write its lock as NuGet writes one.",
                ));
            }
            pinned.insert((id.clone(), version));
        }
    }
    Ok(pinned)
}

/// What restoring the project brings, as its restore graph says it: each
/// package the lock of every project of the graph pins and each package
/// MSBuild downloads whole, at its one version, fetched with the sources
/// NuGet restores that project from: the project's own, read as NuGet
/// reads them from where it runs, and each other set as the graph names
/// it. Each fetch reads the locks of its projects, the project's NuGet
/// configuration files and each folder of the repository a source names.
/// A project of the graph with packages and no lock, and the project
/// with none where a project it references has packages, are refused by
/// name: what they would restore floats, and only a lock holds it.
///
/// `dotnet package download` takes a source by its address alone, which
/// a folder of the repository has none of where a fetch runs: so a
/// folder another project's sources name is read where it is by the
/// restore (`folders`), as NuGet reads a local source, and only what no
/// such folder holds is fetched, from that project's feeds.
fn restored(
    repo: &Repository,
    root: &str,
    manifest: &str,
    graph: &Graph,
) -> Result<Restored, Error> {
    // A project restores the packages of every project it references too:
    // its own lock holds them, and without one nothing does.
    let any_packages = graph.members.iter().any(|m| {
        m.graph
            .frameworks
            .values()
            .any(|f| !f.dependencies.is_empty())
    });
    let own_sources = graph
        .members
        .iter()
        .find(|m| m.manifest == manifest)
        .map(|m| m.graph.restore.sources.keys().cloned().collect::<Vec<_>>())
        .unwrap_or_default();
    let mut hashes = BTreeMap::new();
    let mut share = graph.complete
        && own_sources.len() == 1
        && (own_sources[0].starts_with("https://") || own_sources[0].starts_with("http://"));
    let mut groups: Vec<(Vec<String>, BTreeSet<String>, BTreeSet<String>)> =
        vec![(own_sources, BTreeSet::new(), BTreeSet::new())];
    for member in &graph.members {
        let sources: Vec<String> = member.graph.restore.sources.keys().cloned().collect();
        let at = match groups.iter().position(|(said, _, _)| *said == sources) {
            Some(at) => at,
            None => {
                groups.push((sources, BTreeSet::new(), BTreeSet::new()));
                groups.len() - 1
            }
        };
        let (_, packages, inputs) = &mut groups[at];
        let lock = lock_of(repo, member)?;
        let frameworks = member.graph.frameworks.values();
        share = share
            && at == 0
            && member.graph.restore.config_file_paths.iter().all(|config| {
                of_repository(graph.top, manifest, config)
                    .map_or(true, |at| at.starts_with(".frontseat/"))
            });
        match repo.json::<Lock>(&lock)? {
            Some(read) => {
                let pinned = versions(&read.value, &lock)?;
                share = share && collect_hashes(&read.value, &mut hashes);
                packages.extend(pinned.iter().map(|(id, version)| format!("{id}@{version}")));
                inputs.insert(lock);
            }
            None if frameworks.clone().any(|f| !f.dependencies.is_empty())
                || (member.manifest == manifest && any_packages) =>
            {
                return Err(Error::invalid(
                    "no-lock",
                    &member.manifest,
                    format!("the project has packages and no lock ({lock}): what restoring it brings is held by nothing"),
                    "Set RestorePackagesWithLockFile to true in the project, or in a Directory.Build.props above it, restore it once and commit the packages.lock.json NuGet writes.",
                ));
            }
            None => {}
        }
        for framework in member.graph.frameworks.values() {
            for download in &framework.downloads {
                for version in download.version.split(';') {
                    // One version, as NuGet writes it: [1.2.3] or [1.2.3, 1.2.3].
                    let exact = version
                        .trim()
                        .strip_prefix('[')
                        .and_then(|v| v.strip_suffix(']'))
                        .and_then(|v| match v.split_once(',') {
                            Some((low, high)) if low.trim() == high.trim() => Some(low.trim()),
                            Some(_) => None,
                            None => Some(v.trim()),
                        })
                        .filter(|v| package_word(v) && package_word(&download.name));
                    let Some(exact) = exact else {
                        return Err(Error::not_served(
                            "ranged-download",
                            format!("MSBuild downloads {} at {version}, which is no one version", download.name),
                        )
                        .at(&member.manifest)
                        .help("Download a package whole (PackageDownload) at one exact version, [1.2.3]."));
                    };
                    packages.insert(format!("{}@{exact}", download.name));
                }
            }
        }
    }
    // NuGet reads the configuration files from where it runs up; those of
    // the repository are the project's, the rest the action's own home's.
    let mut configs = BTreeSet::new();
    if let Some(own) = graph.members.iter().find(|m| m.manifest == manifest) {
        for config in &own.graph.restore.config_file_paths {
            if let Ok(at) = of_repository(graph.top, manifest, config) {
                if !at.starts_with(".frontseat/") {
                    configs.insert(at);
                }
            }
        }
    }
    // Check before filtering local feeds. A package already in the
    // repository still needs an audit, even when nothing is fetched.
    let package_free = graph.complete
        && !any_packages
        && groups.iter().all(|(_, packages, _)| packages.is_empty());
    let mut restored = Restored {
        hashes: if share { hashes } else { BTreeMap::new() },
        package_free,
        ..Restored::default()
    };
    for (group, (sources, mut packages, locks)) in groups.into_iter().enumerate() {
        if packages.is_empty() {
            continue;
        }
        let mut inputs: BTreeSet<String> = locks;
        let mut feeds = Vec::new();
        for source in &sources {
            if source.starts_with("https://") || source.starts_with("http://") {
                feeds.push(source.clone());
                continue;
            }
            // A folder of the repository: read where it is.
            let folder = of_repository(graph.top, manifest, source.trim_end_matches('/'))
                .map_err(|_| {
                    Error::not_served(
                        "local-source-outside-the-repository",
                        format!("NuGet restores a project of the graph from {source}, a folder outside the repository"),
                    )
                    .at(manifest)
                    .help("Name a feed by its address, or keep a folder of packages within the repository.")
                })?;
            if group == 0 {
                // The project's own configuration names it, which the
                // fetch reads where it runs.
                inputs.insert(format!("{folder}/**"));
            } else {
                let held = held_in(repo, &folder)?;
                packages.retain(|package| !holds(&held, package));
                restored.folders.insert(folder);
            }
        }
        if group == 0 {
            inputs.extend(configs.iter().cloned());
        } else if feeds.is_empty() {
            // Nothing but folders serves these: what they do not hold,
            // the restore finds nowhere, and says so (NU1101).
            continue;
        }
        if packages.is_empty() {
            continue;
        }
        restored.downloads.push(Download {
            group,
            packages,
            // The project's own sources are what NuGet reads where it runs:
            // its configuration, credentials and mappings among them.
            sources: (group != 0).then_some(feeds),
            inputs: inputs
                .iter()
                .map(|path| from_project(root, path))
                .collect::<Result<_, _>>()?,
        });
    }
    Ok(restored)
}

/// Collect lock identities before making one package store for this
/// restore. A lock can repeat the same pin in several target frameworks.
fn collect_hashes(lock: &Lock, hashes: &mut BTreeMap<String, String>) -> bool {
    for packages in lock.dependencies.values() {
        for (id, entry) in packages {
            if entry.kind == "Project" {
                continue;
            }
            let (Some(version), Some(hash)) = (&entry.resolved, &entry.hash) else {
                return false;
            };
            let key = format!("{id}@{version}").to_ascii_lowercase();
            if hashes.get(&key).is_some_and(|known| known != hash) {
                return false;
            }
            hashes.entry(key).or_insert_with(|| hash.clone());
        }
    }
    true
}

/// Only share the worker's NuGet configuration. A repository config,
/// local feed or partial pin needs the project fetch.
fn shared_packages(
    repo: &Repository,
    global: Option<&(String, project::GlobalJson)>,
    hashes: &BTreeMap<String, String>,
) -> Result<Vec<Action>, Error> {
    let (scope, file) = if let Some((path, _)) = global {
        let Some(content) = repo.read(path)? else {
            return Ok(Vec::new());
        };
        // Bound the copies carried by this Plan to the host's file limit.
        if content
            .len()
            .saturating_mul(hashes.len())
            .saturating_add(hashes.values().map(String::len).sum::<usize>())
            > 1 << 20
        {
            return Ok(Vec::new());
        }
        (
            frontseat_plugin::checksum::hex(path.as_bytes()),
            Some(frontseat_plugin::File {
                path: "global.json".into(),
                content,
                ..Default::default()
            }),
        )
    } else {
        ("default".into(), None)
    };
    let mut actions = Vec::new();
    for (pin, hash) in hashes {
        let Some((id, version)) = pin.split_once('@') else {
            return Ok(Vec::new());
        };
        let name = format!("fetch/nuget/{scope}/{pin}");
        if name.len() > 1024
            || id.contains('+')
            || normal_version(version).as_deref() != Some(version)
            || frontseat_plugin::checksum::decode(&format!("sha512-{hash}"), "sha512", 64).is_none()
        {
            return Ok(Vec::new());
        }
        actions.push(actions::shared_package(
            &name,
            id,
            version,
            hash,
            file.clone(),
        )?);
    }
    Ok(actions)
}

/// What restoring the project brings: the fetches, and the folders of
/// the repository another project's sources name, which its restore
/// reads where they are.
#[derive(Default)]
struct Restored {
    hashes: BTreeMap<String, String>,
    package_free: bool,
    downloads: Vec<Download>,
    folders: BTreeSet<String>,
}

/// The packages of a folder of the repository, as NuGet finds a package
/// in a local source: by its file, `<id>.<version>.nupkg`, in the folder
/// (a flat feed) or beneath it (NuGet's `<id>/<version>/` layout, and
/// `<id>.<version>/`), its id in any case and its version read as a
/// version. Each is the file's name without `.nupkg`, in lower case.
fn held_in(repo: &Repository, folder: &str) -> Result<Vec<String>, Error> {
    Ok(repo
        .glob(folder, &["*.nupkg", "*/*.nupkg", "*/*/*.nupkg"])?
        .iter()
        .filter_map(|file| {
            let name = file.rsplit('/').next().unwrap_or(file).to_ascii_lowercase();
            name.strip_suffix(".nupkg").map(String::from)
        })
        .collect())
}

/// Whether a package, `id@version`, is one of those a folder holds.
fn holds(held: &[String], package: &str) -> bool {
    let Some((id, version)) = package.split_once('@') else {
        return false;
    };
    let (id, version) = (
        id.to_ascii_lowercase(),
        normal_version(&version.to_ascii_lowercase()),
    );
    held.iter().any(|stem| {
        stem.strip_prefix(&id)
            .and_then(|rest| rest.strip_prefix('.'))
            .is_some_and(|rest| version.is_some() && normal_version(rest) == version)
    })
}

/// A version in NuGet's normal form (`NuGetVersion.ToNormalizedString`):
/// three numbers at least, a fourth only where it is not 0, its release
/// label kept and its metadata dropped; None where it is no version.
fn normal_version(version: &str) -> Option<String> {
    let version = version.split_once('+').map_or(version, |(v, _)| v);
    let (numbers, label) = match version.split_once('-') {
        Some((numbers, label)) => (numbers, Some(label)),
        None => (version, None),
    };
    let mut parts: Vec<u64> = Vec::new();
    for part in numbers.split('.') {
        if part.is_empty() || !part.bytes().all(|b| b.is_ascii_digit()) {
            return None;
        }
        parts.push(part.parse().ok()?);
    }
    if parts.is_empty() || parts.len() > 4 {
        return None;
    }
    parts.resize(parts.len().max(3), 0);
    if parts.len() == 4 && parts[3] == 0 {
        parts.pop();
    }
    let numbers: Vec<String> = parts.iter().map(u64::to_string).collect();
    Some(match label {
        Some(label) if !label.is_empty() => format!("{}-{label}", numbers.join(".")),
        Some(_) => return None,
        None => numbers.join("."),
    })
}

/// Advisory severities that fail the project's restore, after NuGet's
/// level, exclusions and warning promotion rules.
fn audit_errors(member: &Member) -> Vec<&'static str> {
    let restore = &member.graph.restore;
    fn said<'a>(of: &'a serde_json::Value, name: &str) -> Option<&'a str> {
        of.get(name).and_then(|v| v.as_str())
    }
    let enabled = said(&restore.audit, "enableAudit").is_none_or(|said| {
        !said.eq_ignore_ascii_case("false") && !said.eq_ignore_ascii_case("disable")
    });
    if !enabled {
        return Vec::new();
    }
    let level = match said(&restore.audit, "auditLevel").map(str::trim) {
        Some(level) if level.eq_ignore_ascii_case("moderate") => 1,
        Some(level) if level.eq_ignore_ascii_case("high") => 2,
        Some(level) if level.eq_ignore_ascii_case("critical") => 3,
        _ => 0,
    };
    let warnings = &restore.warnings;
    let among = |list: &str, code: &str| {
        warnings
            .get(list)
            .and_then(|v| v.as_array())
            .is_some_and(|codes| {
                codes
                    .iter()
                    .any(|c| c.as_str().is_some_and(|c| c.eq_ignore_ascii_case(code)))
            })
    };
    let all = warnings
        .get("allWarningsAsErrors")
        .and_then(|v| v.as_bool())
        == Some(true);
    let fails = |code: &str| {
        !among("noWarn", code)
            && ((all && !among("warnNotAsError", code)) || among("warnAsError", code))
    };
    let mut errors = vec!["NU1900", "NU1905"];
    errors.extend(
        ["NU1901", "NU1902", "NU1903", "NU1904"]
            .into_iter()
            .skip(level)
            .filter(|code| fails(code)),
    );
    if errors.len() == 2 && !fails("NU1900") && !fails("NU1905") {
        errors.clear();
    }
    errors
}

/// A runtime target can repeat a subset of the framework's packages.
/// The framework audit covers it only when every package and version
/// is already present. Never merge a new runtime dependency into the
/// framework restore, which could change NuGet's resolution.
fn covered_by_framework(lock: &Lock) -> bool {
    let Some(base) = lock.dependencies.get("net10.0") else {
        return false;
    };
    lock.dependencies.iter().all(|(target, packages)| {
        target == "net10.0"
            || (target.strip_prefix("net10.0/").is_some_and(package_word)
                && packages.iter().all(|(id, entry)| {
                    entry.kind == "Project"
                        || base.get(id).is_some_and(|original| {
                            original.kind != "Project" && original.resolved == entry.resolved
                        })
                }))
    })
}

/// Each project has its own warning policy and resolved versions. Give
/// each strict project its own restore against the shared package folder.
fn strict_audits(
    repo: &Repository,
    graph: &Graph,
    restored: &Restored,
    shared: &[String],
) -> Result<Vec<Action>, Error> {
    let mut audits = Vec::new();
    if restored.package_free {
        return Ok(audits);
    }
    for member in &graph.members {
        let errors = audit_errors(member);
        if errors.is_empty() {
            continue;
        }
        let audit = &member.graph.restore.audit;
        let unsupported = || {
            Error::not_served("audit", "NuGet warnings are errors and this restore graph cannot be audited offline")
            .at(&member.manifest)
            .help("A strict audit needs a net10.0 lock covering every runtime package version, one package folder, audit mode all without advisory suppressions and a configured NuGet mirror.")
        };
        if !restored.folders.is_empty()
            || restored.downloads.len() != 1
            || restored.downloads[0].group != 0
            || member.graph.frameworks.len() != 1
            || !audit
                .get("auditMode")
                .and_then(|m| m.as_str())
                .is_some_and(|m| m.eq_ignore_ascii_case("all"))
            || audit.get("suppressedAdvisories").is_some()
        {
            return Err(unsupported());
        }
        let target = member
            .graph
            .frameworks
            .get("net10.0")
            .ok_or_else(unsupported)?;
        let lock = lock_of(repo, member)?;
        let read = repo.json::<Lock>(&lock)?.ok_or_else(unsupported)?;
        if !covered_by_framework(&read.value) {
            return Err(unsupported());
        }
        let pinned = versions(&read.value, &lock)?;
        if pinned.is_empty() {
            return Err(unsupported());
        }
        let web = target.references.contains_key("Microsoft.AspNetCore.App");
        audits.push(actions::audit(&pinned, &errors, web, audits.len(), shared));
    }
    Ok(audits)
}

/// The line of a file where it first holds `needle`, or its first.
fn line_in(repo: &Repository, path: &str, needle: &str) -> Result<i32, Error> {
    let text = repo.text(path)?.unwrap_or_default();
    Ok(text
        .lines()
        .position(|line| line.contains(needle))
        .and_then(|at| i32::try_from(at + 1).ok())
        .unwrap_or(1))
}

/// The line of a lock where it pins `id` at `version`: the line that opens
/// the package's entry (`"id": {`) whose `resolved` is the version, as
/// NuGet writes an entry, its `resolved` before anything nested in it;
/// else the first line that names the package, else the first.
fn pinned_at(repo: &Repository, lock: &str, id: &str, version: &str) -> Result<i32, Error> {
    let text = repo.text(lock)?.unwrap_or_default();
    let named = format!("\"{id}\"");
    let resolved = format!("\"resolved\": \"{version}\"");
    let lines: Vec<&str> = text.lines().collect();
    let entry = lines.iter().enumerate().find_map(|(at, line)| {
        let opens = line.trim_start().starts_with(&named) && line.trim_end().ends_with('{');
        let pins = lines[at + 1..]
            .iter()
            .take_while(|line| !line.contains('{') && !line.contains('}'))
            .any(|line| line.contains(&resolved));
        (opens && pins).then_some(at)
    });
    match entry {
        Some(at) => Ok(i32::try_from(at + 1).unwrap_or(1)),
        None => line_in(repo, lock, &named),
    }
}

/// Plans a project from what its evaluations left: after the restore
/// graph's, the fetches of what restoring it brings and the evaluation of
/// it restored, for each framework the graph says it builds for; after
/// those, its compile and test for each, what it provides (its file) and
/// the whole of what it requires: every project its restore graph holds
/// and every package its lock pins.
pub(crate) fn plan(
    repo: &Repository,
    root: &str,
    manifest: &str,
    evaluations: &[frontseat_plugin::Evaluation],
) -> Result<frontseat_plugin::Plan, Error> {
    let left = |name: &str| {
        evaluations
            .iter()
            .find(|e| e.root == root && e.action == name)
            .map(|e| e.content.as_slice())
    };
    let Some(graph) = left(actions::EVALUATE_RESTORE) else {
        return Ok(frontseat_plugin::Plan::replace(
            Vec::new(),
            Vec::new(),
            Vec::new(),
        ));
    };
    let graph: RestoreGraph = serde_json::from_slice(graph)
        .map_err(|error| unread(manifest, actions::EVALUATE_RESTORE, &error.to_string()))?;
    let project = graph
        .restore
        .as_ref()
        .and_then(|roots| {
            roots.keys().find(|path| {
                path.strip_suffix(manifest)
                    .is_some_and(|dir| dir.ends_with('/'))
            })
        })
        .map_or("", String::as_str);
    let top = worker_root(repo, manifest, project)?;
    let graph = graph_of(top, manifest, &graph)?;
    let own = graph
        .members
        .iter()
        .find(|m| m.manifest == manifest)
        .ok_or_else(|| {
            unread(
                manifest,
                actions::EVALUATE_RESTORE,
                "the graph does not hold the project",
            )
        })?;
    let restored = restored(repo, root, manifest, &graph)?;
    let mut looked = project::Above::default();
    let global = project::global_json(repo, root, &mut looked)?;
    let mut actions = if !restored.hashes.is_empty() && looked.nuget_configs(repo, root)?.is_empty()
    {
        shared_packages(repo, global.as_ref(), &restored.hashes)?
    } else {
        Vec::new()
    };
    let shared: Vec<_> = actions.iter().map(|a| a.name.clone()).collect();
    let audits = strict_audits(repo, &graph, &restored, &shared)?;
    let Restored {
        mut downloads,
        folders,
        hashes,
        ..
    } = restored;
    let mut fetched = Fetched {
        sources: folders.into_iter().collect(),
        ..Fetched::default()
    };
    if !project::sdks_of(
        repo,
        std::slice::from_ref(&manifest.to_string()),
        global.as_ref(),
        &mut looked,
    )?
    .is_empty()
    {
        fetched.folders.push(actions::sdks());
        fetched.fetches.push(actions::FETCH_SDKS.to_string());
    }
    if !shared.is_empty() {
        fetched.folders.push(join(
            &frontseat_plugin::repository::home_from(root)?,
            actions::SHARED_PACKAGES,
        ));
        fetched.fetches.extend(shared);
        // The SDK can request additional runtime packs without lock
        // hashes. Keep only those in the project fetch. The strict audit
        // above reads all the pinned packages from the shared store.
        for download in &mut downloads {
            download
                .packages
                .retain(|pin| !hashes.contains_key(&pin.to_ascii_lowercase()));
        }
    }
    for download in &downloads {
        if !download.packages.is_empty() {
            fetched.folders.push(actions::packages(download.group));
            fetched.fetches.push(download.name());
            actions.push(actions::fetch_packages(download));
        }
    }
    // The frameworks the project builds for, as NuGet restores it: one,
    // whether it names it by TargetFramework or TargetFrameworks, or
    // several, each a piece of its actions.
    let frameworks: Vec<&String> = own.graph.frameworks.keys().collect();
    if frameworks.is_empty() {
        return Err(unread(
            manifest,
            actions::EVALUATE_RESTORE,
            "the graph says no framework of the project",
        ));
    }
    for framework in &frameworks {
        if !framework
            .bytes()
            .all(|b| b.is_ascii_alphanumeric() || b".-_+".contains(&b))
        {
            return Err(unread(
                manifest,
                actions::EVALUATE_RESTORE,
                &format!("the framework {framework:?} is no name of one"),
            ));
        }
    }
    let piece = |framework: &str| (frameworks.len() > 1).then(|| framework.to_string());
    let mut built_for = Vec::new();
    for framework in &frameworks {
        let piece = piece(framework);
        actions.push(actions::evaluate_build(
            repo,
            root,
            manifest,
            framework,
            piece.as_deref(),
            &fetched,
        )?);
        built_for.push((framework.to_string(), piece));
    }
    // Only executable build actions depend on the live check. Planning
    // and its offline evaluations never execute the audit.
    for audit in audits {
        fetched.fetches.push(audit.name.clone());
        actions.push(audit);
    }
    let mut every = true;
    let mut packable = repo.profile()? == Profile::Production;
    for (framework, piece) in built_for {
        let name = actions::named(actions::EVALUATE_BUILD, piece.as_deref());
        let Some(evaluated) = left(&name) else {
            every = false;
            continue;
        };
        let evaluated: Evaluated = serde_json::from_slice(evaluated)
            .map_err(|error| unread(manifest, &name, &error.to_string()))?;
        let built = built(repo, root, manifest, &evaluated, framework, piece)?;
        packable &= built.test.is_none()
            && evaluated
                .properties
                .get("IsPackable")
                .is_some_and(|value| value.eq_ignore_ascii_case("true"));
        actions.extend(actions::built(repo, root, &built, &fetched)?);
    }
    if every && packable {
        let mut versions = Vec::new();
        for member in &graph.members {
            let file = &member.manifest;
            let version = if file == manifest {
                frontseat_plugin::placeholders::VERSION.to_owned()
            } else {
                frontseat_plugin::placeholders::project_version(&project_coordinate(file))
                    .ok_or_else(|| {
                        Error::invalid(
                        "invalid-version-path",
                        manifest,
                        format!(
                            "The referenced project {file} cannot be named in a release version."
                        ),
                        "Give the project a plain repository-relative directory without braces.",
                    )
                    })?
            };
            versions.push((file.as_str(), version));
        }
        actions.push(actions::pack(repo, root, manifest, &fetched, &versions)?);
    }
    if !every {
        return Ok(frontseat_plugin::Plan::replace(
            actions,
            Vec::new(),
            Vec::new(),
        ));
    }

    let mut requires = Vec::new();
    for member in graph.members.iter().filter(|m| m.manifest != manifest) {
        // Plain workers report no file accesses. Verify each resolved
        // project in the consuming Plan, including transitive references.
        if repo.root().is_empty() && repo.read(&member.manifest)?.is_none() {
            return Err(unread(
                manifest,
                actions::EVALUATE_RESTORE,
                &format!("missing referenced project {}", member.manifest),
            ));
        }
        // Where a project of the graph references it, the nearer first.
        let referrer = graph
            .members
            .iter()
            .filter(|m| {
                m.graph.restore.frameworks.values().any(|f| {
                    f.project_references
                        .iter()
                        .flat_map(|refs| refs.keys())
                        .any(|r| {
                            of_repository(graph.top, manifest, r).ok().as_deref()
                                == Some(member.manifest.as_str())
                        })
                })
            })
            .min_by_key(|m| m.manifest != manifest)
            .map_or(manifest, |m| m.manifest.as_str());
        let file = project::directory_of(&member.manifest);
        let named = member
            .manifest
            .strip_prefix(file)
            .unwrap_or(&member.manifest);
        requires.push(Requirement {
            coordinate: Some(project_coordinate(&member.manifest)),
            origin: Some(Origin {
                path: referrer.to_string(),
                line: line_in(repo, referrer, named.trim_start_matches('/'))?,
            }),
            ..Default::default()
        });
    }
    let lock = lock_of(repo, own)?;
    if let Some(pinned) = locked(repo, &lock)? {
        for (id, version) in pinned {
            requires.push(Requirement {
                coordinate: Some(coordinate(&id)),
                origin: Some(Origin {
                    path: lock.clone(),
                    line: pinned_at(repo, &lock, &id, &version)?,
                }),
                version,
                // A package comes from its feed, whatever of the workspace
                // has its id.
                outside: true,
            });
        }
    }
    Ok(frontseat_plugin::Plan::replace(
        actions,
        requires,
        vec![Provision {
            coordinate: Some(project_coordinate(&own.manifest)),
            ..Default::default()
        }],
    ))
}

fn unread(manifest: &str, evaluation: &str, why: &str) -> Error {
    Error::new(
        Code::FailedPrecondition,
        "unreadable-evaluation",
        format!("what {evaluation} left is not what MSBuild writes: {why}"),
    )
    .at(manifest)
    .help("Run the evaluation's command in the project's directory to see what MSBuild says.")
}

/// What the project builds for a framework, from what MSBuild said of it
/// restored: its output and intermediates beneath it, and whether it
/// tests, on which runner. A project whose output is not beneath it, and
/// one that reads a file outside the repository, are refused by name.
fn built<'a>(
    repo: &Repository,
    root: &str,
    manifest: &'a str,
    evaluated: &Evaluated,
    framework: String,
    piece: Option<String>,
) -> Result<Built<'a>, Error> {
    let property = |name: &str| {
        evaluated
            .properties
            .get(name)
            .map(String::as_str)
            .unwrap_or_default()
    };
    let top = worker_root(repo, manifest, property("MSBuildProjectFullPath"))?;
    // What the project compiles and references is of its repository;
    // what else it names, its SDK's files and its packages', need not be.
    for kind in ["Compile", "ProjectReference"] {
        for item in evaluated.items.get(kind).into_iter().flatten() {
            if !item.full_path.is_empty() {
                of_repository(top, manifest, &item.full_path)?;
            }
        }
    }
    let beneath_project = |name: &str, path: &str| -> Result<String, Error> {
        let at = of_repository(top, manifest, path.trim_end_matches('/'))?;
        beneath(root, &at)
            .map(|rest| format!("{rest}/"))
            .ok_or_else(|| {
                Error::not_served(
                    "output-outside-the-project",
                    format!("MSBuild writes the project's {name} at {at}, outside its directory"),
                )
                .at(manifest)
                .help("Leave a project's output and intermediates beneath its directory, as the .NET SDK does by default.")
            })
    };
    let directory = directory_of(manifest);
    let at_root = join(top, directory);
    let absolute = |path: &str| {
        if path.starts_with('/') {
            path.to_string()
        } else {
            join(&at_root, &path.replace('\\', "/"))
        }
    };
    let output = beneath_project("output", &absolute(property("TargetDir")))?;
    beneath_project("program", &absolute(property("TargetPath")))?;
    let intermediates = beneath_project(
        "intermediates",
        &absolute(property("BaseIntermediateOutputPath")),
    )?;
    let is = |name: &str| property(name).eq_ignore_ascii_case("true");
    let tests = is("IsTestProject") || is("IsTestingPlatformApplication");
    let test = if tests {
        let platform = project::global_json(repo, root, &mut project::Above::default())?
            .and_then(|(_, json)| json.test.and_then(|t| t.runner))
            .is_some_and(|runner| runner == project::PLATFORM_RUNNER);
        Some(if platform {
            Runner::Platform
        } else {
            Runner::VsTest
        })
    } else {
        None
    };
    let rebase = |value: &str| {
        let target = actions::top(repo);
        if let Some(prefix) = value
            .strip_suffix(top)
            .filter(|p| p.is_empty() || p.ends_with('='))
        {
            return format!("{prefix}{target}");
        }
        value.replace(&format!("{top}/"), &format!("{target}/"))
    };
    let run = match test {
        Some(Runner::Platform) => {
            let (args, dir) = run_of(repo, top, manifest, evaluated, beneath_project)?;
            Some((args.iter().map(|arg| rebase(arg)).collect(), dir))
        }
        _ => None,
    };
    Ok(Built {
        manifest,
        framework,
        piece,
        output,
        intermediates,
        net_core_root: rebase(property("NetCoreRoot")),
        test,
        run,
    })
}

/// The well-known extension point by which Microsoft.Testing.Platform's
/// TRX report registers itself with a test program
/// (`TestingPlatformBuilderHook`, in the props of
/// Microsoft.Testing.Extensions.TrxReport).
const TRX_REPORT: &str = "2006B3F7-93D2-4D9C-9C69-F41A1F21C9C7";

/// How `dotnet test` runs a test project under Microsoft.Testing.Platform
/// (its `TestApplication`): the project's RunCommand with its
/// RunArguments, split as .NET splits a process's arguments, in its
/// RunWorkingDirectory, or where `dotnet test` runs where it says none,
/// with what a launch profile adds. Refused by name: a project of VSTest,
/// which `dotnet test` refuses under this runner
/// (CmdUnsupportedVSTestTestApplicationsDescription); one it cannot run
/// (no RunCommand, or a .dll); one with launch settings, whose profile
/// `dotnet test` applies; one with no TRX report, by which a session that
/// never ended is known; and one that runs outside its directory.
fn run_of(
    repo: &Repository,
    top: &str,
    manifest: &str,
    evaluated: &Evaluated,
    beneath_project: impl Fn(&str, &str) -> Result<String, Error>,
) -> Result<(Vec<String>, String), Error> {
    let property = |name: &str| {
        evaluated
            .properties
            .get(name)
            .map(String::as_str)
            .unwrap_or_default()
    };
    if !property("IsTestingPlatformApplication").eq_ignore_ascii_case("true") {
        return Err(Error::invalid(
            "vstest-project-under-testing-platform",
            manifest,
            "the project tests on VSTest, and global.json chooses Microsoft.Testing.Platform, which `dotnet test` refuses",
            "Make the project a Microsoft.Testing.Platform application (MSTest.Sdk, or EnableMSTestRunner), or choose no runner in global.json.",
        ));
    }
    let command = property("RunCommand");
    if command.is_empty() || command.to_ascii_lowercase().ends_with(".dll") {
        return Err(Error::invalid(
            "unrunnable-test-application",
            manifest,
            format!("the project's RunCommand is {command:?}, which `dotnet test` cannot run"),
            "Leave RunCommand to the .NET SDK, or name a program.",
        ));
    }
    let directory = directory_of(manifest);
    let name = manifest
        .rsplit('/')
        .next()
        .unwrap_or(manifest)
        .rsplit_once('.')
        .map_or(manifest, |(stem, _)| stem);
    let designer = property("AppDesignerFolder").replace('\\', "/");
    let designer = if designer.starts_with('/') {
        of_repository(top, manifest, &designer)?
    } else {
        join(directory, &designer)
    };
    let profiles = [
        join(&designer, "launchSettings.json"),
        join(directory, &format!("{name}.run.json")),
    ];
    for profile in profiles {
        if repo.read(&profile)?.is_some() {
            return Err(Error::not_served(
                "launch-settings",
                format!("`dotnet test` applies the launch profile in {profile} to the project's tests"),
            )
            .at(manifest)
            .help("Give the tests what they need by the project (StartArguments, RunArguments), and remove the launch settings."));
        }
    }
    let hooks = evaluated.items.get("TestingPlatformBuilderHook");
    if !hooks
        .into_iter()
        .flatten()
        .any(|hook| hook.identity.eq_ignore_ascii_case(TRX_REPORT))
    {
        return Err(Error::not_served(
            "testing-platform-without-trx-report",
            "the project has no TRX report, by which a test session that never ended is known",
        )
        .at(manifest)
        .help("Reference Microsoft.Testing.Extensions.TrxReport, as MSTest.Sdk does by default."));
    }
    let mut arguments = vec![command.to_string()];
    arguments.extend(process_arguments(property("RunArguments")));
    let working = property("RunWorkingDirectory");
    let at = if working.is_empty() {
        String::new()
    } else {
        beneath_project("working directory", working)?
            .trim_end_matches('/')
            .to_string()
    };
    Ok((arguments, at))
}

/// A process's arguments, split from one string as .NET splits
/// `ProcessStartInfo.Arguments` on Unix (`Process.Unix.cs`,
/// `ParseArgumentsIntoList`), which `dotnet test` hands RunArguments as:
/// apart by spaces and tabs outside double quotes; a quote that is
/// doubled within quotes is one; backslashes are literal unless before a
/// quote, where each pair is one and one left over makes the quote
/// literal.
fn process_arguments(text: &str) -> Vec<String> {
    let chars: Vec<char> = text.chars().collect();
    let mut out = Vec::new();
    let mut i = 0;
    while i < chars.len() {
        while i < chars.len() && (chars[i] == ' ' || chars[i] == '\t') {
            i += 1;
        }
        if i == chars.len() {
            break;
        }
        let mut current = String::new();
        let mut quoted = false;
        while i < chars.len() {
            let mut slashes = 0;
            while i < chars.len() && chars[i] == '\\' {
                i += 1;
                slashes += 1;
            }
            if slashes > 0 {
                if i >= chars.len() || chars[i] != '"' {
                    current.extend(std::iter::repeat_n('\\', slashes));
                } else {
                    current.extend(std::iter::repeat_n('\\', slashes / 2));
                    if slashes % 2 != 0 {
                        current.push('"');
                        i += 1;
                    }
                }
                continue;
            }
            let c = chars[i];
            if c == '"' {
                if quoted && i + 1 < chars.len() && chars[i + 1] == '"' {
                    current.push('"');
                    i += 1;
                } else {
                    quoted = !quoted;
                }
                i += 1;
                continue;
            }
            if (c == ' ' || c == '\t') && !quoted {
                break;
            }
            current.push(c);
            i += 1;
        }
        out.push(current);
        i += 1;
    }
    out
}
