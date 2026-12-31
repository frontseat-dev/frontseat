//! The programs of a module admitted to it (`crate::graph`), compiled
//! one package at a time and linked, as the go command builds them
//! (`go install`, `go build`): each package of the module that a program
//! is built of is compiled by the go command's compiler, told what the
//! go command tells it (`src/cmd/go/internal/work/gc.go`, `gc` and `ld`),
//! and each program is linked of them and of what the go command
//! compiled once of every package from outside (`link-dependencies/…`).
//! Importers read only the compiler's export data. A changed object
//! still reaches the linker even if all importers reuse their results.
//!
//! What is built for the worker, which a run is given, is linked for
//! the platform Go reports during module discovery, as the go command installs it for
//! the worker it runs on, as the profile has it (`link/<name>`); what
//! the module ships, for each platform its entity ships for, as a
//! package's flags have it (`package/<name>-<os>-<arch>`). Each is the
//! program the go command builds of the module under the workspace
//! arranged for it (`plugin.rs`, `arrange`), but its build ID: what the
//! go command says it was built with (`modinfo`, `src/cmd/go/internal/load`,
//! `setBuildInfo`) is written as the go command writes it there.

use crate::graph::{Admitted, Fallback, Node};
use crate::manifest::{Locked, Module};
use frontseat_plugin::kinds;
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{join, Evaluation};
use std::collections::{BTreeMap, BTreeSet};

/// Where what links a module apart leaves what it makes, beneath the
/// module: a directory the go command passes by. Beneath it, for each
/// build (`Build::piece`): `pkg/<import path>.a`, what the go command
/// compiled of each package from outside, and `own/<import path>.a` of
/// each of the module's; and `bin/<name>`, each program for the worker.
const LINKED: &str = "_go";

/// What the module's programs are linked with from outside, laid out.
pub(super) const LINK_DEPENDENCIES: &str = "link-dependencies";

/// What links a program for the worker.
pub(super) const LINK: &str = "link";

/// Where a program for the worker is left, beneath the module.
pub(super) const PROGRAMS: &str = "_go/bin/";

/// The go command's linker, run as the go command runs it: told no
/// GOROOT, which it would write into a program that keeps it (as one
/// built unoptimized does). `go tool link` tells it the GOROOT of the go
/// command that runs it, whatever it was told; so it is started from
/// where the go command keeps its tools, which that go command says.
// Tool activation may populate GOROOT after the action environment is set.
// Locate the tool first, then clear the worker's path at the exec boundary.
const LINKER: &str = r#"tools=$(go env GOTOOLDIR) || exit 1
export GOROOT=
exec "$tools/link" "$@""#;

/// How many functions the compiler compiles at once (`-c`), which
/// changes nothing of what it makes.
const AT_ONCE: &str = "-c=4";

/// The compiler's optimisations and inlining left off, as the
/// development profile has every package (`-gcflags=all=-N -l`).
const UNOPTIMIZED: [&str; 2] = ["-N", "-l"];

/// The arguments of the go command's compiler for one package, in the
/// order the go command gives them (`gc.go`, `gc`), but the build ID and
/// what the trimmed path of its own directory of work is.
pub(super) struct Compiling<'a> {
    pub(super) out: String,
    pub(super) dir: &'a str,
    pub(super) path: &'a str,
    /// What the package is compiled as: `main` for a program.
    pub(super) as_path: &'a str,
    pub(super) lang: &'a str,
    pub(super) version: &'a str,
    /// What the platform and the profile add: `-shared`, `-N -l`.
    pub(super) flags: &'a [&'a str],
    pub(super) importcfg: String,
    pub(super) files: Vec<String>,
    /// Where the go command's directory of work would be, where a file
    /// compiled is in it, as a test main is: trimmed to nothing after
    /// the package's own directory, as the go command trims it.
    pub(super) work: Option<String>,
}

/// Go writes compiler exports separately from the linker object with
/// -linkobj. The @ separator cannot occur in an import path, so the
/// outputs of lib can coexist with packages under lib.a/ or lib.x/.
fn exports(object: &str) -> String {
    format!("{}.x", object.strip_suffix(".a").expect("package archive"))
}

impl Compiling<'_> {
    pub(super) fn arguments(self) -> Vec<String> {
        // The compiler makes relative file names absolute before applying
        // -trimpath. Only the executing worker knows that prefix.
        let interface = exports(&self.out);
        let mut arguments = if self.dir.starts_with('/') {
            let trim = match &self.work {
                Some(work) => format!("{}=>{};{work}=>", self.dir, self.path),
                None => format!("{}=>{}", self.dir, self.path),
            };
            vec![
                "go".into(),
                "tool".into(),
                "compile".into(),
                "-o".into(),
                interface,
                "-trimpath".into(),
                trim,
            ]
        } else {
            let script = r#"dir=$1; path=$2; shift 2
exec go tool compile -trimpath "$PWD${dir:+/$dir}=>$path" "$@""#;
            [
                "sh", "-c", script, "compile", self.dir, self.path, "-o", &interface,
            ]
            .map(str::to_string)
            .to_vec()
        };
        arguments.extend(
            [
                "-p",
                self.as_path,
                &format!("-lang=go{}", self.lang),
                "-complete",
                "-linkobj",
                &self.out,
                "-goversion",
                self.version,
                AT_ONCE,
            ]
            .map(str::to_string),
        );
        arguments.extend(self.flags.iter().map(|flag| flag.to_string()));
        arguments.extend(
            ["-nolocalimports", "-importcfg", &self.importcfg, "-pack"].map(str::to_string),
        );
        arguments.extend(self.files);
        arguments
    }
}

