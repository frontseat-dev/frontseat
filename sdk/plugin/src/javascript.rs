//! Native package metadata shared by package-manager and framework plugins.
//! Installation layout and test semantics remain with their owning plugins.

use crate::{Coordinate, Error};
use serde::{de::IgnoredAny, Deserialize};
use std::collections::BTreeMap;

/// Use the installed Angular CLI's workspace reader in Node evaluations.
/// The program imports createRequire and resolve from Node.
pub fn angular_program(program: &str) -> String {
    [include_str!("javascript/angular.mjs"), program].concat()
}

/// An installed tool reports paths relative to its own worker. Encode
/// them under the root the planner knows before leaving the worker.
pub fn path_evaluation(
    repo: &crate::Repository,
    root: &str,
    file: &str,
    (program, arguments): (&str, &[String]),
    package: &Package,
) -> Result<crate::Action, Error> {
    let program = [include_str!("javascript/paths.mjs"), program].concat();
    let mut args = vec![crate::repository::up_from(root)?, repo.root().to_owned()];
    args.extend_from_slice(arguments);
    Ok(evaluation(file, (&program, &args), package))
}

mod archives;
pub use archives::Archives;
mod install;
mod lock;
pub use lock::{lock_lines, LockLine};
mod workspace;
pub use workspace::{workspace_entry, WorkspaceRunner};

// The exported arrangement macro expands in the plugin crate.
#[doc(hidden)]
pub use install::arrange_install_manifests;
pub use install::{has_install_hooks, with_install_manifests};

/// What a plugin that reads JavaScript packages is, by its name: one
/// interested in each `package.json`, and in none of what a package
/// manager installed.
pub fn description(name: &str) -> crate::Description {
    crate::Description {
        name: name.into(),
        interests: vec!["**/package.json".into(), "!**/node_modules/**".into()],
        ..Default::default()
    }
}

/// A package's `package.json`, as far as the plugins that build and
/// test JavaScript read it.
#[derive(Clone, Debug, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct Package {
    /// The package's name, where it says one: text other than white
    /// space. A package may say none, as npm, Yarn and pnpm install one
    /// ([`Package::install_name`]).
    #[serde(default, deserialize_with = "named")]
    pub name: Option<String>,
    /// Its scripts, each by its name: `"test": "jest"`.
    #[serde(default)]
    pub scripts: BTreeMap<String, String>,
    /// What it depends on to run, each name with the range it asks for.
    #[serde(default)]
    pub dependencies: BTreeMap<String, String>,
    /// What it depends on to be built and tested.
    #[serde(default)]
    pub dev_dependencies: BTreeMap<String, String>,
    /// The workspaces it is the root of: the globs of its members'
    /// directories, as npm and Yarn both write them.
    pub workspaces: Option<Workspaces>,
    /// The package manager it names (`packageManager`), if it names one.
    pub package_manager: Option<String>,
    /// The settings pnpm 9 and 10 read of a workspace's root package
    /// (`"pnpm"`), which pnpm 11 reads from `pnpm-workspace.yaml` alone.
    #[serde(default)]
    pub pnpm: Option<PnpmSettings>,
}

/// What a pnpm plugin reads of a root package's `"pnpm"` settings.
#[derive(Clone, Debug, Default, Deserialize)]
#[serde(rename_all = "camelCase")]
pub struct PnpmSettings {
    /// The patch each dependency is patched by, its path relative to
    /// the workspace's root, by the dependency it patches.
    #[serde(default)]
    pub patched_dependencies: BTreeMap<String, String>,
}

/// The members of a package's workspaces, as `package.json` writes
/// them: a list of globs, or the same list as `packages` beside what
/// Yarn 1 alone reads (`nohoist`), which is not read.
#[derive(Clone, Debug, Deserialize)]
#[serde(untagged)]
pub enum Workspaces {
    /// `"workspaces": ["packages/*"]`.
    Globs(Vec<String>),
    /// `"workspaces": {"packages": ["packages/*"]}`.
    Packages {
        /// The globs.
        packages: Vec<String>,
        /// What Yarn 1 alone reads.
        #[serde(default)]
        nohoist: Option<IgnoredAny>,
    },
}

impl Workspaces {
    /// The globs of the members' directories, as written.
    pub fn globs(&self) -> &[String] {
        match self {
            Workspaces::Globs(globs)
            | Workspaces::Packages {
                packages: globs, ..
            } => globs,
        }
    }

    /// The patterns that select each member's `package.json` beneath the
    /// workspace's root: each glob, a negation kept as one, with `./`
    /// left off as the package managers leave it.
    pub fn manifests(&self) -> Vec<String> {
        self.globs()
            .iter()
            .map(|glob| {
                let (not, glob) = glob
                    .strip_prefix('!')
                    .map_or(("", glob.as_str()), |glob| ("!", glob));
                let glob = glob
                    .strip_prefix("./")
                    .unwrap_or(glob)
                    .trim_end_matches('/');
                format!("{not}{glob}/package.json")
            })
            .collect()
    }
}

/// What a plugin that installs a package's dependencies finds at `root`:
/// one project, of the plugin's `kind`, named for the package and
/// providing its installation as what the action `install` leaves at
/// each of `installed`.
pub fn installs(
    root: &str,
    name: &str,
    kind: &str,
    (install, installed): (&str, &[String]),
    actions: Vec<crate::Action>,
) -> crate::Analysis {
    let project = crate::Project {
        root: root.into(),
        provides: vec![crate::Provision {
            coordinate: Some(installation(name)),
            artifacts: installed
                .iter()
                .map(|output| crate::OutputRef {
                    action: install.into(),
                    output: output.clone(),
                })
                .collect(),
            ..Default::default()
        }],
        name: name.into(),
        kind: kind.into(),
        manifest: crate::repository::join(root, "package.json"),
        actions,
        ..Default::default()
    };
    crate::Analysis {
        projects: vec![project],
        ..Default::default()
    }
}

