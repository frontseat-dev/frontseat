//! Vet, one package at a time, as the go command vets a module
//! (`go vet`), of a module admitted to it (`crate::graph`): what vet
//! learns of every package the module's packages import from outside is
//! learnt once, for as long as what they are is the same
//! (`vet-dependencies`), and each package of the module is then compiled
//! for what imports it to read (`compile/<dir>`), vet learns what it
//! says of itself (`vet-facts/<dir>`) and vet checks it
//! (`lint/<dir>`), each told the configuration the go command writes for
//! vet ([`config`], `src/cmd/go/internal/work/exec.go`, `buildVetConfig`).
//! An edit to one package runs those of it, and of what imports it, and
//! nothing of the rest.
//!
//! The go command vets a package that has tests of its own with them
//! (`p [p.test]`), and its external tests as a package of their own
//! (`p_test`), so each is checked so: `lint/<dir>`, and
//! `lint/<dir>@xtest`; what the external tests import of the package is
//! that package with its tests, compiled and learnt apart
//! (`compile/<dir>@test`, `vet-facts/<dir>@test`).

use crate::graph::{Admitted, Fallback, Node};
use frontseat_plugin::kinds;
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::join;
use std::collections::BTreeMap;

/// Where what vets a module apart leaves what it makes, beneath the
/// module: a directory the go command passes by, its name beginning
/// with an underscore. Beneath it: `pkg/<import path>.a` and `.vetx`,
/// what was compiled and learnt of each package from outside; `own/` the
/// same of each package of the module, and `test/` of each with its
/// tests.
const VETTED: &str = "_vet";

/// The action that compiles and vets, once, what the module's packages
/// import from outside, and what it leaves.
pub(super) const VET_DEPENDENCIES: &str = "vet-dependencies";
const FROM_OUTSIDE: &str = "_vet/pkg/";

fn outside_file(id: &str, suffix: &str) -> String {
    format!("{FROM_OUTSIDE}{id}.{suffix}")
}

/// What `vet-dependencies` is told: the import path of each package it
/// is to leave, a line each, sorted.
const REQUIRED: &str = "_vet/required";

/// The configuration and the import configuration an action is told.
const CONFIG: &str = "_vet/vet.cfg";
const IMPORTS: &str = "_vet/importcfg";