/// A go command's tool, for a platform.
pub(super) fn tool(arguments: Vec<String>, (os, arch): (&str, &str)) -> Command {
    Command::new(arguments)
        .env("GOOS", os)
        .env("GOARCH", arch)
        .env("CGO_ENABLED", "0")
}

/// A file an action is told, by its path from the project.
pub(super) fn told(path: &str, content: String) -> File {
    File {
        path: path.into(),
        content: content.into_bytes(),
        ..Default::default()
    }
}

/// A platform's link mode, what it adds to every compile, its C linker,
/// and its architecture's level, by the variable that says it (`built_as`).
type BuiltAs = (
    &'static str,
    &'static [&'static str],
    &'static str,
    (&'static str, &'static str),
);

/// What a platform is built as, by the go command's rules for it: the
/// mode it links in, what that adds to every compile, the C linker it
/// names, and the level of its architecture it says it was built for
/// (`src/cmd/go/internal/work/init.go`, `buildModeInit`; `src/internal/platform`,
/// `DefaultPIE`; `src/cmd/go/internal/cfg`, `GetArchEnv`). None of a
/// platform not written here.
fn built_as(os: &str, arch: &str) -> Option<BuiltAs> {
    let level = match arch {
        "amd64" => ("GOAMD64", "v1"),
        "arm64" => ("GOARM64", "v8.0"),
        _ => return None,
    };
    match os {
        "linux" => Some(("exe", &[], "gcc", level)),
        "darwin" => Some(("pie", &["-shared"], "clang", level)),
        _ => None,
    }
}

/// The standard library comes from the toolchain. Its archives can
/// be prepared without staging the module graph or its download cache.
#[derive(Clone, Copy, PartialEq, Eq)]
enum Origin {
    Standard,
    Module,
}

/// What is built of a module's packages apart, for one platform.
pub(super) struct Build {
    os: String,
    arch: String,
    unoptimized: bool,
    /// Whether it is for the worker, or what the module ships.
    worker: bool,
    /// Whether what it is linked with from outside is laid out over the
    /// layer compiled for the worker's own platform, which a worker of
    /// another platform than its graph's leaves for the go command to
    /// compile again (`LAID_OUT`): a build for the worker, and its tests.
    native: bool,
    /// Each package of the module a program is built of, by import path.
    units: BTreeMap<String, Unit>,
    /// Each package from outside the module the programs may be linked
    /// with: every one the listing names but the module's own.
    outside: BTreeMap<String, Origin>,
    programs: Vec<Program>,
    /// The test program of each package of the module with tests, where
    /// the build is the one they are linked in.
    tests: Vec<Program>,
}

struct Unit {
    /// The action that compiles it, and where it leaves what it made,
    /// beneath the module.
    action: String,
    kept: String,
    /// Whether it is compiled by an action of vet's (`crate::vet`).
    reused: bool,
    directory: String,
    dir: String,
    /// The import path of its directory, which its files' positions are
    /// trimmed to.
    path: String,
    /// What it is compiled as (`-p`): `main` for a program and a test
    /// main, `p_test` for external tests.
    as_path: String,
    go_files: Vec<String>,
    generated: bool,
    /// Each package it imports, by the listing's id.
    imports: Vec<String>,
    /// Of a test main, the source the go command generated for it.
    testmain: Option<Vec<u8>>,
}

struct Program {
    name: String,
    /// The listing's id of its main package.
    path: String,
    godebug: String,
    info: LinkInfo,
    /// Of a test program, the import path of the package it tests, and
    /// where it is left beneath the module.
    tested: Option<(String, String)>,
}

#[derive(Default)]
struct LinkInfo {
    modinfo: String,
    /// Standard and module archives reached during the build information walk.
    archives: Vec<String>,
}

impl Build {
    fn new(os: &str, arch: &str, unoptimized: bool, worker: bool, native: bool) -> Self {
        Self {
            os: os.to_string(),
            arch: arch.to_string(),
            unoptimized,
            worker,
            native,
            units: BTreeMap::new(),
            outside: BTreeMap::new(),
            programs: Vec::new(),
            tests: Vec::new(),
        }
    }

    /// What names it in its actions: `linux-amd64`, and
    /// `linux-amd64-unoptimized`.
    fn piece(&self) -> String {
        let unoptimized = if self.unoptimized { "-unoptimized" } else { "" };
        format!("{}-{}{unoptimized}", self.os, self.arch)
    }

    fn platform(&self) -> (&str, &str) {
        (&self.os, &self.arch)
    }

    /// The layer of what the module is built with that what lays out its
    /// dependencies is given, by its name's piece after
    /// `compile-dependencies`: `-linux-amd64`, `-unoptimized-linux-arm64`;
    /// of a build over the worker's own (`native`), `` or `-unoptimized`,
    /// for no platform.
    pub(super) fn layer(&self) -> (String, Option<(&str, &str)>, bool) {
        let unoptimized = if self.unoptimized { "-unoptimized" } else { "" };
        if self.native {
            return (unoptimized.to_string(), None, self.unoptimized);
        }
        (
            format!("{unoptimized}-{}-{}", self.os, self.arch),
            Some(self.platform()),
            self.unoptimized,
        )
    }

    fn archive_groups(&self) -> impl Iterator<Item = (Origin, String)> + '_ {
        [Origin::Standard, Origin::Module]
            .into_iter()
            .filter(|origin| self.outside.values().any(|value| value == origin))
            .map(|origin| {
                let prefix = if origin == Origin::Standard {
                    "std-"
                } else {
                    ""
                };
                (
                    origin,
                    format!("{LINK_DEPENDENCIES}/{prefix}{}", self.piece()),
                )
            })
    }
}

/// How a module's programs are built apart: planned from its graphs.
pub(super) struct Linked {
    at: String,
    version: String,
    lang: String,
    pub(super) builds: Vec<Build>,
    /// Whether the module's tests are built one package at a time.
    tested: bool,
}