/// Give offline node-gyp builds the repository's mise Python. Pure JS
/// workspaces need no Python pin, and fetches never compile native code.
pub fn native_install(repo: &crate::Repository, action: crate::Action) -> crate::Action {
    if repo.tool_version("python").is_some() {
        action.tool("python")
    } else {
        action
    }
}

/// How a package manager is started where it builds native modules
/// offline: by the Node `mise.toml` pins, which tells node-gyp where that
/// Node's own headers are (`npm_config_nodedir`), the directory above the
/// program that runs. With no network, node-gyp could download none, nor
/// `prebuild-install` a module built elsewhere, so a native module is
/// built from the source its checked archive holds
/// (`npm_config_build_from_source`), with the worker's C toolchain. The
/// command's first argument is the package manager's program.
pub fn with_node_headers(command: crate::Command) -> crate::Command {
    const LAUNCH: &str = "const {spawnSync} = require(\"node:child_process\"); \
const {dirname} = require(\"node:path\"); \
const run = spawnSync(process.argv[1], process.argv.slice(2), {stdio: \"inherit\", \
env: {...process.env, npm_config_nodedir: dirname(dirname(process.execPath))}}); \
if (run.error) { console.error(`${process.argv[1]} could not be started: ${run.error.message}`); process.exit(127); } \
if (run.signal) { process.kill(process.pid, run.signal); } \
process.exit(run.status);";
    let mut command = command.env("npm_config_build_from_source", "true");
    command.arguments = ["node", "-e", LAUNCH]
        .into_iter()
        .map(String::from)
        .chain(std::mem::take(&mut command.arguments))
        .collect();
    command
}

/// Whether the package at `root` is the root of the install of `manager`
/// (true), or a package of one above (false); a package another manager
/// installs is refused by that manager's name, one with npm's lock as
/// npm's, and one no lock serves as `invalid-lock`, each saying which
/// plugin to list. A repository installs with one of npm, Yarn and pnpm,
/// and lists the one plugin.
pub fn installs_at(repo: &crate::Repository, root: &str, manager: Manager) -> Result<bool, Error> {
    use crate::repository::join;
    let listed = manager.name();
    match install_of(repo, root)? {
        Some(install) if install.manager != manager => Err(installed_by_another(&install, listed)),
        Some(install) => Ok(install.root == root),
        None => {
            let npm = join(root, "package-lock.json");
            if repo.read(&npm)?.is_some() {
                return Err(
                    Error::not_served("npm", "this package is installed with npm")
                        .at(npm)
                        .help(format!(
                            "List the npm plugin in frontseat.yaml in place of {listed}."
                        )),
                );
            }
            Err(Error::invalid(
                "invalid-lock",
                &join(root, "package.json"),
                format!("no {} serves this package: none is beside it, and none above serves it", manager.lock()),
                format!("Run `{listed} install` where the package is, or make it a package of the workspace above."),
            ))
        }
    }
}

/// The root package of the install of `manager` at `root`, and the
/// version the repository pins `manager` at; none where `root` is no
/// such install's root (see [`installs_at`]), a package of an install
/// above among them.
pub fn install_root<'r>(
    repo: &'r crate::Repository,
    root: &str,
    manager: Manager,
) -> Result<Option<(Package, &'r str)>, Error> {
    if !installs_at(repo, root, manager)? {
        return Ok(None);
    }
    let path = crate::repository::join(root, "package.json");
    let Some(package) = repo.json::<Package>(&path)?.map(|document| document.value) else {
        return Ok(None);
    };
    Ok(Some((package, repo.pinned(manager.name(), &path)?)))
}

/// Refuses a package whose `packageManager` names another than the
/// `manager` the repository pins at `pinned`, which whatever starts it
/// would otherwise switch to.
pub fn held_to_pin(
    package: &Package,
    manager: Manager,
    pinned: &str,
    manifest: &str,
) -> Result<(), Error> {
    let Some(written) = &package.package_manager else {
        return Ok(());
    };
    let name = manager.name();
    let named = written
        .strip_prefix(&format!("{name}@"))
        .map(|version| version.split('+').next().unwrap_or(version));
    if named == Some(pinned) {
        return Ok(());
    }
    Err(Error::invalid(
        "invalid-package-manager",
        manifest,
        format!("packageManager names another package manager than the {name} mise.toml pins"),
        format!("Write \"packageManager\": \"{name}@{pinned}\", or leave it out."),
    ))
}

/// What a plugin that installs a workspace from its root finds at `root`,
/// whose package is `package`: one project of the plugin's `kind`, named
/// as [`Package::install_name`] says, whose action `install` leaves each
/// of `installed`.
pub fn installs_workspace(
    root: &str,
    package: &Package,
    kind: &str,
    installed: &[String],
    actions: Vec<crate::Action>,
) -> crate::Analysis {
    installs(
        root,
        &package.install_name(root),
        kind,
        ("install", installed),
        actions,
    )
}