/// Compiles and vets, over the build cache it is given (the module's
/// layers of what it is built with, for the platform vet is for), each
/// package the module's packages import from outside, and leaves, of
/// each it is told (`REQUIRED`), what the compiler made of it and what
/// vet learnt of it, by its import path: what the go command made and
/// learnt, and nothing written again here. It runs where the module is,
/// under the workspace arranged for it, as the module's actions do, and
/// reads no file of the module but its go.mod and go.sum, so that an
/// edit to the module that changes nothing it imports from outside runs
/// none of it. A shell's, since an action is one command, of what every
/// worker's image holds; no line is a pipe. Each line, by its number:
///
/// 1. any step that fails ends the action, failed;
/// 2. to 4. the cache it is given, where the go command of this shell is
///    told it is, and told that it trimmed it just now (as the layers
///    are, `crate::actions`);
/// 5. the build tags, which it is given before the command;
/// 6. and 7. a package of the module of its own, which imports each
///    package it is told, and where the go command keeps what it ran;
/// 8. and 9. the package;
/// 10. where each package told was compiled, as the go command says
///     (`go list -export`), by as many go commands as the names need; one
///     that ends with 1 is passed by, and what it did not say is missing
///     below;
/// 11. vet run over the package of its own, which vets each package it
///     imports for its facts alone, as the go command vets what a package
///     it vets imports, and keeps what it ran (`-work`): each package's
///     configuration and what vet learnt of it, side by side. One that
///     ends with 1 is passed by, as above;
/// 12. to 15. of each configuration, the package it is of, and the
///     directory it is in, for each package told;
/// 16. and 17. what vet learnt, and what the compiler made, of each,
///     left by its import path;
/// 18. each package told whose either is missing fails the action, by
///     its import path, with what the go command said;
/// 19. what was kept is no more.
const LEARNT: &str = concat!(
    "set -e\n",
    "cache=$HOME/.cache/go-build\n",
    "mkdir -p \"$cache\"; export GOCACHE=\"$cache\"\n",
    "date +%s > \"$cache/trim.txt\"\n",
    "tags=$1; shift\n",
    "v=_vet/vetted; w=$HOME/vetwork\n",
    "rm -rf \"$v\" \"$w\" _vet/pkg; mkdir -p \"$v\" \"$w\" _vet/pkg\n",
    "printf 'package vetted\\n' > \"$v/vetted.go\"\n",
    "sed 's/.*/import _ \"&\"/' _vet/required >> \"$v/vetted.go\"\n",
    "xargs sh -c '\"$@\" || [ $? -eq 1 ]' \"$0\" go list -e -export -trimpath \"$tags\" -f '{{if .Export}}{{.ImportPath}} {{.Export}}{{end}}' < _vet/required > _vet/exported\n",
    "GOTMPDIR=$w go vet -work -trimpath \"$tags\" ./_vet/vetted 2> _vet/vetted.log || [ $? -eq 1 ]\n",
    "work=$(sed -n 's/^WORK=//p' _vet/vetted.log)\n",
    "if [ -n \"$work\" ]; then find \"$work\" -name vet.cfg -exec grep -H '^\t\"ImportPath\": ' {} + > _vet/index || [ $? -eq 1 ]; else : > _vet/index; fi\n",
    "sed -n 's|^\\(.*\\)/vet\\.cfg:\t\"ImportPath\": \"\\(.*\\)\",$|\t\\2\t\\1|p' _vet/index > _vet/indexed\n",
    "sed 's/.*/\t&\t/' _vet/required > _vet/patterns; grep -F -f _vet/patterns _vet/indexed > _vet/chosen || [ $? -eq 1 ]\n",
    copy_package!(),
    "while read -r ip dir; do if [ -f \"$dir/vet.out\" ]; then copy_package \"$dir/vet.out\" \"_vet/pkg/$ip.vetx\"; fi; done < _vet/chosen\n",
    "while read -r ip file; do if [ -n \"$ip\" ]; then copy_package \"$file\" \"_vet/pkg/$ip.a\"; fi; done < _vet/exported\n",
    "while read -r ip; do if [ ! -f \"_vet/pkg/$ip.a\" ] || [ ! -f \"_vet/pkg/$ip.vetx\" ]; then echo \"$0: $ip, which a package of the module imports, was not compiled and vetted apart; the go command said:\" >&2; cat _vet/vetted.log >&2; exit 1; fi; done < _vet/required\n",
    "rm -rf \"$v\" \"$w\" _vet/exported _vet/index _vet/indexed _vet/patterns _vet/chosen _vet/vetted.log \"$cache/trim.txt\"\n",
);

/// What is vetted of each package of a module apart: planned from its
/// graph, before any action of it is made.
pub(super) struct Planned {
    platform: (String, String),
    /// The module's directory where every action runs, whole.
    at: String,
    /// The go command's version, as it says it.
    version: String,
    /// The language version the module's go.mod says, as the compiler
    /// is told it: 1.24.
    lang: String,
    module: String,
    go_version: String,
    /// Every package of the module that is compiled and learnt for what
    /// imports it, and every one that is checked, by the listing's id.
    units: BTreeMap<String, Unit>,
    /// What each package from outside that one of those imports is: of
    /// the standard library, or not.
    outside: BTreeMap<String, bool>,
}

/// One package of the module as it is vetted.
struct Unit {
    /// Its directory within the module, as a piece of a name: `.` for
    /// the module's own.
    piece: String,
    /// Its directory within the module, as the repository names it
    /// beneath the module.
    directory: String,
    /// Its directory, whole, as the go command names it.
    dir: String,
    path: String,
    /// Whether it is the package with its tests, `p [p.test]`.
    tested: bool,
    /// Whether it is the package of external tests.
    external: bool,
    /// A dependency copied for the tests of another package.
    test_copy: bool,
    main: bool,
    go_files: Vec<String>,
    generated: crate::graph::Generated,
    ignored: Vec<String>,
    /// Each import, in order: as the source writes it and the package it
    /// is, by the listing's id.
    imports: Vec<(String, String)>,
    /// Whether what imports it reads what it is compiled to and learnt.
    imported: bool,
    /// Whether it is checked.
    checked: bool,
}