impl Linked {
    pub(super) fn builds_worker(&self) -> bool {
        self.builds.iter().any(|build| build.worker)
    }

    /// The program for the worker of a name, by the action that links
    /// it, where one does.
    pub(super) fn linking(&self, name: &str) -> Option<String> {
        self.builds
            .iter()
            .filter(|build| build.worker)
            .flat_map(|build| build.programs.iter())
            .any(|program| program.name == name)
            .then(|| format!("{LINK}/{name}"))
    }

    /// The test program of a directory of the module, by the action that
    /// links it and where it is left beneath the module, where the
    /// module's tests are built one package at a time.
    pub(super) fn testing(&self, directory: &str) -> Option<(String, String)> {
        if !self.tested {
            return None;
        }
        self.builds
            .iter()
            .flat_map(|build| build.tests.iter())
            .find(|program| program.name == directory)
            .and_then(|program| {
                let (_, out) = program.tested.as_ref()?;
                Some((test_link(directory), out.clone()))
            })
    }
}

/// What links the test program of a directory of the module.
fn test_link(directory: &str) -> String {
    let piece = if directory.is_empty() { "." } else { directory };
    format!("{LINK}/{piece}@test")
}

/// What a module's programs are planned of.
pub(super) struct Asked<'a> {
    pub(super) module: &'a Module,
    pub(super) locked: &'a Locked,
    pub(super) evaluations: &'a [Evaluation],
    pub(super) graphs: &'a crate::graph::Graphs,
    pub(super) worker: Option<&'a str>,
    pub(super) vetted: Option<&'a crate::vet::Planned>,
    /// The programs offered for the worker, by name and directory.
    pub(super) programs: &'a [(String, String)],
    /// The programs shipped for each platform.
    pub(super) shipped: &'a [crate::actions::Shipped],
    pub(super) tags: &'a [String],
    /// The directories of the module whose packages have tests.
    pub(super) tested: &'a [String],
}

/// Plans a module's programs built apart, or says why they are built as
/// today: a module not vetted apart, whose repository has no workspace
/// (the go command lists it alone otherwise than it builds it under the
/// workspace arranged for it, by the GODEBUG it is linked with), a
/// platform not written here, a package a program is built of that
/// embeds, or a graph that is not admitted.
pub(super) fn plan(
    repo: &Repository,
    root: &str,
    asked: &Asked,
) -> Result<Result<Linked, Fallback>, Error> {
    let manifest = join(root, "go.mod");
    // Without a stable root, vet and the worker build stay with the Go
    // driver. A shipped binary can use its own graph and relative inputs.
    let dynamic = repo.root().is_empty();
    if asked.vetted.is_none() && !dynamic {
        return Ok(Err(Fallback::of("unvetted", manifest)));
    }
    if crate::work::of(repo, root)?.is_none() {
        return Ok(Err(Fallback::of("unworked", manifest)));
    }
    let Some((os, arch)) = asked.worker.and_then(|worker| worker.split_once('/')) else {
        return Ok(Err(Fallback::of("platform", manifest)));
    };
    let worker_graph = crate::graph::evaluation(os, arch);
    let unoptimized = repo.profile()? != Profile::Production;
    let mut builds = Vec::new();
    let mut lang = String::new();
    let mut version = String::new();
    // Each graph a module's programs are linked from: its name, the
    // programs, whether unoptimized, and whether for the worker.
    type Wanted<'a> = (String, &'a [(String, String)], bool, bool);
    let mut wanted: Vec<Wanted> = Vec::new();
    if !dynamic {
        wanted.push((worker_graph.clone(), asked.programs, unoptimized, true));
    }
    for shipped in asked.shipped.iter().filter(|s| !s.programs.is_empty()) {
        wanted.push((
            crate::graph::evaluation(&shipped.os, &shipped.arch),
            &shipped.programs,
            false,
            false,
        ));
    }
    if wanted.is_empty() {
        return Ok(Err(Fallback::of("no-program", manifest)));
    }
    for (name, programs, unoptimized, worker) in wanted {
        let admitted = match crate::graph::admit_of(repo, root, asked.module, asked.graphs, &name)?
        {
            Ok(admitted) => admitted,
            Err(fallback) => return Ok(Err(fallback)),
        };
        let Some((os, arch)) = admitted.graph.platform.split_once('/') else {
            return Ok(Err(Fallback::of("no-package", name)));
        };
        // The worker's platform is one whose standard library is
        // compiled for it, as the profile has it: a worker's, or one the
        // module ships for.
        let declared = crate::listed::workers(repo).any(|p| p == (os, arch))
            || asked.shipped.iter().any(|s| s.os == os && s.arch == arch);
        if built_as(os, arch).is_none() || !declared {
            return Ok(Err(Fallback::of(
                "platform",
                admitted.graph.platform.clone(),
            )));
        }
        lang = admitted.lang();
        version = admitted.version.clone();
        let native = worker || crate::actions::cross_target(repo, (os, arch)).is_none();
        let build = Build::new(os, arch, unoptimized, worker, native);
        match building(repo, root, asked, &admitted, programs, build)? {
            Ok(build) => builds.push(build),
            Err(fallback) => return Ok(Err(fallback)),
        }
    }
    // The tests, linked for the worker as `go test -c` links them, with
    // the go command's own flags whatever the profile, in the build of
    // that platform and those flags where there is one; where they
    // cannot be, they are built as today's actions build them.
    let tested = if dynamic || asked.tested.is_empty() {
        false
    } else {
        let name = worker_graph;
        match crate::graph::admit_of(repo, root, asked.module, asked.graphs, &name)? {
            Ok(admitted) => {
                let (os, arch) = admitted.graph.platform.split_once('/').unwrap_or_default();
                let found = builds
                    .iter()
                    .position(|b| b.os == os && b.arch == arch && !b.unoptimized);
                let mut build = match found {
                    Some(at) => builds.remove(at),
                    None => Build::new(os, arch, false, false, true),
                };
                let done = tests(repo, root, asked, &admitted, &name, &mut build)?.is_ok();
                // Kept in its place, which says which of two builds alike
                // is planned.
                match found {
                    Some(at) => builds.insert(at, build),
                    None if done => builds.push(build),
                    None => {}
                }
                done
            }
            Err(_) => false,
        }
    };
    let at_root = repo.root().trim_end_matches('/');
    Ok(Ok(Linked {
        tested,
        at: if dynamic {
            String::new()
        } else if root.is_empty() {
            at_root.to_string()
        } else {
            join(at_root, root)
        },
        version,
        lang,
        builds,
    }))
}

