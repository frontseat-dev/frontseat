//! What the go command says a module is built of, whole: every package
//! of it and every package it and its tests are built with, as the
//! module is built where its repository is (`go list -e -deps -test`),
//! asked as an evaluation of the module and read here; and whether the
//! module is admitted to what is built of each of its packages apart
//! (`crate::vet`), or keeps today's actions, and why.
//!
//! Which is decided here, when the module is planned, and never when an
//! action runs: a module that is not admitted keeps every action it had,
//! and the reason it was not is said by name ([`Fallback`]).

use crate::listed::unread;
use crate::manifest::Module;
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{join, Evaluation};

/// Vet and the dependencies compiled for it must agree on the platform.
pub(super) fn vet_platform<'a>(repo: &'a Repository) -> (&'a str, &'a str) {
    crate::listed::workers(repo)
        .next()
        .expect("at least one worker")
}

/// Where the evaluation keeps the go command's build cache, beneath the
/// module, which the go command fills with the test main of each package
/// it lists the tests of: what its Plan is handed of it
/// (`Evaluate.directory`).
pub(super) const EVALUATED: &str = "_evaluated";

/// What the evaluation asks of each package, a letter that says what it
/// is and the value, each ended by a NUL, which no path holds, so that
/// nothing is quoted: P its import path, which begins it (`fmt [fmt.test]`
/// for a package built again for a test); L where the pattern listed
/// names it, and not only what it is built with; Q the package whose
/// tests it is built for; N its name; S where it is the standard library's; !
/// where the go command could not load it or what it imports; x what
/// the go command said was wrong with it; its module's path M, version
/// V, m where it is a main module, G the go version its go.mod says and
/// R and r the replacement path and version; I each package it imports,
/// including standard library edges needed for linking. Of a package of a main module, beside: D its
/// directory; U its module directory; g its Go files, as the go command builds them for the
/// platform; i the files it passes by; a each file it would build that
/// is not Go (assembly, cgo, an object, C); X each import it maps to
/// another package, the import and the package; e each pattern it
/// embeds by, t each its tests embed by and E each file it embeds; and,
/// of a program, B the GODEBUG it is linked with; and O the platform the
/// go command lists for, `linux/amd64`, which an evaluation told none
/// learns of the worker that ran it.
pub(super) const ASKED: &str = concat!(
    r#"-f=P{{.ImportPath}}{{"\x00"}}{{if not .DepOnly}}L{{"\x00"}}{{end}}"#,
    r#"{{if .ForTest}}Q{{.ForTest}}{{"\x00"}}{{end}}"#,
    r#"N{{.Name}}{{"\x00"}}{{if .Standard}}S{{"\x00"}}{{end}}"#,
    r#"{{if .Incomplete}}!{{"\x00"}}{{end}}{{with .Error}}x{{.Err}}{{"\x00"}}{{end}}"#,
    r#"{{with .Module}}M{{.Path}}{{"\x00"}}{{if .Version}}V{{.Version}}{{"\x00"}}{{end}}"#,
    r#"{{if .Main}}m{{"\x00"}}{{end}}{{if .GoVersion}}G{{.GoVersion}}{{"\x00"}}{{end}}"#,
    crate::work::replacement_fields!(),
    "{{end}}",
    r#"{{range .Imports}}I{{.}}{{"\x00"}}{{end}}"#,
    r#"{{if and .Module .Module.Main}}D{{.Dir}}{{"\x00"}}U{{.Root}}{{"\x00"}}O{{context.GOOS}}/{{context.GOARCH}}{{"\x00"}}"#,
    r#"{{range .GoFiles}}g{{.}}{{"\x00"}}{{end}}"#,
    r#"{{range .IgnoredGoFiles}}i{{.}}{{"\x00"}}{{end}}{{range .IgnoredOtherFiles}}i{{.}}{{"\x00"}}{{end}}"#,
    r#"{{range .SFiles}}a{{.}}{{"\x00"}}{{end}}{{range .CgoFiles}}a{{.}}{{"\x00"}}{{end}}"#,
    r#"{{range .SysoFiles}}a{{.}}{{"\x00"}}{{end}}{{range .CFiles}}a{{.}}{{"\x00"}}{{end}}"#,
    r#"{{range $k, $v := .ImportMap}}X{{$k}} {{$v}}{{"\x00"}}{{end}}"#,
    r#"{{range .EmbedPatterns}}e{{.}}{{"\x00"}}{{end}}"#,
    r#"{{range .TestEmbedPatterns}}t{{.}}{{"\x00"}}{{end}}{{range .XTestEmbedPatterns}}t{{.}}{{"\x00"}}{{end}}"#,
    r#"{{range .EmbedFiles}}E{{.}}{{"\x00"}}{{end}}"#,
    r#"{{if eq .Name "main"}}B{{.DefaultGODEBUG}}{{"\x00"}}{{end}}{{end}}"#,
);

