//! A module's `//go:generate` directives (`crate::generate`): each first
//! listing of a module says each Go file beneath it that holds a line
//! the go command takes for a directive, and a module where one of them
//! is a file `go generate ./...` reaches is given one action that runs
//! them all in place, told and given as its compile is, with every tool
//! the repository pins. Held here by the go command and the listing's
//! shell themselves: each evaluation is run over what it selects, and the
//! module planned from what it printed, whatever the build is.

use crate::go_command_tests::named;
use crate::vet_tests::go_version;
use frontseat_plugin::prelude::*;
use frontseat_plugin_test::{TestContext, TestPlugin, Written};

/// A module with a directive in a package and in a test file, a fixture
/// beneath testdata, and a module nested beneath it with a directive of
/// its own, in which the go command generates nothing.
const DIRECTED: &[(&str, &str)] = &[
    ("app/go.mod", "module example.com/app\n\ngo 1.24\n"),
    (
        "app/lib/lib.go",
        "package lib\n\n//go:generate sh -c \"echo generated > zz.txt\"\n\nconst A = 1\n",
    ),
    (
        "app/lib/lib_test.go",
        "package lib\n\n//go:generate echo from a test\n",
    ),
    ("app/lib/testdata/input.txt", "read by a directive\n"),
    (
        "app/nested/go.mod",
        "module example.com/nested\n\ngo 1.24\n",
    ),
    (
        "app/nested/n.go",
        "package nested\n\n//go:generate echo nested\n",
    ),
];

/// The context a module is planned in: production, the go the test is
/// given pinned and two tools besides, and shipped for two platforms. It
/// says nothing of what the build is: a build and a generate are planned
/// alike.
fn context(plugin: &TestPlugin<impl Plugin>, written: &Written) -> TestContext {
    plugin
        .context(Profile::Production)
        .tool("go", &go_version(written))
        .tool("node", "24")
        .tool("buf", "1.75.0")
        .platform("linux/amd64")
        .platform("darwin/arm64")
}

/// The module at `root` analyzed and planned as the host plans it, each
/// evaluation's result read where it says (the testkit's planned): the
/// project and the actions of the last Plan.
fn planned(written: &Written, root: &str) -> (Project, Vec<Action>) {
    let plugin = TestPlugin::new(crate::served());
    written.planned(&plugin, &context(&plugin, written), root)
}

/// What an evaluation printed, run over what it selects, and over each
/// of `beside`, a path from the root and its content, staged with it.
fn listed(written: &Written, project: &Project, name: &str, beside: &[(&str, &str)]) -> Vec<u8> {
    let action = named(&project.actions, name);
    written.stage(&written.selected(project, action));
    for (path, content) in beside {
        let at = written.root.join(path);
        std::fs::create_dir_all(at.parent().unwrap()).unwrap();
        std::fs::write(at, content).unwrap();
    }
    let printed = written.run(project, action, &[]);
    assert!(
        printed.status.success(),
        "{name}: {}",
        String::from_utf8_lossy(&printed.stderr)
    );
    printed.stdout
}

/// Each file a listing said holds a directive line, as it said it: a
/// `W` and the path from the module, before any package.
fn directed(printed: &[u8]) -> Vec<String> {
    let mut named: Vec<String> = printed
        .split(|byte| *byte == 0)
        .map(|item| item.strip_prefix(b"\n").unwrap_or(item))
        .take_while(|item| !item.starts_with(b"P") && !item.starts_with(b"D"))
        .filter_map(|item| item.strip_prefix(b"W"))
        .map(|name| String::from_utf8(name.to_vec()).unwrap())
        .collect();
    named.sort();
    named
}

/// The inputs of the compile that are what it reads beside its own
/// module: neither a set of its own files, nor a file it embeds, nor
/// the cache compiled for it.
fn beside_the_module(compile: &Action) -> Vec<Input> {
    compile
        .inputs
        .iter()
        .filter(|input| {
            let said = format!("{input:?}");
            !said.contains("InputSet")
                && !said.contains("compile-dependencies")
                && !said.contains("compile-workspace")
        })
        .cloned()
        .collect()
}

