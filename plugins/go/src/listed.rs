//! What the go command says a module is made of, on each platform it is
//! asked of: `go list`, run as an evaluation of the module and read here.
//! Which files it builds, which packages are programs and what they are
//! named, which have tests and what they embed are the go command's to
//! say, by its build constraints and the platform; nothing here says it
//! again.

use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{beneath, join, Evaluation};

/// With no execution information, analysis must cover both supported
/// Linux workers. A configured worker determines the native test and vet
/// graph independently of any cross-compilation targets.
pub(super) fn workers<'a>(repo: &'a Repository) -> impl Iterator<Item = (&'a str, &'a str)> {
    let worker = repo.execution_platform().and_then(|p| p.split_once('/'));
    worker.into_iter().chain(
        [("linux", "amd64"), ("linux", "arm64")]
            .into_iter()
            .filter(move |_| worker.is_none()),
    )
}

/// What an evaluation asks of each package: where it is, its name and
/// import path, which name the program it is, the files it embeds, its
/// test files and the patterns they embed by. `-find` reads no dependency,
/// which an evaluation is not given; it resolves no test file's embed
/// patterns, which a further evaluation asks where there are some.
///
/// Each is written as a letter that says what it is and the value, ended
/// by a NUL, which no path holds, so that nothing is quoted: D a
/// package's directory, which begins it; U its module directory; N its name; I its import path,
/// where it has files of its own to build; E a file it embeds; F a test
/// file; T a pattern its tests embed by.
const ASKED: &str = concat!(
    r#"-f=D{{.Dir}}{{"\x00"}}U{{.Root}}{{"\x00"}}O{{context.GOOS}}/{{context.GOARCH}}{{"\x00"}}N{{.Name}}{{"\x00"}}{{if .GoFiles}}I{{.ImportPath}}{{"\x00"}}{{end}}"#,
    r#"{{range .EmbedFiles}}E{{.}}{{"\x00"}}{{end}}"#,
    r#"{{range .TestGoFiles}}F{{.}}{{"\x00"}}{{end}}"#,
    r#"{{range .XTestGoFiles}}F{{.}}{{"\x00"}}{{end}}"#,
    r#"{{range .TestEmbedPatterns}}T{{.}}{{"\x00"}}{{end}}"#,
    r#"{{range .XTestEmbedPatterns}}T{{.}}{{"\x00"}}{{end}}"#,
);

/// What a further evaluation asks of the packages whose tests embed
/// files: the files, as the go command resolves the patterns, written as
/// a package's own evaluation writes them (`ASKED`). It builds no test,
/// and needs `-test` to resolve them, which `-find` refuses; of the
/// packages `-test` adds, which build the tests, it writes nothing.
const ASKED_OF_TESTS: &str = concat!(
    r#"-f={{if not .ForTest}}D{{.Dir}}{{"\x00"}}U{{.Root}}{{"\x00"}}O{{context.GOOS}}/{{context.GOARCH}}{{"\x00"}}"#,
    r#"{{range .TestEmbedFiles}}E{{.}}{{"\x00"}}{{end}}"#,
    r#"{{range .XTestEmbedFiles}}E{{.}}{{"\x00"}}{{end}}{{end}}"#,
);

/// The name of the evaluation of a module for a platform.
pub(super) fn evaluation(os: &str, arch: &str) -> String {
    format!("{}/{os}-{arch}", frontseat_plugin::kinds::EVALUATE)
}

/// The name of the further evaluation of what the tests of a module's
/// packages embed, on a worker's platform.
fn of_tests(os: &str, arch: &str) -> String {
    format!("{}/tests/{os}-{arch}", frontseat_plugin::kinds::EVALUATE)
}

/// An evaluation of a module: the go command asked, offline and without
/// cgo as every action of the module is, for one platform, given the
/// module's own directory and nothing of a module nested in it
/// (`crate::inputs`); and, where `whole`, the whole repository too, as far
/// as its Go files' imports: a module of a go before graphs were pruned
/// that replaces another by a directory, whose go command reads the
/// go.mod of each module of its graph before it lists anything.
fn asking(
    name: String,
    os: &str,
    arch: &str,
    arguments: Vec<String>,
    whole: Option<&str>,
) -> Action {
    // The module alone: a workspace's go.work, which an evaluation is not
    // given anyway, would make it list others.
    let command = listing(arguments, os, arch).env("GOWORK", "off");
    Action::new(name, command)
        .tool("go")
        .evaluate(ResultSource::stdout())
        .inputs([Input::set(crate::inputs::LISTED)])
        .inputs(whole.map(crate::graph::discovery))
}