/// What runs the listing (`ASKED`), given first where the go command's
/// build cache is (`EVALUATED`, beneath the module), after saying first what the go
/// command is told that the actions built apart would not repeat, each
/// a letter and the value, ended by a NUL: first W each Go file beneath
/// it that holds a `//go:generate` directive line (`crate::generate`); F each of `TOLD`, as `go env`
/// says it, in its order; and Y each Go file beneath the module that
/// says `//go:debug` anywhere, which the go command checks as it builds
/// where it is a directive and lists as nothing: wherever it is in a
/// file, as a directive may follow a comment on its line. A shell's, as `crate::vet`'s, of what every worker's
/// image holds; no line is a pipe.
const LISTED: &str = concat!(
    "set -e\n",
    "GOCACHE=$PWD/$1; export GOCACHE; shift\n",
    searched!(),
    "go env GOFLAGS GOAMD64 GOARM64 GOEXPERIMENT GOFIPS140 GOVERSION > \"$HOME/told\"\n",
    "while IFS= read -r told; do printf 'F%s\\0' \"$told\"; done < \"$HOME/told\"\n",
    "find . -path ./.frontseat -prune -o -name '*.go' -type f -exec grep -lF '//go:debug' {} + > \"$HOME/debugged\" || [ $? -eq 1 ]\n",
    "while IFS= read -r file; do printf 'Y%s\\0' \"$file\"; done < \"$HOME/debugged\"\n",
    "rm -f \"$HOME/told\" \"$HOME/debugged\"\n",
    "exec \"$@\"\n",
);

/// What the go command is told, as `go env` says each, in `LISTED`'s
/// order, as the actions built apart take it: nothing in GOFLAGS, the
/// default level of each architecture (none, for another than the one
/// listed for), no experiment, no FIPS module; and the go command's own
/// version, which the compiler is told.
const TOLD: [(&str, &[&str]); 5] = [
    ("GOFLAGS", &[""]),
    ("GOAMD64", &["", "v1"]),
    ("GOARM64", &["", "v8.0"]),
    ("GOEXPERIMENT", &[""]),
    ("GOFIPS140", &["", "off"]),
];

/// Whether the go command the repository pins lists what the graph's
/// evaluation asks (`DefaultGODEBUG`, of go 1.21 and on): where it does
/// not, or none is pinned, no graph is evaluated and the module keeps
/// today's actions.
pub(super) fn listable(repo: &Repository) -> bool {
    repo.tool_version("go")
        .is_some_and(|pinned| numbers(pinned) >= vec![1, 21])
}

/// The name of the evaluation of what a module is built of, whole, for a
/// platform.
pub(super) fn evaluation(os: &str, arch: &str) -> String {
    format!("{}/graph/{os}-{arch}", frontseat_plugin::kinds::EVALUATE)
}

/// The workspace the go command finds for a module where its repository
/// is: the nearest go.work above the module, within the repository, as
/// a path from the repository's root; none where there is none. Each is
/// read by name, so that one that cannot be read (a link that leaves the
/// repository, a directory) refuses, as the go command would not take it.
pub(super) fn workspace_of(repo: &Repository, root: &str) -> Result<Option<String>, Error> {
    let mut at = root.to_string();
    loop {
        let work = join(&at, "go.work");
        if repo.read(&work)?.is_some() {
            return Ok(Some(work));
        }
        if at.is_empty() {
            return Ok(None);
        }
        at = match at.rsplit_once('/') {
            Some((up, _)) => up.to_string(),
            None => String::new(),
        };
    }
}