/// A module whose listing named a file with a directive is given one
/// producer, `generate`, whatever the build: a build that changes the
/// module's files in place, less the module nested in it, and leaves,
/// exports and says nothing else; `go generate ./...` where the module
/// is, told as its compile is, given what its listing is given (which
/// takes what is generated into it) and all of the module whole (a
/// fixture too), what its compile reads beside it, and every tool the
/// repository pins, the go command first. Nothing else asks of the
/// directives: no evaluation, and no set of the project's.
#[test]
fn a_module_with_a_directive_is_given_one_producer_that_changes_it_in_place() {
    let written = crate::programs::written("generate-directed", DIRECTED);
    let (project, actions) = planned(&written, "app");

    assert!(
        !project
            .actions
            .iter()
            .any(|a| a.name.starts_with("evaluate/generate")),
        "{:?}",
        project.actions.iter().map(|a| &a.name).collect::<Vec<_>>()
    );
    assert!(
        !project
            .input_sets
            .iter()
            .any(|set| set.name == "generating"),
        "no set is declared for the producer"
    );
    let generate = named(&actions, "generate");
    assert_eq!(
        actions.iter().filter(|a| a.name == "generate").count(),
        1,
        "one producer for the module"
    );
    assert!(matches!(generate.kind, Some(ActionKind::Build(_))));
    let changes = generate.changes.as_ref().expect("it changes the module");
    assert_eq!(changes.patterns, ["**", "!nested/**"]);
    assert_eq!(changes.configuration, "");
    assert!(generate.outputs.is_empty());
    assert!(generate.exports.is_empty());
    assert!(generate.platform.is_empty());
    assert!(!generate.versioned);
    let command = generate.command.as_ref().unwrap();
    assert_eq!(command.arguments, ["go", "generate", "./..."]);
    assert_eq!(command.directory, "");
    let compile = named(&actions, "compile").command.as_ref().unwrap();
    assert_eq!(command.environment, compile.environment);
    assert_eq!(generate.tools, ["go", "buf", "node"]);
    assert_eq!(
        generate.inputs[..3],
        [
            Input::set(crate::inputs::LISTED),
            Input::source_all("**"),
            Input::source("!nested/**"),
        ]
    );
}

/// The listing's shell, run over a module by each first listing of it
/// (the graph of the platform built apart, and the plain listing of the
/// other worker's), names each Go file that holds a line beginning
/// `//go:generate` and a space or a tab, as the go command tests a line:
/// in a package, in a test, and beneath testdata, whose name holds a
/// newline and is one name (staged beside what the listing selects: the
/// testkit selects no such name, where the host does). Not a file that says `//go:generated`, the
/// words mid-line, or a directive beneath a space; nor a file that is no
/// Go file.
#[test]
fn each_first_listing_names_each_go_file_with_a_directive_line() {
    let written = crate::programs::written(
        "generate-listed",
        &[
            ("app/go.mod", "module example.com/app\n\ngo 1.24\n"),
            (
                "app/a.go",
                "package a\n\nimport \"fmt\"\n\nvar _ = fmt.Sprint\n\n//go:generate echo a\n",
            ),
            ("app/b_test.go", "package a\n\n//go:generate\techo b\n"),
            (
                "app/c.go",
                "package a\n\n//go:generated echo c\nvar c = 1 //go:generate echo c\n // go:generate echo c\n",
            ),
            ("app/d.txt", "//go:generate echo d\n"),
        ],
    );
    let (project, _) = planned(&written, "app");
    let newline = [("app/testdata/new\nline.go", "//go:generate echo e\n")];
    let want = ["./a.go", "./b_test.go", "./testdata/new\nline.go"];
    for name in ["evaluate/graph/linux-amd64", "evaluate/linux-arm64"] {
        assert_eq!(
            directed(&listed(&written, &project, name, &newline)),
            want,
            "{name}"
        );
    }
}