impl Unit {
    /// Where what it is compiled to, and what vet learns of it, are
    /// left: beneath `test/` for the package with its tests.
    fn kept(&self, suffix: &str) -> String {
        if self.test_copy {
            return format!("{VETTED}/copies/{}@.{suffix}", self.piece);
        }
        let beneath = if self.tested { "test" } else { "own" };
        format!("{VETTED}/{beneath}/{}@.{suffix}", self.path)
    }

    fn named(&self, kind: &str) -> String {
        match (self.tested, self.external) {
            // What checks the package with its tests is the package's.
            (true, _) if kind == VET => format!("{kind}/{}", self.piece),
            (true, _) => format!("{kind}/{}@test", self.piece),
            (_, true) => format!("{kind}/{}@xtest", self.piece),
            _ => format!("{kind}/{}", self.piece),
        }
    }
}

/// The characters of a piece of an action's name, but `@`, which says
/// a package with its tests.
pub(super) fn nameable(piece: &str) -> bool {
    !piece.is_empty()
        && piece
            .chars()
            .all(|c| c.is_ascii_alphanumeric() || "._~+/-".contains(c))
}

/// Whether a module is vetted apart, and how: planned where it is
/// admitted (`crate::graph::admit`) and can be planned; or why not.
pub(super) fn apart(
    repo: &Repository,
    root: &str,
    module: &crate::manifest::Module,
    graphs: &crate::graph::Graphs,
) -> Result<Result<Planned, Fallback>, Error> {
    // The vet configuration requires absolute file names at execution.
    if repo.root().is_empty() {
        return Ok(Err(Fallback::of("dynamic-root", root)));
    }
    match crate::graph::admit(repo, root, module, graphs)? {
        Ok(admitted) => plan(repo, root, &admitted),
        Err(fallback) => Ok(Err(fallback)),
    }
}