/// The evaluation of what a module is built of, for a platform, under the
/// workspace its repository has (`workspace_of`), where it has one: the go
/// command's listing of every package of the module and its tests and of
/// every package they are built with, run where the module is, under the
/// workspace its repository has, given the whole repository where there
/// is one (and only then: what is given the whole repository is asked
/// again whenever any file of it changes), what its own listing reads
/// (which takes what is generated into it) and what each fetch left. It reaches nothing, and is told so, as every action
/// of the module is; it keeps no module index in the build cache, which
/// would say where the module is and when its files were written.
pub(super) fn evaluate(
    repo: &Repository,
    module: &str,
    workspace: Option<&str>,
    platform: (&str, &str),
    tags: &[String],
    locked: &crate::manifest::Locked,
    repository: Option<Input>,
) -> Result<Action, Error> {
    let at = repo.root().trim_end_matches('/');
    let work = crate::work::go_work(at, workspace);
    // The build cache, beneath the module, is said to the shell and not
    // in the environment, which is then every module's alike: what the
    // tools' environment is asked by (`exec/tools`) is the same for each.
    // Z carries the same dependency lines as list-dependencies. Emit
    // them only for the platform that will run the native Go actions.
    let mut asked = ASKED.to_owned();
    if repo.execution_platform().and_then(|p| p.split_once('/')) == Some(platform) {
        asked.push('Z');
        asked.push_str(&crate::actions::dependency_template(module));
        asked.push_str(r#"{{"\x00"}}"#);
    }
    let arguments = crate::listed::of_every_package(
        &[
            "sh", "-c", LISTED, "graph", EVALUATED, "go", "list", "-e", "-deps", "-test", &asked,
        ],
        tags,
    );
    let (os, arch) = platform;
    let command = crate::listed::listing(arguments, os, arch);
    let name = evaluation(os, arch);
    let command = command.env("GOWORK", work).env("GODEBUG", "goindex=0");
    // Plan is handed, of the build cache, only the test mains the go
    // command made (`*-d`): the rest says when it was written, and would
    // make every Plan of the module another.
    Ok(Action::new(name, command)
        .tool("go")
        .evaluate(ResultSource::stdout())
        .plan_directory(EVALUATED, ["**/*-d"])
        .inputs(repository)
        .inputs([Input::set(crate::inputs::LISTED)])
        .inputs(
            locked
                .entries
                .iter()
                .flat_map(crate::actions::fetches_of)
                .map(Input::output),
        ))
}

pub(super) fn discovery() -> Input {
    scoped(&[])
}

pub(super) fn scoped(siblings: &[String]) -> Input {
    let mut imports = crate::inputs::excerpted();
    let mut names = crate::inputs::placeholders();
    for dir in siblings {
        let files = join(&frontseat_plugin::repository::literal(dir), "**/*.go");
        imports.push(format!("!{files}"));
        names.push(files);
    }
    Input::repository_discovery(imports, names)
}

pub(super) fn expanded(name: &str) -> String {
    name.replacen("/graph/", "/expanded/", 1)
}

/// A module as the go command says a package is of it.
#[derive(Default, Clone, Debug, PartialEq, Eq)]
pub(super) struct Of {
    pub(super) path: String,
    pub(super) version: String,
    /// Whether it is a main module: the module, or one of the workspace.
    pub(super) main: bool,
    pub(super) go_version: String,
    /// What replaces it, where something does.
    pub(super) replace: Option<(String, String)>,
}

/// One package of the listing, as the go command says it.
#[derive(Default, Debug)]
pub(super) struct Node {
    /// Its import path as the listing writes it, with the tests it is
    /// built again for after it (`p [p.test]`).
    pub(super) id: String,
    /// Whether the pattern listed names it (`./...`), and not only what
    /// it is built with.
    pub(super) listed: bool,
    /// The package whose tests it is built for, where it is.
    pub(super) for_test: String,
    pub(super) name: String,
    pub(super) standard: bool,
    pub(super) incomplete: bool,
    pub(super) error: Option<String>,
    pub(super) module: Option<Of>,
    /// Direct imports, including those of standard packages.
    pub(super) imports: Vec<String>,
    /// Of a package of a main module: its directory, as the go command
    /// names it.
    pub(super) dir: String,
    pub(super) module_dir: String,
    pub(super) go_files: Vec<String>,
    pub(super) ignored: Vec<String>,
    /// Whether it would build a file that is not Go.
    pub(super) not_go: bool,
    pub(super) import_map: Vec<(String, String)>,
    pub(super) embed_patterns: Vec<String>,
    pub(super) test_embeds: bool,
    pub(super) embed_files: Vec<String>,
    /// Of a program, the GODEBUG it is linked with.
    pub(super) default_godebug: String,
}

impl Node {
    pub(super) fn directory(
        &self,
        repo: &Repository,
        root: &str,
        manifest: &str,
    ) -> Result<String, Error> {
        crate::listed::within(repo, root, manifest, &self.dir, &self.module_dir, "graph")
    }

    /// Its import path, without the tests it is built again for.
    pub(super) fn path(&self) -> &str {
        self.id.split(" [").next().unwrap_or(&self.id)
    }

    /// cmd/go's recompileForTest copies importing packages transitively.
    /// Each keeps its own import path but uses the tested package's archive.
    pub(super) fn test_copy(&self) -> bool {
        let tested = self.for_test.as_str();
        !tested.is_empty()
            && self.path() != tested
            && self.path().strip_suffix("_test") != Some(tested)
            && self.path().strip_suffix(".test") != Some(tested)
    }

    /// Whether it is a package of a main module other than the
    /// standard library.
    pub(super) fn of_main(&self) -> bool {
        self.module.as_ref().is_some_and(|module| module.main)
    }
}

/// What the evaluation said, read.
#[derive(Default, Debug)]
pub(super) struct Graph {
    dependencies: Option<String>,
    pub(super) nodes: Vec<Node>,
    // Full go list IDs distinguish packages rebuilt for different tests.
    by_id: std::collections::BTreeMap<String, usize>,
    first_duplicate: Option<usize>,
    /// What the go command was told (`TOLD`, and its version last).
    pub(super) told: Vec<String>,
    /// Each Go file beneath the module that sets a `//go:debug`.
    pub(super) debugged: Vec<String>,
    /// The platform the go command listed for, as it names it:
    /// `linux/amd64`; empty where the module has no package.
    pub(super) platform: String,
}

impl Graph {
    fn node(&self, id: &str) -> Option<&Node> {
        self.by_id.get(id).map(|&i| &self.nodes[i])
    }

    /// Whether a package of the listing is the test main of another's
    /// tests: a program the go command names for the package it tests,
    /// of which it lists a package built for those tests.
    pub(super) fn testmain(&self, node: &Node) -> bool {
        // Its one file is the go command's own, beneath its cache, where
        // a package's are named in its directory.
        node.name == "main"
            && node.for_test.is_empty()
            && node.go_files.len() == 1
            && node.go_files[0].starts_with('/')
            && node
                .path()
                .strip_suffix(".test")
                .is_some_and(|tested| self.nodes.iter().any(|other| other.for_test == tested))
    }
}

/// Reads what the evaluation printed (`ASKED`).
fn read(manifest: &str, name: &str, content: &[u8]) -> Result<Graph, Error> {
    let mut graph = Graph::default();
    // Each file that holds a directive line, which it says first
    // (`crate::generate::said`), is passed by, whatever bytes it names.
    let (_, content) = crate::generate::said(content);
    for (what, value) in crate::listed::letters(manifest, name, content)? {
        let value = value.to_string();
        if what == 'O' {
            if value != graph.platform {
                crate::listed::check_platform(manifest, name, &value)?;
                graph.platform = value;
            }
            continue;
        }
        if what == 'F' && graph.nodes.is_empty() {
            graph.told.push(value);
            continue;
        }
        if what == 'Y' && graph.nodes.is_empty() {
            graph.debugged.push(value);
            continue;
        }
        if what == 'P' {
            // Keep the first match even for forward references. Admission
            // reports a duplicate only after checking the preceding nodes.
            let i = graph.nodes.len();
            if *graph.by_id.entry(value.clone()).or_insert(i) != i {
                graph.first_duplicate.get_or_insert(i);
            }
            graph.nodes.push(Node {
                id: value,
                ..Node::default()
            });
            continue;
        }
        let Some(node) = graph.nodes.last_mut() else {
            return Err(unread(manifest, name, "it says something of no package"));
        };
        let module = || unread(manifest, name, "it says of a module before naming it");
        match what {
            'Z' => {
                let lines = graph.dependencies.get_or_insert_with(String::new);
                if !value.is_empty() {
                    lines.push_str(&value);
                    lines.push('\n');
                }
            }
            'L' => node.listed = true,
            'Q' => node.for_test = value,
            'N' => node.name = value,
            'S' => node.standard = true,
            '!' => node.incomplete = true,
            'x' => node.error = Some(value),
            'M' => {
                node.module = Some(Of {
                    path: value,
                    ..Of::default()
                })
            }
            'V' => node.module.as_mut().ok_or_else(module)?.version = value,
            'm' => node.module.as_mut().ok_or_else(module)?.main = true,
            'G' => node.module.as_mut().ok_or_else(module)?.go_version = value,
            'R' => node.module.as_mut().ok_or_else(module)?.replace = Some((value, String::new())),
            'r' => {
                let of = node.module.as_mut().ok_or_else(module)?;
                let (_, version) = of
                    .replace
                    .as_mut()
                    .ok_or_else(|| unread(manifest, name, "replacement version without path"))?;
                *version = value;
            }
            'I' => node.imports.push(value),
            'D' => node.dir = value,
            'U' => node.module_dir = value,
            'g' => node.go_files.push(value),
            'i' => node.ignored.push(value),
            'a' => node.not_go = true,
            'X' => {
                let (from, to) = value
                    .split_once(' ')
                    .ok_or_else(|| unread(manifest, name, "an import is mapped to nothing"))?;
                node.import_map.push((from.to_string(), to.to_string()));
            }
            'e' => node.embed_patterns.push(value),
            't' => node.test_embeds = true,
            'E' => node.embed_files.push(value),
            'B' => node.default_godebug = value,
            _ => return Err(unread(manifest, name, "it says what no evaluation asks")),
        }
    }
    Ok(graph)
}

/// The evaluation's result for a platform among a module's: its own,
/// and not a file it filled for its Plan.
pub(super) fn left<'a>(
    evaluations: &'a [Evaluation],
    root: &str,
    name: &str,
) -> Option<&'a Evaluation> {
    evaluations.iter().find(|evaluation| {
        evaluation.root == root && evaluation.action == name && evaluation.path.is_empty()
    })
}