/// The packages, the programs and what they say they were built with,
/// of one build, from its graph.
fn building(
    repo: &Repository,
    root: &str,
    asked: &Asked,
    admitted: &Admitted,
    programs: &[(String, String)],
    mut build: Build,
) -> Result<Result<Build, Fallback>, Error> {
    let manifest = join(root, "go.mod");
    let mut pending = Vec::new();
    for (name, directory) in programs {
        let found = admitted.graph.nodes.iter().find(|node| {
            plain(admitted, node)
                && node.name == "main"
                && node
                    .directory(repo, root, &manifest)
                    .is_ok_and(|within| &within == directory)
        });
        let Some(node) = found else {
            if build.worker {
                continue;
            }
            return Ok(Err(Fallback::of(
                "unlisted",
                format!("{name} in {directory}"),
            )));
        };
        build.programs.push(Program {
            name: name.clone(),
            path: node.id.clone(),
            godebug: node.default_godebug.clone(),
            info: LinkInfo::default(),
            tested: None,
        });
        pending.push(node.id.clone());
    }
    // And, for the worker, every package of the module, which the go
    // command compiles of it (`go install ./...`), as a compile of it
    // that fails fails the module's build.
    if build.worker {
        pending.extend(
            admitted
                .graph
                .nodes
                .iter()
                .filter(|node| plain(admitted, node) && !node.go_files.is_empty())
                .map(|node| node.id.clone()),
        );
    }
    if let Err(fallback) = units(repo, root, asked, admitted, &mut build, pending, None)? {
        return Ok(Err(fallback));
    }
    build.outside = outside(admitted).collect();
    let mut infos = Vec::new();
    for program in &build.programs {
        match modinfo(asked, admitted, &build, &program.path, &program.godebug) {
            Ok(info) => infos.push(info),
            Err(fallback) => return Ok(Err(fallback)),
        }
    }
    for (program, info) in build.programs.iter_mut().zip(infos) {
        program.info = info;
    }
    Ok(Ok(build))
}

/// Each package from outside the module a program or a test may be
/// linked with: every one the listing names but the module's own and
/// `unsafe`, by its import path.
fn outside<'a>(admitted: &'a Admitted<'a>) -> impl Iterator<Item = (String, Origin)> + 'a {
    admitted
        .graph
        .nodes
        .iter()
        .filter(|node| !admitted.own(node) && node.for_test.is_empty() && node.id != "unsafe")
        .map(|node| {
            (
                node.id.clone(),
                if node.standard {
                    Origin::Standard
                } else {
                    Origin::Module
                },
            )
        })
}

/// Whether a package of the listing is one of the module's own as it is
/// built for no tests: no test main, and built again for none.
fn plain(admitted: &Admitted, node: &Node) -> bool {
    admitted.own(node) && node.for_test.is_empty() && !admitted.testmain(node)
}

