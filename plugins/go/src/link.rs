//! The programs of a module admitted to it (`crate::graph`), compiled
//! one package at a time and linked, as the go command builds them
//! (`go install`, `go build`): each package of the module that a program
//! is built of is compiled by the go command's compiler, told what the
//! go command tells it (`cmd/go/internal/work/gc.go`, `gc` and `ld`),
//! and each program is linked of them and of what the go command
//! compiled once of every package from outside (`link-dependencies/…`).
//! An edit to one package compiles it, and what imports it, and links
//! again what it is in; nothing else runs.
//!
//! What is built for the worker, which a run is given, is linked for
//! the platform the worker's evaluation of the module's graph says
//! (`crate::graph::of_the_worker`), as the go command installs it for
//! the worker it runs on, as the profile has it (`link/<name>`); what
//! the module ships, for each platform its entity ships for, as a
//! package's flags have it (`package/<name>-<os>-<arch>`). Each is the
//! program the go command builds of the module under the workspace
//! arranged for it (`plugin.rs`, `arrange`), but its build ID: what the
//! go command says it was built with (`modinfo`, `cmd/go/internal/load`,
//! `setBuildInfo`) is written as the go command writes it there.

use crate::graph::{Admitted, Fallback, Node};
use crate::manifest::{Locked, Module};
use frontseat_plugin::kinds;
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{join, literal, Evaluation};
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

/// The build ID a package is compiled with, and a program linked with:
/// one for all, since what the go command derives its own from is what
/// it alone knows, of the same length as the go command's, so that a
/// program is laid out as its own is.
const COMPILED_ID: &str = "frontseat-go-compile/frontseat-go-compile";
const LINKED_ID: &str =
    "frontseat-go-link-id/frontseat-go-link-id/frontseat-go-link-id/frontseat-go-link-id";

/// The go command's linker, run as the go command runs it: told no
/// GOROOT, which it would write into a program that keeps it (as one
/// built unoptimized does). `go tool link` tells it the GOROOT of the go
/// command that runs it, whatever it was told; so it is started from
/// where the go command keeps its tools, which that go command says.
const LINKER: &str = "exec \"$(go env GOTOOLDIR)/link\" \"$@\"";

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
}