/// Why a module keeps today's actions: said by name, of what in it, as
/// the plugin's specs hold each.
#[derive(Debug, Clone, PartialEq, Eq)]
pub(super) struct Fallback {
    /// What it is, as a word: `incomplete`, `replaced`, `assembly`...
    pub(super) reason: &'static str,
    /// What of the module or its graph it is said of.
    pub(super) what: String,
}

impl Fallback {
    pub(super) fn of(reason: &'static str, what: impl Into<String>) -> Self {
        Self {
            reason,
            what: what.into(),
        }
    }
}

impl std::fmt::Display for Fallback {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        write!(f, "{}: {}", self.reason, self.what)
    }
}

/// A Go version as a go.mod and go.work write one, by its numbers:
/// 1.17, 1.27.3, 1.21rc1 (read as 1.21).
pub(super) fn numbers(version: &str) -> Vec<u32> {
    version
        .trim_start_matches("go")
        .split('.')
        .map(|part| {
            let digits: String = part.chars().take_while(char::is_ascii_digit).collect();
            digits.parse().unwrap_or(0)
        })
        .collect()
}

/// Go vet also examines sources excluded by the current build tags.
#[derive(Clone, Copy, Default)]
pub(super) struct Generated {
    pub(super) compile: bool,
    pub(super) vet: bool,
}