/// A go command that lists, offline and without cgo as every action of
/// the module is, for one platform.
pub(super) fn listing(arguments: Vec<String>, os: &str, arch: &str) -> Command {
    crate::actions::offline(arguments)
        .env("GOOS", os)
        .env("GOARCH", arch)
}

/// `go list` asked these, with the tags the module is built with, of
/// every package of the module.
pub(super) fn of_every_package(asked: &[&str], tags: &[String]) -> Vec<String> {
    let mut arguments: Vec<String> = asked.iter().map(|v| v.to_string()).collect();
    if !tags.is_empty() {
        arguments.extend(["-tags".to_string(), tags.join(",")]);
    }
    arguments.push("./...".into());
    arguments
}

/// What runs a module's first listing of a platform where no graph is
/// listed for it: the search for each Go file that holds a directive
/// line (`crate::generate`), and then the listing.
const SEARCHED: &str = concat!("set -e\n", searched!(), "exec \"$@\"\n");

/// The evaluation of a module for a platform: `go list` of every package
/// of it, with the tags it is built with. A module's first listing of the
/// platform (`first`, as Analyze declares it) says first each Go file
/// that holds a directive line (`SEARCHED`); one a Plan asks further,
/// where the graph could not say the packages, does not, its module's
/// first listing having said it.
pub(super) fn evaluate(
    os: &str,
    arch: &str,
    tags: &[String],
    whole: Option<&str>,
    first: bool,
) -> Action {
    let listing: &[&str] = &["go", "list", "-e", "-find", ASKED];
    let arguments = match first {
        true => of_every_package(
            &[&["sh", "-c", SEARCHED, "listing"], listing].concat(),
            tags,
        ),
        false => of_every_package(listing, tags),
    };
    asking(evaluation(os, arch), os, arch, arguments, whole)
}

/// One package as an evaluation writes it (`ASKED`).
#[derive(Default)]
struct Written<'a> {
    dir: &'a str,
    module_dir: &'a str,
    name: &'a str,
    import_path: &'a str,
    embeds: Vec<&'a str>,
    tests: Vec<&'a str>,
    test_patterns: Vec<&'a str>,
}

/// A package of a module, on one platform, as the go command says it.
#[derive(Default)]
pub(super) struct Package {
    /// Its directory, within the module: empty for the module's own.
    pub(super) directory: String,
    /// What the go command names the program it is, where it is one:
    /// the name of its target.
    pub(super) program: Option<String>,
    /// The files it embeds, within the module.
    pub(super) embeds: Vec<String>,
    /// Its test files, within the module.
    pub(super) tests: Vec<String>,
    /// Whether its tests embed files.
    pub(super) tests_embed: bool,
}

/// What the go command says of a module on one platform.
pub(super) struct Listing {
    pub(super) os: String,
    pub(super) arch: String,
    /// Its packages, in the order of their directories.
    pub(super) packages: Vec<Package>,
}

/// What every evaluation of a module said, read.
pub(super) struct Listed {
    /// On each platform it was asked of, by the order of their names.
    pub(super) listings: Vec<Listing>,
    /// The files its packages' tests embed, within the module, as the go
    /// command resolved them; nothing where none does.
    pub(super) test_embeds: Vec<String>,
    /// The further evaluations a module needs, of what its tests embed:
    /// those still to run among them.
    pub(super) further: Vec<Action>,
    /// Whether every further evaluation has run.
    pub(super) complete: bool,
    /// Each Go file beneath the module that its first listings said holds
    /// a directive line (`crate::generate::said`), each once, sorted.
    pub(super) directed: Vec<String>,
}

impl Listed {
    /// The listing of a platform, where the module was evaluated for it.
    pub(super) fn of(&self, os: &str, arch: &str) -> Option<&Listing> {
        self.listings
            .iter()
            .find(|listing| listing.os == os && listing.arch == arch)
    }
}

/// A package's directory within its module, from the path the go
/// command names it by: beneath the one root every action runs at.
pub(super) fn within(
    repo: &Repository,
    root: &str,
    manifest: &str,
    dir: &str,
    name: &str,
) -> Result<String, Error> {
    let at_root = repo.root().trim_end_matches('/');
    // A module at the repository's root is at the root itself.
    let module = if root.is_empty() {
        at_root.to_string()
    } else {
        join(at_root, root)
    };
    relative(&module, dir, manifest, name)
}

