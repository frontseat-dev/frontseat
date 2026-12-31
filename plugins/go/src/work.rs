//! The workspace a module's actions are built in, as the go command of a
//! checkout finds it: the repository's own go.work above the module,
//! within the repository, with its go.work.sum; or none, and the module
//! is built alone (module mode), each module its go.mod replaces by a
//! directory found where the directory is. Nothing above the repository
//! is followed.
//!
//! What the go command builds the module with is the go command's to
//! say: an evaluation asks it for the module graph (`go list -m all`),
//! and the module's Plan reads that (`Listed`).

use crate::manifest::{Entry, Locked, Module, Sums};
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{join, literal, resolve, Evaluation, NOT_FIXTURES};
use std::collections::{BTreeMap, BTreeSet};

/// The repository's go.work above a module, as a path from the
/// repository's root, and what it replaces.
pub(super) struct Workspace {
    pub(super) work: String,
    pub(super) go: Option<String>,
    settings: Option<String>,
    uses: Vec<String>,
    replacements: Vec<Replacement>,
}

struct Replacement {
    name: String,
    old_version: Option<String>,
    target: String,
    version: Option<String>,
}

impl Workspace {
    /// The main module directories are what files() stages. A missing
    /// workspace member may be the one that raised a selected version.
    pub(super) fn members_listed(&self, listed: &Listed) -> bool {
        let dirs: BTreeSet<_> = listed
            .modules
            .iter()
            .filter(|m| m.main)
            .filter_map(|m| m.dir.as_deref())
            .collect();
        dirs.len() == self.uses.len()
            && self.uses.iter().all(|path| {
                resolve(self.directory(), path).is_some_and(|dir| dirs.contains(dir.as_str()))
            })
    }

    pub(super) fn custom_settings(&self) -> bool {
        self.settings.as_ref().is_none_or(|s| !s.is_empty())
    }

    pub(super) fn replaces(&self, name: &str) -> bool {
        self.replacements
            .iter()
            .any(|replacement| replacement.name == name)
    }

    /// An exact version takes precedence over an unversioned directive.
    pub(super) fn replacement(&self, name: &str, version: &str) -> Option<(&str, &str)> {
        let mut selected = self.replacements.iter().filter(|r| r.name == name);
        let r = selected
            .clone()
            .find(|r| r.old_version.as_deref() == Some(version))
            .or_else(|| selected.find(|r| r.old_version.is_none()))?;
        Some((&r.target, r.version.as_deref()?))
    }

    /// Predict which siblings need only their file names for the first
    /// listing. go list may still discover imports absent from go.mod.
    pub(super) fn unrequired(
        &self,
        repo: &Repository,
        root: &str,
        module: &Module,
    ) -> Result<Vec<String>, Error> {
        let value = repo.compute(&self.work)?;
        let required: BTreeSet<_> = module.requires.iter().map(|r| r.path.as_str()).collect();
        let mut dirs = Vec::new();
        let invalid = || {
            Error::new(
                frontseat_plugin::Code::Internal,
                "workspace-members",
                "invalid shared workspace members",
            )
        };
        for entry in std::str::from_utf8(&value)
            .map_err(|_| invalid())?
            .split_terminator('\0')
        {
            let (dir, path) = entry.split_once('\n').ok_or_else(invalid)?;
            if dir != root && !required.contains(path) {
                dirs.push(dir.to_string());
            }
        }
        Ok(dirs)
    }

    /// The go.work.sum beside it, where the go command keeps its sums.
    pub(super) fn sum(&self) -> String {
        format!("{}.sum", self.work)
    }

    /// The directory it is in, from the repository's root.
    pub(super) fn directory(&self) -> &str {
        self.work.rsplit_once('/').map_or("", |(up, _)| up)
    }
}

/// The workspace of the module at `root`, where its repository has one
/// that uses it. A module a go.work above it does not use stands on its
/// own go.mod and is built alone, as it builds where its directory is
/// told no workspace (GOWORK=off): the go.work does not claim it.
pub(super) fn of(repo: &Repository, root: &str) -> Result<Option<Workspace>, Error> {
    let Some(work) = crate::graph::workspace_of(repo, root)? else {
        return Ok(None);
    };
    let workspace = Workspace::read(repo, &work)?;
    let used = workspace
        .uses
        .iter()
        .any(|path| resolve(workspace.directory(), path).as_deref() == Some(root));
    Ok(used.then_some(workspace))
}