/// Adds to a build each package of the module the packages `pending`
/// names (by the listing's id) are built of, and they, that it does not
/// hold already: for the tests of `test`, where it is for them, the
/// package with its tests, its external tests and its test main, whose
/// source the evaluation `evaluated` left. Says why not where one embeds
/// or its directory can name no action.
fn units(
    repo: &Repository,
    root: &str,
    asked: &Asked,
    admitted: &Admitted,
    build: &mut Build,
    mut pending: Vec<String>,
    test: Option<(&str, &str)>,
) -> Result<Result<(), Fallback>, Error> {
    let manifest = join(root, "go.mod");
    let reuse = !build.unoptimized && build.platform() == crate::graph::vet_platform(repo);
    while let Some(id) = pending.pop() {
        if build.units.contains_key(&id) {
            continue;
        }
        let Some(node) = admitted.node(&id).filter(|node| admitted.own(node)) else {
            continue;
        };
        let path = node.path().to_string();
        // Of the tests of a package, what is built for them alone.
        let of_test = match test {
            Some((tested, _))
                if node.for_test == tested
                    || (path == format!("{tested}.test") && admitted.testmain(node)) =>
            {
                Some(tested.to_string())
            }
            _ if !plain(admitted, node) => return Ok(Err(Fallback::of("retested", id))),
            _ => None,
        };
        if !node.embed_files.is_empty() {
            return Ok(Err(Fallback::of("embeds", id)));
        }
        let directory = node.directory(repo, root, &manifest)?;
        let piece = if directory.is_empty() {
            "."
        } else {
            &directory
        };
        if !crate::vet::nameable(piece) {
            return Ok(Err(Fallback::of("unnamed", id)));
        }
        let main = node.name == "main";
        let mut imports = node.imports.clone();
        // What the linker loads, which the go command adds to what a
        // program is built with (`load.LinkerDeps`), as vet's does; a
        // test main imports it itself.
        if main && of_test.is_none() && !imports.iter().any(|import| import == "runtime") {
            imports.push("runtime".into());
        }
        pending.extend(imports.iter().cloned());
        let testmain = match (&of_test, test) {
            (Some(tested), Some((_, evaluated))) if path == format!("{tested}.test") => {
                match testmain(repo, asked, root, evaluated, node) {
                    Some(source) => Some(source),
                    None => return Ok(Err(Fallback::of("testmain", id))),
                }
            }
            _ => None,
        };
        // The directory's own import path, which the go command trims
        // each package of it to: a test main's too.
        let at = match &of_test {
            Some(tested) if !node.test_copy() => tested.clone(),
            _ => path.clone(),
        };
        let (action, kept, reused) = match &of_test {
            Some(_) => {
                let what = if testmain.is_some() {
                    "testmain"
                } else if path == format!("{tested}_test", tested = node.for_test) {
                    "xtest"
                } else {
                    "test"
                };
                let vetted = asked.vetted.and_then(|vetted| vetted.compiled_tests(&id));
                match vetted {
                    Some((action, kept)) if reuse => (action, kept, true),
                    _ if node.test_copy() => {
                        let Some(copy) = admitted.copy_piece(node, piece) else {
                            return Ok(Err(Fallback::of("unnamed", id)));
                        };
                        let action = format!("{}/{copy}@{}", kinds::COMPILE, build.piece());
                        if action.len() > crate::actions::SHARED_NAME_AT_MOST {
                            return Ok(Err(Fallback::of("unnamed", id)));
                        }
                        (
                            action,
                            format!("{LINKED}/{}/copies/{copy}@.a", build.piece()),
                            false,
                        )
                    }
                    _ => (
                        format!("{}/{piece}@{}-{what}", kinds::COMPILE, build.piece()),
                        format!("{LINKED}/{}/test/{path}@.a", build.piece()),
                        false,
                    ),
                }
            }
            None => match asked.vetted.and_then(|vetted| vetted.compiled(&path)) {
                Some((action, kept)) if reuse => (action, kept, true),
                _ => (
                    format!("{}/{piece}@{}", kinds::COMPILE, build.piece()),
                    format!("{LINKED}/{}/own/{path}@.a", build.piece()),
                    false,
                ),
            },
        };
        build.units.insert(
            id.clone(),
            Unit {
                action,
                kept,
                reused,
                dir: if repo.root().is_empty() {
                    directory.clone()
                } else {
                    node.dir.clone()
                },
                directory,
                path: at,
                // A program's package with its tests is compiled as a
                // library (`load.TestPackagesFor`, `ForceLibrary`).
                as_path: if main && (of_test.is_none() || testmain.is_some()) {
                    "main".into()
                } else {
                    path.clone()
                },
                go_files: node.go_files.clone(),
                generated: admitted.generated(node).compile,
                imports,
                testmain,
            },
        );
    }
    Ok(Ok(()))
}

/// The source of a package's test main, as the go command generated it
/// when its graph's evaluation listed it: the file the listing names, as
/// the evaluation left it for Plan.
fn testmain(
    repo: &Repository,
    asked: &Asked,
    root: &str,
    evaluated: &str,
    node: &Node,
) -> Option<Vec<u8>> {
    let [file] = &node.go_files[..] else {
        return None;
    };
    let at_root = repo.root().trim_end_matches('/');
    let at = if root.is_empty() {
        at_root.to_string()
    } else {
        join(at_root, root)
    };
    let relative = file.strip_prefix(&format!("{at}/"))?;
    if !relative.starts_with(&format!("{}/", crate::graph::EVALUATED)) {
        return None;
    }
    let expanded = crate::graph::expanded(evaluated);
    let evaluated = if crate::graph::left(asked.evaluations, root, &expanded).is_some() {
        &expanded
    } else {
        evaluated
    };
    asked
        .evaluations
        .iter()
        .find(|evaluation| {
            evaluation.root == root && evaluation.action == evaluated && evaluation.path == relative
        })
        .map(|evaluation| evaluation.content.clone())
}

/// Adds to a build the test program of each directory of the module
/// with tests (`tested`, as the module's directories), from the graph
/// `admitted` its evaluation `evaluated` said: each package it is built
/// of, compiled as `go test -c` compiles it, and linked as it links it.
/// Says why not, leaving the build as it was, where the graph lists no
/// tests for a directory, or anything of them cannot be built here.
fn tests(
    repo: &Repository,
    root: &str,
    asked: &Asked,
    admitted: &Admitted,
    evaluated: &str,
    build: &mut Build,
) -> Result<Result<(), Fallback>, Error> {
    let manifest = join(root, "go.mod");
    let before: BTreeSet<String> = build.units.keys().cloned().collect();
    let mut tests = Vec::new();
    let mut outcome = Ok(());
    for directory in asked.tested {
        let found = admitted.graph.nodes.iter().find(|node| {
            admitted.own(node)
                && admitted.testmain(node)
                && node
                    .directory(repo, root, &manifest)
                    .is_ok_and(|within| &within == directory)
        });
        let Some(node) = found else {
            outcome = Err(Fallback::of("untested", directory.clone()));
            break;
        };
        let tested = node.path().trim_end_matches(".test").to_string();
        let Some(name) = crate::programs::test_named(&admitted.module, directory) else {
            outcome = Err(Fallback::of("unnamed", directory.clone()));
            break;
        };
        let pending = vec![node.id.clone()];
        if let Err(fallback) = units(
            repo,
            root,
            asked,
            admitted,
            build,
            pending,
            Some((&tested, evaluated)),
        )? {
            outcome = Err(fallback);
            break;
        }
        let info = match modinfo(asked, admitted, build, &node.id, &node.default_godebug) {
            Ok(info) => info,
            Err(fallback) => {
                outcome = Err(fallback);
                break;
            }
        };
        let out = format!("{LINKED}/{}/tests/{tested}/{name}.test", build.piece());
        tests.push(Program {
            name: directory.clone(),
            path: node.id.clone(),
            godebug: node.default_godebug.clone(),
            info,
            tested: Some((tested, out)),
        });
    }
    if let Err(fallback) = outcome {
        build.units.retain(|id, _| before.contains(id));
        return Ok(Err(fallback));
    }
    build.outside.extend(outside(admitted));
    build.tests = tests;
    Ok(Ok(()))
}