fn relative(module: &str, dir: &str, manifest: &str, name: &str) -> Result<String, Error> {
    if dir == module {
        return Ok(String::new());
    }
    beneath(module, dir)
        .filter(|path| path.split('/').all(|part| !matches!(part, "" | "." | "..")))
        .map(str::to_string)
        .ok_or_else(|| {
            unread(
                manifest,
                name,
                &format!("it names a package at {dir}, outside the module"),
            )
        })
}

impl Written<'_> {
    fn directory(
        &self,
        repo: &Repository,
        root: &str,
        manifest: &str,
        name: &str,
    ) -> Result<String, Error> {
        // A dynamic worker root is private to this invocation of go list.
        if repo.root().is_empty() {
            if !self.module_dir.starts_with('/') || self.module_dir == "/" {
                return Err(unread(
                    manifest,
                    name,
                    "it names no absolute module directory",
                ));
            }
            return relative(self.module_dir, self.dir, manifest, name);
        }
        within(repo, root, manifest, self.dir, name)
    }
}

/// An evaluation whose answer is not as the go command writes one.
pub(super) fn unread(manifest: &str, evaluation: &str, why: &str) -> Error {
    Error::invalid(
        "unread-evaluation",
        manifest,
        format!("what {evaluation} left could not be read: {why}"),
        "Run the evaluation's go list in the module, and fix what it says.",
    )
}

/// Each value an evaluation printed, by the letter that says what it is:
/// a NUL after each, and a newline after each package, as `go list -f`
/// ends each.
pub(super) fn letters<'a>(
    manifest: &str,
    name: &str,
    content: &'a [u8],
) -> Result<Vec<(char, &'a str)>, Error> {
    let text =
        std::str::from_utf8(content).map_err(|_| unread(manifest, name, "it is not UTF-8"))?;
    Ok(text
        .split('\0')
        .filter_map(|item| {
            let item = item.trim_start_matches('\n');
            let mut letters = item.chars();
            let what = letters.next()?;
            Some((what, letters.as_str()))
        })
        .collect())
}

pub(super) fn check_platform(manifest: &str, name: &str, value: &str) -> Result<(), Error> {
    let expected = name.rsplit('/').next().and_then(|p| p.split_once('-'));
    if expected.is_some() && expected == value.split_once('/') {
        return Ok(());
    }
    Err(Error::invalid(
        "go-execution-platform",
        manifest,
        format!("Go reported {value} for {name}"),
        "Remove GOOS and GOARCH overrides and declare cross-build targets in the catalog.",
    ))
}

/// Each package of what one evaluation printed (`ASKED`): a NUL after
/// each value, and a newline after each package, as `go list -f` ends
/// each.
fn written<'a>(manifest: &str, name: &str, content: &'a [u8]) -> Result<Vec<Written<'a>>, Error> {
    let mut packages: Vec<Written> = Vec::new();
    // Each file that holds a directive line, which a first listing says
    // before its packages (`crate::generate::said`), is passed by.
    let (_, content) = crate::generate::said(content);
    for (what, value) in letters(manifest, name, content)? {
        if what == 'D' {
            packages.push(Written {
                dir: value,
                ..Written::default()
            });
            continue;
        }
        let Some(package) = packages.last_mut() else {
            return Err(unread(manifest, name, "it says something of no package"));
        };
        match what {
            'O' => check_platform(manifest, name, value)?,
            'U' => package.module_dir = value,
            'N' => package.name = value,
            'I' => package.import_path = value,
            'E' => package.embeds.push(value),
            'F' => package.tests.push(value),
            'T' => package.test_patterns.push(value),
            _ => return Err(unread(manifest, name, "it says what no evaluation asks")),
        }
    }
    Ok(packages)
}