/// Plans what is vetted of each package of an admitted module apart, or
/// says why it cannot be yet: a package compiled for what imports it
/// that embeds files, whose embedding is not written here yet; one whose
/// directory no action can be named for.
pub(super) fn plan(
    repo: &Repository,
    root: &str,
    admitted: &Admitted,
) -> Result<Result<Planned, Fallback>, Error> {
    let manifest = join(root, "go.mod");
    let at_root = repo.root().trim_end_matches('/');
    let at = if root.is_empty() {
        at_root.to_string()
    } else {
        join(at_root, root)
    };
    let own: Vec<&Node> = admitted
        .graph
        .nodes
        .iter()
        .filter(|node| admitted.own(node))
        .collect();
    let has = |id: &str| own.iter().any(|node| node.id == id);
    let mut units: BTreeMap<String, Unit> = BTreeMap::new();
    for node in &own {
        let path = node.path().to_string();
        let tested = node.for_test == path;
        let external = !node.for_test.is_empty() && path == format!("{}_test", node.for_test);
        // The test main of a package's tests, which nothing vets: named
        // for the package, and said to be built for no tests.
        let main_of_tests = node.name == "main"
            && path.strip_suffix(".test").is_some_and(|tested| {
                has(&format!("{tested} [{tested}.test]"))
                    || has(&format!("{tested}_test [{tested}.test]"))
            });
        if main_of_tests {
            continue;
        }
        let directory = node.directory(repo, root, &manifest)?;
        let piece = if directory.is_empty() {
            ".".to_string()
        } else {
            directory.clone()
        };
        if !nameable(&piece)
            || piece == "std"
            || piece.starts_with("std-")
            || piece.starts_with("std+")
        {
            return Ok(Err(Fallback {
                reason: "unnamed",
                what: node.id.clone(),
            }));
        }
        let test_copy = node.test_copy();
        let piece = if test_copy {
            let Some(copy) = admitted.copy_piece(node, &piece) else {
                return Ok(Err(Fallback {
                    reason: "unnamed",
                    what: node.id.clone(),
                }));
            };
            copy
        } else {
            piece
        };
        // The package is checked with its tests where it has any of its
        // own, and the external tests as a package of their own.
        let checked = if test_copy {
            false
        } else if external || tested {
            true
        } else {
            !has(&format!("{path} [{path}.test]")) && !node.go_files.is_empty()
        };
        let mapped: BTreeMap<&str, &str> = node
            .import_map
            .iter()
            .map(|(from, to)| (to.as_str(), from.as_str()))
            .collect();
        let mut imports: Vec<(String, String)> = node
            .imports
            .iter()
            .map(|id| {
                let raw = mapped.get(id.as_str()).copied().unwrap_or(id.as_str());
                (raw.to_string(), id.clone())
            })
            .collect();
        // A program imports what the linker loads as well, which the go
        // command adds to what it builds it with (`load.LinkerDeps`): the
        // runtime, of a program built without cgo, for no race and no
        // coverage. A package with its tests is no program.
        if node.name == "main" && !tested && !imports.iter().any(|(_, id)| id == "runtime") {
            imports.push(("runtime".into(), "runtime".into()));
        }
        units.insert(
            node.id.clone(),
            Unit {
                piece,
                directory,
                dir: node.dir.clone(),
                path,
                tested,
                external,
                test_copy,
                main: node.name == "main",
                go_files: node.go_files.clone(),
                generated: admitted.generated(node),
                ignored: node.ignored.clone(),
                imports,
                imported: false,
                checked,
            },
        );
    }
    // What is compiled and learnt for what imports it: each package of
    // the module a checked one imports, and each such one imports.
    let mut pending: Vec<String> = units
        .values()
        .filter(|unit| unit.checked)
        .flat_map(|unit| unit.imports.iter().map(|(_, id)| id.clone()))
        .collect();
    while let Some(id) = pending.pop() {
        let Some(unit) = units.get_mut(&id) else {
            continue;
        };
        if unit.imported {
            continue;
        }
        unit.imported = true;
        pending.extend(unit.imports.iter().map(|(_, id)| id.clone()));
    }
    // A package compiled for what imports it is compiled with what it
    // embeds, which is not written here yet.
    for (id, unit) in &units {
        if unit.imported
            && admitted
                .node(id)
                .is_some_and(|node| !node.embed_files.is_empty())
        {
            return Ok(Err(Fallback {
                reason: "embeds",
                what: id.clone(),
            }));
        }
    }
    units.retain(|_, unit| unit.imported || unit.checked);
    let mut outside = BTreeMap::new();
    for unit in units.values() {
        for (_, id) in &unit.imports {
            if units.contains_key(id) || has(id) {
                continue;
            }
            let standard = admitted.node(id).is_some_and(|node| node.standard);
            outside.insert(id.clone(), standard);
        }
    }
    // The go command's own version, which it tells the compiler, as the
    // graph's evaluation said it.
    let (os, arch) = crate::graph::vet_platform(repo);
    Ok(Ok(Planned {
        platform: (os.into(), arch.into()),
        at,
        version: admitted.version.clone(),
        lang: admitted.lang(),
        module: admitted.module.clone(),
        go_version: admitted.go_version.clone(),
        units,
        outside,
    }))
}

/// A string as Go's encoding/json writes one, HTML's characters escaped
/// as it escapes them, as the go command writes vet's configuration.
fn quoted(text: &str) -> String {
    let mut out = String::with_capacity(text.len() + 2);
    out.push('"');
    for c in text.chars() {
        match c {
            '"' => out.push_str("\\\""),
            '\\' => out.push_str("\\\\"),
            '\n' => out.push_str("\\n"),
            '\r' => out.push_str("\\r"),
            '\t' => out.push_str("\\t"),
            '<' | '>' | '&' | '\u{2028}' | '\u{2029}' => {
                out.push_str(&format!("\\u{:04x}", c as u32));
            }
            c if (c as u32) < 0x20 => out.push_str(&format!("\\u{:04x}", c as u32)),
            c => out.push(c),
        }
    }
    out.push('"');
    out
}

