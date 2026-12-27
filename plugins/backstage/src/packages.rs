//! The packages the Backstage CLI builds: a repository whose Yarn install's
//! root depends on `@backstage/cli`, and each package of it that names a
//! role (`backstage.role`). Each is built, linted and tested by the CLI's
//! own command for its role, as its `package.json` scripts run it, handed
//! only what that command reads, each where it was installed.
//!
//! What a project requires is handed with everything its provider
//! requires in turn, so the repository's project provides every
//! workspace's sources, and requires only the install: a package that
//! takes another's sources takes nothing else with them, and two
//! packages that link each other link sources alone, which no action
//! makes. Only what a package's build leaves (`dist/`) is its own
//! project's to provide, and only a backend's build reads it.

use std::collections::{BTreeMap, BTreeSet};

use frontseat_plugin::diagnostics::{Finding, Located};
use frontseat_plugin::javascript::{install_of, Manager, Workspaces};
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{beneath, home_from, join};
use serde::de::IgnoredAny;
use serde::Deserialize;

/// The CLI, as the install lays it out beneath the repository's root.
const CLI: &str = "node_modules/@backstage/cli/bin/backstage-cli";
/// The package that makes a repository one the CLI builds.
const CLI_PACKAGE: &str = "@backstage/cli";
/// Where the repository's one compilation writes its declarations, which
/// a package's build bundles its own from.
const TYPES: &str = "dist-types/";
/// Where a package's build writes what it built.
const BUILT: &str = "dist/";
/// What a backend's build writes, which it ships: the workspace it packed
/// and its manifests alone (`backstage-cli package build`).
const BUNDLES: [&str; 2] = ["dist/bundle.tar.gz", "dist/skeleton.tar.gz"];
/// Where a backend's production install is made for each platform its
/// entity ships for, `<os>_<arch>` beneath it: its workspace's manifests,
/// with its production dependencies installed, as Backstage's own image
/// recipe lays them out before it unpacks the bundle over them.
const APPS: &str = "dist-app";
/// What a backend's production install for a platform is made by, each a
/// piece of its kind: `install/production-<os>-<arch>`, and the fetch of
/// what it installs, `fetch/production-<os>-<arch>`.
const INSTALL: &str = "install";
/// Where the fetch of a production install keeps Yarn's cache, in its
/// home, which the install reads in its own.
const APP_CACHE: &str = "yarn-cache";
/// The action that compiles the repository.
const COMPILE_TYPES: &str = "compile/types";
/// Whether `action` is one this plugin declares, each of which is handed
/// what it reads where its tool reads it, and so arranged with nothing
/// written: one of its kinds, or a backend's production fetch or install
/// for a platform.
pub(super) fn arranged(action: &str) -> bool {
    ARRANGED.contains(&action)
        || [frontseat_plugin::kinds::FETCH, INSTALL]
            .iter()
            .any(|kind| {
                action
                    .strip_prefix(kind)
                    .and_then(|piece| piece.strip_prefix("/production-"))
                    .is_some_and(|platform| !platform.is_empty())
            })
}
const ARRANGED: [&str; 5] = [
    frontseat_plugin::kinds::COMPILE,
    frontseat_plugin::kinds::PACKAGE,
    frontseat_plugin::kinds::LINT,
    frontseat_plugin::kinds::TEST,
    COMPILE_TYPES,
];
/// The roles the pinned CLI knows (`@backstage/cli-node` 0.3.4,
/// `dist/roles/PackageRoles.cjs.js`).
const ROLES: [&str; 12] = [
    "frontend",
    "backend",
    "cli",
    "cli-module",
    "web-library",
    "node-library",
    "common-library",
    "frontend-plugin",
    "frontend-plugin-module",
    "frontend-dynamic-container",
    "backend-plugin",
    "backend-plugin-module",
];
/// The roles whose build bundles its declarations from `dist-types/`: the CLI modules,
/// libraries and plugins, which the CLI builds for publishing.
const TYPED: [&str; 8] = [
    "cli-module",
    "web-library",
    "node-library",
    "common-library",
    "frontend-plugin",
    "frontend-plugin-module",
    "backend-plugin",
    "backend-plugin-module",
];
/// The roles whose build bundles the sources of every workspace package
/// it links: an app.
const BUNDLED: [&str; 2] = ["frontend", "frontend-dynamic-container"];

const HELP: &str = "Build Backstage packages from a Yarn install whose root depends on @backstage/cli, as `backstage-cli new` lays one out, each package naming one of the CLI's roles.";

/// A `package.json` as this plugin reads one: what says whether it is a
/// Backstage repository or package, and nothing it requires. A manifest
/// that is neither is no concern of this plugin's, whatever else it says.
#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct Manifest {
    name: Option<String>,
    backstage: Option<Backstage>,
    #[serde(default)]
    dependencies: BTreeMap<String, IgnoredAny>,
    #[serde(default)]
    dev_dependencies: BTreeMap<String, IgnoredAny>,
    workspaces: Option<Workspaces>,
}

#[derive(Deserialize)]
struct Backstage {
    role: Option<String>,
}

impl Manifest {
    fn depends_on(&self, name: &str) -> bool {
        self.dependencies.contains_key(name) || self.dev_dependencies.contains_key(name)
    }

    fn links(&self) -> impl Iterator<Item = &String> {
        self.dependencies.keys().chain(self.dev_dependencies.keys())
    }
}

/// A workspace of the repository: where it is, and what it links of the
/// others, by name.
struct Member {
    directory: String,
    links: BTreeSet<String>,
}

/// The repository a package is of: its root, its name, its workspaces
/// by name, what its root depends on in production, and each manifest of
/// its workspaces, named or not.
struct Repo {
    root: String,
    name: String,
    members: BTreeMap<String, Member>,
    production: Vec<String>,
    manifests: Vec<String>,
}

fn coordinate(ecosystem: &str, name: &str) -> Coordinate {
    Coordinate {
        ecosystem: ecosystem.into(),
        name: name.into(),
    }
}

fn installation(name: &str) -> Coordinate {
    coordinate("javascript-install", name)
}
fn configuration(name: &str) -> Coordinate {
    coordinate("backstage-configuration", name)
}
fn types(name: &str) -> Coordinate {
    coordinate("backstage-types", name)
}
fn sources(name: &str) -> Coordinate {
    coordinate("backstage-sources", name)
}
fn built(name: &str) -> Coordinate {
    coordinate("backstage-built", name)
}
/// The line of a manifest's text that names `name` as a key of its
/// dependencies, from 1: where a requirement is said; the first line
/// where none does.
fn line_of(text: &str, name: &str) -> i32 {
    let key = format!("\"{name}\"");
    let mut within = false;
    for (index, line) in text.lines().enumerate() {
        let trimmed = line.trim_start();
        if trimmed.starts_with("\"dependencies\"") || trimmed.starts_with("\"devDependencies\"") {
            within = true;
        } else if within && trimmed.starts_with('}') {
            within = false;
        } else if within && trimmed.starts_with(&key) {
            return i32::try_from(index + 1).unwrap_or(1);
        }
    }
    1
}

/// The line of a manifest's text that says its role, from 1.
fn role_line(text: &str) -> i32 {
    text.lines()
        .position(|line| line.contains("\"role\""))
        .and_then(|index| i32::try_from(index + 1).ok())
        .unwrap_or(1)
}

fn requirement(coordinate: Coordinate, manifest: &str, line: i32) -> Requirement {
    Requirement {
        outside: false,
        coordinate: Some(coordinate),
        origin: Some(Origin {
            path: manifest.into(),
            line,
        }),
        version: String::new(),
    }
}

fn read(repo: &Repository, path: &str) -> Result<Option<(Manifest, String)>, Error> {
    Ok(repo
        .json::<Manifest>(path)?
        .map(|document| (document.value, document.text)))
}