/// A module admitted, with its graph: every package of it among the
/// rest, read.
pub(super) struct Admitted<'a> {
    pub(super) graph: &'a Graph,
    /// Package IDs whose native listing includes producer outputs.
    generated: std::collections::BTreeMap<&'a str, Generated>,
    /// The module's path.
    pub(super) module: String,
    /// The go version its go.mod says, as the go command reads it.
    pub(super) go_version: String,
    /// The go command's own version, as it says it: `go1.27.3`.
    pub(super) version: String,
}

impl Admitted<'_> {
    pub(super) fn generated(&self, node: &Node) -> Generated {
        self.generated
            .get(node.id.as_str())
            .copied()
            .unwrap_or_default()
    }

    /// Name a copied dependency by both directories. The module root
    /// needs no suffix. Neither directory can contain the separator @.
    pub(super) fn copy_piece(&self, node: &Node, piece: &str) -> Option<String> {
        let copy = if node.for_test == self.module {
            format!("{piece}@for")
        } else {
            let target = node
                .for_test
                .strip_prefix(&self.module)?
                .strip_prefix('/')?;
            if !crate::vet::nameable(target) {
                return None;
            }
            format!("{piece}@for/{target}")
        };
        (copy.len() + "vet-facts/".len() <= crate::actions::SHARED_NAME_AT_MOST).then_some(copy)
    }

    /// The language version the compiler is told, of the module's go
    /// version, as the go command makes it (`gover.Lang`): its major and
    /// minor numbers, `1.16` where its go.mod says none.
    pub(super) fn lang(&self) -> String {
        let version = if self.go_version.is_empty() {
            "1.16"
        } else {
            &self.go_version
        };
        let numbered: String = version
            .chars()
            .take_while(|c| c.is_ascii_digit() || *c == '.')
            .collect();
        numbered.split('.').take(2).collect::<Vec<_>>().join(".")
    }

    /// Whether a package of the listing is the test main of another's
    /// tests: a program the go command names for the package it tests,
    /// of which it lists a package built for those tests.
    pub(super) fn testmain(&self, node: &Node) -> bool {
        self.graph.testmain(node)
    }

    /// Whether a package of the listing is one of the module's own.
    pub(super) fn own(&self, node: &Node) -> bool {
        node.module
            .as_ref()
            .is_some_and(|module| module.main && module.path == self.module)
    }

    /// The package of the listing by its import path as the listing
    /// writes it.
    pub(super) fn node(&self, id: &str) -> Option<&Node> {
        self.graph.node(id)
    }
}

/// One Plan owns the decoded listings for one module. The action name
/// identifies the platform. Files written alongside a listing are not graphs.
pub(super) struct Graphs {
    pub(super) selected: Option<crate::work::Selection>,
    // A module normally has just the worker and a few cross-build targets.
    by_action: Vec<(String, Result<Graph, Error>)>,
    pub(super) imported: std::collections::BTreeSet<String>,
    pub(super) paths: Option<std::collections::BTreeSet<String>>,
}

impl Graphs {
    pub(super) fn new(root: &str, evaluations: &[Evaluation]) -> Self {
        let manifest = join(root, "go.mod");
        let prefix = format!("{}/graph/", frontseat_plugin::kinds::EVALUATE);
        let mut by_action = Vec::new();
        let mut imported = std::collections::BTreeSet::new();
        let mut paths = Some(std::collections::BTreeSet::new());
        for e in evaluations
            .iter()
            .filter(|e| e.root == root && e.path.is_empty() && e.action.starts_with(&prefix))
        {
            let chosen = left(evaluations, root, &expanded(&e.action)).unwrap_or(e);
            let result = read(&manifest, &chosen.action, &chosen.content);
            if let Ok(graph) = &result {
                for node in &graph.nodes {
                    if let Some(of) = node.module.as_ref().filter(|of| of.main) {
                        imported.insert(of.path.clone());
                    }
                    if let Some(paths) = &mut paths {
                        paths.insert(node.path().to_string());
                        paths.extend(node.imports.iter().cloned());
                    }
                }
            } else {
                // An incomplete set of platforms cannot narrow the fetches.
                paths = None;
            }
            by_action.push((e.action.clone(), result));
        }
        if by_action.is_empty() {
            paths = None;
        }
        Self {
            selected: None,
            by_action,
            imported,
            paths,
        }
    }

    // Drop the platform graphs before building the action list.
    pub(super) fn into_worker_dependencies(self, repo: &Repository) -> Option<String> {
        let (os, arch) = repo.execution_platform()?.split_once('/')?;
        let worker = evaluation(os, arch);
        let (_, graph) = self
            .by_action
            .into_iter()
            .find(|(name, _)| name == &worker)?;
        graph.ok()?.dependencies
    }