impl Compiling<'_> {
    pub(super) fn arguments(self) -> Vec<String> {
        let mut arguments: Vec<String> = [
            "go",
            "tool",
            "compile",
            "-o",
            &self.out,
            "-trimpath",
            &format!("{}=>{}", self.dir, self.path),
            "-p",
            self.as_path,
            &format!("-lang=go{}", self.lang),
            "-complete",
            "-buildid",
            COMPILED_ID,
            "-goversion",
            self.version,
            AT_ONCE,
        ]
        .map(str::to_string)
        .to_vec();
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

/// What a platform is built as, by the go command's rules for it: the
/// mode it links in, what that adds to every compile, the C linker it
/// names, and the level of its architecture it says it was built for
/// (`cmd/go/internal/work/init.go`, `buildModeInit`; `internal/platform`,
/// `DefaultPIE`; `cmd/go/internal/cfg`, `GetArchEnv`). None of a
/// platform not written here.
fn built_as(
    os: &str,
    arch: &str,
) -> Option<(
    &'static str,
    &'static [&'static str],
    &'static str,
    (&'static str, &'static str),
)> {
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

/// What is built of a module's packages apart, for one platform.
pub(super) struct Build {
    os: String,
    arch: String,
    unoptimized: bool,
    /// Whether it is for the worker, or what the module ships.
    worker: bool,
    /// Each package of the module a program is built of, by import path.
    units: BTreeMap<String, Unit>,
    /// Each package from outside the module the programs may be linked
    /// with: every one the listing names but the module's own.
    outside: BTreeSet<String>,
    programs: Vec<Program>,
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
    main: bool,
    go_files: Vec<String>,
    imports: Vec<String>,
}

struct Program {
    name: String,
    path: String,
    godebug: String,
    modinfo: String,
}

impl Build {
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
    /// `compile-dependencies`: `-linux-amd64`, `-unoptimized-linux-arm64`.
    pub(super) fn layer(&self) -> (String, (&str, &str), bool) {
        let unoptimized = if self.unoptimized { "-unoptimized" } else { "" };
        (
            format!("{unoptimized}-{}-{}", self.os, self.arch),
            self.platform(),
            self.unoptimized,
        )
    }

    fn dependencies(&self) -> String {
        format!("{LINK_DEPENDENCIES}/{}", self.piece())
    }
}

/// How a module's programs are built apart: planned from its graphs.
pub(super) struct Linked {
    at: String,
    version: String,
    lang: String,
    pub(super) builds: Vec<Build>,
}

impl Linked {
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
}

/// What a module's programs are planned of.
pub(super) struct Asked<'a> {
    pub(super) module: &'a Module,
    pub(super) locked: &'a Locked,
    pub(super) evaluations: &'a [Evaluation],
    pub(super) vetted: Option<&'a crate::vet::Planned>,
    /// The programs offered for the worker, by name and directory.
    pub(super) programs: &'a [(String, String)],
    /// The programs shipped for each platform.
    pub(super) shipped: &'a [crate::actions::Shipped],
    pub(super) tags: &'a [String],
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
    if asked.vetted.is_none() {
        return Ok(Err(Fallback::of("unvetted", manifest)));
    }
    if crate::graph::workspace_of(repo, root)?.is_none() {
        return Ok(Err(Fallback::of("unworked", manifest)));
    }
    let Ok(pinned) = repo.pinned("go", &manifest) else {
        return Ok(Err(Fallback::of("unpinned", manifest)));
    };
    let unoptimized = repo.profile()? != Profile::Production;
    let mut builds = Vec::new();
    let mut lang = String::new();
    let mut wanted: Vec<(String, &[(String, String)], bool, bool)> = vec![(
        crate::graph::of_the_worker(),
        asked.programs,
        unoptimized,
        true,
    )];
    for shipped in asked.shipped.iter().filter(|s| !s.programs.is_empty()) {
        wanted.push((
            crate::graph::evaluation(&shipped.os, &shipped.arch),
            &shipped.programs,
            false,
            false,
        ));
    }
    for (name, programs, unoptimized, worker) in wanted {
        let admitted =
            match crate::graph::admit_of(repo, root, asked.module, asked.evaluations, &name)? {
                Ok(admitted) => admitted,
                Err(fallback) => return Ok(Err(fallback)),
            };
        let Some((os, arch)) = admitted.graph.platform.split_once('/') else {
            return Ok(Err(Fallback::of("no-package", name)));
        };
        // The worker's platform is one whose standard library is
        // compiled for it, as the profile has it: a worker's, or one the
        // module ships for.
        let declared = crate::listed::WORKERS.contains(&(os, arch))
            || asked.shipped.iter().any(|s| s.os == os && s.arch == arch);
        if built_as(os, arch).is_none() || !declared {
            return Ok(Err(Fallback::of(
                "platform",
                admitted.graph.platform.clone(),
            )));
        }
        lang = admitted
            .go_version
            .split('.')
            .take(2)
            .collect::<Vec<_>>()
            .join(".");
        let build = Build {
            os: os.to_string(),
            arch: arch.to_string(),
            unoptimized,
            worker,
            units: BTreeMap::new(),
            outside: BTreeSet::new(),
            programs: Vec::new(),
        };
        match building(repo, root, asked, &admitted, programs, build)? {
            Ok(build) => builds.push(build),
            Err(fallback) => return Ok(Err(fallback)),
        }
    }
    let at_root = repo.root().trim_end_matches('/');
    Ok(Ok(Linked {
        at: if root.is_empty() {
            at_root.to_string()
        } else {
            join(at_root, root)
        },
        version: format!("go{pinned}"),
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
    let built = |node: &&Node| {
        admitted.own(node) && node.for_test.is_empty() && !node.path().ends_with(".test")
    };
    let own: BTreeMap<&str, &Node> = admitted
        .graph
        .nodes
        .iter()
        .filter(built)
        .map(|node| (node.path(), node))
        .collect();
    let mut pending = Vec::new();
    for (name, directory) in programs {
        let found = own.values().find(|node| {
            node.name == "main"
                && crate::listed::within(repo, root, &manifest, &node.dir, "graph")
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
            path: node.path().to_string(),
            godebug: node.default_godebug.clone(),
            modinfo: String::new(),
        });
        pending.push(node.path().to_string());
    }
    let reuse = !build.unoptimized && build.platform() == crate::graph::APART;
    while let Some(path) = pending.pop() {
        if build.units.contains_key(&path) {
            continue;
        }
        let Some(node) = own.get(path.as_str()) else {
            continue;
        };
        if !node.embed_files.is_empty() {
            return Ok(Err(Fallback::of("embeds", path)));
        }
        let directory = crate::listed::within(repo, root, &manifest, &node.dir, "graph")?;
        let piece = if directory.is_empty() {
            "."
        } else {
            &directory
        };
        if !crate::vet::nameable(piece) {
            return Ok(Err(Fallback::of("unnamed", path)));
        }
        let main = node.name == "main";
        let mut imports = node.imports.clone();
        // What the linker loads, which the go command adds to what a
        // program is built with (`load.LinkerDeps`), as vet's does.
        if main && !imports.iter().any(|import| import == "runtime") {
            imports.push("runtime".into());
        }
        pending.extend(
            imports
                .iter()
                .filter(|i| own.contains_key(i.as_str()))
                .cloned(),
        );
        let vetted = asked.vetted.and_then(|vetted| vetted.compiled(&path));
        let (action, kept, reused) = match vetted {
            Some((action, kept)) if reuse => (action, kept, true),
            _ => (
                format!("{}/{piece}@{}", kinds::COMPILE, build.piece()),
                format!("{LINKED}/{}/own/{path}.a", build.piece()),
                false,
            ),
        };
        build.units.insert(
            path.clone(),
            Unit {
                action,
                kept,
                reused,
                directory,
                dir: node.dir.clone(),
                main,
                go_files: node.go_files.clone(),
                imports,
            },
        );
    }
    build.outside = admitted
        .graph
        .nodes
        .iter()
        .filter(|node| !admitted.own(node) && node.for_test.is_empty() && node.id != "unsafe")
        .map(|node| node.id.clone())
        .collect();
    let mut infos = Vec::new();
    for program in &build.programs {
        match modinfo(asked, admitted, &build, &program.path, &program.godebug) {
            Ok(info) => infos.push(info),
            Err(fallback) => return Ok(Err(fallback)),
        }
    }
    for (program, info) in build.programs.iter_mut().zip(infos) {
        program.modinfo = info;
    }
    Ok(Ok(build))
}

/// What a program says it was built with, as the go command writes it
/// (`setBuildInfo`, and `runtime/debug`'s `BuildInfo.String`), of the
/// module built under the workspace arranged for it: each module of the
/// workspace it is built with replaced by where it is handed, and each
/// fetched one with the sum the module's go.sum locks it by.
fn modinfo(
    asked: &Asked,
    admitted: &Admitted,
    build: &Build,
    main: &str,
    godebug: &str,
) -> Result<String, Fallback> {
    let mut modules: BTreeMap<String, String> = BTreeMap::new();
    let mut seen = BTreeSet::new();
    let mut pending: Vec<String> = admitted
        .node(main)
        .map(|node| node.imports.clone())
        .unwrap_or_default();
    while let Some(id) = pending.pop() {
        if !seen.insert(id.clone()) {
            continue;
        }
        let Some(node) = admitted.node(&id) else {
            continue;
        };
        pending.extend(node.imports.iter().cloned());
        let Some(of) = &node.module else {
            continue;
        };
        if of.path == admitted.module || modules.contains_key(&of.path) {
            continue;
        }
        let line = if of.main {
            let version = asked
                .module
                .requires
                .iter()
                .find(|required| required.path == of.path)
                .map(|required| required.version.clone())
                .ok_or_else(|| Fallback::of("unrequired", of.path.clone()))?;
            format!(
                "dep\t{}\t{version}\n=>\t./{}/{}\t(devel)\t\n\n",
                of.path,
                crate::actions::HANDED_AT,
                of.path
            )
        } else {
            let sum = asked
                .locked
                .entries
                .iter()
                .find(|entry| entry.path == of.path && entry.version == of.version)
                .and_then(|entry| {
                    entry.lines.lines().find_map(|line| {
                        let fields: Vec<&str> = line.split_whitespace().collect();
                        (fields.len() == 3 && fields[1] == of.version)
                            .then(|| fields[2].to_string())
                    })
                })
                .ok_or_else(|| Fallback::of("unsummed", format!("{}@{}", of.path, of.version)))?;
            format!("dep\t{}\t{}\t{sum}\n", of.path, of.version)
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
    Ok(info)
}

/// What the go command brackets a program's build information by, as
/// the linker is told it (`cmd/go/internal/modload`, `infoStart` and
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
    "xargs sh -c '\"$@\" || [ $? -eq 1 ]' \"$0\" go list -e -export \"$@\" -f '{{if .Export}}{{.ImportPath}} {{.Export}}{{end}}' < \"$out/required\" > \"$out/exported\"\n",
    "while read -r ip file; do mkdir -p \"$(dirname \"$out/pkg/$ip\")\"; cp \"$file\" \"$out/pkg/$ip.a\"; done < \"$out/exported\"\n",
    "while read -r ip; do if [ ! -f \"$out/pkg/$ip.a\" ]; then echo \"$0: $ip, which a program of the module is linked with, was not compiled; the go command said:\" >&2; go list -e -export \"$@\" -f '{{.Error}}' \"$ip\" >&2 || true; exit 1; fi; done < \"$out/required\"\n",
    "rm -f \"$out/exported\" \"$GOCACHE/trim.txt\"\n",
);

impl Linked {
    fn whole(&self, path: &str) -> String {
        join(&self.at, path)
    }

    /// Where what a build's package imports was compiled to, beneath the
    /// module: none of `unsafe`.
    fn kept(build: &Build, id: &str) -> Option<String> {
        if id == "unsafe" {
            return None;
        }
        Some(match build.units.get(id) {
            Some(unit) => unit.kept.clone(),
            None => format!("{LINKED}/{}/pkg/{id}.a", build.piece()),
        })
    }

    fn compile(&self, build: &Build, path: &str, unit: &Unit) -> Action {
        let (_, shared, _, _) = built_as(&build.os, &build.arch).unwrap_or_default();
        let mut flags: Vec<&str> = shared.to_vec();
        if build.unoptimized {
            flags.extend(UNOPTIMIZED);
        }
        let mut importcfg = String::from("# import config\n");
        let mut inputs: Vec<Input> = unit
            .go_files
            .iter()
            .map(|file| Input::source(literal(&join(&unit.directory, file))))
            .collect();
        for id in &unit.imports {
            if let Some(file) = Self::kept(build, id) {
                importcfg.push_str(&format!("packagefile {id}={}\n", self.whole(&file)));
            }
            if let Some(imported) = build.units.get(id) {
                inputs.push(Input::output(&imported.action));
            }
        }
        inputs.push(Input::output(build.dependencies()));
        let told_at = format!("{LINKED}/importcfg");
        let arguments = Compiling {
            out: self.whole(&unit.kept),
            dir: &unit.dir,
            path,
            as_path: if unit.main { "main" } else { path },
            lang: &self.lang,
            version: &self.version,
            flags: &flags,
            importcfg: self.whole(&told_at),
            files: unit
                .go_files
                .iter()
                .map(|file| join(&unit.dir, file))
                .collect(),
        }
        .arguments();
        Action::new(&unit.action, tool(arguments, build.platform()))
            .tool("go")
            .inputs(inputs)
            .output(Output::required(&unit.kept))
            .file(told(&told_at, importcfg))
    }

    fn link(&self, build: &Build, program: &Program, versioned: &[String]) -> Action {
        let (mode, _, extld, _) = built_as(&build.os, &build.arch).unwrap_or_default();
        let (name, out) = if build.worker {
            (
                format!("{LINK}/{}", program.name),
                format!("{PROGRAMS}{}", program.name),
            )
        } else {
            let shipped = format!("{}-{}-{}", program.name, build.os, build.arch);
            (
                format!("{}/{shipped}", kinds::PACKAGE),
                format!("{}{shipped}", crate::actions::PACKAGES),
            )
        };
        let mut importcfg = String::new();
        let mut inputs = vec![Input::output(build.dependencies())];
        for (path, unit) in &build.units {
            importcfg.push_str(&format!("packagefile {path}={}\n", self.whole(&unit.kept)));
            inputs.push(Input::output(&unit.action));
        }
        for id in &build.outside {
            if let Some(file) = Self::kept(build, id) {
                importcfg.push_str(&format!("packagefile {id}={}\n", self.whole(&file)));
            }
        }
        let mut info = INFO_START.to_vec();
        info.extend(program.modinfo.as_bytes());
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
        arguments.push(format!("-buildid={LINKED_ID}"));
        for set in versioned {
            arguments.extend(["-X".to_string(), set.clone()]);
        }
        arguments.push(format!("-extld={extld}"));
        let main = build.units.get(&program.path).map(|unit| unit.kept.clone());
        arguments.push(self.whole(&main.unwrap_or_default()));
        // The go command links without a GOROOT, under -trimpath, so that
        // none is in the program (`LINKER`).
        let mut action = Action::new(name, tool(arguments, build.platform()).env("GOROOT", ""))
            .tool("go")
            .inputs(inputs)
            .output(Output::required(out))
            .file(told(&told_at, importcfg));
        if !build.worker {
            action = action.package();
        }
        if !versioned.is_empty() {
            action = action.versioned();
        }
        action
    }
}

/// The actions that build a planned module's programs apart: for each
/// build, what lays out what it is linked with from outside, over the
/// layer `layer` gives for it, given what `given` gives it; a compile of
/// each package of the module it is built of that vet's does not compile
/// already; and a link of each program, versioned where `versioned`, the
/// variables the `version` option sets, says any.
pub(super) fn actions(
    linked: &Linked,
    layer: impl Fn(&Build) -> Input,
    tags: &[String],
    versioned: &[String],
    given: impl Fn(Action) -> Action,
) -> Vec<Action> {
    let mut actions: Vec<Action> = Vec::new();
    for build in &linked.builds {
        // A build for the worker that is a build the module ships is
        // planned once.
        if actions
            .iter()
            .any(|action| action.name == build.dependencies())
        {
            for program in &build.programs {
                actions.push(linked.link(build, program, versioned));
            }
            continue;
        }
        let mut required: Vec<&str> = build.outside.iter().map(String::as_str).collect();
        required.sort_unstable();
        let mut required = required.join("\n");
        required.push('\n');
        let at = format!("{LINKED}/{}", build.piece());
        let mut arguments: Vec<String> = [
            "sh",
            "-c",
            LAID_OUT,
            &build.dependencies(),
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
        actions.push(
            given(Action::new(build.dependencies(), command).tool("go"))
                .inputs([layer(build)])
                .output(Output::required(format!("{at}/pkg/")))
                .file(told(&format!("{at}/required"), required)),
        );
        for (path, unit) in &build.units {
            if !unit.reused {
                actions.push(linked.compile(build, path, unit));
            }
        }
        for program in &build.programs {
            actions.push(linked.link(build, program, versioned));
        }
    }
    actions
}
