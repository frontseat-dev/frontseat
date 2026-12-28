//! What Maven said of a reactor, read where each of its projects is
//! planned: mojo-io's model (`mojo-io-model`, version 1), which the
//! reactor's evaluation left for every project it covers: each project as
//! Maven's effective model and its reactor order say it, and no plugin of
//! the reactor says. Each names its projects and their files by their paths
//! beneath the reactor's root.
use std::collections::{BTreeMap, BTreeSet};

use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{beneath, join, literal};
use serde::Deserialize;

use crate::actions::{self, Run, Task};
use crate::reactor::{self, POM};

/// The coordinate of a Maven project, of the workspace or from outside:
/// `groupId:artifactId`.
pub(crate) fn coordinate(id: &str) -> Coordinate {
    Coordinate {
        ecosystem: "maven".into(),
        name: id.into(),
    }
}

/// The coordinate of what a reactor's fetch left, which every project of
/// the reactor reads: the reactor's root POM.
pub(crate) fn reactor_coordinate(pom: &str) -> Coordinate {
    Coordinate {
        ecosystem: "maven-reactor".into(),
        name: pom.into(),
    }
}

#[derive(Debug, Deserialize)]
struct Model {
    format: String,
    version: u32,
    projects: Vec<ModelProject>,
}

/// A project as mojo-io's model says it. Every path is beneath the
/// reactor's root, `/`-separated, the root itself `""`.
#[derive(Debug, Deserialize)]
#[serde(rename_all = "camelCase")]
struct ModelProject {
    id: String,
    #[serde(default)]
    version: String,
    path: String,
    #[serde(default)]
    poms: Vec<String>,
    #[serde(default)]
    packaging: String,
    #[serde(default)]
    build_directory: Option<String>,
    #[serde(default)]
    artifact: Option<Artifact>,
    #[serde(default)]
    deploy: Option<Deployment>,
    #[serde(default)]
    upstream: Vec<Upstream>,
    #[serde(default)]
    executions: Vec<Execution>,
    #[serde(default)]
    resolved: Vec<Resolved>,
}

/// The file the project's packaging leaves as its main artifact, as
/// mojo-io predicts it from the model.
#[derive(Debug, Deserialize)]
struct Artifact {
    path: String,
}

/// A project of the reactor a project needs, however far: why (`as`:
/// `dependency`, `plugin`, `configuration`, `parent` or `maven`) and the
/// phase of it that must be done, none for all it binds.
#[derive(Debug, Deserialize)]
struct Upstream {
    id: String,
    #[serde(rename = "as")]
    why: String,
    /// A dependency's scope, where the project names it itself; one it
    /// brings with another is of compile or runtime scope.
    #[serde(default)]
    scope: Option<String>,
    #[serde(default)]
    needs: Option<String>,
}

/// An execution of the effective model, as written: its phase none where
/// the model says none, which only its plugin's descriptor says.
#[derive(Debug, Deserialize)]
struct Execution {
    plugin: String,
    goal: String,
    #[serde(default)]
    phase: Option<String>,
}

/// Where a deploy of a project publishes its releases, as its effective
/// model says (mojo-io's `deploy`): by the id a settings file's server is
/// matched by and its address.
#[derive(Debug, Deserialize)]
struct Deployment {
    #[serde(default)]
    id: Option<String>,
    #[serde(default)]
    url: Option<String>,
}

/// The repository of a project's releases, where it is one a publish
/// reaches: over https, with no user or password in its address, by an
/// id that is a word of a settings file. None where the project names
/// none, and `Err` where it names one that is not served.
fn deployment(project: &ModelProject) -> Result<Option<(&str, &str)>, ()> {
    let Some(repository) = project.deploy.as_ref() else {
        return Ok(None);
    };
    let (Some(id), Some(url)) = (repository.id.as_deref(), repository.url.as_deref()) else {
        return Err(());
    };
    let plain_id = !id.is_empty()
        && id
            .bytes()
            .all(|b| b.is_ascii_alphanumeric() || matches!(b, b'.' | b'_' | b'-'));
    let plain_url = url.strip_prefix("https://").is_some_and(|after| {
        let end = after.find(['/', '?', '#']).unwrap_or(after.len());
        authority_plain(&after[..end]) && rest_plain(&after[end..])
    });
    if plain_id && plain_url {
        Ok(Some((id, url)))
    } else {
        Err(())
    }
}

/// Whether an address's authority is a host and a port where it says
/// one, as a URI writes them: a name of labels of letters, digits and
/// hyphens apart by dots (a last dot among them), or an address in
/// brackets of hex digits, colons and dots; and a port of digits that is
/// 1 to 65535, or none written after its colon. No user: it would be a credential in the address.
fn authority_plain(authority: &str) -> bool {
    let (host, port) = if let Some(rest) = authority.strip_prefix('[') {
        let Some((inside, after)) = rest.split_once(']') else {
            return false;
        };
        let bracketed = inside.contains(':')
            && inside
                .bytes()
                .all(|b| b.is_ascii_hexdigit() || b == b':' || b == b'.');
        let port = match after {
            "" => None,
            _ => match after.strip_prefix(':') {
                Some(port) => Some(port),
                None => return false,
            },
        };
        if !bracketed {
            return false;
        }
        (inside, port)
    } else {
        let (host, port) = match authority.split_once(':') {
            Some((host, port)) => (host, Some(port)),
            None => (authority, None),
        };
        let name = host.strip_suffix('.').unwrap_or(host);
        let label = |label: &str| {
            !label.is_empty()
                && label.len() <= 63
                && !label.starts_with('-')
                && !label.ends_with('-')
                && label
                    .bytes()
                    .all(|b| b.is_ascii_alphanumeric() || b == b'-')
        };
        if name.is_empty() || name.len() > 253 || !name.split('.').all(label) {
            return false;
        }
        (host, port)
    };
    !host.is_empty()
        && port.is_none_or(|port| {
            port.is_empty()
                || port.bytes().all(|b| b.is_ascii_digit())
                    && port
                        .trim_start_matches('0')
                        .parse::<u32>()
                        .is_ok_and(|n| (1..=65535).contains(&n))
        })
}