/// A file `go generate ./...` never reaches declares no producer: beneath
/// testdata, beneath a package of a vendor directory, a directory or a file whose name begins with `_` or
/// `.`, or a module nested in this one, which a listing given the whole
/// repository walks (here under a workspace). The control: the same
/// directive in a package of the module declares one, and so does one in
/// a package directory named vendor, which the pattern names, and one in
/// a module whose own directory is beneath one named `_tools`.
#[test]
fn a_directive_go_generate_never_reaches_declares_no_producer() {
    let directive = "package x\n\n//go:generate echo x\n";
    let unreached: &[(&str, &str)] = &[
        ("go.work", "go 1.24\n\nuse (\n\t./app\n\t./app/nested\n)\n"),
        ("app/go.mod", "module example.com/app\n\ngo 1.24\n"),
        ("app/main.go", "package main\n\nfunc main() {}\n"),
        ("app/testdata/x.go", directive),
        ("app/lib/testdata/x.go", directive),
        ("app/vendor/example.com/v/x.go", directive),
        ("app/_x/x.go", directive),
        ("app/.x/x.go", directive),
        ("app/_x.go", directive),
        ("app/.x.go", directive),
        (
            "app/nested/go.mod",
            "module example.com/nested\n\ngo 1.24\n",
        ),
        ("app/nested/n.go", directive),
    ];
    let written = crate::programs::written("generate-unreached", unreached);
    let (project, actions) = planned(&written, "app");
    let graph = directed(&listed(
        &written,
        &project,
        "evaluate/graph/linux-amd64",
        &[],
    ));
    assert!(
        graph.contains(&"./nested/n.go".to_string()) && graph.contains(&"./_x/x.go".to_string()),
        "the listing walked none of them: {graph:?}"
    );
    assert!(
        !actions.iter().any(|a| a.name == "generate"),
        "{:?}",
        actions.iter().map(|a| &a.name).collect::<Vec<_>>()
    );

    for directed in ["app/lib/lib.go", "app/x/vendor/v.go"] {
        let mut reached = unreached.to_vec();
        reached.push((directed, directive));
        let written = crate::programs::written("generate-reached", &reached);
        let (_, actions) = planned(&written, "app");
        assert!(actions.iter().any(|a| a.name == "generate"), "{directed}");
    }

    let tools = crate::programs::written(
        "generate-tools",
        &[
            ("_tools/app/go.mod", "module example.com/app\n\ngo 1.24\n"),
            ("_tools/app/x.go", directive),
        ],
    );
    let (_, actions) = planned(&tools, "_tools/app");
    assert!(actions.iter().any(|a| a.name == "generate"));
}

/// A module of a repository's workspace runs its directives as its
/// compile is built: in the workspace (`GOWORK` empty, so the go command
/// finds the go.work above it), given the go.work and the module of the
/// workspace it is built with, as its compile is.
#[test]
fn a_module_of_a_workspace_runs_its_directives_as_its_compile_is_built() {
    let written = crate::programs::written(
        "generate-workspace",
        &[
            (
                "go.work",
                "go 1.24\n\nuse (\n\t./app\n\t./lib\n)\n",
            ),
            (
                "app/go.mod",
                "module example.com/app\n\ngo 1.24\n\nrequire example.com/lib v0.0.0\n",
            ),
            (
                "app/main.go",
                "package main\n\nimport \"example.com/lib\"\n\n//go:generate go run example.com/lib/gen\n\nfunc main() { println(lib.A) }\n",
            ),
            ("lib/go.mod", "module example.com/lib\n\ngo 1.24\n"),
            ("lib/lib.go", "package lib\n\nconst A = 1\n"),
            ("lib/gen/main.go", "package main\n\nfunc main() {}\n"),
        ],
    );
    let (_, actions) = planned(&written, "app");
    let generate = named(&actions, "generate");
    let compile = named(&actions, "compile");
    let command = generate.command.as_ref().unwrap();
    assert_eq!(
        command.environment.get("GOWORK").map(String::as_str),
        Some("")
    );
    assert_eq!(
        command.environment,
        compile.command.as_ref().unwrap().environment
    );
    let beside = beside_the_module(compile);
    assert!(beside.contains(&Input::source("../go.work")), "{beside:?}");
    assert!(
        beside.contains(&Input::dependency(
            Coordinate {
                ecosystem: "go".into(),
                name: "example.com/lib".into(),
            },
            "{root}"
        )),
        "{beside:?}"
    );
    for input in &beside {
        assert!(
            generate.inputs.contains(input),
            "{input:?} of {:?}",
            generate.inputs
        );
    }
}