impl Workspace {
    fn read(repo: &Repository, work: &str) -> Result<Self, Error> {
        let invalid = || {
            Error::invalid(
                "unread-evaluation",
                work,
                "missing or invalid go work edit -json result",
                "Check the Go workspace metadata.",
            )
        };
        let data = repo.metadata(work)?.ok_or_else(invalid)?;
        let json: serde_json::Value = serde_json::from_slice(&data).map_err(|_| invalid())?;
        if !json.is_object() {
            return Err(invalid());
        }
        let entries = |key: &str| -> Result<&[serde_json::Value], Error> {
            match json.get(key) {
                None | Some(serde_json::Value::Null) => Ok(&[]),
                Some(serde_json::Value::Array(entries)) => Ok(entries),
                _ => Err(invalid()),
            }
        };
        let uses = entries("Use")?
            .iter()
            .map(|used| {
                used["DiskPath"]
                    .as_str()
                    .map(str::to_owned)
                    .ok_or_else(invalid)
            })
            .collect::<Result<_, _>>()?;
        let mut replacements = Vec::new();
        for item in entries("Replace")? {
            let old = &item["Old"];
            let new = &item["New"];
            replacements.push(Replacement {
                name: old["Path"].as_str().ok_or_else(invalid)?.to_owned(),
                old_version: old["Version"].as_str().map(str::to_owned),
                target: new["Path"].as_str().ok_or_else(invalid)?.to_owned(),
                version: new["Version"].as_str().map(str::to_owned),
            });
        }
        let mut settings = String::new();
        if let Some(toolchain) = json["Toolchain"].as_str().filter(|s| !s.is_empty()) {
            settings.push_str(&format!("toolchain {toolchain}\n"));
        }
        for item in entries("Godebug")? {
            let key = item["Key"].as_str().ok_or_else(invalid)?;
            let value = item["Value"].as_str().ok_or_else(invalid)?;
            settings.push_str(&format!("godebug {key}={value}\n"));
        }
        // Before Go 1.27, work edit -json omitted both directives.
        // Detect their presence only. Do not interpret their values or
        // manufacture a workspace from incomplete metadata.
        let incomplete = repo
            .exact_version("go")
            .is_none_or(|v| crate::graph::numbers(v).as_slice() < &[1, 27][..])
            && repo.text(work)?.is_some_and(|raw| {
                raw.lines().any(|line| {
                    match line.trim_start().split([' ', '\t', '(', '\r']).next() {
                        Some("toolchain") => json["Toolchain"].is_null(),
                        Some("godebug") => json["Godebug"].is_null(),
                        _ => false,
                    }
                })
            });
        Ok(Self {
            work: work.into(),
            uses,
            replacements,
            go: json["Go"].as_str().map(str::to_owned),
            settings: (!incomplete).then_some(settings),
        })
    }
}

/// Before go list can run, its staged files must already be selected.
/// Share the manifest hints across consumers. Keep a parent with nested
/// workspace members intact. Only the native graph determines imports.
pub(super) fn workspace_members(repo: &Repository, work: &str) -> Result<Vec<u8>, Error> {
    let workspace = Workspace::read(repo, work)?;
    let members: BTreeSet<_> = workspace
        .uses
        .iter()
        .filter_map(|path| resolve(workspace.directory(), path))
        .collect();
    let mut value = String::new();
    for dir in &members {
        let prefix = format!("{dir}/");
        if dir.is_empty()
            || members
                .range(prefix.clone()..)
                .next()
                .is_some_and(|p| p.starts_with(&prefix))
        {
            continue;
        }
        let file = join(dir, "go.mod");
        let Some(raw) = repo.metadata(&file)? else {
            continue;
        };
        let Ok(module) = Module::parse(&file, &raw) else {
            continue;
        };
        if !dir.contains(['\n', '\0']) && !module.path.contains('\0') {
            value.push_str(dir);
            value.push('\n');
            value.push_str(&module.path);
            value.push('\0');
        }
    }
    Ok(value.into_bytes())
}