/// What the Backstage CLI builds at `root`: the repository's project at
/// its Yarn install's root, or a package's; none where `root` holds no
/// `package.json`, or one that is neither.
pub(super) fn projects(repo: &Repository, root: &str) -> Result<Vec<Project>, Error> {
    let manifest = join(root, "package.json");
    // Most roots are a catalog file's: where no manifest matched, none is
    // read, and the host is not asked again on every warm request for a
    // file that is not there.
    if !repo.matched(&manifest) {
        return Ok(Vec::new());
    }
    let Some((package, text)) = read(repo, &manifest)? else {
        return Ok(Vec::new());
    };
    let role = package
        .backstage
        .as_ref()
        .and_then(|backstage| backstage.role.clone());
    let at_root = package.depends_on(CLI_PACKAGE);
    if role.is_none() && !at_root {
        return Ok(Vec::new());
    }
    let install = install_of(repo, root)?.filter(|install| install.manager == Manager::Yarn);
    if at_root && install.as_ref().is_some_and(|install| install.root == root) {
        let repository = repository_of(repo, root, package)?;
        return Ok(vec![repository_project(&repository)]);
    }
    let Some(role) = role else {
        return Ok(Vec::new());
    };
    if !ROLES.contains(&role.as_str()) {
        return Err(Error::invalid(
            "invalid-role",
            &manifest,
            "backstage.role names no role the pinned Backstage CLI knows",
            format!("Name one of {}.", ROLES.join(", ")),
        )
        .at_line(&manifest, role_line(&text)));
    }
    let Some(install) = install else {
        return Err(Error::not_served(
            "backstage-install",
            "a Backstage package is built from a Yarn install, and no Yarn install serves this one",
        )
        .at(&manifest)
        .help(HELP));
    };
    let root_manifest = join(&install.root, "package.json");
    let Some((workspace, _)) =
        read(repo, &root_manifest)?.filter(|(workspace, _)| workspace.depends_on(CLI_PACKAGE))
    else {
        return Err(Error::invalid(
            "missing-cli",
            &root_manifest,
            "the Yarn install that serves this Backstage package does not depend on @backstage/cli at its root",
            HELP,
        ));
    };
    let repository = repository_of(repo, &install.root, workspace)?;
    loadable_swc(repo, &install.root)?;
    let mut project = package_project(root, &repository, &package, &role, &text, repo.profile()?)?;
    // In either profile, as an image of the backend is built in either.
    if role == "backend" {
        production_installs(repo, &repository, &package, &mut project)?;
    }
    Ok(vec![project])
}

/// Refuses an install whose lock resolves `@swc/core` to a release that
/// cannot load its native addon on a worker: 1.16.12 to 1.16.16 write the
/// addon into a cache only beneath directories each of which is root's or
/// the user's own, and a worker's sandbox shows its build directory and
/// its `/tmp` as another's, a mapped nobody. 1.16.17 and later are told
/// to pass over that check (`SWC_NATIVE_BINDING_CACHE_SKIP_SECURITY_CHECK`,
/// below), and 1.15 and earlier ship the addon as it is. Every compile,
/// lint and test of a Backstage package loads it, through the CLI.
fn loadable_swc(repo: &Repository, root: &str) -> Result<(), Error> {
    let lock = join(root, "yarn.lock");
    let Some(bytes) = repo.read(&lock)? else {
        return Ok(());
    };
    let text = String::from_utf8_lossy(&bytes);
    for row in frontseat_plugin::javascript::lock_lines(&text) {
        let Some(("resolution", resolution)) = row.yarn_field() else {
            continue;
        };
        let Some(version) = resolution.strip_prefix("@swc/core@npm:") else {
            continue;
        };
        let Some(release) = frontseat_plugin::tool_version::Release::exact(version) else {
            continue;
        };
        if release.at_least(1, 16, 12) && !release.at_least(1, 16, 17) {
            return Err(Error::invalid(
                "swc-addon-not-loaded",
                &lock,
                format!("@swc/core {version} cannot load its native addon on a worker: it caches the addon only beneath directories each of which is root's or the user's own, and a worker's are not"),
                "Upgrade @swc/core to 1.16.17 or later (`yarn up -R @swc/core`).",
            )
            .at_line(&lock, row.number));
        }
    }
    Ok(())
}

/// The repository whose root is `root`, read with each of its workspaces.
fn repository_of(repo: &Repository, root: &str, package: Manifest) -> Result<Repo, Error> {
    let manifest = join(root, "package.json");
    let Some(name) = package.name.filter(|name| !name.trim().is_empty()) else {
        return Err(Error::invalid(
            "invalid-manifest",
            &manifest,
            "the root of a Backstage repository names it: its projects are named for it",
            "Name the root's package.json, as `backstage-cli new` does.",
        ));
    };
    let mut members = BTreeMap::new();
    let mut manifests = Vec::new();
    let production: Vec<String> = package.dependencies.keys().cloned().collect();
    let patterns = package
        .workspaces
        .as_ref()
        .map(Workspaces::manifests)
        .unwrap_or_default();
    if !patterns.is_empty() {
        let patterns: Vec<&str> = patterns
            .iter()
            .map(String::as_str)
            .chain(["!**/node_modules/**"])
            .collect();
        for path in repo.glob(root, &patterns)? {
            let Some(directory) =
                beneath(root, &path).and_then(|file| file.strip_suffix("/package.json"))
            else {
                continue;
            };
            manifests.push(join(directory, "package.json"));
            let Some((member, _)) = read(repo, &path)? else {
                continue;
            };
            let Some(name) = member.name.clone() else {
                continue;
            };
            let links = member.links().cloned().collect();
            members.insert(
                name,
                Member {
                    directory: directory.into(),
                    links,
                },
            );
        }
    }
    Ok(Repo {
        root: root.into(),
        name,
        members,
        production,
        manifests,
    })
}

impl Repo {
    /// The workspaces `names` name, and those they link in turn.
    fn closure<'a>(&self, names: impl IntoIterator<Item = &'a String>) -> BTreeSet<String> {
        let mut reached = BTreeSet::new();
        let mut next: Vec<&String> = names.into_iter().collect();
        while let Some(name) = next.pop() {
            if let Some(member) = self.members.get(name) {
                if reached.insert(name.clone()) {
                    next.extend(member.links.iter());
                }
            }
        }
        reached
    }

    /// The workspaces a package links, and those they link in turn, each
    /// with the one it links directly through it: Yarn links a workspace
    /// by any range its version meets, so a link is by name.
    fn linked(&self, package: &Manifest) -> BTreeMap<String, String> {
        let own = package.name.as_deref().unwrap_or_default();
        let mut reached: BTreeMap<String, String> = BTreeMap::new();
        let mut next: Vec<(String, String)> = package
            .links()
            .filter(|name| self.members.contains_key(*name) && name.as_str() != own)
            .map(|name| (name.clone(), name.clone()))
            .collect();
        while let Some((name, through)) = next.pop() {
            if reached.contains_key(&name) || name == own {
                continue;
            }
            if let Some(member) = self.members.get(&name) {
                next.extend(
                    member
                        .links
                        .iter()
                        .filter(|linked| self.members.contains_key(*linked))
                        .map(|linked| (linked.clone(), through.clone())),
                );
            }
            reached.insert(name, through);
        }
        reached
    }
}

