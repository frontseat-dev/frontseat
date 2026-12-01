//! What MSBuild said of a project, read where the project is planned:
//! the restore graph its first evaluation wrote, which says every project
//! it references and what restoring each brings, and what its second said
//! of it once restored. MSBuild names every file by its path beneath the
//! grid's root (Context.root); the plan says each relative to the
//! repository.
use std::collections::{BTreeMap, BTreeSet};

use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{beneath, join};
use serde::Deserialize;

use crate::actions::{self, Built, Runner};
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
    #[serde(default)]
    frameworks: BTreeMap<String, GraphReferences>,
}

#[derive(Debug, Default, Deserialize)]
struct LockProperties {
    #[serde(rename = "nuGetLockFilePath", default)]
    path: Option<String>,
}

#[derive(Debug, Default, Deserialize)]
struct GraphReferences {
    #[serde(rename = "projectReferences", default)]
    project_references: BTreeMap<String, serde_json::Value>,
}

#[derive(Debug, Default, Deserialize)]
struct GraphFramework {
    #[serde(default)]
    dependencies: BTreeMap<String, serde_json::Value>,
    #[serde(rename = "downloadDependencies", default)]
    downloads: Vec<Download>,
}

#[derive(Debug, Deserialize)]
struct Download {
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
    #[serde(rename = "FullPath", default)]
    full_path: String,
}

/// A project of the restore graph: where its file is, by the
/// repository's name for it, and its package id.
struct Member<'a> {
    manifest: String,
    graph: &'a GraphProject,
}

/// The restore graph a project's first evaluation left, read: each
/// project it holds, the project itself among them.
struct Graph<'a> {
    members: Vec<Member<'a>>,
}

/// A file MSBuild named by its path beneath the grid's root, as the
/// repository names it; a file outside the repository is refused by
/// name, since a project evaluates nothing of another repository.
fn of_repository(repo: &Repository, manifest: &str, path: &str) -> Result<String, Error> {
    let root = repo.root().trim_end_matches('/');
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
fn from_project(root: &str, path: &str) -> String {
    if let Some(rest) = beneath(root, path) {
        return rest.to_string();
    }
    let depth = if root.is_empty() {
        0
    } else {
        root.split('/').count()
    };
    format!("{}{path}", "../".repeat(depth))
}

fn graph_of<'a>(
    repo: &Repository,
    manifest: &str,
    graph: &'a RestoreGraph,
) -> Result<Graph<'a>, Error> {
    let mut members = Vec::new();
    // Every project NuGet would restore: the project and each it
    // references, however deep.
    for project in graph.projects.values() {
        members.push(Member {
            manifest: of_repository(repo, manifest, &project.restore.project_path)?,
            graph: project,
        });
    }
    Ok(Graph { members })
}