/// The vendor directory the go command builds the module from by
/// default, from the repository's root, where it does: the one beside
/// the go.work in a workspace, the module's own built alone, where that
/// directory is there, the go.work or go.mod says go 1.14 or later, and
/// its modules.txt is for a workspace exactly where the module is built
/// in one (`go work vendor`, `go mod vendor`). Ported from Go 1.27.3,
/// `src/cmd/go/internal/modload/init.go`, `setDefaultBuildMod` and
/// `modulesTextIsForWorkspace`, and held to the go command by
/// `go_command_tests::which_vendor_directory_the_go_command_builds_from`.
/// The go command then reads what the module is built with of other
/// modules from there, and fetches nothing; a module of the workspace it
/// still reads where it is.
pub(super) fn vendored(
    repo: &Repository,
    root: &str,
    module: &Module,
    workspace: Option<&Workspace>,
) -> Result<Option<String>, Error> {
    let (directory, go) = match workspace {
        Some(workspace) => (
            workspace.directory().to_string(),
            workspace.go.clone().unwrap_or_default(),
        ),
        None => (root.to_string(), module.go.clone()),
    };
    let vendor = join(&directory, "vendor");
    if repo.glob(&vendor, &["**"])?.is_empty() {
        return Ok(None);
    }
    let numbers = crate::graph::numbers(&go);
    if go.is_empty() || numbers.as_slice() < [1, 14].as_slice() {
        return Ok(None);
    }
    // Whether its modules.txt was written for a workspace: its first
    // line's annotations say so.
    let listed = repo
        .text(&join(&vendor, "modules.txt"))?
        .unwrap_or_default();
    let for_workspace = listed
        .lines()
        .next()
        .and_then(|line| line.strip_prefix("## "))
        .is_some_and(|annotations| {
            annotations
                .split(';')
                .any(|each| each.trim() == "workspace")
        });
    Ok((for_workspace == workspace.is_some()).then_some(vendor))
}

/// What an action of a module that is built from a vendor directory
/// reads of it, all of it, as an input of the module or one above it.
pub(super) fn vendor_inputs(root: &str, vendor: &str) -> Vec<Input> {
    let within = if root.is_empty() {
        Some(vendor)
    } else {
        vendor.strip_prefix(&format!("{root}/"))
    };
    let path = match within {
        Some(own) => literal(own),
        None => literal(&from_module(root, vendor)),
    };
    vec![Input::source(join(&path, "**"))]
}

/// What the go command may fetch for a module of a workspace: every line
/// of the go.work.sum and of every go.sum of the repository, each module
/// at each version once (`Locked`). A superset of what the go command checks sums
/// against there (the go.work.sum and each used module's go.sum), so
/// that no go.work is read by hand for which modules it uses.
pub(super) fn locked(
    repo: &Repository,
    module: &Module,
    workspace: &Workspace,
) -> Result<Locked, Error> {
    let value = repo.compute(&workspace.sum())?;
    // Shared returns canonical go.sum lines grouped by module version,
    // with a blank line between groups. An archive sorts before /go.mod.
    let invalid = || {
        Error::new(
            frontseat_plugin::Code::Internal,
            "workspace-sums",
            "invalid shared workspace sums",
        )
    };
    let mut entries = Vec::new();
    for group in std::str::from_utf8(&value)
        .map_err(|_| invalid())?
        .split_terminator("\n\n")
    {
        let mut fields = group.split_whitespace();
        let path = fields.next().ok_or_else(invalid)?;
        if module.replaces(path) && !workspace.replaces(path) {
            continue;
        }
        let raw = fields.next().ok_or_else(invalid)?;
        let version = raw.strip_suffix("/go.mod").unwrap_or(raw);
        entries.push(Entry {
            module: format!("{path}@{version}"),
            path: path.into(),
            version: version.into(),
            archive: raw == version,
            lines: format!("{group}\n"),
            // Go reads the go.mod of every selected workspace dependency.
            go_mod: true,
        });
    }
    Ok(Locked { entries })
}

/// Replacements vary by consumer. Only the merged sums are shared.
pub(super) fn workspace_sums(repo: &Repository, sum: &str) -> Result<Vec<u8>, Error> {
    let mut files = vec![sum.to_owned()];
    files.extend(repo.glob("", &["**/go.sum", NOT_FIXTURES])?);
    let mut sums = Sums::default();
    for file in files {
        if let Some(raw) = repo.text(&file)? {
            sums.read(&file, &raw)?;
        }
    }
    let mut value = Vec::new();
    for entry in sums.finish().entries {
        value.extend_from_slice(entry.lines.as_bytes());
        value.push(b'\n');
    }
    Ok(value)
}