/// A list of strings as `json.MarshalIndent(v, "", "\t")` writes one
/// at the first depth: `[]` where it is empty.
fn list(items: &[String]) -> String {
    if items.is_empty() {
        return "[]".into();
    }
    let lines: Vec<String> = items
        .iter()
        .map(|item| format!("\t\t{}", quoted(item)))
        .collect();
    format!("[\n{}\n\t]", lines.join(",\n"))
}

/// A map of strings, by its keys in order, as the same writes one.
fn map(items: &BTreeMap<String, String>, raw: bool) -> String {
    if items.is_empty() {
        return "{}".into();
    }
    let lines: Vec<String> = items
        .iter()
        .map(|(key, value)| {
            let value = if raw { value.clone() } else { quoted(value) };
            format!("\t\t{}: {value}", quoted(key))
        })
        .collect();
    format!("{{\n{}\n\t}}", lines.join(",\n"))
}

impl Planned {
    /// The action that compiles a package of the module for what imports
    /// it, by its import path, and where it leaves what it made, beneath
    /// the module: the compile the go command makes of it for the
    /// platform vet is for.
    pub(super) fn compiled(&self, path: &str) -> Option<(String, String)> {
        let unit = self.units.get(path)?;
        (unit.imported && !unit.tested && !unit.external)
            .then(|| (unit.named(kinds::COMPILE), unit.kept("a")))
    }

    /// The action that compiles a package of the module with its tests
    /// for its external tests, by the listing's id, and where it leaves
    /// what it made: the compile `go test -c` makes of it for the
    /// platform vet is for.
    pub(super) fn compiled_tests(&self, id: &str) -> Option<(String, String)> {
        let unit = self.units.get(id)?;
        (unit.imported && (unit.tested || unit.test_copy))
            .then(|| (unit.named(kinds::COMPILE), unit.kept("a")))
    }

    /// A path beneath the module, whole.
    fn whole(&self, path: &str) -> String {
        join(&self.at, path)
    }

    /// Where what a package imported is compiled to, or what vet learnt
    /// of it, is: of the module's, as its unit keeps it; of one from
    /// outside, as `vet-dependencies` leaves it. None of `unsafe`, which
    /// nothing compiles.
    fn kept(&self, id: &str, suffix: &str) -> Option<String> {
        if id == "unsafe" {
            return None;
        }
        Some(match self.units.get(id) {
            Some(unit) => self.whole(&unit.kept(suffix)),
            // Outside packages come from go list -export as combined archives.
            None => self.whole(&outside_file(id, if suffix == "x" { "a" } else { suffix })),
        })
    }