/// Whether what follows an address's authority is a path, a query and a
/// fragment as a URI writes them: each character unreserved or a
/// delimiter, or a percent and two hex digits.
fn rest_plain(rest: &str) -> bool {
    let bytes = rest.as_bytes();
    let mut i = 0;
    while i < bytes.len() {
        if bytes[i] == b'%' {
            let encoded = bytes.get(i + 1).is_some_and(u8::is_ascii_hexdigit)
                && bytes.get(i + 2).is_some_and(u8::is_ascii_hexdigit);
            if !encoded {
                return false;
            }
            i += 3;
            continue;
        }
        if !(bytes[i].is_ascii_alphanumeric() || b"-._~!$&'()*+,;=:@/?#".contains(&bytes[i])) {
            return false;
        }
        i += 1;
    }
    true
}

/// Whether a variable's name is one a publish may be given, as the host
/// holds it to: upper-case letters, digits and underscores, and none the
/// host sets or keeps (`PATH`, `HOME`, `TMPDIR`, `MISE_…`, `FRONTSEAT_…`).
fn variable(name: &str) -> bool {
    let mut bytes = name.bytes();
    bytes
        .next()
        .is_some_and(|b| b.is_ascii_uppercase() || b == b'_')
        && bytes.all(|b| b.is_ascii_uppercase() || b.is_ascii_digit() || b == b'_')
        && !matches!(name, "PATH" | "HOME" | "TMPDIR")
        && !name.starts_with("MISE_")
        && !name.starts_with("FRONTSEAT_")
}

#[derive(Debug, Deserialize)]
struct Resolved {
    coordinate: String,
    #[serde(rename = "for")]
    what: String,
    #[serde(default)]
    via: Option<String>,
}

/// The p2 unit a project of a Tycho reactor is: a bundle by its symbolic
/// name, a feature by its id, each the project's artifactId, as Tycho
/// holds them to be.
fn p2_unit(project: &ModelProject) -> Option<Coordinate> {
    let namespace = match project.packaging.as_str() {
        "eclipse-plugin" | "eclipse-test-plugin" => "osgi.bundle",
        "eclipse-feature" => "org.eclipse.update.feature",
        _ => return None,
    };
    let (_, artifact) = project.id.rsplit_once(':')?;
    Some(Coordinate {
        ecosystem: "p2".into(),
        name: format!("{namespace}/{artifact}"),
    })
}

/// Where a bundle's manifest names a unit it requires, by its name.
fn tycho_origin(repo: &Repository, root: &str, unit: &Coordinate) -> Result<Option<Origin>, Error> {
    let (_, name) = unit.name.split_once('/').unwrap_or(("", &unit.name));
    for manifest in [
        "META-INF/MANIFEST.MF",
        "src/main/resources/META-INF/MANIFEST.MF",
    ] {
        let path = join(root, manifest);
        let Some(text) = repo.text(&path)? else {
            continue;
        };
        let names = |line: &str| {
            line.split(|c: char| c == ',' || c == ';' || c == ':' || c.is_whitespace())
                .any(|word| word == name)
        };
        if let Some(at) = text.lines().position(names) {
            return Ok(Some(Origin {
                path,
                line: i32::try_from(at + 1).unwrap_or(1),
            }));
        }
    }
    Ok(None)
}

fn unread(manifest: &str, why: &str) -> Error {
    Error::new(
        Code::FailedPrecondition,
        "unreadable-evaluation",
        format!(
            "what {} left is not mojo-io's model: {why}",
            actions::EVALUATE
        ),
    )
    .at(manifest)
    .help("Run the evaluation's command in the reactor's root to see what Maven says.")
}

/// Whether the host takes a path as an output an action leaves: a plain
/// path beneath the project, one spelling of one place, of nothing the
/// host keeps there (`.frontseat`), as the host holds an output
/// (`plainOutput`, build/engine/pluginhost/check.go).
fn plain_output(path: &str) -> bool {
    frontseat_plugin::repository::plain(path)
        && path.split('/').all(|part| part != ".")
        && !path.contains(['\\', '\0'])
        && path != ".frontseat"
        && !path.starts_with(".frontseat/")
}

/// A name as Maven writes a group, an artifact, a version, a goal or an
/// execution's id in an invocation: nothing a command line reads as an
/// option or as two arguments.
fn word(text: &str) -> bool {
    !text.is_empty()
        && !text.starts_with('-')
        && text
            .chars()
            .all(|c| c.is_ascii_alphanumeric() || matches!(c, '.' | '_' | '-' | '+'))
}

/// A project as Maven names it, `groupId:artifactId`.
fn project_id(id: &str) -> bool {
    id.split_once(':')
        .is_some_and(|(group, artifact)| word(group) && word(artifact))
}

/// The phases of Maven's default lifecycle, in order, as Maven 3 names
/// them.
const PHASES: [&str; 23] = [
    "validate",
    "initialize",
    "generate-sources",
    "process-sources",
    "generate-resources",
    "process-resources",
    "compile",
    "process-classes",
    "generate-test-sources",
    "process-test-sources",
    "generate-test-resources",
    "process-test-resources",
    "test-compile",
    "process-test-classes",
    "test",
    "prepare-package",
    "package",
    "pre-integration-test",
    "integration-test",
    "post-integration-test",
    "verify",
    "install",
    "deploy",
];