/// The action `install` of a workspace: `command`, run with `tools`,
/// reading `read` and what the action `fetch` kept, and leaving each of
/// `installed`, each optional, since a package manager writes none where
/// there is nothing to install.
pub fn install_action(
    command: crate::Command,
    tools: &[&str],
    read: Vec<crate::Input>,
    installed: Vec<String>,
) -> crate::Action {
    let action = tools
        .iter()
        .fold(crate::Action::new("install", command), |action, tool| {
            action.tool(*tool)
        })
        .inputs(
            read.into_iter()
                .chain([crate::Input::output(crate::kinds::FETCH)]),
        );
    installed.into_iter().fold(action, |action, output| {
        action.output(crate::Output::optional(output))
    })
}

/// Yarn's settings, as every action that runs Yarn gives them: the Yarn
/// `mise.toml` pins, never a release `.yarnrc.yml` vendors (`yarnPath`);
/// its cache where the action says (`YARN_CACHE_FOLDER`), not the
/// user's global one; telemetry sent nowhere; and every archive checked
/// against the lock's checksum and every certificate verified, whatever
/// `.yarnrc.yml` or `.env.yarn` say, a variable of Yarn's own taking the
/// place of both. The registry is the one the worker names, as it names
/// its mirror, since an action's own variable would be set over the
/// worker's (else what `.yarnrc.yml` names).
pub const YARN_SETTINGS: [(&str, &str); 5] = [
    ("YARN_IGNORE_PATH", "1"),
    ("YARN_ENABLE_GLOBAL_CACHE", "false"),
    ("YARN_ENABLE_TELEMETRY", "false"),
    ("YARN_CHECKSUM_BEHAVIOR", "throw"),
    ("YARN_ENABLE_STRICT_SSL", "true"),
];

/// Yarn, run with `arguments`, its settings ([`YARN_SETTINGS`]) and its
/// cache at `cache`.
pub fn yarn(arguments: &[&str], cache: &str) -> crate::Command {
    YARN_SETTINGS.into_iter().fold(
        crate::Command::new(["yarn"].into_iter().chain(arguments.iter().copied()))
            .env("YARN_CACHE_FOLDER", cache),
        |command, (name, value)| command.env(name, value),
    )
}

/// `command`, run once each of `manifests` is a writable file of the
/// action's own: Yarn can normalize a manifest even during an immutable
/// install with its build step skipped, and what an action is handed is
/// read-only. Each is replaced, at its own path, by a copy, so the paths
/// Yarn and its dependencies see are unchanged. Each is relative to where
/// the command runs.
pub fn writable_manifests(mut command: crate::Command, manifests: &[String]) -> crate::Command {
    command.arguments = [
        "node",
        "-e",
        include_str!("javascript/writable-manifests.cjs"),
    ]
    .into_iter()
    .map(String::from)
    .chain([manifests.len().to_string()])
    .chain(manifests.iter().cloned())
    .chain(command.arguments)
    .collect();
    command
}

/// The lockfile of a Yarn install, beside the root's `package.json`.
pub const YARN_LOCK: &str = "yarn.lock";
/// The lockfile of a pnpm install, beside the root's `package.json`.
pub const PNPM_LOCK: &str = "pnpm-lock.yaml";

/// A package manager that installs a workspace from its root, by one
/// lockfile there, as each plugin that installs is told apart from
/// npm's, which installs each package by its own `package-lock.json`.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Manager {
    /// Yarn: `yarn.lock`, its workspaces in the root's `package.json`.
    Yarn,
    /// pnpm: `pnpm-lock.yaml`, its workspaces in `pnpm-workspace.yaml`.
    Pnpm,
}

impl Manager {
    /// Its lockfile's name.
    pub fn lock(self) -> &'static str {
        match self {
            Manager::Yarn => YARN_LOCK,
            Manager::Pnpm => PNPM_LOCK,
        }
    }

    /// Its name, as a plugin that installs with it is listed.
    pub fn name(self) -> &'static str {
        match self {
            Manager::Yarn => "yarn",
            Manager::Pnpm => "pnpm",
        }
    }
}

/// The install of a workspace that serves a package: its manager, and
/// its root's directory.
#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Install {
    /// What installs it.
    pub manager: Manager,
    /// The workspace's root, where its lockfile is.
    pub root: String,
}

/// The install that serves the package at `root`, if one does: `root`'s
/// own where its directory holds a Yarn or pnpm lockfile, or that of the
/// nearest directory above it that holds one. Beneath a Yarn lockfile,
/// only a package the root's `workspaces` list is the install's: Yarn
/// takes the nearest lockfile above a package for its project's, so one
/// it does not list is served by none, and npm's where it has a lock of
/// npm's. Beneath a pnpm lockfile every package is taken for pnpm's,
/// without reading `pnpm-workspace.yaml`: reading YAML costs every call of
/// a plugin that links its reader, npm's among them, about 340
/// allocations (`TestBudgetOfNpmAnalysis`), and a repository installs
/// with one manager. A repository installs with one of npm, Yarn and pnpm, and lists
/// its one plugin; each refuses a package another installs, by name.
pub fn install_of(repo: &crate::Repository, root: &str) -> Result<Option<Install>, Error> {
    Ok(install_with_lock(repo, root)?.map(|(install, _)| install))
}