/// The name of the evaluation of a module's graph of modules.
pub(super) const MODULES: &str = "evaluate/modules";

// Both go list -m and the package graph expose the selected module.
macro_rules! replacement_fields {
    () => {
        r#"{{with .Replace}}R{{.Path}}{{"\x00"}}{{with .Version}}r{{.}}{{"\x00"}}{{end}}{{end}}"#
    };
}
pub(super) use replacement_fields;

/// What the evaluation asks of each module of the graph, a letter and a
/// value each ended by a NUL: M its path, which begins it; V its
/// version; m where it is a main module; R and r the path and version of
/// what replaces it; D the directory the go command builds it from. F,
/// before them, what the go command is told in GOFLAGS.
const ASKED: &str = concat!(
    r#"-f=M{{.Path}}{{"\x00"}}{{with .Version}}V{{.}}{{"\x00"}}{{end}}"#,
    r#"{{if .Main}}m{{"\x00"}}{{end}}"#,
    replacement_fields!(),
    r#"{{with .Dir}}D{{.}}{{"\x00"}}{{end}}"#,
);

/// What runs the listing of the modules: worker platform (W), GOFLAGS (F), then the
/// listing, then each module at each version of the graph the go command
/// reads a go.mod of (`go mod graph`), a G each, after a g that says the
/// go command said it: where it could not, nothing narrows what of the
/// module cache an action is given (`narrowed`).
const GRAPHED: &str = concat!(
    "printf 'A%s\\0' \"$PWD\"\n",
    "printf 'W%s\\0' \"$(go env GOOS GOARCH)\"\n",
    "printf 'F%s\\0' \"$(go env GOFLAGS)\"\n",
    "\"$@\"\n",
    "listed=$?\n",
    "if go mod graph > \"$HOME/graph\" 2> /dev/null; then\n",
    "  printf 'g\\0'\n",
    "  tr ' ' '\\n' < \"$HOME/graph\" > \"$HOME/nodes\"\n",
    "  while IFS= read -r node; do printf 'G%s\\0' \"$node\"; done < \"$HOME/nodes\"\n",
    "fi\n",
    "rm -f \"$HOME/graph\" \"$HOME/nodes\"\n",
    "exit $listed\n",
);

// With a dynamic worker root, let Go discover the enclosing staged
// workspace. An explicit GOWORK must be absolute.
pub(super) fn go_work(at: &str, workspace: Option<&str>) -> String {
    match workspace {
        None => "off".to_string(),
        Some(_) if at.is_empty() => String::new(),
        Some(work) => join(at, work),
    }
}

pub(super) const MODULE_FILES: [&str; 5] = [
    "**/go.mod",
    "**/go.sum",
    "**/go.work",
    "**/go.work.sum",
    "**/vendor/modules.txt",
];

/// Module discovery reads manifests and checksums, including those of
/// local replacements. Package source and embeds belong to the separate
/// package listings. Vendored workspaces also need vendor/modules.txt.
pub(super) fn evaluate(
    repo: &Repository,
    workspace: Option<&Workspace>,
    vendored: bool,
    locked: &Locked,
) -> Action {
    let at = repo.root().trim_end_matches('/');
    let work = go_work(at, workspace.map(|w| w.work.as_str()));
    let mut arguments = [
        "sh", "-c", GRAPHED, "modules", "go", "list", "-m", "-e", ASKED,
    ]
    .map(str::to_string)
    .to_vec();
    // Built from a vendor directory, the go command says no graph (it
    // has none to say), and the main modules are what is built of the
    // repository: what it builds with of other modules is vendored.
    if !vendored {
        arguments.push("all".to_string());
    }
    let command = crate::actions::offline(arguments).env("GOWORK", work);
    Action::new(MODULES, command)
        .tool("go")
        .evaluate(ResultSource::stdout())
        .inputs([Input::repository_sources(MODULE_FILES)])
        .inputs(
            locked
                .entries
                .iter()
                .filter(|entry| entry.go_mod)
                .map(|entry| Input::output(crate::actions::metadata_fetched(entry))),
        )
}