/// The phase a project's compile runs its lifecycle up to.
const COMPILED: &str = "process-classes";
/// The first phase after its compile: where what runs after it starts.
const AFTER_COMPILE: &str = "generate-test-sources";
/// The phase a project's package runs its lifecycle up to.
const PACKAGED: &str = "package";
/// The first phase after its package.
const AFTER_PACKAGE: &str = "pre-integration-test";
/// The goal that makes the POM a project is published with.
const FLATTEN: &str = "org.codehaus.mojo:flatten-maven-plugin:flatten";
/// The goals bound before a project's package that write its version.
const VERSION_GOALS: [&str; 5] = [
    "org.apache.maven.plugins:maven-resources-plugin:resources",
    "org.apache.maven.plugins:maven-plugin-plugin:descriptor",
    "org.springframework.boot:spring-boot-maven-plugin:build-info",
    "io.github.git-commit-id:git-commit-id-maven-plugin:revision",
    "pl.project13.maven:git-commit-id-plugin:revision",
];
/// The phase `mvn verify` runs its lifecycle up to.
const VERIFIED: &str = "verify";

/// A phase as Maven 4 may write it, as a phase: its hooks (`before:`,
/// `after:`, `at:`) where their phase is, and its priority
/// (`package[100]`) left out.
fn named(name: &str) -> &str {
    let name = name.trim();
    let name = ["before:", "after:", "at:"]
        .iter()
        .find_map(|hook| name.strip_prefix(hook))
        .unwrap_or(name);
    match name.split_once('[') {
        Some((phase, priority)) if priority.ends_with(']') => phase,
        _ => name,
    }
}

/// Where a phase is in the default lifecycle, by Maven 3's name or Maven
/// 4's (`named`), each of Maven 4's where the last of Maven 3's it stands
/// for is. None for a phase of no lifecycle known here.
fn phase(name: &str) -> Option<usize> {
    let maven3 = match named(name) {
        "sources" => "process-sources",
        "resources" => "process-resources",
        // Maven 4's compile (`process-classes`, its `after:compile`) leaves
        // `ready` out, and its package leaves `build` out: each is where
        // the first phase after it is.
        "ready" => "generate-test-sources",
        "test-sources" => "process-test-sources",
        "test-resources" => "process-test-resources",
        "unit-test" => "test",
        "build" => "pre-integration-test",
        other => other,
    };
    PHASES.iter().position(|p| *p == maven3)
}

/// The index of a phase this plugin names, which is one of `PHASES`.
fn at(name: &str) -> usize {
    phase(name).unwrap_or(PHASES.len())
}

/// Where an execution of the model runs: by the compile; after it, at a
/// phase up to `verify`; never in a build of the default lifecycle up to
/// `verify` (bound to `none`, to a phase after `verify` or to another
/// lifecycle's); or where the model does not say, which only its plugin's
/// descriptor says.
#[derive(Clone, Copy, PartialEq, Eq)]
enum Bound {
    Compile,
    After(usize),
    Never,
    Unknown,
}

fn bound(execution: &Execution) -> Bound {
    match execution.phase.as_deref().map(named) {
        None | Some("") => Bound::Unknown,
        // What another lifecycle binds runs in no build of this one.
        Some(
            "none" | "pre-clean" | "clean" | "post-clean" | "pre-site" | "site" | "post-site"
            | "site-deploy",
        ) => Bound::Never,
        Some(name) => match phase(name) {
            None => Bound::Unknown,
            Some(i) if i <= at(COMPILED) => Bound::Compile,
            Some(i) if i <= at(VERIFIED) => Bound::After(i),
            Some(_) => Bound::Never,
        },
    }
}

/// What the actions of a project are, from its model's executions alone,
/// so that whoever plans the project, and whoever plans one that needs
/// it, say the same: whether it compiles, runs anything after its
/// compile up to `verify`, packages; and the goals that run its tests,
/// Tycho's among them. An execution the model gives no phase is in every
/// stage: only its plugin's descriptor says where it is.
#[derive(Default)]
struct Shape {
    compiles: bool,
    after: bool,
    packages: bool,
    runners: Vec<String>,
    osgi: bool,
    qualifier: bool,
    aggregates: bool,
}

fn shape(project: &ModelProject) -> Shape {
    let mut shape = Shape::default();
    for execution in &project.executions {
        let bound = bound(execution);
        match bound {
            Bound::Compile => shape.compiles = true,
            Bound::After(i) => {
                shape.after = true;
                shape.packages |= (at("prepare-package")..=at(PACKAGED)).contains(&i);
            }
            Bound::Unknown => {
                shape.compiles = true;
                shape.after = true;
                shape.packages = true;
            }
            Bound::Never => continue,
        }
        if execution.plugin == "org.eclipse.tycho:tycho-packaging-plugin" {
            shape.qualifier |= execution.goal == "build-qualifier";
            shape.aggregates |= execution.goal == "build-qualifier-aggregator";
        }
        if runs_tests(execution) && !matches!(bound, Bound::Compile) {
            let goal = format!("{}:{}", execution.plugin, execution.goal);
            if !shape.runners.contains(&goal) {
                shape.runners.push(goal);
            }
            shape.osgi |= execution.plugin == "org.eclipse.tycho:tycho-surefire-plugin";
        }
    }
    shape
}

/// What a project's action is handed of a project it needs: the latest
/// state that project must have.
#[derive(Clone, Copy, Ord, PartialOrd, Eq, PartialEq)]
enum Stage {
    Compile,
    Package,
    Verify,
}

impl Stage {
    /// The stage a phase of a project needed is done by: none, all it
    /// binds.
    fn of(needs: Option<&str>) -> Self {
        match needs.and_then(phase) {
            Some(i) if i <= at(COMPILED) => Self::Compile,
            Some(i) if i <= at(PACKAGED) => Self::Package,
            _ => Self::Verify,
        }
    }

    /// The stage of `project` an action is handed where it needs `self`:
    /// itself where an action of the project runs after its compile, else
    /// its compile, and nothing where no action of it leaves anything.
    fn offered(self, project: &ModelProject) -> Option<Self> {
        let shape = shape(project);
        if shape.after {
            Some(self)
        } else if shape.compiles {
            Some(Self::Compile)
        } else {
            None
        }
    }