// Workspace runners need the importers in the same lock that identified
// the installation. Keep those bytes across the lookup.
fn install_with_lock(
    repo: &crate::Repository,
    root: &str,
) -> Result<Option<(Install, Vec<u8>)>, Error> {
    use crate::repository::join;
    // A lockfile that is not there costs nothing to read; one that is,
    // is the install's, which serves the package then.
    let locked = |directory: &str| -> Result<Option<(Manager, Vec<u8>)>, Error> {
        for manager in [Manager::Yarn, Manager::Pnpm] {
            if let Some(bytes) = repo.read(&join(directory, manager.lock()))? {
                return Ok(Some((manager, bytes)));
            }
        }
        Ok(None)
    };
    if let Some((manager, bytes)) = locked(root)? {
        return Ok(Some((
            Install {
                manager,
                root: root.into(),
            },
            bytes,
        )));
    }
    /// Only what says a root's workspaces is read of it: a root of no
    /// name is a root all the same, and its manifest is not this
    /// package's.
    #[derive(Deserialize)]
    struct Root {
        workspaces: Option<Workspaces>,
    }
    let manifest = join(root, "package.json");
    let mut above = root;
    while !above.is_empty() {
        above = above.rsplit_once('/').map_or("", |(parent, _)| parent);
        let Some((manager, bytes)) = locked(above)? else {
            continue;
        };
        let install = Install {
            manager,
            root: above.into(),
        };
        if manager == Manager::Pnpm {
            return Ok(Some((install, bytes)));
        }
        let Some(workspaces) = repo
            .json::<Root>(&join(above, "package.json"))?
            .and_then(|document| document.value.workspaces)
        else {
            return Ok(None);
        };
        let patterns = workspaces.manifests();
        let patterns: Vec<&str> = patterns.iter().map(String::as_str).collect();
        let member = !patterns.is_empty() && repo.glob(above, &patterns)?.contains(&manifest);
        return Ok(member.then_some((install, bytes)));
    }
    Ok(None)
}

/// A package another plugin's manager installs, refused by the plugin
/// `listed` asked about it: by that manager's name (`yarn-not-served`),
/// at its lockfile, saying which plugin to list in its place.
pub fn installed_by_another(install: &Install, listed: &str) -> Error {
    let manager = install.manager.name();
    Error::not_served(manager, format!("this package is installed with {manager}"))
        .at(crate::repository::join(
            &install.root,
            install.manager.lock(),
        ))
        .help(format!(
            "List the {manager} plugin in frontseat.yaml in place of {listed}."
        ))
}

/// Run the executable the package manager installed in the package's
/// own bin directory. npm can link to a Node entry point, and pnpm can
/// install a shell launcher there. Both find the pinned Node on PATH.
pub fn entry<A: Into<String>>(
    program: &str,
    arguments: impl IntoIterator<Item = A>,
) -> crate::Command {
    crate::Command::new(
        [format!("node_modules/.bin/{program}")]
            .into_iter()
            .chain(arguments.into_iter().map(Into::into)),
    )
}

/// What a plugin that runs what a package's own installation holds
/// finds at `root`: one project, of the plugin's `kind`, named for the
/// package, requiring its installation and arranged whether or not
/// anything is handed, so that one listed without what installs it is
/// refused by name (see [`arranged`]).
pub fn runs_installed(
    root: &str,
    package: Package,
    kind: &str,
    actions: Vec<crate::Action>,
) -> crate::Analysis {
    let manifest = crate::repository::join(root, "package.json");
    crate::Analysis {
        projects: vec![crate::Project {
            root: root.into(),
            requires: vec![package.requires_installation(&manifest)],
            name: package.name.clone().unwrap_or_default(),
            kind: kind.into(),
            manifest,
            always_arranged: true,
            // Declared where an action reads it, or where an evaluation's
            // Plan adds the actions that read it, and nowhere else: a
            // package refused (esbuild's) reads nothing.
            input_sets: actions
                .iter()
                .any(|action| {
                    matches!(action.kind, Some(crate::ActionKind::Evaluate(_)))
                        || action.inputs.iter().any(|input| {
                            matches!(&input.kind, Some(crate::wire::input::Kind::InputSet(name)) if name == SOURCE)
                        })
                })
                .then(source)
                .into_iter()
                .collect(),
            actions,
            ..Default::default()
        }],
        ..Default::default()
    }
}

/// The input set every action of a package that runs what its
/// installation holds reads beside the whole repository ([`observed`]):
/// the package's own files, but its installation, and what a generator
/// writes into it, which the whole repository never holds. A package's
/// tool reads source beneath it, its workspace's packages among it (a
/// TypeScript configuration that includes `packages/*/src`), so what is
/// generated into a package is given to each package above it too. Of the
/// checkout, it is given nothing the whole repository leaves out: what
/// actions leave. An [`evaluation`] reads it only where its plugin adds
/// it, for a tool that lists the files it would read (TypeScript's
/// `--showConfig`, tsdown's entries), what is generated among them; each
/// generator it reads then runs before the workspace is planned.
pub const SOURCE: &str = "javascript-source";

/// The input set [`SOURCE`] names, which a project of a package declares
/// where an action of it reads it ([`runs_installed`] does).
#[must_use]
pub fn source() -> crate::InputSet {
    crate::InputSet {
        name: SOURCE.into(),
        inputs: ["**", "!**/node_modules/**"]
            .map(crate::Input::source)
            .to_vec(),
        accepts_generated: true,
        ..Default::default()
    }
}

/// An action of a package that runs what the package's installation
/// holds, given the whole repository and the installation, and kept by
/// what its tool was seen to read of them, as every action that reaches
/// no network is: for a tool whose configuration is a program, or that
/// reads what only it knows.
pub fn observed(
    name: impl Into<String>,
    command: crate::Command,
    package: &Package,
) -> crate::Action {
    crate::Action::new(name, command).tool("node").inputs([
        crate::Input::whole_repository(),
        crate::Input::set(SOURCE),
        package.installed(),
    ])
}