/// One module of the graph, as the go command says it.
#[derive(Default, Debug, Clone, PartialEq, Eq)]
pub(super) struct Of {
    pub(super) path: String,
    pub(super) version: String,
    pub(super) main: bool,
    pub(super) replace: Option<(String, String)>,
    /// Where it is built from, from the repository's root, where that is
    /// in the repository.
    pub(super) dir: Option<String>,
}

impl Of {
    /// Whether it is built from a directory of the repository: a main
    /// module of the workspace, or one replaced by a directory.
    pub(super) fn local(&self) -> bool {
        self.dir.is_some()
            && (self.main || self.replace.as_ref().is_some_and(|(_, v)| v.is_empty()))
    }
}

/// What the evaluation said: the graph, and GOFLAGS.
pub(super) struct Listed {
    pub(super) modules: Vec<Of>,
    pub(super) worker: Option<String>,
    pub(super) goflags: String,
    /// Each module at each version of the graph the go command reads a
    /// go.mod of, where it said them.
    pub(super) graph: Option<std::collections::BTreeSet<String>>,
}

/// Reads what the evaluation of the module at `root` printed, where it
/// ran. What cannot be read says nothing of the graph, as what was not
/// asked says nothing: the module is then handed what its go.mod says,
/// and its own actions say what is wrong with it.
pub(super) fn listed(
    repo: &Repository,
    root: &str,
    manifest: &str,
    evaluations: &[Evaluation],
) -> Result<Option<Listed>, Error> {
    let listed = read_listed(repo, root, manifest, evaluations)
        .ok()
        .flatten();
    if let (Some(expected), Some(actual)) = (
        repo.execution_platform(),
        listed.as_ref().and_then(|m| m.worker.as_deref()),
    ) {
        if actual != expected {
            return Err(Error::invalid(
                "go-execution-platform",
                manifest,
                format!("Go reports {actual} for native actions on a {expected} worker"),
                "Remove GOOS and GOARCH overrides and declare cross-build targets in the catalog.",
            ));
        }
    }
    Ok(listed)
}

fn read_listed(
    repo: &Repository,
    root: &str,
    manifest: &str,
    evaluations: &[Evaluation],
) -> Result<Option<Listed>, Error> {
    let Some(evaluated) = crate::graph::left(evaluations, root, MODULES) else {
        return Ok(None);
    };
    let mut at = repo.root().trim_end_matches('/');
    let mut listed = Listed {
        modules: Vec::new(),
        worker: None,
        goflags: String::new(),
        graph: None,
    };
    for (what, value) in crate::listed::letters(manifest, MODULES, &evaluated.content)? {
        match what {
            'A' => {
                if at.is_empty() {
                    at = if root.is_empty() {
                        value
                    } else {
                        value.strip_suffix(&format!("/{root}")).unwrap_or_default()
                    };
                    if !at.starts_with('/')
                        || at == "/"
                        || at.split('/').any(|s| matches!(s, "." | ".."))
                    {
                        return Err(crate::listed::unread(
                            manifest,
                            MODULES,
                            "invalid worker directory",
                        ));
                    }
                }
                continue;
            }
            'W' => {
                listed.worker = value
                    .split_once('\n')
                    .map(|(os, arch)| format!("{os}/{arch}"));
                continue;
            }
            'F' => {
                listed.goflags = value.to_string();
                continue;
            }
            'g' => {
                listed.graph = Some(Default::default());
                continue;
            }
            'G' => {
                if let Some(graph) = listed.graph.as_mut() {
                    graph.insert(value.to_string());
                }
                continue;
            }
            _ => {}
        }
        if what == 'M' {
            listed.modules.push(Of {
                path: value.to_string(),
                ..Of::default()
            });
            continue;
        }
        let Some(of) = listed.modules.last_mut() else {
            return Err(crate::listed::unread(
                manifest,
                MODULES,
                "it says something of no module",
            ));
        };
        match what {
            'V' => of.version = value.to_string(),
            'm' => of.main = true,
            'R' => of.replace = Some((value.to_string(), String::new())),
            'r' => {
                if let Some((_, version)) = of.replace.as_mut() {
                    *version = value.to_string();
                }
            }
            'D' => {
                of.dir = if at.is_empty() {
                    None
                } else if value == at {
                    Some(String::new())
                } else {
                    value
                        .strip_prefix(at)
                        .and_then(|rest| rest.strip_prefix('/'))
                        .map(str::to_string)
                };
            }
            _ => {
                return Err(crate::listed::unread(
                    manifest,
                    MODULES,
                    "it says what no evaluation asks",
                ));
            }
        }
    }
    Ok(Some(listed))
}