    /// The stage of `upstream` an action of a project is handed: what the
    /// model says the project needs of it, and, for an action that runs
    /// after the compile (`after`), at least its package where it is a
    /// dependency of compile or runtime scope, which Maven packages
    /// with the project (a war's, a Spring Boot jar's, an assembly's).
    fn wanted(upstream: &Upstream, after: bool) -> Self {
        let needs = Self::of(upstream.needs.as_deref());
        let runtime = upstream.why == "dependency"
            && matches!(
                upstream.scope.as_deref(),
                None | Some("compile" | "runtime")
            );
        if after && runtime {
            needs.max(Self::Package)
        } else {
            needs
        }
    }

    fn coordinate(self, id: &str) -> Coordinate {
        let stage = match self {
            Self::Compile => return coordinate(id),
            Self::Package => "package",
            Self::Verify => "verify",
        };
        Coordinate {
            ecosystem: "maven-task".into(),
            name: format!("{id}:{stage}"),
        }
    }
}

/// The goals that run tests: Surefire's unit tests, failsafe's
/// integration tests and Tycho's tests of a bundle.
fn runs_tests(execution: &Execution) -> bool {
    matches!(
        (execution.plugin.as_str(), execution.goal.as_str()),
        ("org.apache.maven.plugins:maven-surefire-plugin", "test")
            | (
                "org.apache.maven.plugins:maven-failsafe-plugin",
                "integration-test"
            )
            | (
                "org.eclipse.tycho:tycho-surefire-plugin",
                "test" | "plugin-test" | "bnd-test"
            )
    )
}

/// A path of the model beneath a project's directory, relative to it,
/// where it is one plainly.
fn within<'a>(project: &str, path: &'a str) -> Option<&'a str> {
    let inside = if project.is_empty() {
        Some(path)
    } else {
        beneath(project, path)
    };
    inside.filter(|p| !p.is_empty() && frontseat_plugin::repository::plain(p))
}

/// The Maven property that sets, in a release, the version of the project
/// and of every project it needs whose POM says none (`0.0.0`): each its
/// own release's. None where every POM says its version, and in a build
/// that ships nothing. What the release packages of the reactor is packaged
/// at one mapping, and projects the project does not need are kept out of
/// it, and so out of what the action is found by.
fn release_mapping(
    repo: &Repository,
    own: &ModelProject,
    upstream: &[String],
    model: &Model,
    manifest: &str,
    alone: bool,
) -> Result<Option<String>, Error> {
    if repo.profile()? != Profile::Production {
        return Ok(None);
    }
    if alone && model.projects.len() == 1 {
        if own.version != "0.0.0" {
            return Ok(None);
        }
        let revision = reactor::project_element(repo, manifest, &["version"])?.as_deref()
            == Some("${revision}");
        let property = if revision {
            "-Drevision="
        } else {
            "-Dmojoio.versions=.="
        };
        return Ok(Some(format!(
            "{property}{}",
            frontseat_plugin::placeholders::VERSION
        )));
    }
    let moving: Vec<_> = model
        .projects
        .iter()
        .filter(|p| p.version == "0.0.0" && (p.id == own.id || upstream.contains(&p.id)))
        .collect();
    let mut versions = Vec::new();
    for member in &model.projects {
        // mojo-io uses the deepest directory mapping. An ancestor
        // must not silently move a fixed child or an unrelated sibling.
        let mapped = moving.iter().any(|p| p.id == member.id);
        if !mapped
            && !moving.iter().any(|p| {
                p.path.is_empty()
                    || member
                        .path
                        .strip_prefix(&p.path)
                        .is_some_and(|rest| rest.starts_with('/'))
            })
        {
            continue;
        }
        let directory = if member.path.is_empty() {
            "."
        } else {
            &member.path
        };
        if directory != "."
            && (!plain_output(directory)
                || directory.contains([',', '=', '{', '}'])
                || directory.trim() != directory)
        {
            return Err(unread(
                manifest,
                "a versionless directory cannot be named in Maven's release version mapping",
            ));
        }
        let version = if !mapped {
            if !word(&member.version) {
                return Err(unread(
                    manifest,
                    "a nested project needs a plain Maven version",
                ));
            }
            member.version.clone()
        } else if member.id == own.id {
            frontseat_plugin::placeholders::VERSION.to_owned()
        } else {
            let dependency = p2_unit(member).unwrap_or_else(|| coordinate(&member.id));
            frontseat_plugin::placeholders::project_version(&dependency).ok_or_else(|| {
                unread(
                    manifest,
                    "a dependency coordinate cannot be named in a release version",
                )
            })?
        };
        versions.push(format!("{directory}={version}"));
    }
    Ok((!versions.is_empty()).then(|| format!("-Dmojoio.versions={}", versions.join(","))))
}