/// The evaluation of a package by a JavaScript tool its installation
/// holds, as Nx loads a tool's configuration to learn where it writes:
/// `program`, an ES module Node runs in the package's directory, loads
/// the configuration with the tool's own API and writes, into the file
/// its first argument names, `{"outDirs": [...]}`, each directory the
/// tool writes into, as the tool resolved it, and, where the tool may or
/// may not write into one, `"optionalOutDirs": [...]`, and, where it
/// writes over a file it reads (tsdown its package.json's exports),
/// `"rewrites": [...]`, each file, which [`written`] refuses. It is given the whole
/// repository and the package's installation, and writes `file`, its
/// result ([`crate::ResultSource::file`]), for [`written`] to read. What follows `file` among its arguments is
/// `arguments`.
pub fn evaluation(
    file: &str,
    (program, arguments): (&str, &[String]),
    package: &Package,
) -> crate::Action {
    let command = ["node", "--input-type=module", "-e", program, file]
        .into_iter()
        .map(String::from)
        .chain(arguments.iter().cloned());
    crate::Action::new(crate::kinds::EVALUATE, crate::Command::new(command))
        .tool("node")
        .evaluate(crate::ResultSource::file(file))
        .inputs([crate::Input::whole_repository(), package.installed()])
}

/// Where a package's tool writes, as a path relative to the package at
/// `root` and written as the tool reads it (`../dist`, `./lib`): the
/// directory beneath the package it names, with no slash at its end; or
/// none where it is out of the package, the package's own directory or in
/// its installation, where nothing an action of the package leaves can be
/// kept ([`written_outside`]).
#[must_use]
pub fn within(root: &str, relative: &str) -> Option<String> {
    inside(root, &crate::repository::resolve(root, relative)?)
}

/// The path of the repository `place` relative to the package at `root`,
/// where it is beneath the package and not in its installation: what
/// [`within`] says of a path the tool wrote relative to the package.
#[must_use]
pub fn inside(root: &str, place: &str) -> Option<String> {
    let within = crate::repository::beneath(root, place)?;
    let installed = within == "node_modules" || within.starts_with("node_modules/");
    (!installed).then(|| within.to_string())
}

/// What an [`evaluation`] left, read as `T`: what it left that is not
/// is refused by name (`invalid-evaluation`), said of the package's
/// `manifest`.
pub fn left<T: serde::de::DeserializeOwned>(
    evaluation: &crate::Evaluation,
    manifest: &str,
) -> Result<T, Error> {
    serde_json::from_slice(&evaluation.content).map_err(|error| {
        Error::new(
            crate::Code::InvalidArgument,
            "invalid-evaluation",
            format!("the evaluation left what its tool does not say: {error}"),
        )
        .at(manifest)
    })
}

/// The path of the repository `place` written beneath the root every
/// action runs at (`top`, as [`crate::Repository::root`] says it), as
/// the repository's own: none where it is not beneath that root.
#[must_use]
pub fn of_root<'a>(top: &str, place: &'a str) -> Option<&'a str> {
    place
        .strip_prefix(top.trim_end_matches('/'))?
        .strip_prefix('/')
}

/// The refusal, by name (`<what>-not-served`), of what a package says
/// that a plugin does not serve: said of the package's `manifest`, with
/// `help` saying what to write instead.
pub fn not_served(what: &str, manifest: &str, message: impl Into<String>, help: &str) -> Error {
    Error::not_served(what, message).at(manifest).help(help)
}

/// The refusal, by name (`output-outside-not-served`), of a package whose
/// `tool` writes where nothing an action of the package leaves can be
/// kept: out of the package, at its own directory or in its
/// installation; said of the file `at` that says where it writes. A build
/// whose outputs are not kept would pass leaving nothing.
pub fn written_outside(tool: &str, at: &str) -> Error {
    Error::not_served(
        "output-outside",
        format!("{tool} writes where nothing it leaves can be kept: out of the package, at its own directory, or in its installation"),
    )
    .at(at)
    .help(format!("Have {tool} write into a directory beneath the package, outside node_modules."))
}

/// What an [`evaluation`] said `tool` writes into, beneath the package at
/// `root`: each directory relative to it and ending in a slash, required
/// where the tool writes into it and optional where it may (one said
/// both ways is required). One out of the package (or out of the root
/// every action runs at), the package's own directory, or in its
/// installation is refused by name ([`written_outside`]), and so is a
/// tool that writes over a file (`rewrite-not-served`), which is a source
/// that no action may write: its compile would change what it read; what
/// the evaluation left that is not what it writes is refused by name too
/// (`invalid-evaluation`).
pub fn written(
    repo: &crate::Repository,
    root: &str,
    evaluations: &[crate::Evaluation],
    tool: &str,
) -> Result<Vec<crate::Output>, Error> {
    #[derive(Deserialize)]
    #[serde(rename_all = "camelCase")]
    struct Said {
        out_dirs: Vec<String>,
        #[serde(default)]
        optional_out_dirs: Vec<String>,
        #[serde(default)]
        rewrites: Vec<String>,
    }
    let manifest = crate::repository::join(root, "package.json");
    let mut places: Vec<crate::Output> = Vec::new();
    for evaluation in evaluations {
        let said: Said = left(evaluation, &manifest)?;
        if let Some(file) = said.rewrites.first() {
            let file = of_root(repo.root(), file).unwrap_or(file);
            return Err(Error::not_served(
                "rewrite",
                format!("{tool} writes over {file}, a source of the repository, which no action may write: its build would change what it read"),
            )
            .at(&manifest)
            .help(format!("Have {tool} write only into a directory beneath the package, and write what it would write over a source by hand.")));
        }
        let said = said.out_dirs.into_iter().map(|place| (place, false)).chain(
            said.optional_out_dirs
                .into_iter()
                .map(|place| (place, true)),
        );
        for (place, optional) in said {
            let Some(within) = of_root(repo.root(), &place)
                .and_then(|place| inside(root, place.trim_end_matches('/')))
            else {
                return Err(written_outside(tool, &manifest));
            };
            let path = format!("{within}/");
            match places.iter_mut().find(|output| output.path == path) {
                Some(output) => output.optional &= optional,
                None if optional => places.push(crate::Output::optional(path)),
                None => places.push(crate::Output::required(path)),
            }
        }
    }
    Ok(places)
}