/// What a program says it was built with, as the go command writes it
/// (`setBuildInfo`, and `runtime/debug`'s `BuildInfo.String`), of the
/// module built as its checkout builds it: each main module of the
/// repository's workspace it is built with as it is, `(devel)`, and each
/// fetched one with the sum its lock locks it by.
fn modinfo(
    asked: &Asked,
    admitted: &Admitted,
    build: &Build,
    main: &str,
    godebug: &str,
) -> Result<LinkInfo, Fallback> {
    let mut modules: BTreeMap<String, String> = BTreeMap::new();
    let mut archives = Vec::new();
    let mut seen = BTreeSet::new();
    // cmd/go adds runtime as a linker dependency even for a main with
    // no imports. Follow the graph Go listed for this platform.
    let mut pending = vec!["runtime"];
    if let Some(node) = admitted.node(main) {
        pending.extend(node.imports.iter().map(String::as_str));
    }
    while let Some(id) = pending.pop() {
        if !seen.insert(id) {
            continue;
        }
        let Some(node) = admitted.node(id) else {
            continue;
        };
        pending.extend(node.imports.iter().map(String::as_str));
        if !admitted.own(node) && id != "unsafe" {
            archives.push(id.to_owned());
        }
        let Some(of) = &node.module else {
            continue;
        };
        if of.path == admitted.module || modules.contains_key(&of.path) {
            continue;
        }
        // A main module of the repository's workspace, which the go
        // command of a checkout says it built as it was.
        let line = if of.main {
            format!("dep\t{}\t(devel)\t\n", of.path)
        } else {
            let (path, version) = of
                .replace
                .as_ref()
                .map_or((&of.path, &of.version), |(p, v)| (p, v));
            let sum = asked
                .locked
                .entries
                .iter()
                .find(|entry| &entry.path == path && &entry.version == version)
                .and_then(|entry| {
                    entry.lines.lines().find_map(|line| {
                        let fields: Vec<&str> = line.split_whitespace().collect();
                        (fields.len() == 3 && fields[1] == version).then(|| fields[2].to_string())
                    })
                })
                .ok_or_else(|| Fallback::of("unsummed", format!("{path}@{version}")))?;
            // runtime/debug.BuildInfo.String nests the replacement line
            // inside the original dependency, including its final newline.
            if of.replace.is_some() {
                format!(
                    "dep\t{}\t{}\n=>\t{path}\t{version}\t{sum}\n\n",
                    of.path, of.version
                )
            } else {
                format!("dep\t{path}\t{version}\t{sum}\n")
            }
        };
        modules.insert(of.path.clone(), line);
    }
    let mut info = format!("path\t{main}\nmod\t{}\t(devel)\t\n", admitted.module);
    info.extend(modules.into_values());
    let (_, _, _, (level, value)) = built_as(&build.os, &build.arch).unwrap_or_default();
    let mut settings = vec![
        ("-buildmode", "exe".to_string()),
        ("-compiler", "gc".into()),
    ];
    if build.unoptimized {
        settings.push(("-gcflags", "all=-N -l".into()));
    }
    if !asked.tags.is_empty() {
        settings.push(("-tags", asked.tags.join(",")));
    }
    settings.push(("-trimpath", "true".into()));
    if !godebug.is_empty() {
        settings.push(("DefaultGODEBUG", godebug.to_string()));
    }
    settings.extend([
        ("CGO_ENABLED", "0".to_string()),
        ("GOARCH", build.arch.clone()),
        ("GOOS", build.os.clone()),
        (level, value.to_string()),
    ]);
    for (key, value) in settings {
        let value = if value.contains([' ', '\t', '\r', '\n', '"', '`']) {
            quoted(value.as_bytes())
        } else {
            value
        };
        info.push_str(&format!("build\t{key}={value}\n"));
    }
    archives.sort_unstable();
    Ok(LinkInfo {
        modinfo: info,
        archives,
    })
}

/// What the go command brackets a program's build information by, as
/// the linker is told it (`src/cmd/go/internal/modload`, `infoStart` and
/// `infoEnd`).
const INFO_START: [u8; 16] = [
    0x30, 0x77, 0xaf, 0x0c, 0x92, 0x74, 0x08, 0x02, 0x41, 0xe1, 0xc1, 0x07, 0xe6, 0xd6, 0x18, 0xe6,
];
const INFO_END: [u8; 16] = [
    0xf9, 0x32, 0x43, 0x31, 0x86, 0x18, 0x20, 0x72, 0x00, 0x82, 0x42, 0x10, 0x41, 0x16, 0xd8, 0xf2,
];

/// Bytes as Go's strconv.Quote writes them, of what is ASCII; each other
/// byte as `\x..`, which is how it writes a byte that is no character.
pub(super) fn quoted(bytes: &[u8]) -> String {
    let mut out = String::from("\"");
    for &byte in bytes {
        match byte {
            b'"' => out.push_str("\\\""),
            b'\\' => out.push_str("\\\\"),
            0x07 => out.push_str("\\a"),
            0x08 => out.push_str("\\b"),
            0x0c => out.push_str("\\f"),
            b'\n' => out.push_str("\\n"),
            b'\r' => out.push_str("\\r"),
            b'\t' => out.push_str("\\t"),
            0x0b => out.push_str("\\v"),
            0x20..=0x7e => out.push(byte as char),
            _ => out.push_str(&format!("\\x{byte:02x}")),
        }
    }
    out.push('"');
    out
}