/// Plans a project of a reactor from the model its reactor's evaluation
/// left: its compile, what runs after it, its tests, what it provides (its
/// coordinate, with what its compile left; and, for the reactor's root,
/// what its fetch left) and what it needs: every project of the reactor it
/// needs, at the stage it needs each, the reactor's fetch, and every
/// artifact its dependencies resolve to, from outside.
pub(crate) fn plan(
    repo: &Repository,
    root: &str,
    evaluations: &[frontseat_plugin::Evaluation],
) -> Result<frontseat_plugin::Plan, Error> {
    let manifest = join(root, POM);
    let Some(evaluation) = evaluations.iter().find(|e| e.action == actions::EVALUATE) else {
        return Ok(frontseat_plugin::Plan::keep(Vec::new()));
    };
    let reactor = evaluation.root.as_str();
    let model: Model = serde_json::from_slice(&evaluation.content)
        .map_err(|error| unread(&manifest, &error.to_string()))?;
    if model.format != "mojo-io-model" || model.version != 1 {
        return Err(unread(
            &manifest,
            "its format is not mojo-io-model, version 1",
        ));
    }
    let projects: BTreeMap<&str, &ModelProject> =
        model.projects.iter().map(|p| (p.id.as_str(), p)).collect();
    // What reaches Maven's command line is what mojo-io writes: projects
    // by their ids, each one the model describes, nothing an option.
    for project in &model.projects {
        if !project_id(&project.id) {
            return Err(unread(
                &manifest,
                "it names a project by what is no groupId:artifactId",
            ));
        }
        if let Some(upstream) = project
            .upstream
            .iter()
            .find(|u| !project_id(&u.id) || !projects.contains_key(u.id.as_str()))
        {
            return Err(unread(
                &manifest,
                &format!(
                    "{} needs {:?}, which is no project it describes",
                    project.id, upstream.id
                ),
            ));
        }
    }
    let own_path = if root == reactor {
        String::new()
    } else {
        beneath(reactor, root).unwrap_or(root).to_string()
    };
    if root == reactor {
        // Every project of the reactor is one the plugin found, and one the
        // evaluation covers: a module named through a property is not.
        let modules = reactor::modules(repo, reactor)?;
        for project in &model.projects {
            let at = if project.path.is_empty() {
                reactor.to_string()
            } else {
                join(reactor, &project.path)
            };
            if at != reactor && !modules.iter().any(|m| m.directory == at) {
                return Err(Error::not_served(
                    "module-named-through-a-property",
                    "Maven's reactor holds a project that no <module> of the reactor's POMs names as it is written",
                )
                .at(manifest.as_str())
                .help("Name each module by its directory, plainly, in <modules>."));
            }
        }
    }
    let Some(own) = model.projects.iter().find(|p| p.path == own_path) else {
        // A module of a profile Maven did not activate: it is not built.
        return Ok(frontseat_plugin::Plan::keep(Vec::new()));
    };
    let build = own
        .build_directory
        .as_deref()
        .and_then(|d| within(&own.path, d))
        .ok_or_else(|| {
            Error::not_served(
                "output-outside-the-project",
                format!(
                    "Maven builds {} into {}, which is not beneath its directory",
                    own.id,
                    own.build_directory.as_deref().unwrap_or("nowhere it says")
                ),
            )
            .at(manifest.as_str())
            .help("Keep a project's <build><directory> beneath it, as target is.")
        })?;
    let shape = shape(own);

    // What each action of the project is handed of the projects it needs:
    // every one, however far, at the stage it needs, since the host
    // follows no other project's requirements for it; its compile, as the
    // model says, and what runs after it, its dependencies packaged too.
    let handed_at = |after: bool| {
        let mut inputs: BTreeMap<&str, Stage> = BTreeMap::new();
        for upstream in own.upstream.iter().filter(|u| u.id != own.id) {
            let project = projects[upstream.id.as_str()];
            if let Some(stage) = Stage::wanted(upstream, after).offered(project) {
                let entry = inputs.entry(upstream.id.as_str()).or_insert(stage);
                *entry = (*entry).max(stage);
            }
        }
        inputs
    };
    let (compile_inputs, after_inputs) = (handed_at(false), handed_at(true));
    // Whether a project of the reactor needs this one packaged and no
    // further, which its own package then leaves, ahead of what verifies
    // it.
    let needed_packaged = model.projects.iter().any(|other| {
        let after = self::shape(other).after;
        other.id != own.id
            && other.upstream.iter().any(|u| {
                u.id == own.id
                    && [false, after]
                        .into_iter()
                        .any(|after| Stage::wanted(u, after).offered(own) == Some(Stage::Package))
            })
    });
    // The file Maven's packaging leaves as the main artifact, as mojo-io
    // predicts it from the model, which another plugin's project reads by
    // its path (an image of the jar). Where the checkout holds a copy of
    // it, which a reader would be given beside what Maven built, it is
    // provided by nothing, and the project is planned all the same.
    let mut main_artifact = None;
    if let Some(file) = own
        .artifact
        .as_ref()
        .and_then(|a| within(&own.path, &a.path))
        .filter(|file| plain_output(file))
    {
        let copied = !repo
            .glob(root, &[&literal(file), &format!("{}/**", literal(file))])?
            .is_empty();
        if !copied {
            main_artifact = Some(file.to_string());
        }
    }
    let packaged = shape.compiles && shape.packages && needed_packaged;
    // The action whose Maven first packages the project: the build's
    // package, or what verifies it, or, of a bundle Tycho tests, its test.
    let packager = if packaged {
        Some(actions::PACKAGED)
    } else if shape.osgi {
        Some(frontseat_plugin::kinds::TEST)
    } else if shape.after {
        Some(actions::VERIFIED)
    } else {
        None
    };

    let mut selected = BTreeSet::new();
    let upstream: Vec<String> = own
        .upstream
        .iter()
        .filter(|u| u.id != own.id)
        .map(|u| u.id.clone())
        .collect();
    // Tycho's p2 metadata includes live Java objects. A feature, site or
    // OSGi test must package its reactor units here, with writable targets.
    let mut units = BTreeSet::new();
    let mut omit = shape.runners.clone();
    if shape.aggregates || shape.osgi {
        for id in &upstream {
            let member = projects[id.as_str()];
            if p2_unit(member).is_none() || units.contains(id.as_str()) {
                continue;
            }
            let runners = self::shape(member).runners;
            // mojo-io reports every selected project's tests together.
            if shape.osgi && !runners.is_empty() {
                continue;
            }
            units.insert(id.as_str());
            for goal in runners {
                if !omit.contains(&goal) {
                    omit.push(goal);
                }
            }
        }
    }
    let only = std::iter::once(own.id.as_str())
        .chain(units.iter().copied())
        .collect::<Vec<_>>()
        .join(",");
    let mut task = |name: &str| {
        let assemble = (shape.aggregates && matches!(name, actions::PACKAGED | actions::VERIFIED))
            || (shape.osgi && name == frontseat_plugin::kinds::TEST);
        Task {
            dependencies: if name != frontseat_plugin::kinds::COMPILE {
                &after_inputs
            } else {
                &compile_inputs
            }
            .iter()
            .filter(|(id, _)| !assemble || !units.contains(**id))
            .map(|(id, stage)| {
                selected.insert((*id, *stage));
                stage.coordinate(id)
            })
            .collect(),
            top: repo.root(),
            reactor,
            id: &own.id,
            root,
            build,
            only: if assemble { &only } else { &own.id },
            upstream: upstream.clone(),
            own_fetch: root == reactor,
        }
    };
    // Replaying target/ loses the expanded version Tycho stores on the
    // MavenProject at validate.
    let needs_session = shape.qualifier || shape.aggregates;
    let mapping = release_mapping(repo, own, &upstream, &model, &manifest, root == reactor)?;
    // What a release packages of a project another one's archive holds is
    // at its release's version too, and so is a compile Maven loads such a
    // package in (a plugin of the reactor). Every other compile is the
    // build's, which a release repeats nothing of.
    let moves = |project: &ModelProject| {
        project.version == "0.0.0"
            || project
                .upstream
                .iter()
                .any(|u| projects[u.id.as_str()].version == "0.0.0")
    };
    let loads_moving = compile_inputs
        .iter()
        .any(|(id, stage)| *stage > Stage::Compile && moves(projects[id]));
    let versioned = |name: &str| {
        mapping.is_some()
            && model.projects.len() > 1
            && match name {
                actions::PACKAGED | actions::VERIFIED => true,
                frontseat_plugin::kinds::COMPILE => loads_moving,
                _ => false,
            }
    };
    // The POM flatten chose can lie beside pom.xml by a name of its own,
    // which no action hands on, so flatten runs again in each. What a
    // compile wrote of the version is written again where a release gives
    // another.
    let rerun = |versioned: bool| -> Vec<String> {
        own.executions
            .iter()
            .map(|e| format!("{}:{}", e.plugin, e.goal))
            .filter(|goal| goal == FLATTEN || (versioned && VERSION_GOALS.contains(&goal.as_str())))
            .collect::<BTreeSet<_>>()
            .into_iter()
            .collect()
    };
    let after_compile = || (shape.compiles && !needs_session).then_some(AFTER_COMPILE);
    let target = format!("{}/", build.trim_end_matches('/'));
    let left = || {
        if own.packaging == "pom" {
            Output::optional(&target)
        } else {
            Output::required(&target)
        }
    };
    let mut actions = Vec::new();
    let mut outputs = BTreeMap::new();
    if shape.compiles {
        let run = Run {
            phase: COMPILED,
            ..Run::default()
        };
        let mut action = actions::compile(&task(frontseat_plugin::kinds::COMPILE), &run, build);
        // A POM's compile may run what leaves nothing.
        action.outputs.retain(|o| o.path != target);
        actions.push(action.output(left()));
        outputs.insert(Stage::Compile, frontseat_plugin::kinds::COMPILE);
    }
    if packaged {
        // What others need packaged, ahead of what verifies it: its tests
        // compiled and its package, the goals that run tests left out.
        let run = Run {
            phase: PACKAGED,
            from: after_compile(),
            rerun: rerun(versioned(actions::PACKAGED)),
            omit: omit.clone(),
        };
        actions.push(actions::package(&task(actions::PACKAGED), &run, build));
        outputs.insert(Stage::Package, actions::PACKAGED);
    }
    if shape.osgi {
        // One Maven, its tests among it: Tycho resolves the OSGi test class
        // path from the bundle model its compiler builds in the session
        // that runs them, so a build runs none of what `mvn verify` runs
        // here.
        let run = Run {
            phase: VERIFIED,
            ..Run::default()
        };
        let action = actions::test(&task(frontseat_plugin::kinds::TEST), &run, root).output(left());
        outputs.insert(Stage::Verify, frontseat_plugin::kinds::TEST);
        outputs
            .entry(Stage::Package)
            .or_insert(frontseat_plugin::kinds::TEST);
        actions.push(action);
    } else if shape.after {
        // What `mvn verify` runs after the compile, or the package, with the
        // goals that run tests left out, which a build runs: whether a
        // test is skipped as Maven is configured is Maven's to know as it
        // runs, so what a build checks is checked whatever it is.
        let run = Run {
            phase: VERIFIED,
            from: if packaged && !needs_session {
                Some(AFTER_PACKAGE)
            } else {
                after_compile()
            },
            rerun: rerun(versioned(actions::VERIFIED)),
            omit: omit.clone(),
        };
        let over = if packaged {
            actions::PACKAGED
        } else {
            frontseat_plugin::kinds::COMPILE
        };
        let mut action = actions::verify(&task(actions::VERIFIED), &run, build, over);
        action.outputs.retain(|o| o.path != target);
        action = action.output(left());
        outputs.insert(Stage::Verify, actions::VERIFIED);
        outputs.entry(Stage::Package).or_insert(actions::VERIFIED);
        actions.push(action);
        if !shape.runners.is_empty() {
            // Its tests: all `mvn verify` runs after the compile, its tests
            // among it, in one Maven, as it would run alone, so that what a
            // goal reads of a test's run, wherever it is bound, and an
            // integration test's setup and teardown, are there. A test
            // Maven is configured to skip runs none, which its report says.
            let run = Run {
                phase: VERIFIED,
                from: after_compile(),
                rerun: rerun(false),
                ..Run::default()
            };
            actions.push(actions::test(
                &task(frontseat_plugin::kinds::TEST),
                &run,
                root,
            ));
        }
    }
    // What needs the project reads the POM flatten chose, which its state
    // names and which is not in the build directory.
    let flattens = own
        .executions
        .iter()
        .any(|e| format!("{}:{}", e.plugin, e.goal) == FLATTEN);
    if flattens {
        for action in &mut actions {
            if outputs.values().any(|name| *name == action.name) {
                action.outputs.push(Output::optional(actions::FLATTENED));
            }
        }
    }
    if let (Some(file), Some(packager)) = (&main_artifact, packager) {
        if let Some(action) = actions.iter_mut().find(|a| a.name == packager) {
            // A prediction: where Maven makes it elsewhere, only what reads
            // it by this path fails, for want of it.
            action.outputs.push(Output::optional(file));
        }
    }

    // What a release ships of the project, in the production profile,
    // where its packaging leaves a file: its main artifact and its POM,
    // and its publish, where its model says where a deploy publishes. A
    // release of what is not served here is refused before Maven runs
    // (`Versions.refusal`): a POM project of the reactor the project
    // inherits from, which nothing publishes beside it, a repository a
    // publish does not reach, and a POM Maven 4 makes another one of.
    // A POM project its POM says is deployed is not served (above): it is
    // packaged by its POM alone, by its validate phase, and a release of
    // it is refused by name, so that it does not tag what publishes
    // nothing.
    let versions = actions::Versions {
        property: mapping.clone(),
        said: (own.version != "0.0.0").then(|| (own.id.clone(), own.version.clone())),
        refusal: reactor::model_version(repo, &manifest)?
            .filter(|version| version != "4.0.0")
            .map(|version| {
                format!(
                    "REFUSED release-pom-model: the project {} is of the model {version}, whose consumer POM is not made here: release it with a POM of the model 4.0.0.",
                    own.id
                )
            }),
    };
    let unserved = |ids: &[&str]| {
        let refusal = format!(
            "REFUSED release-not-served: the project {} would be released at {} with what this build releases, and releasing it is not served by what builds it.",
            ids.join(" and "),
            frontseat_plugin::placeholders::VERSION
        );
        actions::Versions {
            refusal: Some(refusal),
            ..versions.clone()
        }
    };
    if repo.profile()? == Profile::Production
        && own.packaging == "pom"
        && deployment(own) != Ok(None)
    {
        let artifact = own.id.split_once(':').map_or(own.id.as_str(), |(_, a)| a);
        let release = actions::Release {
            artifact: None,
            pom: format!("{artifact}.pom"),
            versions: unserved(&[&own.id]),
        };
        let run = Run {
            phase: "validate",
            ..Run::default()
        };
        actions.push(actions::released(
            &task(frontseat_plugin::kinds::PACKAGE),
            &run,
            root,
            &release,
        ));
    }
    let released = Run {
        phase: PACKAGED,
        from: after_compile(),
        rerun: rerun(mapping.is_some()),
        omit: shape.runners.clone(),
    };
    if repo.profile()? == Profile::Production
        && own.packaging != "pom"
        && shape.compiles
        && shape.packages
    {
        let (group, artifact) = own.id.split_once(':').unwrap_or(("", own.id.as_str()));
        let deploy = deployment(own);
        if main_artifact.is_none() && deploy != Ok(None) {
            // Deployed, and of no main artifact mojo-io can say (one of a
            // classifier): what a release would publish is not served, so a
            // release of it is refused by name, by a package of its POM
            // alone; every other build packages that.
            let release = actions::Release {
                artifact: None,
                pom: format!("{artifact}.pom"),
                versions: unserved(&[&own.id]),
            };
            actions.push(actions::released(
                &task(frontseat_plugin::kinds::PACKAGE),
                &released,
                root,
                &release,
            ));
        }
        if let Some(file) = &main_artifact {
            let extension = file.rsplit_once('.').map_or("jar", |(_, e)| e);
            let file = format!("{artifact}.{extension}");
            let mut left_out = Vec::new();
            if deploy.is_err() {
                left_out.push(own.id.as_str());
            }
            if let Ok(Some(_)) = deploy {
                for pom in own.poms.iter().skip(1) {
                    if let Some(parent) = model
                        .projects
                        .iter()
                        .find(|p| join(&p.path, POM) == *pom && p.packaging == "pom")
                    {
                        left_out.push(parent.id.as_str());
                    }
                }
            }
            let release = actions::Release {
                artifact: Some(file.clone()),
                pom: format!("{artifact}.pom"),
                versions: if left_out.is_empty() {
                    versions.clone()
                } else {
                    unserved(&left_out)
                },
            };
            let package = actions::released(
                &task(frontseat_plugin::kinds::PACKAGE),
                &released,
                root,
                &release,
            );
            actions.push(package);
            if let Ok(Some((_, url))) = deploy {
                let username = repo.option_str(crate::plugin::PUBLISH_USERNAME)?;
                let password = repo.option_str(crate::plugin::PUBLISH_PASSWORD)?;
                let mirror = repo.option_str(crate::plugin::PUBLISH_MIRROR)?;
                let refused = |option: &str, why: &str| {
                    Error::invalid(
                        "invalid-publish-variable",
                        &manifest,
                        format!("the option {option} {why}"),
                        "Name a variable of its own by upper-case letters, digits and underscores, as MAVEN_USERNAME, and not one the host sets or keeps (PATH, HOME, TMPDIR, MISE_…, FRONTSEAT_…).",
                    )
                };
                for (option, value) in [
                    (crate::plugin::PUBLISH_USERNAME, username),
                    (crate::plugin::PUBLISH_PASSWORD, password),
                    (crate::plugin::PUBLISH_MIRROR, mirror),
                ] {
                    if !variable(value) {
                        return Err(refused(option, "names no variable a publish may be given"));
                    }
                }
                if username == password {
                    return Err(refused(
                        crate::plugin::PUBLISH_PASSWORD,
                        "names the variable publish-username names",
                    ));
                }
                if mirror == username || mirror == password {
                    return Err(refused(
                        crate::plugin::PUBLISH_MIRROR,
                        "names a variable publish-username or publish-password names",
                    ));
                }
                actions.push(actions::publish(&actions::Deploy {
                    group,
                    artifact,
                    packaging: &own.packaging,
                    release: &release,
                    file: &file,
                    url,
                    username,
                    password,
                    mirror,
                }));
            }
        }
    }

    for action in &mut actions {
        if versioned(&action.name) {
            actions::held(
                action,
                &actions::Versions {
                    property: mapping.clone(),
                    ..actions::Versions::default()
                },
            );
        }
    }

    let mut requires = Vec::new();
    let own_text = repo.text(&manifest)?.unwrap_or_default();
    let line = |needle: &str| -> i32 {
        own_text
            .lines()
            .position(|line| line.contains(needle))
            .and_then(|at| i32::try_from(at + 1).ok())
            .unwrap_or(1)
    };
    let artifact_of = |id: &str| id.rsplit_once(':').map_or(id, |(_, a)| a).to_string();
    if root != reactor {
        let (_, listed) = reactor::reactor_of(repo, root)?;
        let origin = listed.map_or_else(
            || Origin {
                path: manifest.clone(),
                line: 1,
            },
            |module| Origin {
                path: module.listed_by,
                line: module.line,
            },
        );
        requires.push(Requirement {
            coordinate: Some(reactor_coordinate(&join(reactor, POM))),
            origin: Some(origin),
            ..Default::default()
        });
    }
    let mut origins = BTreeMap::new();
    for upstream in &upstream {
        let upstream = upstream.as_str();
        // A bundle or a feature of a Tycho reactor is needed as p2 needs it:
        // by the unit Tycho resolved, at the line of the manifest that
        // requires it, where the manifest says so.
        let unit = projects.get(upstream).and_then(|p| p2_unit(p));
        let origin = match &unit {
            Some(unit) => tycho_origin(repo, root, unit)?,
            None => None,
        };
        let origin = origin.unwrap_or_else(|| Origin {
            path: manifest.clone(),
            line: line(&format!(
                "<artifactId>{}</artifactId>",
                artifact_of(upstream)
            )),
        });
        origins.insert(upstream, origin.clone());
        if requires.iter().any(|r: &Requirement| {
            r.coordinate.as_ref() == Some(&unit.clone().unwrap_or_else(|| coordinate(upstream)))
        }) {
            continue;
        }
        requires.push(Requirement {
            coordinate: Some(unit.unwrap_or_else(|| coordinate(upstream))),
            origin: Some(origin),
            ..Default::default()
        });
    }
    for (id, stage) in selected {
        let handoff = stage.coordinate(id);
        if requires
            .iter()
            .any(|r| r.coordinate.as_ref() == Some(&handoff))
        {
            continue;
        }
        let origin = origins.get(id).cloned().unwrap_or_else(|| Origin {
            path: manifest.clone(),
            line: line(&format!("<artifactId>{}</artifactId>", artifact_of(id))),
        });
        requires.push(Requirement {
            coordinate: Some(handoff),
            origin: Some(origin),
            ..Default::default()
        });
    }
    let mut seen: Vec<String> = Vec::new();
    for resolved in own.resolved.iter().filter(|r| r.what == "dependency") {
        let mut parts = resolved.coordinate.split(':');
        let (Some(group), Some(artifact)) = (parts.next(), parts.next()) else {
            return Err(unread(
                &manifest,
                "it names a resolved artifact by what is no coordinate",
            ));
        };
        let version = resolved.coordinate.rsplit(':').next().unwrap_or_default();
        let id = format!("{group}:{artifact}");
        if seen.contains(&id) {
            continue;
        }
        seen.push(id.clone());
        let through = resolved.via.as_deref().unwrap_or(&id);
        requires.push(Requirement {
            coordinate: Some(coordinate(&id)),
            origin: Some(Origin {
                path: manifest.clone(),
                line: line(&format!(
                    "<artifactId>{}</artifactId>",
                    artifact_of(through)
                )),
            }),
            version: version.into(),
            // An artifact Maven resolved from a repository comes from
            // there, whatever of the workspace has its coordinate.
            outside: true,
        });
    }
    let provision = |coordinate: Coordinate, action: Option<&&str>| Provision {
        coordinate: Some(coordinate),
        artifacts: action
            .into_iter()
            .flat_map(|name| {
                std::iter::once(format!("{build}/"))
                    .chain(flattens.then(|| actions::FLATTENED.into()))
                    .map(|output| OutputRef {
                        action: (*name).into(),
                        output,
                    })
            })
            .collect(),
        ..Default::default()
    };
    let first = outputs.values().next();
    let mut provides = vec![provision(coordinate(&own.id), first)];
    if let Some(unit) = p2_unit(own) {
        provides.push(provision(unit, outputs.get(&Stage::Package).or(first)));
    }
    for stage in [Stage::Package, Stage::Verify] {
        if let Some(action) = outputs.get(&stage) {
            provides.push(provision(stage.coordinate(&own.id), Some(action)));
        }
    }
    if let (Some(file), Some(packager)) = (main_artifact, packager) {
        provides.push(Provision {
            coordinate: Some(Coordinate::file(join(root, &file))),
            artifacts: vec![OutputRef {
                action: packager.into(),
                output: file,
            }],
            ..Default::default()
        });
    }
    if root == reactor {
        provides.push(Provision {
            coordinate: Some(reactor_coordinate(&manifest)),
            artifacts: vec![OutputRef {
                action: actions::FETCH.into(),
                output: actions::repository(),
            }],
            ..Default::default()
        });
    }
    Ok(frontseat_plugin::Plan::replace(actions, requires, provides))
}