/// What a compile keeps of the places a tool writes, `places`: each
/// once, and none beneath a directory among them, which keeps it; each
/// required where any said of it, or beneath it, is.
#[must_use]
pub fn outermost(places: Vec<crate::Output>) -> Vec<crate::Output> {
    let mut kept: Vec<crate::Output> = Vec::new();
    for place in places {
        let holds = |outer: &crate::Output, inner: &crate::Output| {
            outer.path == inner.path
                || (outer.path.ends_with('/') && inner.path.starts_with(outer.path.as_str()))
        };
        if let Some(outer) = kept.iter_mut().find(|outer| holds(outer, &place)) {
            outer.optional &= place.optional;
            continue;
        }
        let required = !place.optional
            || kept
                .iter()
                .any(|inner| holds(&place, inner) && !inner.optional);
        kept.retain(|inner| !holds(&place, inner));
        kept.push(if required {
            crate::Output::required(place.path)
        } else {
            crate::Output::optional(place.path)
        });
    }
    kept
}

/// The compile of a package that runs `command`, observed, leaving
/// `written`: what the tool writes, as its evaluation said ([`written`]).
pub fn compile(
    command: crate::Command,
    package: &Package,
    written: &[crate::Output],
) -> crate::Action {
    written.iter().cloned().fold(
        observed(crate::kinds::COMPILE, command, package),
        crate::Action::output,
    )
}

/// The Plan of a package an [`evaluation`] covers: its compile, running
/// `command` and leaving where the evaluation said `tool` writes
/// ([`compile`], [`outermost`]), and none where it says the tool writes
/// nothing; keeping what its analysis said it requires, its own
/// installation, and that it provides nothing ([`runs_installed`]), which
/// is the whole of it.
pub fn planned(
    repo: &crate::Repository,
    root: &str,
    (package, tool): (&Package, &str),
    evaluations: &[crate::Evaluation],
    command: crate::Command,
) -> Result<crate::Plan, Error> {
    let written = outermost(written(repo, root, evaluations, tool)?);
    let actions = if written.is_empty() {
        Vec::new()
    } else {
        let compiled = compile(command, package, &written);
        let mut actions = vec![compiled];
        let required: Vec<_> = written
            .iter()
            .filter(|o| !o.optional)
            .map(|o| o.path.as_str())
            .collect();
        if repo.profile()? == crate::Profile::Production && !required.is_empty() {
            let project = root
                .rsplit('/')
                .next()
                .filter(|n| !n.is_empty())
                .unwrap_or("bundle");
            let file = format!("{project}-{}.tar", tool.to_ascii_lowercase());
            actions.push(actions[0].archive(crate::kinds::PACKAGE, &file, &required));
        }
        actions
    };
    Ok(crate::Plan::keep(actions))
}

/// What plans a package from what its evaluations left
/// ([`crate::Plugin::plan`]): the package at a root, read as
/// [`Runner`] reads it.
pub type Planner =
    fn(&crate::Repository, &str, &Package, &[crate::Evaluation]) -> Result<crate::Plan, Error>;

/// A plugin of a JavaScript tool that runs from each package's own
/// installation: a package is its project where `actions` gives it any,
/// found as [`runs_installed`] finds one, and arranged once what its
/// actions were handed is the package's own installation at its own root.
pub struct Runner {
    /// The plugin's name, as it is listed: "typescript".
    pub name: &'static str,
    /// The tool, as people say it, in a refusal: "TypeScript".
    pub tool: &'static str,
    /// The kind of project it finds: "typescript-project".
    pub kind: &'static str,
    /// The packages a package names among its own dependencies where it
    /// may be the plugin's ("typescript"): one that names none is no
    /// project, and is read no further, whatever else its manifest says.
    pub uses: &'static [&'static str],
    /// The actions of the package at a root, read through the
    /// repository: none where the package is not the plugin's.
    pub actions: fn(&crate::Repository, &str, &Package) -> Result<Vec<crate::Action>, Error>,
    /// What the package's evaluations say of it, where its actions hold
    /// one (`Action::evaluate`): none where they hold none.
    pub plan: Option<Planner>,
    /// The reader of the report its tests say their runner writes
    /// (`Action::test_report`), in the runner's own format
    /// ([`crate::reports`]): none where its tests say no report.
    pub test_report: Option<TestReader>,
    /// The options the plugin takes, which its actions and plan read
    /// through the repository.
    pub options: fn() -> Vec<crate::PluginOption>,
}

/// What reads a test runner's report of a run into whether tests ran
/// ([`crate::reports::junit`], [`crate::reports::jest`]).
pub type TestReader = fn(&[u8]) -> Result<crate::TestResult, Error>;

fn read_report(
    reader: Option<TestReader>,
    report: &crate::ToolReport,
) -> Result<crate::TestResult, Error> {
    match reader {
        Some(read) => read(report.content),
        None => Err(crate::contract::no_test_report()),
    }
}

