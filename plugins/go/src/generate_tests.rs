//! A module's `//go:generate` directives (`crate::generate`): each module
//! is asked once, whatever it ships for, whether it has any, by the go
//! command (`go generate -n`, read from its standard error), and one that
//! has some is given one action that runs them all in place, told and
//! given as its compile is, with every tool the repository pins. Held
//! here by the go command itself: each evaluation is run over what it
//! selects, and the module planned from what it printed.

use crate::go_command_tests::named;
use crate::vet_tests::go_version;
use frontseat_plugin::prelude::*;
use frontseat_plugin_test::{TestContext, TestPlugin, Written};

/// The evaluation that asks whether a module has a directive.
const ASKED: &str = "evaluate/generate";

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
/// given pinned and two tools besides, and shipped for two platforms.
fn context(plugin: &TestPlugin<impl Plugin>, written: &Written) -> TestContext {
    plugin
        .context(Profile::Production)
        .tool("go", &go_version(written))
        .tool("node", "24")
        .tool("buf", "1.75.0")
        .platform("linux/amd64")
        .platform("darwin/arm64")
        .generating()
}

/// The module at `root` analyzed and planned as the host plans it, each
/// evaluation's result read where it says (the testkit's planned): the
/// project, what the generate evaluation printed on its standard error,
/// and the actions of the last Plan.
fn planned(written: &Written, root: &str) -> (Project, Vec<u8>, Vec<Action>) {
    let plugin = TestPlugin::new(crate::served());
    let (project, actions) = written.planned(&plugin, &context(&plugin, written), root);
    let asked = project
        .actions
        .iter()
        .find(|action| action.name == ASKED)
        .expect("the generate evaluation");
    written.stage(&written.selected(&project, asked));
    let printed = written.run(&project, asked, &[]).stderr;
    (project, printed, actions)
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

/// A module whose go command printed a directive is given one producer,
/// `generate`: a build that changes the module's files in place, less
/// the module nested in it, and leaves, exports and says nothing else;
/// `go generate ./...` where the module is, told as its compile is,
/// given all of the module (a fixture too) and what its compile reads
/// beside it, and every tool the repository pins, the go command first.
/// The evaluation that said so is the go command's, asked once whatever
/// the module ships for, of what it scans, and read from standard error.
/// Before the plugin asked, no module had one.
#[test]
fn a_module_with_a_directive_is_given_one_producer_that_changes_it_in_place() {
    let written = crate::programs::written("generate-directed", DIRECTED);
    let (project, printed, actions) = planned(&written, "app");

    let asked: Vec<&Action> = project.actions.iter().filter(|a| a.name == ASKED).collect();
    assert_eq!(asked.len(), 1, "one evaluation, whatever the platforms");
    let command = asked[0].command.as_ref().unwrap();
    assert_eq!(
        command.arguments,
        ["go", "generate", "-n", "-mod=readonly", "./..."]
    );
    assert_eq!(
        command.environment.get("GOWORK").map(String::as_str),
        Some("off")
    );
    assert_eq!(
        command.environment.get("GOPROXY").map(String::as_str),
        Some("off")
    );
    assert_eq!(asked[0].tools, ["go"]);
    assert_eq!(
        asked[0].as_evaluation().unwrap().result,
        Some(ResultSource::stderr())
    );
    assert_eq!(asked[0].inputs, [Input::set(crate::inputs::TESTED)]);
    let printed = String::from_utf8(printed).unwrap();
    assert!(printed.contains("echo from a test"), "{printed}");
    assert!(!printed.contains("nested"), "{printed}");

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
    assert_eq!(generate.inputs[0], Input::set(crate::inputs::GENERATING));
    let set = project
        .input_sets
        .iter()
        .find(|set| set.name == crate::inputs::GENERATING)
        .unwrap();
    assert_eq!(
        set.inputs,
        [Input::source_all("**"), Input::source("!nested/**")]
    );
    assert!(set.excerpted.is_empty() && set.accepts_generated);
}

/// A module whose go command printed no directive, or only its own
/// words (`go: `, as of a module of no package), is given no producer,
/// and its actions are what they are where its evaluation said nothing:
/// today's. The control is the module with a directive, beside.
#[test]
fn a_module_whose_go_command_printed_no_directive_has_no_producer() {
    let quiet = crate::programs::written(
        "generate-quiet",
        &[
            ("app/go.mod", "module example.com/app\n\ngo 1.24\n"),
            (
                "app/lib/lib.go",
                "package lib\n\n// go:generate is no directive\n",
            ),
        ],
    );
    let (_, printed, actions) = planned(&quiet, "app");
    assert!(printed.is_empty(), "{}", String::from_utf8_lossy(&printed));
    assert!(!actions.iter().any(|a| a.changes.is_some()));
    assert!(!actions.iter().any(|a| a.name == "generate"));

    let empty = crate::programs::written(
        "generate-no-package",
        &[("app/go.mod", "module example.com/app\n\ngo 1.24\n")],
    );
    let (_, printed, actions) = planned(&empty, "app");
    let printed = String::from_utf8(printed).unwrap();
    assert!(printed.starts_with("go: "), "{printed}");
    assert!(!actions.iter().any(|a| a.name == "generate"));

    let directed = crate::programs::written("generate-control", DIRECTED);
    let (_, _, actions) = planned(&directed, "app");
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
    let (_, _, actions) = planned(&written, "app");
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

/// A build that does not generate is planned as it was before there was
/// any of this: a module with directives and no tests is given no
/// evaluation of them, no producer, no set of what a producer reads, and
/// nothing it needs (gather-modules/whole), whatever its directives say,
/// a malformed one among them. The control is the same module, of a
/// build that generates, which has each.
#[test]
fn a_build_that_does_not_generate_is_planned_as_if_there_were_no_directives() {
    let malformed = &[
        ("app/go.mod", "module example.com/app\n\ngo 1.24\n"),
        (
            "app/lib/lib.go",
            "package lib\n\n//go:generate echo \"never closed\n\nconst A = 1\n",
        ),
    ];
    let plain = &[
        ("app/go.mod", "module example.com/app\n\ngo 1.24\n"),
        ("app/lib/lib.go", "package lib\n\nconst A = 1\n"),
    ];
    let plugin = TestPlugin::new(crate::served());
    let of = |files: &[(&str, &str)], generating: bool| {
        let written = crate::programs::written(
            if generating {
                "generate-not-plain"
            } else {
                "generate-plain"
            },
            files,
        );
        let mut context = plugin
            .context(Profile::Production)
            .tool("go", &go_version(&written))
            .platform("linux/amd64");
        if generating {
            context = context.generating();
        }
        let (project, actions) = written.planned(&plugin, &context, "app");
        let mut names: Vec<String> = project
            .actions
            .iter()
            .chain(&actions)
            .map(|action| action.name.clone())
            .collect();
        names.sort();
        names.dedup();
        let sets: Vec<String> = project
            .input_sets
            .iter()
            .map(|set| set.name.clone())
            .collect();
        (names, sets)
    };
    let (directed, directed_sets) = of(malformed, false);
    let (undirected, undirected_sets) = of(plain, false);
    assert_eq!(directed, undirected);
    assert_eq!(directed_sets, undirected_sets);
    assert!(
        !directed
            .iter()
            .any(|name| name.starts_with("gather-modules/whole")),
        "{directed:?}"
    );
    // The control: generating, it asks, and declares the producer.
    let (generating, sets) = of(&DIRECTED[..3], true);
    assert!(generating.contains(&ASKED.to_string()), "{generating:?}");
    assert!(
        generating.contains(&"generate".to_string()),
        "{generating:?}"
    );
    assert!(sets.contains(&"generating".to_string()), "{sets:?}");
}