/// The module's own packages, as its own evaluation would print them
/// (`ASKED`), of what it is built of, whole (`crate::graph`): those the
/// listing's pattern names, of the module itself and not another of a
/// workspace beneath it, but the test mains it lists of their tests.
/// None where the graph names none of the module's packages (a
/// workspace that does not use the module lists none of it, nor does a
/// module of no package, which its own evaluation says), lists one of
/// no module, or one of the module embeds files or its tests do: the
/// graph keeps the go command's cache beneath the module, where a
/// pattern may match it, which the module's own evaluation does not.
fn of_graph<'a>(graph: &'a crate::graph::Graph, module: &str) -> Option<Vec<Written<'a>>> {
    let ours = |node: &crate::graph::Node| {
        node.module
            .as_ref()
            .is_some_and(|of| of.main && of.path == module)
    };
    let mut printed = Vec::new();
    for node in graph
        .nodes
        .iter()
        .filter(|node| node.listed && node.for_test.is_empty() && ours(node))
        // Nor the test main the go command lists for a package's tests.
        .filter(|node| !graph.testmain(node))
    {
        if !node.embed_patterns.is_empty() || node.test_embeds {
            return None;
        }
        let path = node.path();
        let external = format!("{path}_test");
        let variant = |id: &str| {
            graph.nodes.iter().find(|each| {
                // And not a package it imports built again for its
                // tests (with a profile, `recompileForTest`), which
                // the pattern does not name.
                each.listed
                    && each.dir == node.dir
                    && each.for_test == path
                    && each.path() == id
                    && ours(each)
            })
        };
        // Its test files: those of it built again with its tests, which
        // are its own and then its tests' (`load.TestPackagesFor`), and
        // those of its external tests.
        let mut tests: Vec<&str> = Vec::new();
        if let Some(with_tests) = variant(path) {
            let own = |file: &&String| !node.go_files.contains(file);
            tests.extend(with_tests.go_files.iter().filter(own).map(String::as_str));
        }
        if let Some(external) = variant(&external) {
            tests.extend(external.go_files.iter().map(String::as_str));
        }
        printed.push(Written {
            dir: &node.dir,
            module_dir: &node.module_dir,
            name: &node.name,
            import_path: if node.go_files.is_empty() { "" } else { path },
            embeds: Vec::new(),
            tests,
            test_patterns: Vec::new(),
        });
    }
    // A package the go command could not say the module of, which it
    // does of one it fails to load early (a program it cannot link for
    // the platform), may be the module's: what is read is then not all
    // of it.
    let unaccounted = graph
        .nodes
        .iter()
        .any(|node| node.listed && !node.standard && node.module.is_none());
    (!printed.is_empty() && !unaccounted).then_some(printed)
}