/// Refuses GOFLAGS that change which go.mod, go.sum or vendor directory
/// the go command reads: what the module is built with would then be
/// other than what it is planned from.
pub(super) fn plain_flags(manifest: &str, goflags: &str) -> Result<(), Error> {
    for flag in goflags.split_whitespace() {
        if flag.starts_with("-mod=") || flag.starts_with("-modfile=") {
            return Err(Error::not_served(
                "goflags",
                format!(
                    "GOFLAGS holds {flag}, which changes what the go command builds the module from"
                ),
            )
            .at(manifest)
            .help("Leave -mod and -modfile out of GOFLAGS where the repository builds."));
        }
    }
    Ok(())
}

/// The path from the module at `root` to a file of the repository, as an
/// input names one above its project.
pub(super) fn from_module(root: &str, file: &str) -> String {
    let up = if root.is_empty() {
        0
    } else {
        root.split('/').count()
    };
    format!("{}{}", "../".repeat(up), file)
}

/// Each file of the workspace the go command reads where the module is
/// built in it, as inputs of an action of the module: the go.work, its
/// go.work.sum, and each main module's go.mod and go.sum, by the
/// directories the go command named; every go.mod and go.sum of the
/// repository where it named none.
pub(super) fn files(
    repo: &Repository,
    root: &str,
    workspace: &Workspace,
    listed: Option<&Listed>,
) -> Result<Vec<Input>, Error> {
    let mut files = vec![workspace.work.clone(), workspace.sum()];
    match listed {
        Some(listed) => {
            for of in listed.modules.iter().filter(|of| of.main) {
                if let Some(dir) = &of.dir {
                    files.push(join(dir, "go.mod"));
                    files.push(join(dir, "go.sum"));
                }
            }
        }
        None => files.extend(repo.glob("", &["**/go.mod", "**/go.sum", NOT_FIXTURES])?),
    }
    files.sort();
    files.dedup();
    let mut inputs = Vec::new();
    for file in files {
        if repo.read(&file)?.is_none() {
            continue;
        }
        // Its own go.mod and go.sum its sets select; a go.work beside
        // them they do not.
        let within = if root.is_empty() {
            Some(file.as_str())
        } else {
            file.strip_prefix(&format!("{root}/"))
        };
        match within {
            Some("go.mod" | "go.sum") => {}
            Some(own) => inputs.push(Input::source(literal(own))),
            None => inputs.push(Input::source(literal(&from_module(root, &file)))),
        }
    }
    Ok(inputs)
}

/// What reads the fetches of a module: each whole.
pub(super) fn fetch_inputs(locked: &Locked) -> Vec<Input> {
    locked
        .entries
        .iter()
        .flat_map(crate::actions::fetches_of)
        .map(Input::output)
        .collect()
}

/// What an action of a module of a workspace is given of the module
/// cache, as the go command reads it (Go 1.27.3, `modload`): the go.mod
/// of each module at each version of the graph (`readModGraph`), through
/// one action that gathers them (`gathered`); and the archive of each
/// module it may fetch for an import (`importFromModules`), which is,
/// for each path a package of the module's graphs is or imports, each
/// prefix of it that is a module the graph selects (its replacement where
/// replaced by a version), a main module or a directory excepted: the
/// module that provides the package, and each other the go command
/// downloads to see whether it holds the package too (an `+incompatible`
/// ancestor of a `/vN` path). Where the go command named no graph, or no
/// package, every go.mod and archive locked.
pub(super) struct Narrowed<'a> {
    /// The entries whose go.mod and info are gathered.
    pub(super) metadata: Vec<&'a Entry>,
    /// The entries whose archive each action reads.
    pub(super) archives: Vec<&'a Entry>,
    pub(super) selected: Selection,
}

/// One index shared by archive selection and every platform's package graph.
/// A replacement changes the archive, not the version Go selected for the
/// original module path.
#[derive(Default)]
pub(super) struct Selection(BTreeMap<String, Selected>);

struct Selected {
    version: String,
    replace: Option<(String, String)>,
    archive: String,
}

impl Selection {
    pub(super) fn matches(&self, of: &crate::graph::Of) -> bool {
        self.0.get(&of.path).is_some_and(|selected| {
            selected.version == of.version && selected.replace == of.replace
        })
    }
}