    pub(super) fn get(&self, name: &str) -> Option<Result<&Graph, &Error>> {
        self.by_action
            .iter()
            .find(|(action, _)| action == name)
            .map(|(_, result)| result.as_ref())
    }

    pub(super) fn expand(&self, root: &str, evaluations: &[Evaluation]) -> Vec<String> {
        self.by_action
            .iter()
            .filter_map(|(name, graph)| {
                let full = expanded(name);
                if left(evaluations, root, &full).is_some() {
                    return None;
                }
                let graph = graph.as_ref().ok()?;
                graph
                    .nodes
                    .iter()
                    .any(|node| node.error.is_some() || node.incomplete)
                    .then_some(full)
            })
            .collect()
    }
}

/// Whether a module is admitted to what is built of each package apart,
/// from what its graph's evaluation said, its go.mod, its repository's
/// workspace and the Go the repository pins; or why it keeps today's
/// actions. Each reason is one the go command would build the module
/// otherwise for under the workspace arranged for its actions (a main
/// module and replacements), or that nothing here builds yet.
pub(super) fn admit<'a>(
    repo: &Repository,
    root: &str,
    module: &Module,
    graphs: &'a Graphs,
) -> Result<Result<Admitted<'a>, Fallback>, Error> {
    let (os, arch) = vet_platform(repo);
    admit_of(repo, root, module, graphs, &evaluation(os, arch))
}

/// Whether a module is admitted, from what an evaluation of its graph by
/// name said (`admit`).
pub(super) fn admit_of<'a>(
    repo: &Repository,
    root: &str,
    module: &Module,
    graphs: &'a Graphs,
    name: &str,
) -> Result<Result<Admitted<'a>, Fallback>, Error> {
    match graphs.get(name) {
        None => Ok(Err(Fallback::of("unlisted", name))),
        Some(Err(e)) if e.reason == "unread-evaluation" => Ok(Err(Fallback::of("unread", name))),
        Some(Err(e)) => Err(e.clone()),
        Some(Ok(graph)) => Ok(admitting(
            repo,
            root,
            module,
            graph,
            graphs.selected.as_ref(),
        )),
    }
}

/// What of the repository keeps a module from being admitted, whatever
/// its graph says: a workspace that says otherwise than the repository
/// pins, what is vendored, and a profile its programs are built with.
fn repository_admits(
    repo: &Repository,
    root: &str,
    manifest: &str,
    graph: &Graph,
) -> Result<(), Fallback> {
    // What the repository's workspace says, which its listing was made
    // under, is what the workspace arranged for the module's actions says.
    let pinned = repo.pinned("go", manifest).ok().map(str::to_string);
    let workspace = crate::work::of(repo, root)
        .map_err(|_| Fallback::of("workspace", "unavailable workspace metadata"))?;
    let work = workspace.as_ref().map(|w| &w.work);
    // A sibling go.mod can affect discovery without being handed to the
    // action. Only trust replacements the arranged go.work reproduces.
    for of in graph.nodes.iter().filter_map(|node| node.module.as_ref()) {
        if let Some((path, version)) = &of.replace {
            if version.is_empty()
                || workspace
                    .as_ref()
                    .and_then(|w| w.replacement(&of.path, &of.version))
                    != Some((path.as_str(), version.as_str()))
            {
                return Err(Fallback::of("replaced", of.path.clone()));
            }
        }
    }
    if let Some(workspace) = &workspace {
        let work = &workspace.work;
        if workspace.custom_settings() {
            return Err(Fallback::of(
                "workspace",
                format!("{work} says a toolchain or a godebug"),
            ));
        }
        if workspace.go.is_none() || workspace.go != pinned {
            return Err(Fallback::of(
                "workspace",
                format!("{work} is for another go than the repository pins"),
            ));
        }
    }
    // What the module vendors, and a workspace vendors beside its go.work,
    // which the listing reads.
    let mut vendored = vec![join(root, "vendor/modules.txt")];
    if let Some(work) = &work {
        vendored.push(match work.rsplit_once('/') {
            Some((at, _)) => join(at, "vendor/modules.txt"),
            None => "vendor/modules.txt".to_string(),
        });
    }
    for file in vendored {
        if repo.read(&file).ok().flatten().is_some() {
            return Err(Fallback::of("vendor", file));
        }
    }
    if let Ok(found) = repo.glob(root, &["**/default.pgo"]) {
        if let Some(first) = found.first() {
            return Err(Fallback::of("profile", first.clone()));
        }
    }
    Ok(())
}

