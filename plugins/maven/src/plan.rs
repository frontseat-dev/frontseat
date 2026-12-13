//! What Maven said of a reactor, read where each of its projects is
//! planned: mojo-io's graph (`mojo-io-task-graph`, version 1), which the
//! reactor's evaluation left for every project it covers. Each names its
//! projects by their paths beneath the reactor's root, and its files by
//! `{projectRoot}` and `{workspaceRoot}`.
use std::collections::{BTreeMap, BTreeSet};

use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{beneath, join, literal};
use serde::Deserialize;

use crate::actions::{self, Task};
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
struct Graph {
    format: String,
    version: u32,
    #[serde(default)]
    granularity: Option<String>,
    projects: Vec<GraphProject>,
}

/// How the graph groups a project's executions into tasks: by stage,
/// which the evaluation asks for (`-Dmojoio.graph.granularity`), and
/// which the plan reads.
pub(crate) const GRANULARITY: &str = "stage";

#[derive(Debug, Deserialize)]
#[serde(rename_all = "camelCase")]
struct GraphProject {
    id: String,
    path: String,
    #[serde(default)]
    poms: Vec<String>,
    #[serde(default)]
    packaging: String,
    #[serde(default)]
    build_directory: Option<String>,
    #[serde(default)]
    main_artifact: Option<MainArtifact>,
    #[serde(default)]
    distribution_management: Option<Distribution>,
    #[serde(default)]
    reactor_references: Vec<String>,
    #[serde(default)]
    depends_on: Vec<String>,
    #[serde(default)]
    dependencies: Vec<ReactorDependency>,
    #[serde(default)]
    executions: Vec<Execution>,
    #[serde(default)]
    tasks: Vec<GraphTask>,
    #[serde(default)]
    resolved: Vec<Resolved>,
}

/// What a project's packaging leaves as its main artifact, as mojo-io
/// says it: the one output of the execution Maven binds to the package
/// phase for the packaging, resolved as that execution is configured, a
/// file or a directory; or no path, and why.
#[derive(Debug, Deserialize)]
struct MainArtifact {
    #[serde(default)]
    execution: Option<String>,
    #[serde(default)]
    path: Option<String>,
    #[serde(default)]
    kind: Option<String>,
}

/// Where a deploy of a project publishes, as its effective model says
/// (mojo-io's `distributionManagement`): the repository of its releases.
#[derive(Debug, Deserialize)]
struct Distribution {
    #[serde(default)]
    repository: Option<Deployment>,
}