/// What `Narrowed` says, of a lock, the graph of modules and the paths a
/// module's packages are and import.
pub(super) fn narrowed<'a>(
    locked: &'a Locked,
    listed: Option<&Listed>,
    paths: Option<&BTreeSet<String>>,
) -> Narrowed<'a> {
    // Only a go.mod that is fetched (`Entry::go_mod`) is gathered, so
    // that the gather names no fetch no action is: in a workspace, the
    // one place this is read, that is every go.mod locked
    // (`crate::work::locked`).
    let all = || Narrowed {
        selected: Selection::default(),
        metadata: locked.entries.iter().filter(|entry| entry.go_mod).collect(),
        archives: locked
            .entries
            .iter()
            .filter(|entry| entry.archive)
            .collect(),
    };
    let (Some(listed), Some(paths)) = (listed, paths) else {
        return all();
    };
    let Some(graph) = &listed.graph else {
        return all();
    };
    // What the graph selects of each module path, as what is fetched.
    let mut selected = BTreeMap::new();
    for of in listed.modules.iter().filter(|of| !of.main) {
        let (path, version) = of
            .replace
            .as_ref()
            .map_or((&of.path, &of.version), |(p, v)| (p, v));
        if version.is_empty() {
            continue;
        }
        let module = Selected {
            version: of.version.clone(),
            replace: of.replace.clone(),
            archive: format!("{path}@{version}"),
        };
        if selected.insert(of.path.clone(), module).is_some() {
            return all();
        }
    }
    let mut wanted = BTreeSet::new();
    for path in paths {
        let mut prefix = path.as_str();
        loop {
            if let Some(chosen) = selected.get(prefix) {
                wanted.insert(chosen.archive.as_str());
            }
            match prefix.rsplit_once('/') {
                Some((up, _)) => prefix = up,
                None => break,
            }
        }
    }
    let replacing: BTreeSet<_> = selected.values().map(|m| m.archive.as_str()).collect();
    // The go.mod of each module of the graph, and of each that replaces
    // one by a version: each where it is fetched, as above.
    let read = |entry: &&Entry| {
        entry.go_mod && (graph.contains(&entry.module) || replacing.contains(entry.module.as_str()))
    };
    let held = |entry: &&Entry| entry.archive && wanted.contains(entry.module.as_str());
    let metadata = locked.entries.iter().filter(read).collect();
    let archives: Vec<_> = locked.entries.iter().filter(held).collect();
    let staged: BTreeSet<_> = archives
        .iter()
        .filter(|e| e.go_mod)
        .map(|e| e.module.as_str())
        .collect();
    selected.retain(|_, m| !m.version.is_empty() && staged.contains(m.archive.as_str()));
    Narrowed {
        metadata,
        archives,
        selected: Selection(selected),
    }
}

/// What an action reads of the archives `narrowed` named: each archive,
/// its hash and the module unpacked, and not its go.mod, which it reads
/// through what gathers them.
pub(super) fn archive_inputs(narrowed: &Narrowed) -> Vec<Input> {
    narrowed
        .archives
        .iter()
        .map(|entry| Input::output(crate::actions::fetched(entry)))
        .collect()
}

/// What gathers, for a module of a workspace, the go.mod and info of each
/// module `narrowed` named, which every action of the module reads: the
/// go command of a workspace reads the go.mod of each module of the
/// graph, whichever is built. Read through this one action, what each
/// waits for of them is one action.
pub(super) fn gathered(narrowed: &Narrowed) -> Action {
    gather(
        GATHERED,
        narrowed
            .metadata
            .iter()
            .map(|entry| crate::actions::Fetch::GoMod.named(entry)),
    )
}

/// What gathers, for a module that has tests, every go.mod and every
/// archive what it is built with locks (its go.sum, or in a workspace
/// its go.work.sum and every go.sum), which each of its tests reads: a
/// test may run the go command over its module or the workspace, which
/// reads modules none of its packages imports. Read through this one
/// action, what each test waits for of them is one action, however many
/// the lock holds and however many tests the module has; its compiles
/// stay given what they are. None where nothing is fetched.
pub(super) fn gathered_whole(locked: &Locked) -> Option<Action> {
    let fetches: Vec<(String, Vec<String>)> = locked
        .entries
        .iter()
        .flat_map(|entry| crate::actions::Fetch::of(entry).map(|fetch| fetch.named(entry)))
        .collect();
    (!fetches.is_empty()).then(|| gather(GATHERED_WHOLE, fetches))
}