/// Reads what a module's evaluations left: those for each platform it
/// was evaluated for, and, where a package's tests embed files on a
/// worker's platform, the further evaluation of what they embed there,
/// which is declared here where it has not run.
pub(super) fn read(
    repo: &Repository,
    root: &str,
    module: &str,
    evaluations: &[Evaluation],
    graphs: &crate::graph::Graphs,
    tags: &[String],
    given_whole: Option<&str>,
) -> Result<Listed, Error> {
    let manifest = join(root, "go.mod");
    let left = |name: &str| {
        evaluations
            .iter()
            .find(|evaluation| evaluation.root == root && evaluation.action == name)
    };
    let mut listings = Vec::new();
    let mut further = Vec::new();
    let mut test_embeds = Vec::new();
    let mut directed = Vec::new();
    let mut complete = true;
    for evaluation in evaluations
        .iter()
        .filter(|evaluation| evaluation.root == root && evaluation.path.is_empty())
    {
        let piece = evaluation
            .action
            .strip_prefix(frontseat_plugin::kinds::EVALUATE)
            .and_then(|piece| piece.strip_prefix('/'));
        // A platform's own evaluation, `evaluate/<os>-<arch>`, and not
        // a further one of what tests embed; or, where the module has
        // none for a platform, what it is built of there, whole
        // (`crate::graph`), which says all its own does and what its
        // tests embed beside.
        let own = piece.filter(|platform| !platform.contains('/'));
        let whole = piece
            .and_then(|piece| piece.strip_prefix("graph/"))
            .filter(|platform| !platform.contains('/'));
        let Some((os, arch)) = own.or(whole).and_then(|platform| platform.split_once('-')) else {
            continue;
        };
        // What a first listing says of the files that hold a directive
        // line, whatever becomes of the rest of it.
        directed.extend(crate::generate::said(&evaluation.content).0);
        let printed = match whole {
            None => written(&manifest, &evaluation.action, &evaluation.content)?,
            // A graph of a platform the module has its own evaluation
            // for says nothing more of it.
            Some(_) if left(&self::evaluation(os, arch)).is_some() => continue,
            Some(_) => {
                // Where the graph cannot say the module's packages
                // (`of_graph`), the module's own evaluation of the
                // platform says them, and is asked.
                let entries = match graphs.get(&evaluation.action) {
                    Some(Ok(graph)) => of_graph(graph, module),
                    Some(Err(e)) if e.reason != "unread-evaluation" => return Err(e.clone()),
                    _ => None,
                };
                let Some(printed) = entries else {
                    further.push(self::evaluate(os, arch, tags, given_whole, false));
                    complete = false;
                    continue;
                };
                printed
            }
        };
        // What the module's packages are, from what its evaluation
        // printed.
        let mut packages = Vec::new();
        for each in printed {
            let directory = each.directory(repo, root, &manifest, &evaluation.action)?;
            let file = |name: &&str| join(&directory, name);
            // Named as the go command names the program it builds of
            // the package (its DefaultExecName), and not by where it
            // would install it, which says no name where GOBIN is set
            // and the platform is not the go command's own.
            let program = (each.name == "main")
                .then(|| crate::programs::exec_name(each.import_path))
                .flatten()
                .map(str::to_string);
            packages.push(Package {
                program,
                embeds: each.embeds.iter().map(file).collect(),
                tests: each.tests.iter().map(file).collect(),
                tests_embed: !each.test_patterns.is_empty(),
                directory,
            });
        }
        packages.sort_by(|a, b| a.directory.cmp(&b.directory));
        if workers(repo).any(|p| p == (os, arch)) {
            let embedding: Vec<String> = packages
                .iter()
                .filter(|package| package.tests_embed)
                .map(|package| {
                    if package.directory.is_empty() {
                        ".".to_string()
                    } else {
                        format!("./{}", package.directory)
                    }
                })
                .collect();
            if !embedding.is_empty() {
                let name = of_tests(os, arch);
                let mut arguments: Vec<String> = ["go", "list", "-e", "-test", ASKED_OF_TESTS]
                    .map(str::to_string)
                    .to_vec();
                if !tags.is_empty() {
                    arguments.extend(["-tags".to_string(), tags.join(",")]);
                }
                // The packages by their directories, after "--": what
                // follows is no flag of the go command's.
                arguments.push("--".into());
                arguments.extend(embedding);
                further.push(asking(name.clone(), os, arch, arguments, given_whole));
                match left(&name) {
                    Some(evaluated) => {
                        for each in written(&manifest, &name, &evaluated.content)? {
                            let directory = each.directory(repo, root, &manifest, &name)?;
                            test_embeds
                                .extend(each.embeds.iter().map(|file| join(&directory, file)));
                        }
                    }
                    None => complete = false,
                }
            }
        }
        listings.push(Listing {
            os: os.to_string(),
            arch: arch.to_string(),
            packages,
        });
    }
    test_embeds.sort();
    test_embeds.dedup();
    directed.sort();
    directed.dedup();
    Ok(Listed {
        listings,
        test_embeds,
        further,
        complete,
        directed,
    })
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn package_paths_stay_within_the_module_of_the_listing() {
        let packages = written(
            "app/go.mod",
            "listing",
            b"D/worker/a/app/pkg\0U/worker/a/app\0Npkg\0",
        )
        .unwrap();
        let package = &packages[0];
        let directory = |dir: &str| relative(package.module_dir, dir, "app/go.mod", "listing");
        assert_eq!(directory(package.dir).unwrap(), "pkg");
        assert_eq!(directory(package.module_dir).unwrap(), "");
        for outside in [
            "/worker/b/app/pkg",
            "/worker/a/application",
            "/worker/a/app/../other",
        ] {
            assert!(directory(outside).is_err());
        }
    }
}
#[test]
fn planning_rejects_wrong_platform_in_graph_and_direct_listings() {
    use crate::vet_tests::left_of;
    use frontseat_plugin_test::TestPlugin;
    let host = frontseat_plugin_test::TestHost::new(frontseat_plugin_test::Files::new());
    let context = TestPlugin::new(crate::served())
        .context(Profile::Development)
        .root("/repo")
        .execution_platform("linux/arm64");
    let repo = context.repository(&host);
    for (action, prefix) in [
        ("evaluate/graph/linux-arm64", "Papp"),
        ("evaluate/linux-arm64", "D/repo/app"),
        ("evaluate/tests/linux-arm64", "D/repo/app"),
    ] {
        for arch in ["amd64", "arm64"] {
            let bytes = format!("{prefix}\0Olinux/{arch}\0").into_bytes();
            let result = if action.contains("/tests/") {
                crate::listed::written("app/go.mod", action, &bytes).map(|_| ())
            } else {
                let evaluations = [left_of(action, bytes)];
                crate::listed::read(
                    &repo,
                    "app",
                    "app",
                    &evaluations,
                    &crate::graph::Graphs::new("app", &evaluations),
                    &[],
                    None,
                )
                .map(|_| ())
            };
            assert_eq!(result.is_ok(), arch == "arm64", "{action}: {result:?}");
        }
    }
}