    /// The configuration the go command writes for vet of a package
    /// (`src/cmd/go/internal/work/exec.go`, `buildVetConfig` and `vet`),
    /// field by field, in its order: vet that learns the package's facts
    /// alone and leaves them, or that checks it.
    fn config(&self, unit: &Unit, facts: bool) -> String {
        let at_dir = |files: &[String]| -> Vec<String> {
            files.iter().map(|file| join(&unit.dir, file)).collect()
        };
        let mut import_map = BTreeMap::new();
        let mut package_file = BTreeMap::new();
        let mut standard = BTreeMap::new();
        let mut package_vetx = BTreeMap::new();
        for (raw, id) in &unit.imports {
            let path = id.split(" [").next().unwrap_or(id).to_string();
            import_map.insert(raw.clone(), path.clone());
            if let Some(file) = self.kept(id, "x") {
                package_file.insert(path.clone(), file);
            }
            if let Some(file) = self.kept(id, "vetx") {
                package_vetx.insert(path.clone(), file);
            }
            if self.outside.get(id).copied().unwrap_or(false) {
                standard.insert(path, "true".to_string());
            }
        }
        let vetx = if facts {
            self.whole(&unit.kept("vetx"))
        } else {
            self.whole("_vet/vet.out")
        };
        let module = format!(
            concat!(
                "{{\n\t\t\"Path\": {},\n\t\t\"Version\": \"\",\n\t\t\"Replace\": null,\n",
                "\t\t\"Time\": null,\n\t\t\"Main\": true,\n\t\t\"Indirect\": false,\n",
                "\t\t\"Dir\": {},\n\t\t\"GoMod\": {},\n\t\t\"GoVersion\": {},\n\t\t\"Error\": null\n\t}}"
            ),
            quoted(&self.module),
            quoted(&self.at),
            quoted(&self.whole("go.mod")),
            quoted(&self.go_version),
        );
        let go_version = if self.go_version.is_empty() {
            "go1.16".to_string()
        } else {
            format!("go{}", self.go_version)
        };
        let fields = [
            ("ID", quoted(&unit.path)),
            ("Compiler", quoted("gc")),
            ("Dir", quoted(&unit.dir)),
            ("ImportPath", quoted(&unit.path)),
            ("GoFiles", list(&at_dir(&unit.go_files))),
            ("NonGoFiles", list(&[])),
            ("IgnoredFiles", list(&at_dir(&unit.ignored))),
            ("Module", module),
            ("ImportMap", map(&import_map, false)),
            ("PackageFile", map(&package_file, false)),
            ("Standard", map(&standard, true)),
            ("PackageVetx", map(&package_vetx, false)),
            ("VetxOnly", facts.to_string()),
            ("VetxOutput", quoted(&vetx)),
            // The check returns its JSON to the plugin via the execution log.
            ("Stdout", quoted("")),
            ("GoVersion", quoted(&go_version)),
            ("FixArchive", quoted("")),
            ("SucceedOnTypecheckFailure", "false".to_string()),
        ];
        let body: Vec<String> = fields
            .iter()
            .map(|(name, value)| format!("\t{}: {value}", quoted(name)))
            .collect();
        format!("{{\n{}\n}}\n", body.join(",\n"))
    }

    /// The import configuration the compiler of a package is told: where
    /// each package it imports was compiled.
    fn importcfg(&self, unit: &Unit) -> String {
        let mut out = String::from("# import config\n");
        for (_, id) in &unit.imports {
            if let Some(file) = self.kept(id, "x") {
                let path = id.split(" [").next().unwrap_or(id);
                out.push_str(&format!("packagefile {path}={file}\n"));
            }
        }
        out
    }

    /// The files of a package by name, as inputs, and what each package
    /// of the module it imports was compiled to (and, for vet, what vet
    /// learnt of it), and what `vet-dependencies` left.
    fn given(&self, unit: &Unit, facts: bool) -> Vec<Input> {
        let mut inputs = crate::inputs::package_files(
            &unit.directory,
            if facts {
                unit.generated.vet
            } else {
                unit.generated.compile
            },
            unit.go_files
                .iter()
                .chain(if facts { &unit.ignored[..] } else { &[] }),
        );
        for (_, id) in &unit.imports {
            if let Some(imported) = self.units.get(id) {
                inputs.push(Input::output(imported.kept("x")));
                if facts {
                    inputs.push(Input::output(imported.named(VET_FACTS)));
                }
            } else if id != "unsafe" {
                inputs.push(Input::output(outside_file(id, "a")));
                if facts {
                    inputs.push(Input::output(outside_file(id, "vetx")));
                }
            }
        }
        inputs
    }
}

/// What learns vet's facts of a package of the module.
const VET_FACTS: &str = "vet-facts";
/// What checks a package of the module: a lint, named as one is, so
/// that what asks for the module's lint (`--only lint`) is given it.
pub(super) const VET: &str = kinds::LINT;

/// A go command's tool, for the platform vet is for.
fn tool(planned: &Planned, arguments: Vec<String>) -> Command {
    crate::link::tool(arguments, (&planned.platform.0, &planned.platform.1))
}

use crate::link::told;