/// An action, `name`, that gathers what each of `fetches` left (each
/// fetch by its name, with what it leaves). It runs nothing, and leaves
/// what it was given. Its command names itself and each fetch it
/// gathers: an action that reaches no network is kept by what it is
/// seen to read, and this one reads nothing, so what it gathers must be
/// said where it is kept by, or one workspace's would be taken for
/// another's, and one gather for another that gathers the same fetches.
fn gather(name: &str, fetches: impl IntoIterator<Item = (String, Vec<String>)>) -> Action {
    // Each fetch once, in one order, whichever of a workspace's locks
    // named it.
    let mut fetches: Vec<_> = fetches.into_iter().collect();
    fetches.sort_unstable_by(|a, b| a.0.cmp(&b.0));
    fetches.dedup_by(|a, b| a.0 == b.0);
    let mut arguments: Vec<String> = ["sh", "-c", ":", name].map(str::to_string).to_vec();
    arguments.extend(fetches.iter().map(|(name, _)| name.clone()));
    // Each file it gathers is one it leaves, by its own name: the
    // directory they are in holds the archives an action reads beside
    // them, which no place held whole may.
    // It reads each fetch whole, by its name: the files it leaves are
    // named as the fetch leaves them, and an input names an action or
    // what one action alone leaves.
    let mut action = Action::new(name, Command::new(arguments)).inputs(
        fetches
            .iter()
            .map(|(fetch, _)| Input::output(fetch.clone())),
    );
    for file in fetches.into_iter().flat_map(|(_, files)| files) {
        action = action.output(Output::required(file));
    }
    action
}

/// Emit the generated workspace from Go's decoded directives. Only local
/// paths move when the file is staged beneath its original directory.
pub(super) fn rebased(workspace: &Workspace, up: &str) -> Result<String, Error> {
    use crate::link::quoted;

    let directory = |name: &str| {
        let path =
            if name.starts_with('/') || (up == "." && (name == ".." || name.starts_with("../"))) {
                name.to_owned()
            } else if name == "." {
                up.to_owned()
            } else {
                format!("{up}/{}", name.strip_prefix("./").unwrap_or(name))
            };
        quoted(path.as_bytes())
    };
    let mut out = String::new();
    if let Some(go) = &workspace.go {
        out.push_str(&format!("go {go}\n"));
    }
    out.push_str(workspace.settings.as_deref().ok_or_else(|| {
        Error::invalid(
            "unread-evaluation",
            &workspace.work,
            "go work edit -json omitted workspace settings needed for a local replacement",
            "Use Go 1.27 or newer to report toolchain and godebug directives.",
        )
    })?);
    for name in &workspace.uses {
        out.push_str(&format!("use {}\n", directory(name)));
    }
    for replacement in &workspace.replacements {
        out.push_str(&format!("replace {}", quoted(replacement.name.as_bytes())));
        if let Some(version) = &replacement.old_version {
            out.push_str(&format!(" {version}"));
        }
        out.push_str(" => ");
        if let Some(version) = &replacement.version {
            out.push_str(&format!(
                "{} {version}",
                quoted(replacement.target.as_bytes())
            ));
        } else {
            out.push_str(&directory(&replacement.target));
        }
        out.push('\n');
    }
    Ok(out)
}

/// The way up from the module at `root` to the directory `to` above it.
pub(super) fn up_to(root: &str, to: &str) -> String {
    let depth = |p: &str| {
        if p.is_empty() {
            0
        } else {
            p.split('/').count()
        }
    };
    let n = depth(root) - depth(to);
    if n == 0 {
        ".".to_string()
    } else {
        vec![".."; n].join("/")
    }
}

/// The action of a module of a workspace that gathers what each fetch of
/// the workspace left, which each other action of the module reads as one.
pub(super) const GATHERED: &str = "gather-modules";

/// The action of a module that gathers everything each fetch of what it
/// is locked with left, every go.mod and every archive, narrowed by
/// nothing, which each of its tests reads as one (`gathered_whole`).
pub(super) const GATHERED_WHOLE: &str = "gather-modules/whole";