/// The repository's project: the one compilation over every package,
/// as Backstage's `tsc` script runs it, writing the declarations each
/// package's build bundles its own from; what every package reads at its
/// root; and each workspace's sources.
fn repository_project(repository: &Repo) -> Project {
    let manifest = join(&repository.root, "package.json");
    let compile = Action::new(
        COMPILE_TYPES,
        // Once, from nothing, as Backstage's `tsc:full` runs it for CI:
        // an incremental compilation would leave what the next one reads.
        Command::new([
            "node",
            "node_modules/typescript/bin/tsc",
            "--incremental",
            "false",
        ]),
    )
    .tool("node")
    .inputs([
        Input::set("repository"),
        Input::dependency(installation(&repository.name), "{root}"),
    ])
    .output(Output::required(TYPES));
    let mut input_sets = vec![
        InputSet {
            name: "repository".into(),
            inputs: [
                "**",
                "!**/node_modules/**",
                "!**/dist/**",
                &format!("!**/{APPS}/**"),
                "!dist-types/**",
                "!.yarn/**",
            ]
            .map(Input::source)
            .to_vec(),
            // What a generator writes into a package is read as the
            // package's own source, by the repository's types and by each
            // package, as the checkout's would be.
            accepts_generated: true,
            ..Default::default()
        },
        InputSet {
            name: "configuration".into(),
            inputs: [
                "package.json",
                "tsconfig.json",
                "yarn.lock",
                "backstage.json",
                "app-config*.yaml",
                ".eslintrc*",
                ".eslintignore",
            ]
            .map(Input::source)
            .to_vec(),
            ..Default::default()
        },
    ];
    let mut provides = vec![
        Provision {
            coordinate: Some(configuration(&repository.name)),
            sources: "configuration".into(),
            ..Default::default()
        },
        Provision {
            coordinate: Some(types(&repository.name)),
            artifacts: vec![OutputRef {
                action: COMPILE_TYPES.into(),
                output: TYPES.into(),
            }],
            ..Default::default()
        },
    ];
    for (index, (name, member)) in repository.members.iter().enumerate() {
        let set = format!("workspace-{index}");
        input_sets.push(InputSet {
            name: set.clone(),
            inputs: [
                format!("{}/**", member.directory),
                format!("!{}/node_modules/**", member.directory),
                format!("!{}/dist/**", member.directory),
                format!("!{}/{APPS}/**", member.directory),
            ]
            .map(Input::source)
            .to_vec(),
            accepts_generated: true,
            ..Default::default()
        });
        provides.push(Provision {
            coordinate: Some(sources(name)),
            sources: set,
            ..Default::default()
        });
    }
    Project {
        root: repository.root.clone(),
        kind: "backstage-repository".into(),
        name: repository.name.clone(),
        manifest: manifest.clone(),
        input_sets,
        requires: vec![requirement(installation(&repository.name), &manifest, 1)],
        provides,
        actions: vec![compile],
        ..Default::default()
    }
}

/// Where the CLI's Jest writes its JSON report of a package's test,
/// relative to the package: cleared before each run, so only that run's
/// is read.
const REPORT: &str = ".frontseat-jest.json";

/// A package's project: its build, lint and test, each the CLI's command
/// for its role, run from the install, and each handed only what it reads:
///
/// - every one: the install and the repository's configuration;
/// - a library's or a plugin's build: the repository's declarations, its
///   imports left to whoever depends on it;
/// - an app's build: the sources of what it links, which it bundles;
/// - a backend's build: the sources of what it links and what their
///   builds left, which it packs without building them again;
/// - a test: the sources of what it links, which its imports reach.
fn package_project(
    root: &str,
    repository: &Repo,
    package: &Manifest,
    role: &str,
    text: &str,
    profile: Profile,
) -> Result<Project, Error> {
    let manifest = join(root, "package.json");
    let name = package.name.clone().unwrap_or_default();
    // The way up from the package to the install's root, where the CLI is.
    let up = beneath(&repository.root, root).map_or(0, |below| below.split('/').count());
    let cli = std::iter::repeat_n("..", up)
        .chain([CLI])
        .collect::<Vec<_>>()
        .join("/");
    // SWC (1.16.12 and later) places its native addon in a cache, in the
    // action's home or else its TMPDIR, and refuses one with an ancestor
    // it cannot tell is root's or the user's own: a worker's /tmp is the
    // host's root's, which a rootless sandbox shows as a mapped nobody, so
    // no cache passes, and SWC does not load. SWC's own opt-out (1.16.17
    // and later; an earlier 1.16 is refused, loadable_swc) skips that
    // ancestor check alone; its paths, its cache entries' own ownership and
    // an executable mount are still checked. Both places are the action's
    // own, made anew for it, in a sandbox that runs one action at a time.
    let command = |arguments: &[&str]| {
        Command::new(
            ["node", cli.as_str(), "package"]
                .into_iter()
                .chain(arguments.iter().copied()),
        )
        .env("SWC_NATIVE_BINDING_CACHE_SKIP_SECURITY_CHECK", "1")
    };
    let linked = repository.linked(package);
    let placed = |coordinate: Coordinate| Input::dependency(coordinate, "{root}");
    let every = || {
        [
            Input::set("package"),
            placed(installation(&repository.name)),
            placed(configuration(&repository.name)),
        ]
    };
    let linked_sources = || linked.keys().map(|name| placed(sources(name)));
    let backend = role == "backend";
    let typed = TYPED.contains(&role);
    let bundled = BUNDLED.contains(&role) || backend;
    let mut compile_inputs: Vec<Input> = every().into_iter().collect();
    if typed {
        compile_inputs.push(placed(types(&repository.name)));
    }
    if bundled {
        compile_inputs.extend(linked_sources());
    }
    if backend {
        compile_inputs.extend(linked.keys().map(|name| placed(built(name))));
    }
    // A backend packs each workspace package it links as that package's
    // own build left it, handed it here; it builds none of them again.
    let build = if backend {
        command(&["build", "--skip-build-dependencies"])
    } else {
        command(&["build"])
    };
    // What a backend's build leaves is what it ships: the workspace it
    // packed, and the manifests alone, which its image installs from
    // (Backstage's own recipe), on a machine of the image's platform, so
    // that the native modules it builds are that platform's.
    // A backend's build is named for what it is, its package, so that a
    // run asked for what packages (`--only package`) is given it.
    let (built_files, built_by): (Vec<&str>, &str) = if backend {
        (BUNDLES.to_vec(), frontseat_plugin::kinds::PACKAGE)
    } else {
        (vec![BUILT], frontseat_plugin::kinds::COMPILE)
    };
    let mut compile = built_files.iter().fold(
        Action::new(built_by, build)
            .tool("node")
            .inputs(compile_inputs),
        |action, output| action.output(Output::required(*output)),
    );
    if backend {
        compile = compile.package();
    }
    // Each finding on a line of its own, which `report` reads.
    let lint = Action::new(
        frontseat_plugin::kinds::LINT,
        command(&["lint", "--format", "unix"]),
    )
    .tool("node")
    .inputs(every())
    .check();
    // Once, not watching, as continuous integration runs Jest. Jest
    // says which tests ran in its own JSON report, which is what says
    // whether it ran any: a run of none, which the CLI has Jest pass
    // (`--passWithNoTests`), is one the report says ran none.
    let test = Action::new(
        frontseat_plugin::kinds::TEST,
        command(&[
            "test",
            "--no-watch",
            "--ci",
            "--json",
            &format!("--outputFile={REPORT}"),
        ])
        .env("CI", "true"),
    )
    .tool("node")
    .inputs(every().into_iter().chain(linked_sources()))
    .test_report(ResultSource::file(REPORT));
    let mut requires = vec![
        requirement(installation(&repository.name), &manifest, 1),
        requirement(configuration(&repository.name), &manifest, 1),
    ];
    if typed {
        requires.push(requirement(types(&repository.name), &manifest, 1));
    }
    for (linked, through) in &linked {
        let line = line_of(text, through);
        requires.push(requirement(sources(linked), &manifest, line));
        if backend {
            requires.push(requirement(built(linked), &manifest, line));
        }
    }
    // What an image of a backend copies of its package, its bundle, is
    // provided by its path, as a file a project leaves.
    let mut provides = vec![Provision {
        coordinate: Some(built(&name)),
        artifacts: built_files
            .iter()
            .map(|output| OutputRef {
                action: built_by.into(),
                output: (*output).into(),
            })
            .collect(),
        ..Default::default()
    }];
    if backend {
        provides.push(Provision {
            coordinate: Some(Coordinate::file(join(root, BUNDLES[0]))),
            artifacts: vec![OutputRef {
                action: built_by.into(),
                output: BUNDLES[0].into(),
            }],
            ..Default::default()
        });
    }
    let mut actions = vec![compile, lint, test];
    if profile == Profile::Production && !backend {
        let stem = name.trim_start_matches('@').replace('/', "-");
        let package = if bundled {
            actions[0].archive(
                frontseat_plugin::kinds::PACKAGE,
                &format!("{stem}-backstage.tar"),
                &[BUILT],
            )
        } else {
            // Yarn applies files, publishConfig and workspace ranges to the
            // package the CLI compiled. Packing needs the workspace manifests.
            let manifests = frontseat_plugin::javascript::manifests(&repository.name);
            requires.push(requirement(manifests.clone(), &manifest, 1));
            let file = format!("{stem}.tgz");
            Action::new(
                frontseat_plugin::kinds::PACKAGE,
                frontseat_plugin::javascript::yarn(
                    &["pack", "--out", &format!("./{file}")],
                    &format!("{}/{APP_CACHE}", home_from(root)?),
                )
                .env("YARN_ENABLE_NETWORK", "false"),
            )
            .tool("node")
            .tool("yarn")
            .inputs([
                Input::set("package"),
                placed(manifests),
                placed(installation(&repository.name)),
                Input::output(built_by),
            ])
            .output(Output::required(file))
            .package()
        };
        actions.push(package);
    }
    Ok(Project {
        root: root.into(),
        kind: "backstage-package".into(),
        name: name.clone(),
        manifest,
        input_sets: vec![InputSet {
            name: "package".into(),
            inputs: ["**", "!node_modules/**", "!dist/**", "!dist-app/**"]
                .map(Input::source)
                .to_vec(),
            accepts_generated: true,
            ..Default::default()
        }],
        requires,
        provides,
        actions,
        ..Default::default()
    })
}