/// Where NuGet keeps a project's lock: where the project says, or
/// `packages.<project name>.lock.json` beside it where that is there,
/// else `packages.lock.json` beside it.
fn lock_of(repo: &Repository, member: &Member) -> Result<String, Error> {
    let directory = directory_of(&member.manifest);
    if let Some(said) = member.graph.restore.lock.path.as_deref() {
        if said.starts_with('/') {
            return of_repository(repo, &member.manifest, said);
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

/// The packages a lock pins, `id@version` by id: each of every framework
/// that is no project's.
fn locked(repo: &Repository, lock: &str) -> Result<Option<BTreeMap<String, String>>, Error> {
    let Some(read) = repo.json::<Lock>(lock)? else {
        return Ok(None);
    };
    let mut pinned = BTreeMap::new();
    for packages in read.value.dependencies.values() {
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
            pinned.insert(id.clone(), version);
        }
    }
    Ok(Some(pinned))
}

/// What restoring the project brings, as its restore graph says it: each
/// package the lock of every project of the graph pins, each package
/// MSBuild downloads whole, at its one version, and each MSBuild SDK the
/// graph's projects name; and the files the fetch reads: those locks and
/// the NuGet configuration files restoring the project reads. A project
/// of the graph with packages and no lock is refused by name: what it
/// would restore floats, and only a lock holds it.
fn restored(
    repo: &Repository,
    root: &str,
    manifest: &str,
    graph: &Graph,
) -> Result<(BTreeSet<String>, Vec<String>), Error> {
    let mut packages = BTreeSet::new();
    let mut inputs = BTreeSet::new();
    // A project restores the packages of every project it references too:
    // its own lock holds them, and without one nothing does.
    let any_packages = graph.members.iter().any(|m| {
        m.graph
            .frameworks
            .values()
            .any(|f| !f.dependencies.is_empty())
    });
    for member in &graph.members {
        let lock = lock_of(repo, member)?;
        let frameworks = member.graph.frameworks.values();
        match locked(repo, &lock)? {
            Some(pinned) => {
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
    let manifests: Vec<String> = graph.members.iter().map(|m| m.manifest.clone()).collect();
    let global = project::global_json(repo, root)?;
    for sdk in project::sdks_of(repo, &manifests, global.as_ref())? {
        packages.insert(sdk.package());
    }
    // NuGet reads the configuration files from where it runs up; those of
    // the repository are the project's, the rest the action's own home's.
    if let Some(own) = graph.members.iter().find(|m| m.manifest == manifest) {
        for config in &own.graph.restore.config_file_paths {
            if let Ok(at) = of_repository(repo, manifest, config) {
                if !at.starts_with(".frontseat/") {
                    inputs.insert(at);
                }
            }
        }
    }
    Ok((packages, inputs.into_iter().collect()))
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

/// Plans a project from what its evaluations left: after the restore
/// graph's, the fetch of what restoring it brings and the evaluation of
/// it restored; after both, its compile, test and format, what it
/// provides (its package id) and the whole of what it requires: every
/// project its restore graph holds and every package its lock pins.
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
        return Ok(frontseat_plugin::Plan::default());
    };
    let graph: RestoreGraph = serde_json::from_slice(graph)
        .map_err(|error| unread(manifest, actions::EVALUATE_RESTORE, &error.to_string()))?;
    let graph = graph_of(repo, manifest, &graph)?;
    let (packages, inputs) = restored(repo, root, manifest, &graph)?;
    let fetched = !packages.is_empty();
    let inputs: Vec<String> = inputs.iter().map(|path| from_project(root, path)).collect();
    let mut actions = Vec::new();
    if fetched {
        actions.push(actions::fetch_packages(&packages, &inputs));
    }
    actions.push(actions::evaluate_build(repo, root, manifest, fetched)?);
    let Some(evaluated) = left(actions::EVALUATE_BUILD) else {
        return Ok(frontseat_plugin::Plan {
            actions,
            ..Default::default()
        });
    };
    let evaluated: Evaluated = serde_json::from_slice(evaluated)
        .map_err(|error| unread(manifest, actions::EVALUATE_BUILD, &error.to_string()))?;
    let built = built(repo, root, manifest, &evaluated, fetched)?;
    actions.extend(actions::built(repo, root, &built)?);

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
    let mut requires = Vec::new();
    for member in graph.members.iter().filter(|m| m.manifest != manifest) {
        // Where a project of the graph references it, the nearer first.
        let referrer = graph
            .members
            .iter()
            .filter(|m| {
                m.graph.restore.frameworks.values().any(|f| {
                    f.project_references.keys().any(|r| {
                        of_repository(repo, manifest, r).ok().as_deref()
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
                    line: line_in(repo, &lock, &format!("\"{id}\""))?,
                }),
                version,
                // A package comes from its feed, whatever of the workspace
                // has its id.
                outside: true,
            });
        }
    }
    Ok(frontseat_plugin::Plan {
        actions,
        requires,
        provides: vec![Provision {
            coordinate: Some(project_coordinate(&own.manifest)),
            ..Default::default()
        }],
    })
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

/// What the project builds, from what MSBuild said of it restored: its
/// output and intermediates beneath it, and whether it tests, on which
/// runner. A project that builds for several frameworks, one whose output
/// is not beneath it, and one that reads a file outside the repository,
/// are refused by name.
fn built<'a>(
    repo: &Repository,
    root: &str,
    manifest: &'a str,
    evaluated: &Evaluated,
    fetched: bool,
) -> Result<Built<'a>, Error> {
    let property = |name: &str| {
        evaluated
            .properties
            .get(name)
            .map(String::as_str)
            .unwrap_or_default()
    };
    if property("TargetFramework").is_empty() && !property("TargetFrameworks").is_empty() {
        return Err(Error::not_served(
            "multi-targeting",
            format!(
                "the project builds for several frameworks ({})",
                property("TargetFrameworks")
            ),
        )
        .at(manifest));
    }
    // What the project compiles and references is of its repository;
    // what else it names, its SDK's files and its packages', need not be.
    for kind in ["Compile", "ProjectReference"] {
        for item in evaluated.items.get(kind).into_iter().flatten() {
            if !item.full_path.is_empty() {
                of_repository(repo, manifest, &item.full_path)?;
            }
        }
    }
    let beneath_project = |name: &str, path: &str| -> Result<String, Error> {
        let at = of_repository(repo, manifest, path.trim_end_matches('/'))?;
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
    let at_root = join(repo.root(), directory);
    let absolute = |path: &str| {
        if path.starts_with('/') {
            path.to_string()
        } else {
            join(&at_root, &path.replace('\\', "/"))
        }
    };
    let output = beneath_project("output", &absolute(property("TargetDir")))?;
    let program = beneath_project("program", &absolute(property("TargetPath")))?
        .trim_end_matches('/')
        .to_string();
    let intermediates = beneath_project(
        "intermediates",
        &absolute(property("BaseIntermediateOutputPath")),
    )?;
    let tests = property("IsTestProject").eq_ignore_ascii_case("true")
        || property("IsTestingPlatformApplication").eq_ignore_ascii_case("true");
    let test = if tests {
        let platform = project::global_json(repo, root)?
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
    Ok(Built {
        manifest,
        output,
        intermediates,
        program,
        test,
        fetched,
    })
}