/// A module that has no tests and fetches what it is built with: its
/// producer reads each fetch, every go.mod and archive the lock locks,
/// directly, and nothing gathers them (`gather-modules/whole`), as no
/// test reads them. The control: the same module with a test has that
/// gathering, as without a directive, and its producer reads it.
#[test]
fn the_producer_of_an_untested_module_reads_each_fetch_and_nothing_gathers_them() {
    let sums = "example.com/dep0 v1.0.0 h1:A=\nexample.com/dep0 v1.0.0/go.mod h1:B=\n";
    let module = (
        "app/go.mod",
        "module example.org/app\n\ngo 1.21\n\nrequire example.com/dep0 v1.0.0\n",
    );
    let main = (
        "app/main.go",
        "package main\n\n//go:generate echo x\n\nfunc main() {}\n",
    );
    let untested =
        crate::programs::written("generate-untested", &[module, main, ("app/go.sum", sums)]);
    let (_, actions) = planned(&untested, "app");
    let names: Vec<&String> = actions.iter().map(|a| &a.name).collect();
    assert!(
        !names.iter().any(|name| name.starts_with("gather-modules")),
        "{names:?}"
    );
    let generate = named(&actions, "generate");
    for fetch in [
        "fetch/example.com/dep0@v1.0.0",
        "fetch/example.com/dep0@v1.0.0/go.mod",
    ] {
        assert!(
            generate.inputs.contains(&Input::output(fetch)),
            "{fetch} of {:?}",
            generate.inputs
        );
    }

    let tested = crate::programs::written(
        "generate-tested",
        &[
            module,
            main,
            ("app/go.sum", sums),
            (
                "app/main_test.go",
                "package main\n\nimport \"testing\"\n\nfunc TestMain(t *testing.T) {}\n",
            ),
        ],
    );
    let (_, actions) = planned(&tested, "app");
    let generate = named(&actions, "generate");
    assert!(generate
        .inputs
        .contains(&Input::output(crate::work::GATHERED_WHOLE)));
}

/// A module with a directive, a malformed one among them, is planned
/// action for action as the same module without it, but for its one
/// producer, which no build but a generate keeps: the same names, each
/// declared the same, and the same sets. The control: the module
/// without the directive has no producer.
#[test]
fn a_module_with_a_directive_is_planned_as_without_it_but_for_its_producer() {
    let test = (
        "app/lib/lib_test.go",
        "package lib\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {}\n",
    );
    let malformed = &[
        ("app/go.mod", "module example.com/app\n\ngo 1.24\n"),
        (
            "app/lib/lib.go",
            "package lib\n\n//go:generate echo \"never closed\n\nconst A = 1\n",
        ),
        test,
    ];
    let plain = &[
        ("app/go.mod", "module example.com/app\n\ngo 1.24\n"),
        ("app/lib/lib.go", "package lib\n\nconst A = 1\n"),
        test,
    ];
    // Each written where the other was, after it, so that what names
    // where an action is staged names the same.
    let of = |files: &[(&str, &str)]| {
        let written = crate::programs::written("generate-planned", files);
        planned(&written, "app")
    };
    let (directed_project, mut directed) = of(malformed);
    let (plain_project, undirected) = of(plain);
    assert!(directed.iter().any(|a| a.name == "generate"));
    assert!(!undirected.iter().any(|a| a.name == "generate"));
    directed.retain(|a| a.name != "generate");
    assert_eq!(directed, undirected);
    assert_eq!(directed_project.actions, plain_project.actions);
    assert_eq!(directed_project.input_sets, plain_project.input_sets);
}

/// A name a first listing says that is not UTF-8 is still a name, taken
/// as one `go generate ./...` may reach, and what the listing says after
/// it, its packages, is read as the go command wrote it. The control: a
/// listing that says no such file has none, and its packages are all of
/// it.
#[test]
fn a_name_that_is_not_utf8_is_a_name_and_the_packages_after_it_are_read() {
    let printed = b"W./a\xff.go\0W./b.go\0D/root/app\0Nmain\0\n";
    let named = crate::generate::named(printed);
    assert_eq!(named.len(), 2);
    assert!(crate::generate::reached(&named, &[]));
    assert_eq!(crate::generate::listed(printed), b"D/root/app\0Nmain\0\n");
    let plain = b"D/root/app\0Nmain\0\n";
    assert!(crate::generate::named(plain).is_empty());
    assert_eq!(crate::generate::listed(plain), plain);
}