/// What lays out what a build is linked with from outside, over the
/// build cache it is given (the module's layer for its platform and
/// flags): each package it is told (`required`), where the go command
/// compiled it (`go list -export`), by its import path; any it did not
/// compile fails the action, by its import path, with what the go
/// command said of it. A shell's, as `crate::vet`'s, of what every
/// worker's image holds; no line is a pipe.
const LAID_OUT: &str = concat!(
    "set -e\n",
    "export GOCACHE=$HOME/.cache/go-build; mkdir -p \"$GOCACHE\"; date +%s > \"$GOCACHE/trim.txt\"\n",
    "out=$1; shift\n",
    "rm -rf \"$out/pkg\"; mkdir -p \"$out/pkg\"\n",
    "if [ ! -s \"$out/required\" ]; then exit 0; fi\n",
    "xargs sh -c '\"$@\" || [ $? -eq 1 ]' \"$0\" go list -e -export \"$@\" -f '{{if .Export}}{{.ImportPath}} {{.Export}}{{end}}' < \"$out/required\" > \"$out/exported\"\n",
    copy_package!(),
    "while read -r ip file; do copy_package \"$file\" \"$out/pkg/$ip.a\"; done < \"$out/exported\"\n",
    "while read -r ip; do if [ ! -f \"$out/pkg/$ip.a\" ]; then echo \"$0: $ip, which a program of the module is linked with, was not compiled; the go command said:\" >&2; go list -e -export \"$@\" -f '{{.Error}}' \"$ip\" >&2 || true; exit 1; fi; done < \"$out/required\"\n",
    "rm -f \"$out/exported\" \"$GOCACHE/trim.txt\"\n",
);

impl Linked {
    fn whole(&self, path: &str) -> String {
        join(&self.at, path)
    }

    fn archive(build: &Build, id: &str) -> String {
        format!("{LINKED}/{}/pkg/{id}.a", build.piece())
    }

    /// Where what a build's package imports was compiled to, beneath the
    /// module: none of `unsafe`.
    fn kept(build: &Build, id: &str) -> Option<String> {
        if id == "unsafe" {
            return None;
        }
        Some(match build.units.get(id) {
            Some(unit) => exports(&unit.kept),
            None => Self::archive(build, id),
        })
    }

    fn compile(&self, build: &Build, unit: &Unit) -> Action {
        let (_, shared, _, _) = built_as(&build.os, &build.arch).unwrap_or_default();
        let mut flags: Vec<&str> = shared.to_vec();
        if build.unoptimized {
            flags.extend(UNOPTIMIZED);
        }
        let mut importcfg = String::from("# import config\n");
        let mut inputs: Vec<Input> = Vec::new();
        let told_at = format!("{LINKED}/importcfg");
        // A test main is told its source, in a directory of its own, which
        // its positions are trimmed from as the go command trims them
        // from its directory of work.
        let main_at = format!("{LINKED}/{TESTMAIN}");
        let (dir, files) = match &unit.testmain {
            Some(_) => (
                format!("{}/", self.whole(LINKED)),
                vec![self.whole(&main_at)],
            ),
            None => {
                inputs = crate::inputs::package_files(
                    &unit.directory,
                    unit.generated,
                    unit.go_files.iter(),
                );
                (
                    unit.dir.clone(),
                    unit.go_files
                        .iter()
                        .map(|file| join(&unit.dir, file))
                        .collect(),
                )
            }
        };
        for id in &unit.imports {
            if let Some(file) = Self::kept(build, id) {
                let path = id.split(" [").next().unwrap_or(id);
                importcfg.push_str(&format!("packagefile {path}={}\n", self.whole(&file)));
                inputs.push(Input::output(file));
            }
        }
        let arguments = Compiling {
            out: self.whole(&unit.kept),
            dir: &dir,
            path: &unit.path,
            as_path: &unit.as_path,
            lang: &self.lang,
            version: &self.version,
            flags: &flags,
            importcfg: self.whole(&told_at),
            files,
            work: unit.testmain.as_ref().map(|_| self.whole(LINKED)),
        }
        .arguments();
        let mut action = Action::new(&unit.action, tool(arguments, build.platform()))
            .tool("go")
            .inputs(inputs)
            .output(Output::required(&unit.kept))
            .output(Output::required(exports(&unit.kept)))
            .file(told(&told_at, importcfg));
        if let Some(source) = &unit.testmain {
            action = action.file(File {
                path: main_at,
                content: source.clone(),
                ..Default::default()
            });
        }
        action
    }