/// A repository a deploy publishes to, by the id a settings file's
/// server is matched by and its address.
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
fn deployment(project: &GraphProject) -> Result<Option<(&str, &str)>, ()> {
    let Some(repository) = project
        .distribution_management
        .as_ref()
        .and_then(|d| d.repository.as_ref())
    else {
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
struct ReactorDependency {
    id: String,
}

fn reachable<'a>(
    own: &'a GraphProject,
    projects: &BTreeMap<&str, &'a GraphProject>,
    edges: impl Fn(&'a GraphProject) -> Vec<&'a str>,
) -> BTreeSet<&'a str> {
    let mut reached = BTreeSet::new();
    let mut next = edges(own);
    while let Some(id) = next.pop() {
        if id != own.id && reached.insert(id) {
            if let Some(project) = projects.get(id) {
                next.extend(edges(project));
            }
        }
    }
    reached
}

#[derive(Debug, Deserialize)]
struct Execution {
    id: String,
    plugin: String,
    goal: String,
    invocation: String,
    #[serde(default)]
    skip: Option<bool>,
}

#[derive(Debug, Deserialize)]
#[serde(rename_all = "camelCase")]
struct GraphTask {
    name: String,
    #[serde(default)]
    executions: Vec<String>,
    #[serde(default)]
    depends_on: Vec<String>,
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
fn p2_unit(project: &GraphProject) -> Option<Coordinate> {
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
            "what {} left is not mojo-io's graph: {why}",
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

/// The tasks a project's compile runs: those before its tests, as the
/// graph orders them (`stage`).
const BEFORE_TESTS: [&str; 2] = ["validate", "compile"];
/// The task its tests run.
const TESTS: &str = "test";

/// The tasks after them, which `mvn verify` runs: what a project
/// packages, and what verifies it (integration tests, checks).
const AFTER_TESTS: [&str; 2] = ["package", "verify"];

/// A reactor task edge names the producer and the stage Maven needs.
#[derive(Clone, Copy, Ord, PartialOrd, Eq, PartialEq)]
enum Stage {
    Compile,
    Package,
    Verify,
}

impl Stage {
    fn of(name: &str) -> Option<Self> {
        match name {
            "validate" | "compile" => Some(Self::Compile),
            "package" => Some(Self::Package),
            "test" | "verify" => Some(Self::Verify),
            _ => None,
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

/// The latest state each upstream must have for the tasks in one invocation.
fn stage_inputs<'a>(
    project: &'a GraphProject,
    stages: &[&str],
    mut inputs: BTreeMap<&'a str, Stage>,
) -> BTreeMap<&'a str, Stage> {
    for task in project
        .tasks
        .iter()
        .filter(|t| stages.contains(&t.name.as_str()))
    {
        for edge in &task.depends_on {
            if let Some((id, stage)) = edge.rsplit_once(':') {
                if let Some(stage) = Stage::of(stage).filter(|_| id != project.id) {
                    let entry = inputs.entry(id).or_insert(stage);
                    *entry = (*entry).max(stage);
                }
            }
        }
    }
    inputs
}

/// The plugins that run tests, by the goal that does: Surefire's unit
/// tests, failsafe's integration tests and Tycho's tests of a bundle.
/// An action of a project with no compile of its own reads none.
fn reads_no_compile(action: &mut Action) {
    action
        .inputs
        .retain(|i| *i != Input::output(frontseat_plugin::kinds::COMPILE));
}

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

/// A mojo as mojo-io says it is run: `groupId:artifactId:version:goal`,
/// with `@executionId`.
fn invocation(text: &str) -> bool {
    let (mojo, execution) = text.split_once('@').unwrap_or((text, "x"));
    let parts: Vec<&str> = mojo.split(':').collect();
    parts.len() == 4 && parts.iter().all(|part| word(part)) && word(execution)
}

/// Plans a project of a reactor from the graph its reactor's evaluation
/// left: its compile and its tests, what it provides (its coordinate,
/// with what its compile left; and, for the reactor's root, what its
/// fetch left) and what it needs: the projects of the reactor Maven puts
/// before it, the reactor's fetch, and every artifact its dependencies
/// resolve to, from outside.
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
    let graph: Graph = serde_json::from_slice(&evaluation.content)
        .map_err(|error| unread(&manifest, &error.to_string()))?;
    if graph.format != "mojo-io-task-graph" || graph.version != 1 {
        return Err(unread(
            &manifest,
            "its format is not mojo-io-task-graph, version 1",
        ));
    }
    if graph.granularity.as_deref() != Some(GRANULARITY) {
        return Err(unread(
            &manifest,
            &format!("its tasks are not grouped by {GRANULARITY}"),
        ));
    }
    // What reaches Maven's command line is what mojo-io writes: projects
    // by their ids, mojos by their invocations, nothing an option.
    for project in &graph.projects {
        let ids = std::iter::once(&project.id)
            .chain(&project.depends_on)
            .chain(&project.reactor_references);
        if ids.into_iter().any(|id| !project_id(id)) {
            return Err(unread(
                &manifest,
                "it names a project by what is no groupId:artifactId",
            ));
        }
        if project
            .executions
            .iter()
            .any(|e| !invocation(&e.invocation))
        {
            return Err(unread(
                &manifest,
                "it names a mojo by what is no groupId:artifactId:version:goal@id",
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
        for project in &graph.projects {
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
    let Some(own) = graph.projects.iter().find(|p| p.path == own_path) else {
        // A module of a profile Maven did not activate: it is not built.
        return Ok(frontseat_plugin::Plan::keep(Vec::new()));
    };
    let build = own
        .build_directory
        .as_deref()
        .and_then(|d| d.strip_prefix("{projectRoot}/"))
        .filter(|d| frontseat_plugin::repository::plain(d))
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

    let executions: BTreeMap<&str, &Execution> =
        own.executions.iter().map(|e| (e.id.as_str(), e)).collect();
    // A task's mojos, each as the project's executions say it is run; with
    // `run_tests` false, those that run tests left out.
    let mut tasks = BTreeMap::new();
    for task in &own.tasks {
        let mut members = Vec::new();
        for id in &task.executions {
            let Some(execution) = executions.get(id.as_str()) else {
                return Err(unread(
                    &manifest,
                    &format!(
                        "the task {} runs {id:?}, which is none of its executions",
                        task.name
                    ),
                ));
            };
            members.push(*execution);
        }
        tasks.insert(task.name.as_str(), members);
    }
    let invocations = |names: &[&str], run_tests: bool| -> Vec<String> {
        names
            .iter()
            .filter_map(|name| tasks.get(name))
            .flatten()
            .filter(|e| run_tests || !runs_tests(e))
            .map(|e| e.invocation.clone())
            .collect()
    };
    // What a task of a project of the reactor needs of this one: its
    // compile, or what its package task leaves too, as a bundle of a Tycho
    // reactor needs another's.
    let projects: BTreeMap<&str, &GraphProject> =
        graph.projects.iter().map(|p| (p.id.as_str(), p)).collect();
    // Every project of the reactor Maven puts before it, however far: the
    // host follows no other project's requirements for it.
    let upstreams = reachable(own, &projects, |p| {
        p.depends_on.iter().map(String::as_str).collect()
    });
    let dependencies = reachable(own, &projects, |p| {
        p.dependencies.iter().map(|d| d.id.as_str()).collect()
    });
    // Maven replays the native state of reactor parents even when no task
    // edge names them. The evaluation lists the actual POM inheritance chain.
    let parent_poms: BTreeMap<_, _> = graph
        .projects
        .iter()
        .filter_map(|project| {
            let stage = Stage::of(&project.tasks.last()?.name)?;
            Some((join(&project.path, POM), (project.id.as_str(), stage)))
        })
        .collect();
    let mut parents = BTreeMap::new();
    let mut as_parent = None;
    for child in &graph.projects {
        for pom in child.poms.iter().skip(1) {
            let path = if let Some(path) = pom.strip_prefix("{workspaceRoot}/") {
                path.to_owned()
            } else if let Some(path) = pom.strip_prefix("{projectRoot}/") {
                join(&child.path, path)
            } else {
                continue;
            };
            if let Some(&(id, stage)) = parent_poms.get(&path) {
                if id == own.id {
                    as_parent = Some(stage);
                } else if (child.id == own.id || upstreams.contains(&child.id.as_str()))
                    && !dependencies.contains(id)
                {
                    parents.insert(id, stage);
                }
            }
        }
    }
    let needed_after = |stage: &str| {
        let dependency = format!("{}:{stage}", own.id);
        graph.projects.iter().any(|other| {
            other.id != own.id
                && other
                    .tasks
                    .iter()
                    .any(|t| t.depends_on.contains(&dependency))
        })
    };
    let needed_verified =
        as_parent == Some(Stage::Verify) || needed_after("verify") || needed_after("test");
    let needed_packaged = as_parent == Some(Stage::Package) || needed_after("package");

    // A reactor versioned by `${revision}` is told the build's version in
    // the production profile: every task of it, so that nothing a release
    // ships was built at another.
    let mut revision = false;
    if repo.profile()? == Profile::Production {
        for project in &graph.projects {
            let at = if project.path.is_empty() {
                reactor.to_string()
            } else {
                join(reactor, &project.path)
            };
            if reactor::revisioned(repo, &join(&at, POM))? {
                revision = true;
                break;
            }
        }
    }
    let mut selected = BTreeSet::new();
    let mut task = |invocations: Vec<String>, stages: &[&str]| Task {
        dependencies: stage_inputs(own, stages, parents.clone())
            .into_iter()
            .map(|(id, stage)| {
                selected.insert((id, stage));
                stage.coordinate(id)
            })
            .collect(),
        top: repo.root(),
        reactor,
        id: &own.id,
        references: own.reactor_references.clone(),
        invocations,
        own_fetch: root == reactor,
        revision,
    };
    let mut actions = Vec::new();
    // Which tasks each action's Maven runs, in the order the actions are
    // declared: an execution's output is left by the first that runs it.
    let mut ran: Vec<(String, Vec<&str>)> = Vec::new();
    let compiled = invocations(&BEFORE_TESTS, true);
    let mut outputs = BTreeMap::new();
    let has_compile = !compiled.is_empty();
    if has_compile {
        actions.push(actions::compile(&task(compiled, &BEFORE_TESTS), build));
        ran.push((
            frontseat_plugin::kinds::COMPILE.into(),
            BEFORE_TESTS.to_vec(),
        ));
        outputs.insert(Stage::Compile, frontseat_plugin::kinds::COMPILE);
        if needed_packaged && tasks.contains_key("package") {
            let stages = [TESTS, "package"];
            actions.push(actions::package(
                &task(invocations(&stages, false), &stages),
                build,
            ));
            ran.push((actions::PACKAGED.into(), stages.to_vec()));
            outputs.insert(Stage::Package, actions::PACKAGED);
        }
    }
    // What `mvn verify` runs after the compile. A project is tested
    // where a runner runs that no switch skips as Maven is configured, and
    // the run says whether it ran a test: whatever gives a runner its test
    // classes is Maven's to know as it runs. Where no runner runs, no test
    // is said to have passed, and what the rest does (compiling the tests,
    // packaging, checking) is run all the same.
    let tail = [TESTS, AFTER_TESTS[0], AFTER_TESTS[1]];
    let runs = tail
        .iter()
        .filter_map(|name| tasks.get(name))
        .flatten()
        .any(|e| runs_tests(e) && e.skip != Some(true));
    // Tycho resolves the OSGi test class path from the bundle model its
    // compiler builds in this Maven session. Recreate it in lifecycle order.
    let osgi = runs
        && own.executions.iter().any(|e| {
            e.plugin == "org.eclipse.tycho:tycho-surefire-plugin"
                && runs_tests(e)
                && e.skip != Some(true)
        });
    let target = format!("{}/", build.trim_end_matches('/'));
    let left = || {
        if own.packaging == "pom" {
            Output::optional(&target)
        } else {
            Output::required(&target)
        }
    };
    let leaves = tasks.contains_key("package") || needed_verified;
    if osgi {
        // One Maven, its tests among it: what Tycho's tests resolve is
        // made in the session that runs them, so a build runs none of
        // what `mvn verify` runs here.
        let stages = ["validate", "compile", "test", "package", "verify"];
        let mut action = actions::test(&task(vec!["verify".into()], &stages), root);
        reads_no_compile(&mut action);
        if leaves {
            action = action.output(left());
            if needed_verified {
                outputs.insert(Stage::Verify, frontseat_plugin::kinds::TEST);
            }
            if !has_compile && needed_packaged {
                outputs.insert(Stage::Package, frontseat_plugin::kinds::TEST);
            }
        }
        ran.push((action.name.clone(), stages.to_vec()));
        actions.push(action);
    } else if !runs {
        // No test runs: all `mvn verify` runs after the compile, in one
        // Maven, which a build runs.
        let verified = invocations(&tail, true);
        if !verified.is_empty() {
            let mut action = actions::verify(&task(verified, &tail), build);
            if leaves {
                action.outputs.retain(|o| o.path != target);
                action = action.output(left());
                if needed_verified {
                    outputs.insert(Stage::Verify, actions::VERIFIED);
                }
                if !has_compile && needed_packaged {
                    outputs.insert(Stage::Package, actions::VERIFIED);
                }
            }
            if !has_compile {
                reads_no_compile(&mut action);
            }
            ran.push((action.name.clone(), tail.to_vec()));
            actions.push(action);
        }
    } else {
        // A build compiles its tests and packages, with the goals that run
        // tests left out, which is no test, and is read by no test: a
        // test runs all `mvn verify` runs after the compile, its tests
        // among it, in one Maven, as it would run alone, so that what a
        // goal reads of a test's run, wherever it is bound, and an
        // integration test's setup and teardown, are there.
        let built = [TESTS, AFTER_TESTS[0]];
        if outputs.get(&Stage::Package) != Some(&actions::PACKAGED) {
            let skipping = invocations(&built, false);
            if !skipping.is_empty() {
                let mut action = actions::package(&task(skipping, &built), build);
                if !has_compile {
                    reads_no_compile(&mut action);
                }
                action.outputs.retain(|o| o.path != target);
                action = action.output(left());
                if needed_packaged {
                    outputs.insert(Stage::Package, actions::PACKAGED);
                }
                ran.push((action.name.clone(), built.to_vec()));
                actions.push(action);
            }
        }
        let mut action = actions::test(&task(invocations(&tail, true), &tail), root);
        if leaves {
            action.outputs.retain(|o| o.path != target);
            action = action.output(left());
            if needed_verified {
                outputs.insert(Stage::Verify, frontseat_plugin::kinds::TEST);
            }
            if needed_packaged && !outputs.contains_key(&Stage::Package) {
                outputs.insert(Stage::Package, frontseat_plugin::kinds::TEST);
            }
        }
        if !has_compile {
            reads_no_compile(&mut action);
        }
        ran.push((action.name.clone(), tail.to_vec()));
        actions.push(action);
    }

    // The file Maven's packaging leaves as the main artifact, which
    // another plugin's project reads by its path (an image of the jar),
    // left by the first action whose Maven runs the execution that writes
    // it: the build's package, which packages with the goals that run
    // tests left out, or, where no build packages, the test. Where
    // mojo-io cannot say the file, or the checkout holds a copy of it,
    // which a reader would be given beside what Maven built, it is
    // provided by nothing, and the project is planned all the same.
    let mut main_artifact = None;
    if let Some((file, packager)) = own
        .main_artifact
        .as_ref()
        .filter(|a| a.kind.as_deref() == Some("file"))
        .and_then(|a| {
            let file = a.path.as_deref()?.strip_prefix("{projectRoot}/")?;
            let execution = a.execution.as_deref()?;
            let task = own
                .tasks
                .iter()
                .find(|t| t.executions.iter().any(|e| e == execution))?;
            let (action, _) = ran
                .iter()
                .find(|(_, stages)| stages.contains(&task.name.as_str()))?;
            Some((file.to_string(), action.clone()))
        })
        .filter(|(file, _)| plain_output(file))
    {
        let copied = !repo
            .glob(root, &[&literal(&file), &format!("{}/**", literal(&file))])?
            .is_empty();
        if !copied {
            if let Some(action) = actions.iter_mut().find(|a| a.name == packager) {
                action.outputs.push(Output::required(&file));
            }
            main_artifact = Some((file, packager));
        }
    }

    // What a release ships of the project, in the production profile,
    // where its packaging leaves a file: its main artifact and its POM,
    // and its publish, where its distributionManagement names a
    // repository. A release of what is not served here is refused by
    // mojo-io before anything runs (`Release.unserved`): a POM project of
    // the reactor the project inherits from, which nothing publishes
    // beside it, and a repository a publish does not reach.
    // A POM project its POM says is deployed is not served (above): it is
    // packaged by its POM alone, by its validate phase, and listed
    // unserved, so that a release of it is refused by name and does not
    // tag what publishes nothing.
    if repo.profile()? == Profile::Production
        && own.packaging == "pom"
        && deployment(own) != Ok(None)
    {
        let artifact = own.id.split_once(':').map_or(own.id.as_str(), |(_, a)| a);
        let release = actions::Release {
            artifact: None,
            pom: format!("{artifact}.pom"),
            unserved: vec![own.id.clone()],
            compiled: false,
        };
        actions.push(actions::released(
            &task(vec!["validate".into()], &["validate"]),
            root,
            &release,
        ));
    }
    if repo.profile()? == Profile::Production
        && own.packaging != "pom"
        && has_compile
        && tasks.contains_key("package")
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
                unserved: vec![own.id.clone()],
                compiled: true,
            };
            let stages = [TESTS, "package"];
            actions.push(actions::released(
                &task(invocations(&stages, false), &stages),
                root,
                &release,
            ));
        }
        if let Some((file, _)) = &main_artifact {
            let extension = file.rsplit_once('.').map_or("jar", |(_, e)| e);
            let file = format!("{artifact}.{extension}");
            let mut release = actions::Release {
                artifact: Some(file.clone()),
                pom: format!("{artifact}.pom"),
                unserved: Vec::new(),
                compiled: true,
            };
            if deploy.is_err() {
                release.unserved.push(own.id.clone());
            }
            if let Ok(Some(_)) = deploy {
                let poms: BTreeMap<String, &GraphProject> = graph
                    .projects
                    .iter()
                    .map(|p| (join(&p.path, POM), p))
                    .collect();
                for pom in own.poms.iter().skip(1) {
                    let path = if let Some(path) = pom.strip_prefix("{workspaceRoot}/") {
                        path.to_owned()
                    } else if let Some(path) = pom.strip_prefix("{projectRoot}/") {
                        join(&own.path, path)
                    } else {
                        continue;
                    };
                    if let Some(parent) = poms.get(&path).filter(|p| p.packaging == "pom") {
                        release.unserved.push(parent.id.clone());
                    }
                }
            }
            let stages = [TESTS, "package"];
            let package =
                actions::released(&task(invocations(&stages, false), &stages), root, &release);
            actions.push(package);
            if let Ok(Some((id, url))) = deploy {
                let username = repo.option_str(crate::plugin::PUBLISH_USERNAME)?;
                let password = repo.option_str(crate::plugin::PUBLISH_PASSWORD)?;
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
                actions.push(actions::publish(&actions::Deploy {
                    group,
                    artifact,
                    packaging: &own.packaging,
                    release: &release,
                    file: &file,
                    repository: id,
                    url,
                    username,
                    password,
                }));
            }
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
    for upstream in upstreams {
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
            .map(|name| OutputRef {
                action: (*name).into(),
                output: format!("{build}/"),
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
    if let Some((file, packager)) = main_artifact {
        provides.push(Provision {
            coordinate: Some(Coordinate::file(join(root, &file))),
            artifacts: vec![OutputRef {
                action: packager,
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