impl crate::Plugin for Runner {
    fn describe(&self) -> crate::Description {
        crate::Description {
            options: (self.options)(),
            ..description(self.name)
        }
    }

    fn analyze(&self, repo: &crate::Repository, root: &str) -> Result<crate::Analysis, Error> {
        /// What a manifest depends on, read before anything else of it:
        /// a package of another tool's, or a marker that says only
        /// `{"type": "module"}`, is none of the plugin's, named or not.
        #[derive(Deserialize)]
        #[serde(rename_all = "camelCase")]
        struct Depends {
            #[serde(default)]
            dependencies: std::collections::BTreeMap<String, IgnoredAny>,
            #[serde(default)]
            dev_dependencies: std::collections::BTreeMap<String, IgnoredAny>,
        }
        let manifest = crate::repository::join(root, "package.json");
        let uses = |depends: &Depends| {
            self.uses.iter().any(|name| {
                depends.dependencies.contains_key(*name)
                    || depends.dev_dependencies.contains_key(*name)
            })
        };
        if !repo
            .json::<Depends>(&manifest)?
            .is_some_and(|document| uses(&document.value))
        {
            return Ok(crate::Analysis::default());
        }
        let Some(package) = found(repo, root)? else {
            return Ok(crate::Analysis::default());
        };
        let actions = (self.actions)(repo, root, &package)?;
        if actions.is_empty() {
            return Ok(crate::Analysis::default());
        }
        Ok(runs_installed(root, package, self.kind, actions))
    }

    fn arrange(
        &self,
        repo: &crate::Repository,
        root: &str,
        _actions: &[String],
        handed: &[crate::Handoff],
    ) -> Result<Vec<crate::File>, Error> {
        arranged(repo, root, handed, (self.tool, self.name))
    }

    /// What a test's runner said of the run in the report its test says
    /// it writes ([`crate::Action::test_report`]), read by the plugin's
    /// own reader of its format (`test_report`); not served where its
    /// tests say no report.
    fn test_result(
        &self,
        report: &crate::ToolReport,
        _exit_code: i32,
    ) -> Result<crate::TestResult, Error> {
        read_report(self.test_report, report)
    }

    fn plan(
        &self,
        repo: &crate::Repository,
        root: &str,
        evaluations: &[crate::Evaluation],
    ) -> Result<crate::Plan, Error> {
        let (Some(plan), Some(package)) = (self.plan, found(repo, root)?) else {
            return Err(Error::not_served(
                "plan",
                "this plugin declares no evaluation of the package, and plans nothing of it",
            )
            .help("Only a plugin that declares an evaluation plans the project it covers."));
        };
        plan(repo, root, &package, evaluations)
    }
}

/// The package at `root`, as a [`Runner`] finds it in Analyze, Plan and
/// Arrange alike: named as its install is ([`Package::at`]).
fn found(repo: &crate::Repository, root: &str) -> Result<Option<Package>, Error> {
    let manifest = crate::repository::join(root, "package.json");
    Ok(repo
        .json::<Package>(&manifest)?
        .map(|document| document.value.at(root)))
}

/// What a project [`runs_installed`] found is arranged with: nothing,
/// once what its actions were handed is the package's own installation
/// at its own root ([`handed_own_installation`]).
fn arranged(
    repo: &crate::Repository,
    root: &str,
    handed: &[crate::Handoff],
    names: (&str, &str),
) -> Result<Vec<crate::File>, Error> {
    let manifest = crate::repository::join(root, "package.json");
    let package = found(repo, root)?.ok_or_else(|| {
        Error::invalid(
            "invalid-manifest",
            &manifest,
            "the package is missing",
            "Arrange only a package the plugin found.",
        )
    })?;
    handed_own_installation(&package, &manifest, handed, names)?;
    Ok(Vec::new())
}

/// Holds what an action of the package at `manifest` was handed to the
/// package's own installation, placed at the package's own root, which a
/// plugin of `tool` (its name as people say it, "Jest") listed as
/// `listed` runs what it holds from; refusing anything else by name
/// (`missing-installation`). `{root}` is resolved by the host: another
/// repository is refused there, another directory is no `.` here. A name
/// alone cannot stand in for an installation made from a different
/// manifest, lock or tool pin.
pub fn handed_own_installation(
    package: &Package,
    manifest: &str,
    handed: &[crate::Handoff],
    (tool, listed): (&str, &str),
) -> Result<(), Error> {
    if handed.len() == 1
        && handed[0].coordinate.as_ref() == Some(&package.own_installation())
        && handed[0].into == "."
    {
        return Ok(());
    }
    Err(Error::invalid(
        "missing-installation",
        manifest,
        format!("{tool} requires the installed dependencies of this package at its own root"),
        format!("List beside {listed} the plugin that installs this package at its own root: npm for a package of its own lock, yarn for a Yarn workspace's root; a member of a workspace is not served yet."),
    ))
}

/// Reads a package's name: an empty one is none, as npm takes it
/// (`pkg.name || nameFromFolder(path)`); one of white space alone is
/// refused as a mistake of the file, without repeating what was written.
/// The line said is where the JSON reader stopped: the name's own where
/// a key follows it.
fn named<'de, D: serde::Deserializer<'de>>(deserializer: D) -> Result<Option<String>, D::Error> {
    let name = String::deserialize(deserializer)?;
    if name.is_empty() {
        return Ok(None);
    }
    if name.trim().is_empty() {
        return Err(serde::de::Error::custom(
            "the package's name is white space alone: name it, or say none",
        ));
    }
    Ok(Some(name))
}