/// A backend's production install, for each platform its entity ships
/// for, in either profile, as an image of it is built in either: the workspace its build packs, with its
/// production dependencies installed as Backstage's own image recipe
/// installs them, the root's and the backend's with what it links
/// (`yarn workspaces focus --production`), on a worker of that platform,
/// so that every native module it builds is that platform's. Each is two
/// actions on a worker of the platform, each handed what Yarn reads at
/// the root, the root's manifest, lock, settings and patches and every
/// workspace's manifest (`javascript-manifests:`, the Yarn install's), and
/// nothing of any workspace's sources or of the install:
///
/// - `fetch/production-<os>-<arch>` brings every package the lock names
///   into Yarn's cache, as the Yarn install's fetch does, with a network
///   and its build step skipped (`--mode=skip-build`), so that nothing a
///   dependency says runs there, whatever `dependenciesMeta` lets build,
///   and the lock held as it is (`--immutable`): from the backend's own
///   directory, where Yarn finds the repository's root above it, and so
///   fetched again only where one of those changed;
/// - `install/production-<os>-<arch>` is handed the same in
///   `dist-app/<os>_<arch>/`, as the repository lays it out, and installs
///   the root and the backend there offline, from that cache, each native
///   module built from its source against the pinned Node's headers,
///   leaving `node_modules`.
///
/// Declared in a development build too, they run only where something
/// asks for them: an image of the backend, which copies the directory the
/// install leaves, provided by its path (`file:`), as its bundle is.
fn production_installs(
    repo: &Repository,
    repository: &Repo,
    package: &Manifest,
    project: &mut Project,
) -> Result<(), Error> {
    if repo.platforms().is_empty() {
        return Ok(());
    }
    let root = project.root.clone();
    let own = package.name.clone().unwrap_or_default();
    // What is installed besides the backend: what it links, and what the
    // root depends on in production, with what they link in turn.
    let linked: Vec<String> = repository
        .linked(package)
        .into_keys()
        .chain(repository.closure(&repository.production))
        .filter(|name| *name != own)
        .collect::<BTreeSet<String>>()
        .into_iter()
        .collect();
    // Each workspace installed, by where it is beneath the repository's
    // root.
    let mut workspaces: Vec<String> = linked
        .iter()
        .chain([&own])
        .filter_map(|name| repository.members.get(name))
        .map(|member| member.directory.clone())
        .collect();
    workspaces.sort();
    workspaces.dedup();
    // The root's manifest and every workspace's, from the backend's
    // directory, which the fetch's Yarn may write.
    let up = beneath(&repository.root, &root).map_or(0, |below| below.split('/').count());
    let up = "../".repeat(up);
    let writable: Vec<String> = std::iter::once(format!("{up}package.json"))
        .chain(
            repository
                .manifests
                .iter()
                .map(|manifest| format!("{up}{manifest}")),
        )
        .collect();
    let manifests = frontseat_plugin::javascript::manifests(&repository.name);
    // Yarn reads its cache's folder from where it is started: the
    // fetch's from the backend's directory, the install's from its own.
    let home = |directory: &str| -> Result<String, Error> {
        Ok(format!("{}/{APP_CACHE}", home_from(directory)?))
    };
    for platform in repo.platforms() {
        let Some((os, arch)) = platform.split_once('/') else {
            continue;
        };
        let app = format!("{APPS}/{os}_{arch}");
        let fetch = format!("{}/production-{os}-{arch}", frontseat_plugin::kinds::FETCH);
        let install = format!("{INSTALL}/production-{os}-{arch}");
        let fetched = home(&root)?;
        let cache = home(&join(&root, &app))?;
        project.actions.push(
            Action::new(
                &fetch,
                frontseat_plugin::javascript::writable_manifests(
                    frontseat_plugin::javascript::yarn(
                        &["install", "--immutable", "--mode=skip-build"],
                        &fetched,
                    ),
                    &writable,
                ),
            )
            .tool("node")
            .tool("yarn")
            .inputs([Input::dependency(manifests.clone(), "{root}")])
            // A backend of no dependency leaves no cache.
            .output(Output::optional(format!("~/{APP_CACHE}/")))
            .fetch()
            .on(platform.as_str()),
        );
        // Offline, from that cache, with the linker that leaves
        // node_modules, as the image runs it: the root, and the backend
        // with the workspaces it depends on in production.
        let offline = frontseat_plugin::javascript::with_node_headers(
            frontseat_plugin::javascript::yarn(
                &[
                    "workspaces",
                    "focus",
                    "--production",
                    repository.name.as_str(),
                    own.as_str(),
                ],
                &cache,
            )
            .env("YARN_ENABLE_NETWORK", "false")
            .env("YARN_NODE_LINKER", "node-modules")
            .directory(&app),
        );
        let mut action = Action::new(&install, offline)
            .tool("node")
            .tool("yarn")
            .inputs([
                Input::output(&fetch),
                Input::dependency(manifests.clone(), &app),
            ])
            .output(Output::required(format!("{app}/node_modules/")))
            .on(platform.as_str());
        action = frontseat_plugin::javascript::native_install(repo, action);
        // A workspace keeps what Yarn could not hoist in a node_modules of
        // its own.
        for workspace in &workspaces {
            action = action.output(Output::optional(format!("{app}/{workspace}/node_modules/")));
        }
        // What an image of the backend copies for the platform, the
        // directory the install leaves, is provided by its path, as a file
        // a project leaves: every directory the install may leave there.
        project.provides.push(Provision {
            coordinate: Some(Coordinate::file(join(&root, &app))),
            artifacts: action
                .outputs
                .iter()
                .map(|output| OutputRef {
                    action: install.clone(),
                    output: output.path.clone(),
                })
                .collect(),
            ..Default::default()
        });
        project.actions.push(action);
    }
    project
        .requires
        .push(requirement(manifests, &project.manifest, 1));
    Ok(())
}

/// What a package's lint found, each finding as ESLint's `unix` format
/// prints it, `file:line:column: message [Severity/rule]`, its file named
/// whole; a file not beneath the package's directory is no finding of it.
pub(super) fn linted(root: &str, printed: &Printed) -> Vec<Diagnostic> {
    const LINTED: Finding = Finding {
        rule_id: "backstage/lint",
        help: "Fix what ESLint reports, by the rule it names, as `backstage-cli package lint` runs it.",
    };
    let within = format!("/{root}/");
    String::from_utf8_lossy(&printed.stdout)
        .lines()
        .filter_map(Located::read)
        .filter_map(|at| {
            let file = at.path.rsplit_once(within.as_str()).map(|(_, file)| file)?;
            LINTED.at(root, file, at.line, at.message)
        })
        .collect()
}