fn admitting<'a>(
    repo: &Repository,
    root: &str,
    module: &Module,
    graph: &'a Graph,
    selected: Option<&crate::work::Selection>,
) -> Result<Admitted<'a>, Fallback> {
    let manifest = join(root, "go.mod");
    // What the go command is told otherwise than the actions built apart
    // would be, which it lists as nothing.
    let mut told = graph.told.iter();
    for (name, alike) in TOLD {
        match told.next() {
            Some(value) if alike.contains(&value.as_str()) => {}
            _ => return Err(Fallback::of("told", name)),
        }
    }
    let Some(version) = told.next().filter(|v| v.starts_with("go")).cloned() else {
        return Err(Fallback::of("told", "GOVERSION"));
    };
    // A go before 1.23 knows no GOARM64, and a program's build
    // information, which what is linked apart writes as the go command
    // of 1.23 and on does (`crate::link`), says none of it there.
    if numbers(version.trim_start_matches("go")) < vec![1, 23] {
        return Err(Fallback::of("go-version", version));
    }
    if let Some(file) = graph.debugged.first() {
        return Err(Fallback::of("godebug", file.clone()));
    }
    if let Some((replaced, _, _)) = module.replacements.first() {
        return Err(Fallback::of(
            "replaced",
            format!("{manifest} replaces {replaced}"),
        ));
    }
    let mut admitted = Admitted {
        generated: Default::default(),
        module: module.path.clone(),
        go_version: String::new(),
        version,
        graph,
    };
    let mut go_version = None;
    // Two packages listed by one import path, as a program named for the
    // test main of another package's tests, are told apart by nothing a
    // package is found by here.
    for (i, node) in graph.nodes.iter().enumerate() {
        if graph.first_duplicate == Some(i) {
            return Err(Fallback::of("listed-twice", node.id.clone()));
        }
        if node.incomplete || node.error.is_some() {
            return Err(Fallback::of("incomplete", node.id.clone()));
        }
        let own = admitted.own(node);
        if !node.for_test.is_empty() && !own {
            return Err(Fallback::of("tested-outside", node.id.clone()));
        }
        if own {
            go_version = node.module.as_ref().map(|of| of.go_version.clone());
            if node.not_go {
                return Err(Fallback::of("not-go", node.id.clone()));
            }
            if node.test_embeds || node.embed_patterns.iter().any(|p| p.starts_with("all:")) {
                return Err(Fallback::of("embeds", node.id.clone()));
            }
            continue;
        }
        let Some(of) = &node.module else {
            continue;
        };
        // A package from outside built of the module's own, which what
        // compiles it apart is given nothing of.
        if let Some(back) = node.imports.iter().find(|import| {
            admitted
                .node(import)
                .is_some_and(|imported| admitted.own(imported))
        }) {
            return Err(Fallback::of(
                "imports-the-module",
                format!("{} imports {back}", node.id),
            ));
        }
        if of.main {
            // A module of the workspace: one the module requires, which
            // its arranged workspace replaces with its directory.
            if !module.requires.iter().any(|r| r.path == of.path) {
                return Err(Fallback::of("unrequired", of.path.clone()));
            }
            continue;
        }
        // A sibling can introduce a dependency or raise a version. In a
        // workspace the package listing must agree with the module listing
        // and the archive the action actually receives.
        let matches = match selected {
            Some(selection) => selection.matches(of),
            None => module
                .requires
                .iter()
                .any(|r| r.path == of.path && r.version == of.version),
        };
        if !matches {
            return Err(Fallback::of(
                "selected-otherwise",
                format!("{}@{}", of.path, of.version),
            ));
        }
        if let Some(back) = node.imports.iter().find(|import| {
            admitted
                .node(import)
                .is_some_and(|imported| !imported.standard && imported.of_main())
        }) {
            return Err(Fallback::of(
                "imports-the-workspace",
                format!("{} imports {back}", node.id),
            ));
        }
    }
    let Some(go_version) = go_version else {
        return Err(Fallback::of("no-package", module.path.clone()));
    };
    // What the repository holds beside what the graph says, read only of
    // a module the graph would admit.
    repository_admits(repo, root, &manifest, graph)?;
    // A producer's files are visible to go list but absent from Plan's
    // checkout. Only packages that saw one need generated inputs.
    let others = admitted
        .graph
        .nodes
        .iter()
        .filter(|node| admitted.own(node))
        .flat_map(|node| &node.ignored)
        .any(|file| !file.ends_with(".go"));
    let checked: std::collections::BTreeSet<String> = repo
        .glob(root, &[if others { "**/*" } else { "**/*.go" }])
        .map_err(|_| Fallback::of("unread", manifest.clone()))?
        .into_iter()
        .collect();
    for node in &graph.nodes {
        if !admitted.own(node) || admitted.testmain(node) {
            continue;
        }
        let Ok(directory) = node.directory(repo, root, &manifest) else {
            return Err(Fallback::of("outside", node.id.clone()));
        };
        let at = if directory.is_empty() {
            root.to_string()
        } else {
            join(root, &directory)
        };
        for (files, compile) in [(&node.go_files, true), (&node.ignored, false)] {
            for name in files {
                let file = join(&at, name);
                if checked.contains(&file) {
                    continue;
                }
                if !file.ends_with(".go") {
                    return Err(Fallback::of("generated", file));
                }
                let generated = admitted.generated.entry(&node.id).or_default();
                generated.compile |= compile;
                generated.vet = true;
            }
        }
    }
    let lang = numbers(if go_version.is_empty() {
        "1.16"
    } else {
        &go_version
    });
    if lang < vec![1, 17] {
        return Err(Fallback::of(
            "go-version",
            format!("{manifest} says go {go_version}, before modules' graphs were pruned"),
        ));
    }
    Ok(Admitted {
        go_version,
        ..admitted
    })
}