/// The installed environment of the package of a name: what the plugin
/// that installs it provides, and a framework that runs it requires,
/// placed at this package's own root. Its ecosystem,
/// `javascript-install`, is the one these plugins agree on.
pub fn installation(name: &str) -> Coordinate {
    Coordinate {
        ecosystem: "javascript-install".into(),
        name: name.into(),
    }
}

/// What a package manager reads at a workspace's root to install it,
/// named for its install: the root's manifest, its lock, its settings,
/// the patches it applies and every workspace's manifest, and nothing of
/// any workspace's sources. Its ecosystem, `javascript-manifests`, is the
/// one these plugins agree on; its provider requires nothing, so what is
/// handed it is handed nothing else.
pub fn manifests(name: &str) -> Coordinate {
    Coordinate {
        ecosystem: "javascript-manifests".into(),
        name: name.into(),
    }
}

impl Package {
    /// What the install of this package, at `root`, is named: its name,
    /// or, for a package that says none, its directory as no package can
    /// be named (`./docs`, `.` at the repository's root), as npm names a
    /// package of no name by its folder (`@npmcli/name-from-folder`),
    /// which another package may be named too: npm takes the two for two.
    /// No package's name begins with `.`.
    pub fn install_name(&self, root: &str) -> String {
        match (self.name.as_deref(), root) {
            (Some(name), _) => name.into(),
            (None, "") => ".".into(),
            (None, root) => format!("./{root}"),
        }
    }

    /// The package as a plugin that runs what its installation holds
    /// finds it at `root`: named as its install is
    /// ([`Package::install_name`]), its own name or, for a package that
    /// says none, its directory.
    pub fn at(mut self, root: &str) -> Self {
        self.name = Some(self.install_name(root));
        self
    }

    /// The installation of the package, by the name [`Package::at`]
    /// gave it.
    fn own_installation(&self) -> Coordinate {
        installation(self.name.as_deref().unwrap_or_default())
    }

    /// What a project that runs what this package's installation holds
    /// requires: the installation, which no lock gives a version. The
    /// host requires a requirement to say the line it is said on; no line
    /// of `package.json` says it, and it is said of the file, from 1.
    pub fn requires_installation(&self, manifest: &str) -> crate::Requirement {
        crate::Requirement {
            outside: false,
            coordinate: Some(self.own_installation()),
            origin: Some(crate::Origin {
                path: manifest.into(),
                line: 1,
            }),
            version: String::new(),
        }
    }

    /// The input that hands an action the package's installation, at
    /// the package's own root: where its tool is found.
    pub fn installed(&self) -> crate::Input {
        crate::Input::dependency(self.own_installation(), "{root}")
    }

    /// A dependency declared directly by the native package manifest.
    pub fn depends_on(&self, name: &str) -> bool {
        self.dependencies.contains_key(name) || self.dev_dependencies.contains_key(name)
    }

    /// Refuses, by name (`package-manager-not-served`), a package whose
    /// `packageManager` names another manager than npm: one that names
    /// npm, at whatever version, is npm's, run by the npm the pinned Node
    /// brings, which reads nothing of the field, as npm itself does (only
    /// Corepack holds a package to it).
    pub fn managed_by_npm(&self, manifest: &str) -> Result<(), Error> {
        let npm = self
            .package_manager
            .as_deref()
            .is_none_or(|manager| manager == "npm" || manager.starts_with("npm@"));
        if npm {
            return Ok(());
        }
        Err(Error::not_served(
            "package-manager",
            "the packageManager the package names is not npm, which is the one served",
        )
        .at(manifest)
        .help("Name npm in packageManager, or leave it out: the npm pinned Node brings runs the package."))
    }
}

#[cfg(test)]
mod tests {
    use super::Package;

    /// A name that is empty or white space alone is refused at its line
    /// where a key follows it, saying nothing of what was written; the
    /// control is a name.
    #[test]
    fn a_package_is_named() {
        let package = |name: &str| {
            serde_json::from_str::<Package>(&format!(
                "{{\n  \"name\": \"{name}\",\n  \"version\": \"1.0.0\"\n}}"
            ))
        };
        assert_eq!(
            package("web")
                .ok()
                .and_then(|package| package.name)
                .as_deref(),
            Some("web")
        );
        for blank in [" ", " \\t\\n "] {
            let refused = package(blank).expect_err("a blank name is refused");
            assert_eq!(refused.line(), 2, "{blank:?}");
            assert!(
                refused
                    .to_string()
                    .starts_with("the package's name is white space alone"),
                "{refused}"
            );
        }
    }

    /// A package that says no name, or an empty one, which npm takes for
    /// none, is read, and its install named by its directory as no
    /// package can be named (`./js`; `.` at the repository's root), so
    /// that a package named as its directory is (`js`) is another. The
    /// control: one with a name is named by it.
    #[test]
    fn a_package_of_no_name_is_named_by_its_directory() {
        for manifest in [r#"{"private":true}"#, r#"{"name":"","private":true}"#] {
            let nameless: Package = serde_json::from_str(manifest).expect("read");
            assert_eq!(nameless.install_name("js"), "./js", "{manifest}");
            assert_eq!(nameless.install_name(""), ".", "{manifest}");
        }
        let named: Package = serde_json::from_str(r#"{"name":"portal"}"#).expect("read");
        assert_eq!(named.install_name("js"), "portal");
        let named: Package = serde_json::from_str(r#"{"name":"js"}"#).expect("read");
        assert_eq!(named.install_name("site"), "js");
    }
}