    /// What links a program, or the test program of a package
    /// (`Program::tested`): of each package of the module it is built
    /// of, what the build compiled, and each from outside.
    fn link(&self, build: &Build, program: &Program, versioned: &[String]) -> Action {
        let (mode, _, extld, _) = built_as(&build.os, &build.arch).unwrap_or_default();
        let tested = program.tested.as_ref().map(|(tested, _)| tested);
        let (name, out) = match (&program.tested, build.worker) {
            (Some((_, out)), _) => (test_link(&program.name), out.clone()),
            (None, true) => (
                format!("{LINK}/{}", program.name),
                format!("{PROGRAMS}{}", program.name),
            ),
            (None, false) => {
                let shipped = format!("{}-{}-{}", program.name, build.os, build.arch);
                (
                    format!("{}/{shipped}", kinds::PACKAGE),
                    format!("{}{shipped}", crate::actions::PACKAGES),
                )
            }
        };
        let mut importcfg = String::new();
        let mut inputs = Vec::new();
        // Each package of the module it is built of, by its import path:
        // of a test program, each built for its tests in place of the
        // package as it is built for none.
        let mut linked: BTreeMap<&str, &Unit> = BTreeMap::new();
        let mut pending = vec![program.path.as_str()];
        while let Some(id) = pending.pop() {
            let Some(unit) = build.units.get(id) else {
                continue;
            };
            let path = id.split(" [").next().unwrap_or(id);
            if linked.insert(path, unit).is_none() {
                pending.extend(unit.imports.iter().map(String::as_str));
            }
        }
        for (path, unit) in &linked {
            importcfg.push_str(&format!("packagefile {path}={}\n", self.whole(&unit.kept)));
            inputs.push(Input::output(&unit.kept));
        }
        for id in &program.info.archives {
            let file = Self::archive(build, id);
            importcfg.push_str(&format!("packagefile {id}={}\n", self.whole(&file)));
            inputs.push(Input::output(file));
        }
        let mut info = INFO_START.to_vec();
        info.extend(program.info.modinfo.as_bytes());
        info.extend(INFO_END);
        importcfg.push_str(&format!("modinfo {}\n", quoted(&info)));
        let told_at = format!("{LINKED}/importcfg.link");
        let mut arguments: Vec<String> = ["sh", "-c", LINKER, "link", "-o", &self.whole(&out)]
            .map(str::to_string)
            .to_vec();
        arguments.extend(["-importcfg".to_string(), self.whole(&told_at)]);
        if !program.godebug.is_empty() {
            arguments.push(format!("-X=runtime.godebugDefault={}", program.godebug));
        }
        arguments.push(format!("-buildmode={mode}"));
        arguments.extend([
            "-buildid".into(),
            frontseat_plugin::placeholders::ACTION_ID.into(),
        ]);
        // What the go command sets of a test program (`testing.testBinary`),
        // and the variables a program's version is linked into.
        let sets: Vec<String> = match tested {
            Some(_) => vec!["testing.testBinary=1".into()],
            None => versioned.to_vec(),
        };
        for set in &sets {
            arguments.extend(["-X".to_string(), set.clone()]);
        }
        arguments.push(format!("-extld={extld}"));
        let main = build.units.get(&program.path).map(|unit| unit.kept.clone());
        arguments.push(self.whole(&main.unwrap_or_default()));
        // The go command links without a GOROOT, under -trimpath, so that
        // none is in the program (`LINKER`).
        let mut action = Action::new(name, tool(arguments, build.platform()))
            .tool("go")
            .inputs(inputs)
            .output(Output::required(out))
            .file(told(&told_at, importcfg));
        if tested.is_none() && !build.worker {
            action = action.package();
        }
        if tested.is_none() && !versioned.is_empty() {
            action = action.versioned();
        }
        action
    }
}

/// Where a test main's source is told, beneath where what links a
/// module apart leaves what it makes: the name the go command gives it.
const TESTMAIN: &str = "_testmain.go";

/// The actions that build a planned module's programs apart: for each
/// build, what lays out what it is linked with from outside, over the
/// layer `layer` gives for it, given what `given` gives it; a compile of
/// each package of the module it is built of that vet's does not compile
/// already; and a link of each program, versioned where `versioned`, the
/// variables the `version` option sets, says any.
pub(super) fn actions(
    repo: &Repository,
    linked: &Linked,
    layer: impl Fn(&Build) -> Option<Input>,
    tags: &[String],
    versioned: &[String],
    given: impl Fn(Action) -> Action,
) -> Vec<Action> {
    let mut actions: Vec<Action> = Vec::new();
    let mut planned = BTreeSet::new();
    for build in &linked.builds {
        // A build for the worker that is a build the module ships is
        // planned once.
        if !planned.insert(build.piece()) {
            for program in &build.programs {
                actions.push(linked.link(build, program, versioned));
            }
            continue;
        }
        for (origin, name) in build.archive_groups() {
            let ids = build
                .outside
                .iter()
                .filter_map(|(id, kind)| (*kind == origin).then_some(id));
            let at = format!("{LINKED}/{}", build.piece());
            let mut arguments: Vec<String> = [
                "sh",
                "-c",
                LAID_OUT,
                &name,
                &linked.whole(&at),
                "-trimpath",
                &format!("-tags={}", tags.join(",")),
            ]
            .map(str::to_string)
            .to_vec();
            if build.unoptimized {
                arguments.push("-gcflags=all=-N -l".into());
            }
            let command = tool(arguments, build.platform())
                .env("GOPROXY", "off")
                .env("GOSUMDB", "off")
                .env("GODEBUG", "goindex=0")
                .env("MISE_GO_SET_GOBIN", "false");
            let mut dependencies = match origin {
                Origin::Standard => {
                    let (_, platform, unoptimized) = build.layer();
                    let std = crate::actions::std_input(repo, platform, unoptimized, tags);
                    Action::new(name, command.env("GOWORK", "off"))
                        .tool("go")
                        .inputs(std)
                }
                Origin::Module => given(Action::new(name, command).tool("go")).inputs(layer(build)),
            };
            let mut required = String::new();
            for id in ids {
                required.push_str(id);
                required.push('\n');
                dependencies = dependencies.output(Output::required(Linked::archive(build, id)));
            }
            actions.push(dependencies.file(told(&format!("{at}/required"), required)));
        }
        for unit in build.units.values() {
            if !unit.reused {
                actions.push(linked.compile(build, unit));
            }
        }
        for program in build.programs.iter().chain(&build.tests) {
            actions.push(linked.link(build, program, versioned));
        }
    }
    actions
}