#[cfg(test)]
mod tests {
    use super::{numbers, read};

    #[test]
    fn two_nameable_paths_can_exceed_the_action_name_limit_together() {
        let graph = super::Graph::default();
        let admitted = super::Admitted {
            graph: &graph,
            generated: Default::default(),
            module: "app".into(),
            go_version: String::new(),
            version: String::new(),
        };
        let path = "deep/".repeat(103) + "pkg";
        let node = super::Node {
            for_test: format!("app/{path}"),
            ..Default::default()
        };
        assert!(admitted.copy_piece(&node, "helper").is_some());
        assert!(admitted.copy_piece(&node, &path).is_none());
    }

    #[test]
    fn package_index_preserves_listing_order_and_full_test_ids() {
        let graph = read(
            "go.mod",
            "evaluate/graph/linux-arm64",
            b"Pz\0Iapp\0Papp [app.test]\0Papp\0Nfirst\0Papp\0Nsecond\0Pz\0",
        )
        .unwrap();
        assert_eq!(graph.nodes[0].id, "z");
        assert_eq!(
            graph.node(&graph.nodes[0].imports[0]).unwrap().name,
            "first"
        );
        assert!(std::ptr::eq(
            graph.node("app [app.test]").unwrap(),
            &graph.nodes[1]
        ));
        assert!(graph.node("missing").is_none());
        assert_eq!(graph.first_duplicate, Some(3));
    }

    #[test]
    fn a_plan_shares_each_platform_graph_within_one_module() {
        use crate::vet_tests::left_of;
        let arm = "evaluate/graph/linux-arm64";
        let amd = "evaluate/graph/linux-amd64";
        let mut other = left_of(arm, b"Pother\0".to_vec());
        other.root = "other".into();
        let mut output = left_of(arm, b"Poutput\0".to_vec());
        output.path = "generated".into();
        let results = [
            other,
            output,
            left_of(arm, b"Parm\0Mapp\0m\0Idep\0Olinux/arm64\0".to_vec()),
            left_of(amd, b"Pamd\0Olinux/amd64\0".to_vec()),
        ];
        let graphs = super::Graphs::new("app", &results);
        let first = graphs.get(arm).unwrap().unwrap();
        assert!(std::ptr::eq(first, graphs.get(arm).unwrap().unwrap()));
        assert_eq!(first.nodes[0].path(), "arm");
        assert_eq!(graphs.get(amd).unwrap().unwrap().nodes[0].path(), "amd");
        assert!(graphs.imported.contains("app"));
        let paths = graphs.paths.as_ref().unwrap();
        assert_eq!(paths.len(), 3);
        assert!(paths.contains("dep"));
    }

    #[test]
    fn unreadable_platform_keeps_imports_but_prevents_narrowing_fetches() {
        use crate::vet_tests::left_of;
        let graphs = super::Graphs::new(
            "app",
            &[
                left_of("evaluate/graph/linux-amd64", b"Nm\0".to_vec()),
                left_of("evaluate/graph/linux-arm64", b"Ppkg\0Mlocal\0m\0".to_vec()),
            ],
        );
        assert!(graphs.paths.is_none());
        assert!(graphs.imported.contains("local"));
        assert!(graphs.get("evaluate/graph/linux-amd64").unwrap().is_err());
    }

    #[test]
    fn a_graph_must_match_the_requested_platform() {
        let result = b"Papp\0Olinux/arm64\0";
        assert!(read("go.mod", "evaluate/graph/linux-arm64", result).is_ok());
        assert!(read("go.mod", "evaluate/graph/linux-amd64", result).is_err());
    }

    #[test]
    fn what_the_evaluation_printed_is_read_letter_by_letter() {
        let printed = b"Pexample.com/m\0Nm\0Mexample.com/m\0m\0G1.24\0Ifmt\0D/r/app\0ga.go\0ib_windows.go\0Xold new\0\nPfmt\0Nfmt\0S\0";
        let graph = read("app/go.mod", "evaluate/graph/linux-amd64", printed).unwrap();
        assert_eq!(graph.nodes.len(), 2);
        let m = &graph.nodes[0];
        assert_eq!(m.path(), "example.com/m");
        assert!(m.module.as_ref().unwrap().main);
        assert_eq!(m.go_files, ["a.go"]);
        assert_eq!(m.ignored, ["b_windows.go"]);
        assert_eq!(m.import_map, [("old".to_string(), "new".to_string())]);
        assert!(graph.nodes[1].standard);
        assert!(read("app/go.mod", "e", b"Nnothing\0").is_err());
    }

    #[test]
    fn a_version_is_read_by_its_numbers() {
        assert!(numbers("1.17") >= vec![1, 17]);
        assert!(numbers("1.16") < vec![1, 17]);
        assert!(numbers("1.21rc1") >= vec![1, 17]);
    }
}