#[cfg(test)]
mod tests {
    use frontseat_plugin::prelude::*;
    use frontseat_plugin::wire::input::Kind;
    use frontseat_plugin_test::{named, outputs, Files, Read, TestHost, TestPlugin};

    /// A repository as `backstage-cli new` lays one out: the manifests of
    /// the archive's `backstage-hello`, whose lock Yarn 4 wrote.
    fn repository() -> Files {
        Files::from_dir(concat!(env!("CARGO_MANIFEST_DIR"), "/testdata/packages"))
            .expect("the fixture is read")
    }

    fn projects(files: Files, roots: &[&str]) -> Vec<Project> {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        plugin
            .analyze(&TestHost::new(files), &context, roots)
            .projects()
            .into_iter()
            .collect()
    }

    fn project(files: Files, root: &str) -> Project {
        projects(files, &[root])
            .pop()
            .unwrap_or_else(|| panic!("no project at {root}"))
    }

    #[test]
    fn production_packages_every_backstage_role() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Production);
        for role in super::ROLES {
            let files = repository().with(
                "plugins/hello/package.json",
                format!(r#"{{"name":"@hello/common","backstage":{{"role":"{role}"}}}}"#),
            );
            let projects = plugin
                .analyze(&TestHost::new(files), &context, &["plugins/hello"])
                .projects();
            let actions = &projects[0].actions;
            let packages: Vec<_> = actions.iter().filter(|a| a.is_package()).collect();
            assert_eq!(packages.len(), 1, "{role}");
            let package = packages[0];
            match role {
                "backend" => assert_eq!(package.outputs.len(), 2),
                "frontend" | "frontend-dynamic-container" => {
                    assert_eq!(package.inputs, [Input::output("compile")])
                }
                _ => {
                    assert!(package.inputs.contains(&Input::output("compile")), "{role}");
                    assert_eq!(
                        package.outputs,
                        [Output::required("hello-common.tgz")],
                        "{role}"
                    );
                }
            }
        }
    }

    /// The project at root of the fixture, analyzed in profile for each
    /// platform of platforms.
    fn shipped(profile: Profile, platforms: &[&str], root: &str) -> Project {
        let plugin = TestPlugin::new(crate::served());
        let context = platforms
            .iter()
            .fold(plugin.context(profile), |context, platform| {
                context.platform(platform)
            });
        plugin
            .analyze(&TestHost::new(repository()), &context, &[root])
            .projects()
            .into_iter()
            .next()
            .unwrap_or_else(|| panic!("no project at {root}"))
    }

    fn arguments(project: &Project, name: &str) -> Vec<String> {
        named(&project.actions, name)
            .command
            .clone()
            .unwrap()
            .arguments
    }

    /// What an action is handed of other projects, each as
    /// `ecosystem:name`, and the input sets it reads.
    fn handed(project: &Project, name: &str) -> Vec<String> {
        named(&project.actions, name)
            .inputs
            .iter()
            .map(|input| match input.kind.as_ref() {
                Some(Kind::Dependency(dependency)) => match dependency.selection.as_ref() {
                    Some(frontseat_plugin::wire::dependency_input::Selection::Coordinate(
                        coordinate,
                    )) => {
                        assert_eq!(dependency.into, "{root}");
                        format!("{}:{}", coordinate.ecosystem, coordinate.name)
                    }
                    other => panic!("{other:?}"),
                },
                Some(Kind::InputSet(set)) => format!("set {set}"),
                other => panic!("{other:?}"),
            })
            .collect()
    }

    fn required(project: &Project) -> Vec<(String, i32)> {
        project
            .requires
            .iter()
            .map(|requirement| {
                let coordinate = requirement.coordinate.as_ref().unwrap();
                (
                    format!("{}:{}", coordinate.ecosystem, coordinate.name),
                    requirement.origin.as_ref().unwrap().line,
                )
            })
            .collect()
    }

    /// A root its catalog file made one, with no manifest beside it, is
    /// analyzed with no manifest read: the host said what matched there,
    /// and a file not read is not asked of the host again on every warm
    /// request. The control: a root where the manifest matched is read,
    /// and is a package's project.
    #[test]
    fn a_manifest_that_did_not_match_is_not_read() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        let files = repository().with(
            "catalog/catalog-info.yaml",
            "apiVersion: backstage.io/v1alpha1\nkind: Component\nmetadata: {name: catalog}\nspec: {type: service, lifecycle: production, owner: team}\n",
        );
        let host = TestHost::new(files);
        let found = plugin.analyze(&host, &context, &["catalog"]).projects();
        assert!(found.is_empty(), "{found:?}");
        assert!(
            !read_of(&host, "catalog/package.json"),
            "{:?}",
            host.reads()
        );
        let host = TestHost::new(repository());
        let found = plugin
            .analyze(&host, &context, &["plugins/hello"])
            .projects();
        assert_eq!(found.len(), 1, "{found:?}");
        assert!(read_of(&host, "plugins/hello/package.json"));
    }

    /// A root a package's manifest made, with no catalog file beside it,
    /// is analysed with no catalog file read; the control: a root whose
    /// catalog file matched is read, and its entity found.
    #[test]
    fn a_catalog_file_that_did_not_match_is_not_read() {
        let plugin = TestPlugin::new(crate::served());
        let host = TestHost::new(repository());
        let catalog = plugin.catalog(&host, "plugins/hello").answered();
        assert!(catalog.entities.is_empty());
        assert!(
            !read_of(&host, "plugins/hello/catalog-info.yaml"),
            "{:?}",
            host.reads()
        );
        let files = repository().with(
            "catalog/catalog-info.yaml",
            "apiVersion: backstage.io/v1alpha1\nkind: Component\nmetadata: {name: catalog}\nspec: {type: service, lifecycle: production, owner: team}\n",
        );
        let host = TestHost::new(files);
        assert_eq!(
            plugin.catalog(&host, "catalog").answered().entities.len(),
            1
        );
        assert!(read_of(&host, "catalog/catalog-info.yaml"));
    }

    #[test]
    fn project_analysis_reads_no_entity_manifest_after_catalog_discovery() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        let manifest = "plugins/hello/catalog-info.yaml";
        let host = TestHost::new(repository().with(manifest,
            "apiVersion: backstage.io/v1alpha1\nkind: Component\nmetadata: {name: hello}\nspec: {type: service, lifecycle: production, owner: team}\n",
        ));
        let projects = plugin
            .analyze(&host, &context, &["plugins/hello"])
            .projects();
        assert_eq!(projects.len(), 1);
        assert!(!read_of(&host, manifest), "{:?}", host.reads());
    }

    fn read_of(host: &TestHost, path: &str) -> bool {
        host.reads()
            .iter()
            .any(|read| matches!(read, Read::File { path: p, .. } if p == path))
    }

    /// What a package is handed is placed where the CLI reads it, at the
    /// install's root ({root}), so nothing is written for it: arranging
    /// what was handed answers no file, for a package's actions and the
    /// repository's compilation alike.
    #[test]
    fn what_is_handed_is_read_where_it_is_placed_and_nothing_is_written() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        let host = TestHost::new(repository());
        let handed = |name: &str, into: &str| Handoff {
            coordinate: Some(Coordinate {
                ecosystem: "javascript-install".into(),
                name: name.into(),
            }),
            into: into.into(),
        };
        for (root, actions, into) in [
            (
                "plugins/hello",
                ["compile", "lint", "test"].as_slice(),
                "../..",
            ),
            (
                "packages/backend",
                ["package", "lint", "test"].as_slice(),
                "../..",
            ),
            ("", ["compile/types"].as_slice(), "."),
        ] {
            let files = plugin
                .arrange(
                    &host,
                    &context,
                    root,
                    actions,
                    &[handed("backstage-hello", into)],
                )
                .answered()
                .files;
            assert!(files.is_empty(), "{root}: wrote {files:?}");
        }
        // The control: an action it does not declare is refused.
        plugin
            .arrange(&host, &context, "plugins/hello", &["invented"], &[])
            .refused("unsupported-arrangement");
    }

    /// The repository is one project at its root, whose one compilation
    /// writes the declarations, and which provides its configuration, its
    /// declarations and each workspace's sources; each package that names
    /// a role is a project the CLI builds, lints and tests as its role
    /// says, run from the install.
    #[test]
    fn a_repository_and_each_of_its_packages_are_built_by_the_cli() {
        let found = projects(
            repository(),
            &[
                "",
                "plugins/hello",
                "plugins/hello-react",
                "plugins/hello-backend",
                "packages/backend",
            ],
        );
        let kinds: Vec<(&str, &str)> = found
            .iter()
            .map(|project| (project.root.as_str(), project.kind.as_str()))
            .collect();
        assert_eq!(
            kinds,
            [
                ("", "backstage-repository"),
                ("plugins/hello", "backstage-package"),
                ("plugins/hello-react", "backstage-package"),
                ("plugins/hello-backend", "backstage-package"),
                ("packages/backend", "backstage-package"),
            ]
        );
        let repository = &found[0];
        assert_eq!(
            arguments(repository, "compile/types"),
            [
                "node",
                "node_modules/typescript/bin/tsc",
                "--incremental",
                "false"
            ]
        );
        assert_eq!(
            handed(repository, "compile/types"),
            ["set repository", "javascript-install:root"]
        );
        let provided: Vec<String> = repository
            .provides
            .iter()
            .map(|provision| {
                let coordinate = provision.coordinate.as_ref().unwrap();
                format!("{}:{}", coordinate.ecosystem, coordinate.name)
            })
            .collect();
        assert_eq!(
            provided,
            [
                "backstage-configuration:root",
                "backstage-types:root",
                "backstage-sources:@hello/backend",
                "backstage-sources:@hello/common",
                "backstage-sources:@hello/react",
                "backstage-sources:backend",
            ]
        );
        let configuration = repository
            .input_sets
            .iter()
            .find(|set| set.name == "configuration")
            .unwrap();
        let patterns: Vec<&str> = configuration
            .inputs
            .iter()
            .filter_map(|input| match input.kind.as_ref() {
                Some(Kind::Source(pattern)) => Some(pattern.as_str()),
                _ => None,
            })
            .collect();
        assert_eq!(
            patterns,
            [
                "package.json",
                "tsconfig.json",
                "yarn.lock",
                "backstage.json",
                "app-config*.yaml",
                ".eslintrc*",
                ".eslintignore"
            ]
        );
        let cli = "../../node_modules/@backstage/cli/bin/backstage-cli";
        assert_eq!(
            arguments(&found[1], "compile"),
            ["node", cli, "package", "build"]
        );
        assert_eq!(
            arguments(&found[4], "package"),
            ["node", cli, "package", "build", "--skip-build-dependencies"]
        );
        assert_eq!(
            arguments(&found[1], "lint"),
            ["node", cli, "package", "lint", "--format", "unix"]
        );
        assert_eq!(
            arguments(&found[1], "test"),
            [
                "node",
                cli,
                "package",
                "test",
                "--no-watch",
                "--ci",
                "--json",
                "--outputFile=.frontseat-jest.json"
            ]
        );
        let test = named(&found[1].actions, "test");
        // Whether tests ran is what Jest's own JSON report says, which the
        // CLI's Jest writes where the test says: a run of none, which the
        // CLI passes (`--passWithNoTests`), is one it says ran none.
        assert_eq!(
            test.as_test().and_then(|test| test.report.as_ref()),
            Some(&frontseat_plugin::TestReport {
                source: Some(ResultSource::file(".frontseat-jest.json")),
                no_tests_exit_code: 0,
            })
        );
        let none = br#"{"numFailedTests":0,"numPassedTests":0,"testResults":[]}"#;
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        assert_eq!(
            plugin
                .test_result(&context, &found[1].root, "test", 0, none)
                .answered()
                .test,
            Some(TestResult {
                executed: 0,
                complete: true
            })
        );
        assert_eq!(
            test.command
                .as_ref()
                .unwrap()
                .environment
                .get("CI")
                .map(String::as_str),
            Some("true")
        );
        // Each of the CLI's commands loads SWC where its addon may be
        // placed in a sandbox's own directories.
        for name in ["compile", "lint", "test"] {
            assert_eq!(
                named(&found[1].actions, name)
                    .command
                    .as_ref()
                    .unwrap()
                    .environment
                    .get("SWC_NATIVE_BINDING_CACHE_SKIP_SECURITY_CHECK")
                    .map(String::as_str),
                Some("1"),
                "{name}"
            );
        }
        assert!(test.as_test().is_some() && named(&found[1].actions, "lint").as_check().is_some());
        let provided = &found[1].provides[0];
        assert_eq!(
            (
                provided.coordinate.as_ref().unwrap().name.as_str(),
                provided.artifacts[0].output.as_str()
            ),
            ("@hello/common", "dist/")
        );
    }

    /// Each action is handed only what its command reads: a library's
    /// build the declarations and none of what it links; a backend's build
    /// the sources and builds of everything it links, at any depth, and
    /// no declarations; lint nothing linked; a test the sources of what it
    /// links, and no declarations, so that a change elsewhere runs it
    /// again only where it reaches what it links.
    #[test]
    fn each_action_is_handed_only_what_its_command_reads() {
        let every = [
            "set package",
            "javascript-install:root",
            "backstage-configuration:root",
        ];
        let with = |more: &[&str]| -> Vec<String> {
            every
                .iter()
                .chain(more)
                .map(|input| input.to_string())
                .collect()
        };
        let library = project(repository(), "plugins/hello");
        assert_eq!(handed(&library, "compile"), with(&["backstage-types:root"]));
        assert_eq!(handed(&library, "lint"), with(&[]));
        assert_eq!(handed(&library, "test"), with(&[]));
        let plugin = project(repository(), "plugins/hello-backend");
        assert_eq!(handed(&plugin, "compile"), with(&["backstage-types:root"]));
        assert_eq!(
            handed(&plugin, "test"),
            with(&["backstage-sources:@hello/common"])
        );
        let backend = project(repository(), "packages/backend");
        assert_eq!(
            handed(&backend, "package"),
            with(&[
                "backstage-sources:@hello/backend",
                "backstage-sources:@hello/common",
                "backstage-built:@hello/backend",
                "backstage-built:@hello/common",
            ])
        );
        // What it reaches through the plugin is said at the line that
        // links the plugin.
        assert_eq!(
            required(&backend),
            [
                ("javascript-install:root".to_string(), 1),
                ("backstage-configuration:root".to_string(), 1),
                ("backstage-sources:@hello/backend".to_string(), 12),
                ("backstage-built:@hello/backend".to_string(), 12),
                ("backstage-sources:@hello/common".to_string(), 12),
                ("backstage-built:@hello/common".to_string(), 12),
            ]
        );
    }

    /// Yarn links a workspace by any range its version meets, so a
    /// workspace named by a plain range is linked; and two packages that
    /// link each other, a dependency cycle Yarn allows, link sources
    /// alone, and no build of one is handed to the other.
    #[test]
    fn a_workspace_is_linked_by_its_name_and_a_cycle_links_sources_alone() {
        let plain = repository().with(
            "plugins/hello-backend/package.json",
            "{\n  \"name\": \"@hello/backend\",\n  \"backstage\": {\"role\": \"backend-plugin\", \"pluginPackages\": [\"@hello/common\"]},\n  \"dependencies\": {\n    \"@hello/common\": \"^0.1.0\"\n  }\n}\n",
        );
        let plugin = project(plain, "plugins/hello-backend");
        assert!(
            required(&plugin).contains(&("backstage-sources:@hello/common".to_string(), 5)),
            "{:?}",
            required(&plugin)
        );
        let cycle = repository().with(
            "plugins/hello/package.json",
            r#"{"name":"@hello/common","backstage":{"role":"common-library"},"devDependencies":{"@hello/backend":"workspace:^"}}"#,
        );
        for root in ["plugins/hello", "plugins/hello-backend"] {
            let package = project(cycle.clone(), root);
            assert!(
                required(&package)
                    .iter()
                    .all(|(coordinate, _)| !coordinate.starts_with("backstage-built:")),
                "{root}: {:?}",
                required(&package)
            );
        }
    }

    /// A `package.json` that says nothing of Backstage is no concern of
    /// this plugin's, however little it says, and the catalog file beside
    /// it is read; the controls are the roles the pinned CLI knows, which
    /// are built, and one it does not, which is refused at its line.
    #[test]
    fn a_package_json_of_no_backstage_is_none_of_its_concern() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        let catalog = "apiVersion: backstage.io/v1alpha1\nkind: Component\nmetadata: {name: lib}\nspec: {type: library, lifecycle: production, owner: team}\n";
        for manifest in [
            r#"{"type":"module"}"#,
            r#"{"private":true,"dependencies":{"x":{"y":1}}}"#,
            r#"{"name":"lib"}"#,
        ] {
            let files = Files::new()
                .with("lib/package.json", manifest)
                .with("lib/catalog-info.yaml", catalog);
            let host = TestHost::new(files);
            let answered = plugin.analyze(&host, &context, &["lib"]).answered();
            assert_eq!(
                plugin.catalog(&host, "lib").answered().entities.len(),
                1,
                "{manifest}"
            );
            assert!(answered.analyses[0].projects.is_empty(), "{manifest}");
        }
        for role in ["cli-module", "frontend-dynamic-container", "frontend"] {
            let files = repository().with(
                "plugins/hello/package.json",
                format!(r#"{{"name":"@hello/common","backstage":{{"role":"{role}"}}}}"#),
            );
            project(files, "plugins/hello");
        }
        let unknown = repository().with(
            "plugins/hello/package.json",
            "{\n  \"name\": \"@hello/common\",\n  \"backstage\": {\n    \"role\": \"widget\"\n  }\n}\n",
        );
        let refused = plugin
            .analyze(&TestHost::new(unknown), &context, &["plugins/hello"])
            .refused("invalid-role");
        assert_eq!(refused.line, 4);
    }

    /// A lock that resolves @swc/core to a release that cannot load its
    /// native addon on a worker (1.16.12 to 1.16.16) is refused by name,
    /// at its line, with the upgrade; the controls are the release before
    /// and the first after, each a project.
    #[test]
    fn a_lock_of_an_swc_that_cannot_load_on_a_worker_is_refused() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        let lock = |version: &str| {
            let fixture = std::fs::read_to_string(concat!(
                env!("CARGO_MANIFEST_DIR"),
                "/testdata/packages/yarn.lock"
            ))
            .expect("the fixture's lock is read");
            repository().with(
                "yarn.lock",
                format!("{fixture}\n\"@swc/core@npm:^1.15.6\":\n  version: {version}\n  resolution: \"@swc/core@npm:{version}\"\n  languageName: node\n  linkType: hard\n"),
            )
        };
        let nested = repository().with(
            "yarn.lock",
            "pkg:\n  dependencies:\n    resolution: \"@swc/core@npm:1.16.13\"\n",
        );
        assert_eq!(projects(nested, &["plugins/hello"]).len(), 1);
        for version in ["1.16.12", "1.16.13", "1.16.16"] {
            let refused = plugin
                .analyze(&TestHost::new(lock(version)), &context, &["plugins/hello"])
                .refused("swc-addon-not-loaded");
            assert_eq!(refused.path, "yarn.lock", "{version}");
            assert!(refused.help.contains("1.16.17"), "{version}");
        }
        for version in ["1.15.41", "1.16.17", "1.16.22"] {
            assert_eq!(
                projects(lock(version), &["plugins/hello"]).len(),
                1,
                "{version}"
            );
        }
    }

    /// What the CLI cannot build is refused by name: a package no Yarn
    /// install serves; a Yarn install whose root does not depend on the
    /// CLI; a root of no name. The controls are a package that names no
    /// role, and a Yarn install of no Backstage, which are no projects.
    #[test]
    fn what_the_cli_cannot_build_is_refused_by_name() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        let refused = |files: Files, root: &str, reason: &str| {
            plugin
                .analyze(&TestHost::new(files), &context, &[root])
                .refused(reason)
        };
        let npm = Files::new()
            .with(
                "web/package.json",
                r#"{"name":"web","backstage":{"role":"web-library"}}"#,
            )
            .with("web/package-lock.json", "{}");
        refused(npm, "web", "backstage-install-not-served");
        let without = repository().with(
            "package.json",
            r#"{"name":"root","private":true,"workspaces":["packages/*","plugins/*"]}"#,
        );
        assert_eq!(
            refused(without.clone(), "plugins/hello", "missing-cli").path,
            "package.json"
        );
        assert!(projects(without, &[""]).is_empty());
        let nameless = repository().with(
            "package.json",
            r#"{"private":true,"workspaces":["packages/*","plugins/*"],"devDependencies":{"@backstage/cli":"^0.36.5"}}"#,
        );
        refused(nameless, "", "invalid-manifest");
        let roleless =
            repository().with("plugins/hello/package.json", r#"{"name":"@hello/common"}"#);
        assert!(projects(roleless, &["plugins/hello"]).is_empty());
    }

    /// What ESLint found is read from its `unix` lines as findings of the
    /// package's files, at their lines, its own summary and a file beyond
    /// the package left out.
    #[test]
    fn what_lint_finds_is_reported_at_its_file_and_line() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        let printed = Printed::new(
            1,
            "/b/root/x/plugins/hello-react/src/Greeting.tsx:1:8: React default imports are deprecated. [Warning/no-restricted-syntax]\n/b/root/x/plugins/other/src/a.ts:3:1: elsewhere [Error/x]\n\n2 problems\n",
            "",
        );
        let found = plugin
            .report(
                &TestHost::new(repository()),
                &context,
                "plugins/hello-react",
                "lint",
                &printed,
            )
            .answered()
            .diagnostics;
        let at: Vec<(String, i32, &str)> = found
            .iter()
            .map(|finding| {
                let location = finding.source_location.as_ref().unwrap();
                (
                    location.path.clone(),
                    location.line,
                    finding.rule_id.as_str(),
                )
            })
            .collect();
        assert_eq!(
            at,
            [(
                "plugins/hello-react/src/Greeting.tsx".to_string(),
                1,
                "backstage/lint"
            )]
        );
    }

    /// A backend's build is what it ships, platform-neutral: the workspace
    /// it packed and its manifests, each a file a release lists, which its
    /// image installs from on a machine of the image's platform, and is
    /// named `package`, as a run asks for what packages; a library's build
    /// is no package, is named `compile`, and leaves its `dist/`.
    #[test]
    fn a_backends_build_is_its_package_of_what_it_packed() {
        let backend = project(repository(), "packages/backend");
        let compile = named(&backend.actions, "package");
        assert!(compile.is_package());
        assert!(!backend
            .actions
            .iter()
            .any(|action| action.name == "compile"));
        assert_eq!(
            compile.outputs,
            [
                Output::required("dist/bundle.tar.gz"),
                Output::required("dist/skeleton.tar.gz")
            ]
        );
        assert!(
            backend
                .actions
                .iter()
                .filter(|action| action.is_package())
                .count()
                == 1
        );
        let library = project(repository(), "plugins/hello");
        let compile = named(&library.actions, "compile");
        assert!(!compile.is_package());
        assert_eq!(compile.outputs[0].path, "dist/");
    }

    /// A backend installs its production dependencies for each platform
    /// its entity ships for, on a worker of that platform, in a production
    /// build and a development one alike, as an image of it is built in
    /// either: a fetch with a network and its build step skipped, and an
    /// install handed the same in `dist-app/<os>_<arch>`, offline from what
    /// that fetch kept, leaving `node_modules`. The controls: a backend
    /// shipped for no platform declares none, nor does a library.
    #[test]
    fn a_backends_production_install_is_made_on_each_platform_it_ships_for() {
        // What an action is handed, each `ecosystem:name@into`.
        let placed = |action: &Action| -> Vec<String> {
            action
                .inputs
                .iter()
                .map(|input| match input.kind.as_ref() {
                    Some(Kind::Dependency(dependency)) => match dependency.selection.as_ref() {
                        Some(frontseat_plugin::wire::dependency_input::Selection::Coordinate(
                            coordinate,
                        )) => format!(
                            "{}:{}@{}",
                            coordinate.ecosystem, coordinate.name, dependency.into
                        ),
                        other => panic!("{other:?}"),
                    },
                    Some(Kind::InputSet(set)) => format!("set {set}"),
                    Some(Kind::Output(output)) => format!("output {output}"),
                    other => panic!("{other:?}"),
                })
                .collect()
        };
        let env = |action: &Action, name: &str| -> Option<String> {
            action
                .command
                .as_ref()
                .unwrap()
                .environment
                .get(name)
                .cloned()
        };
        let both = ["linux/amd64", "linux/arm64"];
        let backend = shipped(Profile::Production, &both, "packages/backend");
        for (platform, piece) in [
            ("linux/amd64", "linux-amd64"),
            ("linux/arm64", "linux-arm64"),
        ] {
            let fetch = named(&backend.actions, &format!("fetch/production-{piece}"));
            assert!(fetch.is_fetch());
            assert_eq!(fetch.platform, platform);
            let arguments = &fetch.command.as_ref().unwrap().arguments;
            // Each manifest made writable, from the backend's directory.
            let writable: Vec<&str> = arguments[4..9].iter().map(String::as_str).collect();
            assert_eq!(arguments[3], "5");
            assert!(writable.contains(&"../../package.json"));
            assert!(writable.contains(&"../../plugins/hello-react/package.json"));
            assert_eq!(
                arguments[9..],
                ["yarn", "install", "--immutable", "--mode=skip-build"]
            );
            assert_eq!(
                env(fetch, "YARN_CACHE_FOLDER").as_deref(),
                Some("../../.frontseat/home/yarn-cache")
            );
            assert_eq!(fetch.outputs, [Output::optional("~/yarn-cache/")]);
            assert_eq!(placed(fetch), ["javascript-manifests:root@{root}"]);
            let install = named(&backend.actions, &format!("install/production-{piece}"));
            assert!(!install.is_fetch());
            assert_eq!(install.platform, platform);
            assert!(install.files.is_empty());
            let app = format!("dist-app/{}", platform.replace('/', "_"));
            let command = install.command.as_ref().unwrap();
            assert_eq!(command.directory, app);
            // The root, and the backend with what it depends on.
            assert!(command.arguments.ends_with(&[
                "yarn".to_string(),
                "workspaces".into(),
                "focus".into(),
                "--production".into(),
                "root".into(),
                "backend".into()
            ]));
            for (variable, value) in [
                ("YARN_ENABLE_NETWORK", "false"),
                ("YARN_NODE_LINKER", "node-modules"),
                (
                    "YARN_CACHE_FOLDER",
                    "../../../../.frontseat/home/yarn-cache",
                ),
            ] {
                assert_eq!(env(install, variable).as_deref(), Some(value), "{variable}");
            }
            assert_eq!(
                placed(install),
                [
                    format!("output fetch/production-{piece}"),
                    format!("javascript-manifests:root@{app}"),
                ]
            );
            assert_eq!(
                install.outputs[0],
                Output::required(format!("{app}/node_modules/"))
            );
        }
        let required = required(&backend);
        assert!(required
            .iter()
            .any(|(each, _)| each == "javascript-manifests:root"));
        // Handed nothing of a workspace's sources, nor of the install.
        for action in [
            "fetch/production-linux-amd64",
            "install/production-linux-amd64",
        ] {
            assert!(!placed(named(&backend.actions, action))
                .iter()
                .any(
                    |handed| handed.contains("backstage-") || handed.contains("javascript-install")
                ));
        }
        let pieces = |project: &Project| -> Vec<String> {
            project
                .actions
                .iter()
                .filter(|action| action.name.contains("/production-"))
                .map(|action| action.name.clone())
                .collect()
        };
        assert_eq!(pieces(&backend).len(), 4);
        assert_eq!(
            pieces(&shipped(Profile::Development, &both, "packages/backend")),
            pieces(&backend)
        );
        assert!(pieces(&shipped(Profile::Production, &[], "packages/backend")).is_empty());
        assert!(pieces(&shipped(Profile::Production, &both, "plugins/hello")).is_empty());
    }

    /// What Yarn holds of a repository is fetched whole: a workspace that
    /// names no package is still one whose manifest the fetch makes
    /// writable; and a workspace the root depends on in production, which
    /// focusing the root installs, is one the install may leave a
    /// node_modules in, though the backend links none of it. The control:
    /// a workspace the root depends on only in development is not.
    #[test]
    fn a_backends_production_install_holds_what_the_root_installs() {
        let root = r#"{"name":"root","private":true,"workspaces":["packages/*","plugins/*"],
            "dependencies":{"@hello/react":"workspace:^"},
            "devDependencies":{"@backstage/cli":"^0.36.5","tools":"workspace:^"}}"#;
        let files = repository()
            .with("package.json", root)
            .with("packages/unnamed/package.json", r#"{"private":true}"#)
            .with(
                "packages/tools/package.json",
                r#"{"name":"tools","private":true}"#,
            );
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Production).platform("linux/arm64");
        let backend = plugin
            .analyze(&TestHost::new(files), &context, &["packages/backend"])
            .projects()
            .into_iter()
            .next()
            .expect("a project");
        let fetch = named(&backend.actions, "fetch/production-linux-arm64");
        let arguments = &fetch.command.as_ref().unwrap().arguments;
        assert!(
            arguments.contains(&"../../packages/unnamed/package.json".to_string()),
            "{arguments:?}"
        );
        let install = named(&backend.actions, "install/production-linux-arm64");
        let outputs = outputs(install);
        assert!(
            outputs.contains(&"dist-app/linux_arm64/plugins/hello-react/node_modules/"),
            "{outputs:?}"
        );
        assert!(
            !outputs.contains(&"dist-app/linux_arm64/packages/tools/node_modules/"),
            "{outputs:?}"
        );
    }

    /// A backend provides what an image of it copies, each by its path
    /// from the repository's root, as a file a project leaves: the bundle
    /// its package writes, and, for each platform it ships for, the
    /// directory its install leaves, of the install's `node_modules` and
    /// each workspace's it may leave. The controls: a backend shipped for
    /// no platform provides no such directory, and a library provides no
    /// file at all.
    #[test]
    fn a_backend_provides_its_bundle_and_each_platforms_app() {
        let analyzed =
            |platforms: &[&str], root: &str| shipped(Profile::Development, platforms, root);
        let files = |project: &Project| -> Vec<(String, Vec<(String, String)>)> {
            project
                .provides
                .iter()
                .filter_map(|provision| {
                    let coordinate = provision.coordinate.as_ref()?;
                    (coordinate.ecosystem == "file").then(|| {
                        (
                            coordinate.name.clone(),
                            provision
                                .artifacts
                                .iter()
                                .map(|artifact| (artifact.action.clone(), artifact.output.clone()))
                                .collect(),
                        )
                    })
                })
                .collect()
        };
        let backend = analyzed(&["linux/arm64"], "packages/backend");
        let provided = files(&backend);
        assert_eq!(
            provided[0],
            (
                "packages/backend/dist/bundle.tar.gz".to_string(),
                vec![("package".to_string(), "dist/bundle.tar.gz".to_string())]
            )
        );
        let (app, artifacts) = &provided[1];
        assert_eq!(app, "packages/backend/dist-app/linux_arm64");
        let install = named(&backend.actions, "install/production-linux-arm64");
        let left: Vec<(String, String)> = install
            .outputs
            .iter()
            .map(|output| (install.name.clone(), output.path.clone()))
            .collect();
        assert_eq!(artifacts, &left, "every directory the install may leave");
        assert_eq!(provided.len(), 2);
        assert_eq!(
            files(&analyzed(&[], "packages/backend")),
            provided[..1].to_vec()
        );
        assert!(files(&analyzed(&["linux/arm64"], "plugins/hello")).is_empty());
    }
}