/// The actions that vet a planned module apart: what learns of what it
/// imports from outside, over the cache `cache` leaves (the module's
/// layers for the platform vet is for), and for each of its packages the
/// compile and the facts what imports it reads, and the check.
pub(super) fn actions(
    planned: &Planned,
    cache: Input,
    tags: &[String],
    given: impl Fn(Action) -> Action,
) -> Vec<Action> {
    let mut actions = Vec::new();
    let mut required = planned
        .outside
        .keys()
        .map(String::as_str)
        .filter(|id| *id != "unsafe")
        .peekable();
    if required.peek().is_some() {
        let tags = format!("-tags={}", tags.join(","));
        let command = tool(
            planned,
            ["sh", "-c", LEARNT, VET_DEPENDENCIES, &tags]
                .map(str::to_string)
                .to_vec(),
        )
        .env("GOPROXY", "off")
        .env("GOSUMDB", "off")
        .env("GODEBUG", "goindex=0")
        .env("MISE_GO_SET_GOBIN", "false");
        let mut dependencies =
            given(Action::new(VET_DEPENDENCIES, command).tool("go")).inputs([cache]);
        let mut names = String::new();
        for id in required {
            names.push_str(id);
            names.push('\n');
            for suffix in ["a", "vetx"] {
                dependencies = dependencies.output(Output::required(outside_file(id, suffix)));
            }
        }
        actions.push(dependencies.file(told(REQUIRED, names)));
    }
    for unit in planned.units.values() {
        if unit.imported {
            let pkgpath = if unit.main && !unit.tested && !unit.test_copy {
                "main".to_string()
            } else {
                unit.path.clone()
            };
            let arguments = crate::link::Compiling {
                out: planned.whole(&unit.kept("a")),
                dir: &unit.dir,
                path: &unit.path,
                as_path: &pkgpath,
                lang: &planned.lang,
                version: &planned.version,
                flags: &[],
                importcfg: planned.whole(IMPORTS),
                files: unit
                    .go_files
                    .iter()
                    .map(|file| join(&unit.dir, file))
                    .collect(),
                work: None,
            }
            .arguments();
            actions.push(
                Action::new(unit.named(kinds::COMPILE), tool(planned, arguments))
                    .tool("go")
                    .inputs(planned.given(unit, false))
                    .output(Output::required(unit.kept("a")))
                    .output(Output::required(unit.kept("x")))
                    .file(told(IMPORTS, planned.importcfg(unit))),
            );
            actions.push(
                Action::new(unit.named(VET_FACTS), vet_command(planned, false))
                    .tool("go")
                    .inputs(planned.given(unit, true))
                    .output(Output::required(unit.kept("vetx")))
                    .file(told(CONFIG, planned.config(unit, true))),
            );
        }
        if unit.checked {
            actions.push(
                Action::new(unit.named(VET), vet_command(planned, true))
                    .tool("go")
                    .inputs(planned.given(unit, true))
                    .file(told(CONFIG, planned.config(unit, false)))
                    .check(),
            );
        }
    }
    actions
}

/// vet, as the go command runs it over one package: told its
/// configuration. Only checks emit diagnostics. Facts keep their ordinary exit status.
fn vet_command(planned: &Planned, check: bool) -> Command {
    let mut args = vec!["go".into(), "tool".into(), "vet".into()];
    if check {
        args.push("-json".into());
    }
    args.push(planned.whole(CONFIG));
    tool(planned, args)
}

/// Whether an action is one that checks a package apart.
pub(super) fn checks(action: &str) -> bool {
    action
        .strip_prefix(VET)
        .is_some_and(|rest| rest.starts_with('/'))
}

/// What vet printed of a package, each line naming a file by its path
/// whole, as its configuration names it: the path made relative to the
/// module, as `go vet` prints it.
pub(super) fn relative<'a>(root_whole: &str, root: &str, line: &'a str) -> &'a str {
    let at = root_whole.trim_end_matches('/');
    let module = if root.is_empty() {
        format!("{at}/")
    } else {
        format!("{at}/{root}/")
    };
    line.strip_prefix(module.as_str()).unwrap_or(line)
}

#[cfg(test)]
mod tests {
    use super::{list, quoted};

    #[test]
    fn a_string_is_quoted_as_go_quotes_it() {
        assert_eq!(
            quoted("a<b>&\"c\\\n"),
            "\"a\\u003cb\\u003e\\u0026\\\"c\\\\\\n\""
        );
        assert_eq!(list(&[]), "[]");
    }
}
