use frontseat_plugin::prelude::*;
use frontseat_plugin_test::{Files, Read, TestHost, TestPlugin};

const RUN_WITH_CACHE: &str = r#"export GOCACHE="$HOME/.cache/go-build"; mkdir -p "$GOCACHE"; date +%s > "$GOCACHE/trim.txt"; exec "$@""#;

/// The module these tests read, spelled here: it holds more than the
/// fixture the conformance harness reads (testdata/), which is that
/// harness's to keep small.
const MODULE: &[(&str, &str)] = &[
    (
        "app/go.mod",
        "module example.com/hello\n\ngo 1.27\n\nrequire example.com/dep v1.0.0\n",
    ),
    (
        "app/go.sum",
        "example.com/dep v1.0.0 h1:archive\nexample.com/dep v1.0.0/go.mod h1:metadata\n",
    ),
    ("app/main.go", "package main\nfunc main() {}\n"),
    ("app/main_test.go", "package main\n"),
    ("app/internal/ledger/ledger.go", "package ledger\n"),
    (
        "app/internal/ledger/ledger_test.go",
        "package ledger_test\n",
    ),
    // A directory with nothing but a test of another system's: the go
    // command builds it no program on a worker, and lists no package.
    (
        "app/internal/other/other_windows_test.go",
        "package other\n",
    ),
    // A module nested in it, which is a module of its own: nothing of
    // it is its tests'.
    ("app/tools/go.mod", "module example.com/tools\n\ngo 1.27\n"),
    ("app/tools/tool.go", "package tools\n"),
    // A fixture's go.mod, which is no module of the repository's.
    (
        "app/testdata/fixture/go.mod",
        "module example.com/fixture\n",
    ),
];

/// The module, malformed (its go.mod names no module) or unlocked (it
/// has no go.sum), held in memory.
fn files(malformed: bool, locked: bool) -> Files {
    let mut files = Files::new();
    for (path, content) in MODULE {
        if (*path == "app/go.sum" && !locked) || (*path == "app/go.mod" && malformed) {
            continue;
        }
        files = files.with(path, *content);
    }
    if malformed {
        files = files.with("app/go.mod", "go 1.27\n");
    }
    files
}

fn plugin() -> TestPlugin<impl Plugin> {
    crate::test_plugin()
}

#[test]
fn workspace_graphs_follow_the_worker_and_distinct_shipping_platforms() {
    let plugin = plugin();
    let host = crate::prepared(TestHost::new(
        files(false, true).with("go.work", "go 1.27\n\nuse ./app\n"),
    ));
    for (worker, target, expected) in [
        ("linux/arm64", "linux/arm64", vec!["linux-arm64"]),
        ("linux/amd64", "linux/amd64", vec!["linux-amd64"]),
        (
            "linux/arm64",
            "linux/amd64",
            vec!["linux-amd64", "linux-arm64"],
        ),
    ] {
        let context = plugin
            .context(Profile::Development)
            .tool("go", "1.27.3")
            .execution_platform(worker)
            .platform(target);
        let answer = plugin.analyze(&host, &context, &["app"]).answered();
        let mut graphs: Vec<_> = answer.analyses[0].projects[0]
            .actions
            .iter()
            .filter_map(|a| a.name.strip_prefix("evaluate/graph/"))
            .collect();
        graphs.sort_unstable();
        assert_eq!(graphs, expected);
    }
}

#[test]
fn served_plugin_composes_manifest_inputs_and_profile_actions() {
    let plugin = plugin();
    assert_eq!(plugin.describe().name, "go");
    let written = crate::programs::written("composed", MODULE);
    for profile in [Profile::Development, Profile::Production] {
        let host = crate::prepared(TestHost::new(files(false, true)));
        let got = plugin
            .analyze(&host, &plugin.context(profile), &["app"])
            .answered();
        assert_eq!(got.analyses.len(), 1);
        let got = &got.analyses[0];
        assert_eq!(got.projects.len(), 1);
        let project = &got.projects[0];
        assert_eq!(
            (project.name.as_str(), project.manifest.as_str()),
            ("example.com/hello", "app/go.mod")
        );
        assert_eq!(project.requires[0].origin.as_ref().unwrap().line, 5);
        // It requires the module at the version its go.mod says, which
        // its go.sum locks.
        assert_eq!(project.requires[0].version, "v1.0.0");
        assert_eq!(project.provides[0].sources, "module");
        let set = |name: &str| {
            &project
                .input_sets
                .iter()
                .find(|set| set.name == name)
                .unwrap()
                .inputs
        };
        assert!(set("module").contains(&Input::source("!**/*_test.go")));
        // The go command is asked of all of the module, beneath a
        // directory whose name begins with a dot too, and nothing of the
        // module nested in it.
        assert_eq!(
            set("listed"),
            &[Input::source_all("**"), Input::source("!tools/**")]
        );
        // Analysis fetches what the module locks, and asks the go command
        // what the module is made of, on each worker's platform.
        let names: Vec<_> = project.actions.iter().map(|a| a.name.as_str()).collect();
        // And it declares the standard library compiled as its layers
        // are compiled, which belongs to no module.
        // A production build compiles nothing unoptimized.
        // Its go.mod apart from its archive, which only what builds a package
        // of it reads.
        let mut expected = vec![
            "fetch/example.com/dep@v1.0.0/go.mod",
            "fetch/example.com/dep@v1.0.0",
            "compile/std",
        ];
        if profile == Profile::Development {
            expected.push("compile/std-unoptimized");
        }
        // Neither what the module is built of, whole, nor the library
        // for the platform its packages are vetted apart for
        // (`crate::graph`) where no go is pinned that lists it.
        // Nor the graph of modules it is built with, built alone of what
        // it fetches (`crate::work`).
        expected.extend(["evaluate/linux-amd64", "evaluate/linux-arm64"]);
        assert_eq!(names, expected);
        let evaluate = &project.actions[expected.len() - 2];
        assert_eq!(evaluate.inputs, [Input::set("listed")]);
        // The search for each file that holds a directive line, then the
        // listing.
        assert_eq!(
            evaluate.command.as_ref().unwrap().arguments[..2],
            ["sh", "-c"]
        );
        assert_eq!(
            evaluate.command.as_ref().unwrap().arguments[3..8],
            ["listing", "go", "list", "-e", "-find"]
        );
        assert_eq!(
            evaluate.command.as_ref().unwrap().environment["GOARCH"],
            "amd64"
        );
        // What it read: the module's go.mod and go.sum, and the go.mod of
        // each module beneath it, and no Go file: which are built is the
        // go command's to say.
        let reads = host.reads();
        assert!(reads.contains(&Read::File {
            path: "app/go.sum".into(),
            found: true
        }));
        assert!(!reads.iter().any(|read| matches!(
            read,
            Read::File { path, .. } if path.ends_with(".go") || path.contains("testdata")
        )));
        let (_, planned) = written.planned(&plugin, &plugin.context(profile), "app");
        // What the module is built with is listed by an action that
        // reads what its lint reads, and compiled by an action of its
        // own that reads what was listed and what each fetch left, and
        // no source of the module: once as every action but a
        // development compile compiles, and once as that does.
        // It is given the module's Go files as far as their imports, as
        // the go command reads them where it lists, and its tests whole
        // (`crate::inputs::IMPORTED`), from what its lint reads whole.
        let list = planned
            .iter()
            .find(|action| action.name == "list-dependencies")
            .unwrap();
        let lint = planned.iter().find(|a| a.name == "lint").unwrap();
        assert_eq!(
            list.inputs,
            lint.inputs
                .iter()
                .filter(|input| **input != Input::output("compile-dependencies"))
                .map(|input| if *input == Input::set("sources") {
                    Input::set("imported")
                } else {
                    input.clone()
                })
                .collect::<Vec<_>>()
        );
        let excerpted = |name: &str| {
            &project
                .input_sets
                .iter()
                .find(|set| set.name == name)
                .unwrap()
                .excerpted
        };
        assert_eq!(excerpted("imported"), &["**/*.go", "!**/*_test.go"]);
        assert_eq!(excerpted("listed"), &["**/*.go", "!**/*_test.go"]);
        assert_eq!(
            project
                .input_sets
                .iter()
                .find(|set| set.name == "listed")
                .unwrap()
                .placeholders,
            crate::inputs::placeholders()
        );
        assert!(excerpted("sources").is_empty() && excerpted("module").is_empty());
        let imported = &project
            .input_sets
            .iter()
            .find(|set| set.name == "imported")
            .unwrap()
            .inputs;
        assert_eq!(imported, set("sources"));
        let listing = &list.command.as_ref().unwrap().arguments;
        assert_eq!(listing[..2], ["sh", "-c"]);
        assert_eq!(
            listing[3..9],
            ["list-dependencies", "go", "list", "-e", "-deps", "-test"]
        );
        assert_eq!(listing.last().map(String::as_str), Some("./..."));
        assert_eq!(
            list.outputs
                .iter()
                .map(|o| (o.path.as_str(), o.optional))
                .collect::<Vec<_>>(),
            [
                ("~/built-with/go.mod", false),
                ("~/built-with/go.sum", false),
                ("~/built-with/packages", false),
                ("~/built-with/external", false),
                ("~/built-with-workspace", false)
            ]
        );
        let layers: Vec<&Action> = planned
            .iter()
            .filter(|action| action.name.starts_with("compile-dependencies"))
            .collect();
        assert_eq!(
            layers.iter().map(|a| a.name.as_str()).collect::<Vec<_>>(),
            if profile == Profile::Development {
                vec!["compile-dependencies", "compile-dependencies-unoptimized"]
            } else {
                vec!["compile-dependencies"]
            }
        );
        for layer in &layers {
            let std = if layer.name.ends_with("unoptimized") {
                "compile/std-unoptimized"
            } else {
                "compile/std"
            };
            assert_eq!(
                layer.inputs,
                [
                    Input::output("~/built-with/go.mod"),
                    Input::output("~/built-with/go.sum"),
                    Input::output(if layer.name.ends_with("unoptimized") {
                        "~/built-with/external"
                    } else {
                        "~/built-with/packages"
                    }),
                    Input::output(std),
                    Input::output("fetch/example.com/dep@v1.0.0/go.mod"),
                    Input::output("fetch/example.com/dep@v1.0.0")
                ],
                "{}",
                layer.name
            );
            let left: Vec<_> = layer
                .outputs
                .iter()
                .map(|o| (o.path.as_str(), o.optional))
                .collect();
            assert_eq!(left, [("~/.cache/go-build/", false)]);
            let arguments = &layer.command.as_ref().unwrap().arguments;
            let flags = if layer.name == "compile-dependencies" {
                3
            } else {
                4
            };
            // A shell runs the go command, and then makes the cache
            // the same as any other run's: named for the action, and
            // given the build tags, here none, and the go command's
            // arguments as they are, the tags among them.
            assert_eq!(arguments[..2], ["sh", "-c"]);
            assert_eq!(arguments[3..5], [layer.name.as_str(), "-tags="]);
            let arguments = &arguments[5..];
            assert_eq!(arguments[..4], ["go", "build", "-trimpath", "-tags="]);
            assert_eq!(
                arguments.contains(&"-gcflags=all=-N -l".to_string()),
                flags == 4
            );
            // The packages are what was listed, and none is named
            // here.
            assert_eq!(arguments.len(), flags + 1, "{arguments:?}");
        }
        let planned: Vec<Action> = planned
            .into_iter()
            .filter(|action| {
                !action.name.ends_with("-dependencies") && !action.name.ends_with("-unoptimized")
            })
            .collect();
        // Each action that compiles is given what the module is built
        // with as its own flags compile it; gofmt and a test are not.
        for (name, layer) in [
            ("lint", Some("compile-dependencies")),
            ("format", None),
            (
                "compile",
                Some(if profile == Profile::Development {
                    "compile-dependencies-unoptimized"
                } else {
                    "compile-dependencies"
                }),
            ),
            ("compile-tests", Some("compile-dependencies")),
            ("test/.", None),
        ] {
            let action = planned.iter().find(|a| a.name == name).unwrap();
            let given: Vec<&Input> = action
                .inputs
                .iter()
                .filter(|input| {
                    ["compile-dependencies", "compile-dependencies-unoptimized"]
                        .iter()
                        .any(|layer| **input == Input::output(*layer))
                })
                .collect();
            assert_eq!(
                given,
                layer.map(Input::output).iter().collect::<Vec<_>>(),
                "{name}"
            );
        }
        // A package is built for the platform it names, and is given no
        // cache of whichever worker made one.
        for package in planned.iter().filter(|a| a.name.starts_with("package")) {
            assert!(
                !package
                    .inputs
                    .contains(&Input::output("compile-dependencies")),
                "{}",
                package.name
            );
        }
        let mut actions = project.actions[..2].to_vec();
        actions.extend(planned);
        let project = &Project {
            actions,
            ..project.clone()
        };
        let names: Vec<_> = project.actions.iter().map(|a| a.name.as_str()).collect();
        assert_eq!(
            names,
            [
                "fetch/example.com/dep@v1.0.0/go.mod",
                "fetch/example.com/dep@v1.0.0",
                "lint",
                "format",
                "compile",
                // The programs of its tests, then a test for each package
                // the go command says has tests: the module's own and one
                // beneath it.
                "compile-tests",
                "test/.",
                "test/internal/ledger",
                // What the tests read of the fetches, gathered.
                "gather-modules/whole",
                // The module's own directory says package main: a program.
                "run/hello",
            ]
        );
        // Its go.mod is fetched apart, and its archive.
        let go_mod = &project.actions[0];
        assert_eq!(
            go_mod.command.as_ref().unwrap().arguments,
            ["go", "list", "-x", "-m", "-json", "example.com/dep@v1.0.0"]
        );
        let kept: Vec<_> = go_mod.outputs.iter().map(|o| o.path.as_str()).collect();
        assert_eq!(
            kept,
            [
                "~/go/pkg/mod/cache/download/example.com/dep/@v/v1.0.0.info",
                "~/go/pkg/mod/cache/download/example.com/dep/@v/v1.0.0.mod",
            ]
        );
        let fetch = &project.actions[1];
        assert!(fetch.inputs.is_empty());
        for action in [go_mod, fetch] {
            let files = &action.as_shared_fetch().unwrap().tool_files;
            assert_eq!(files["go"].paths, ["bin/go", "go.env"]);
        }
        assert_eq!(
            fetch.command.as_ref().unwrap().arguments,
            ["go", "mod", "download", "-x", "example.com/dep@v1.0.0"]
        );
        // It is told the line of the lock that locks the archive it
        // fetches, and nothing of the project: the go.mod's line is
        // checked by the project's own go command, which reads it.
        let told: Vec<_> = fetch
            .files
            .iter()
            .map(|file| {
                (
                    file.path.as_str(),
                    String::from_utf8(file.content.clone()).unwrap(),
                )
            })
            .collect();
        assert_eq!(
            told,
            [
                ("go.mod", "module fetch.invalid\n\ngo 1.21\n".to_string()),
                ("go.sum", "example.com/dep v1.0.0 h1:archive\n".to_string()),
            ]
        );
        let kept: Vec<_> = fetch.outputs.iter().map(|o| o.path.as_str()).collect();
        assert_eq!(
            kept,
            [
                "~/go/pkg/mod/cache/download/example.com/dep/@v/v1.0.0.zip",
                "~/go/pkg/mod/cache/download/example.com/dep/@v/v1.0.0.ziphash",
                "~/go/pkg/mod/example.com/dep@v1.0.0/",
            ]
        );
        // A program reads what the compile left, and nothing of a fetch.
        let program = project.actions.last().unwrap();
        assert_eq!(program.inputs, [Input::output("compile")]);
        assert!(program.is_program());
        for built in &project.actions[2..6] {
            // gofmt reads the module's Go files and nothing else: no
            // module that was fetched, and none it is handed.
            assert_eq!(
                built
                    .inputs
                    .contains(&Input::output("fetch/example.com/dep@v1.0.0")),
                built.name != "format",
                "{} reads {:?}",
                built.name,
                built.inputs
            );
            assert!(built.as_shared_fetch().is_none(), "{}", built.name);
        }
        assert_eq!(project.actions[3].inputs, [Input::set("formatted")]);
        assert_eq!(
            set("formatted"),
            &[
                Input::source("**/*.go"),
                Input::source("!**/testdata/**"),
                Input::source("!tools/**")
            ]
        );
        // The compile is given no test file, which it builds nothing
        // of; the checks and the tests' compile are given them.
        for (action, given) in [(2, "sources"), (4, "module"), (5, "sources")] {
            assert_eq!(
                project.actions[action].inputs[0],
                Input::set(given),
                "{}",
                project.actions[action].name
            );
        }
        assert_eq!(
            project.actions[4]
                .command
                .as_ref()
                .unwrap()
                .arguments
                .contains(&"-gcflags=all=-N -l".to_string()),
            profile == Profile::Development
        );
        let build = &project.actions[5];
        assert!(build.as_test().is_none());
        assert_eq!(
            build.command.as_ref().unwrap().arguments,
            [
                "sh",
                "-ec",
                RUN_WITH_CACHE,
                "go-cache",
                "go",
                "test",
                "-c",
                "-trimpath",
                "-o",
                "_tests/0/",
                ".",
                "./internal/ledger/..."
            ]
        );
        let left: Vec<_> = build
            .outputs
            .iter()
            .map(|o| (o.path.as_str(), o.optional))
            .collect();
        // Each is left on every worker, as the go command says.
        assert_eq!(
            left,
            [
                ("_tests/0/hello.test", false),
                ("_tests/0/ledger.test", false)
            ]
        );
        // A test runs its own program in its package's directory, and
        // reads that program, what stands beside its package and its
        // fixtures, and nothing of another package; of the fetches, what
        // gathers every one of them.
        let (own, ledger) = (&project.actions[6], &project.actions[7]);
        assert!(own.as_test().is_some() && ledger.as_test().is_some());
        // Each program is left, and each test always run.
        assert!(
            own.as_test().is_some_and(|test| !test.idle_without_inputs)
                && ledger
                    .as_test()
                    .is_some_and(|test| !test.idle_without_inputs)
        );
        let command = own.command.as_ref().unwrap();
        assert_eq!(
            (command.arguments.as_slice(), command.directory.as_str()),
            (
                [
                    "./_tests/0/hello.test".to_string(),
                    "-test.paniconexit0".to_string(),
                    "-test.timeout=10m".to_string()
                ]
                .as_slice(),
                ""
            )
        );
        assert_eq!(
            own.inputs,
            [
                Input::output("_tests/0/hello.test"),
                // Its package's directory, but what others keep beneath
                // it, and the packages beneath it.
                Input::source("**"),
                Input::source("!**/vendor/**"),
                Input::source("!**/node_modules/**"),
                Input::source("!internal/ledger/**"),
                Input::source("!tools/**"),
                Input::source("testdata/**"),
                // Every fetch of the module's lock, for a test that runs
                // the go command, through what gathers them.
                Input::output("gather-modules/whole")
            ]
        );
        let command = ledger.command.as_ref().unwrap();
        assert_eq!(
            (command.arguments.as_slice(), command.directory.as_str()),
            (
                [
                    "../../_tests/0/ledger.test".to_string(),
                    "-test.paniconexit0".to_string(),
                    "-test.timeout=10m".to_string()
                ]
                .as_slice(),
                "internal/ledger"
            )
        );
        assert_eq!(
            ledger.inputs,
            [
                Input::output("_tests/0/ledger.test"),
                Input::source("internal/ledger/**"),
                Input::source("!internal/ledger/**/vendor/**"),
                Input::source("!internal/ledger/**/node_modules/**"),
                Input::source("internal/ledger/testdata/**"),
                Input::output("gather-modules/whole")
            ]
        );
        assert!(
            !own.inputs.iter().any(|input| matches!(
                input.kind,
                Some(frontseat_plugin::wire::input::Kind::Dependency(_))
            )) && ledger.outputs.is_empty()
        );
        assert!(project.actions[2].as_check().is_some() && project.actions[3].as_check().is_some());
        assert_eq!(project.actions[3].as_check().unwrap().rewrites, ["**/*.go"]);
        assert_eq!(
            project.actions[3].command.as_ref().unwrap().arguments,
            [
                "find",
                ".",
                "-path",
                "./.frontseat",
                "-prune",
                "-o",
                "-path",
                "./.git",
                "-prune",
                "-o",
                "-type",
                "f",
                "-name",
                "*.go",
                "!",
                "-name",
                ".*",
                "-exec",
                "gofmt",
                "-l",
                "{}",
                "+"
            ]
        );
        assert_eq!(
            project.actions[3]
                .as_check()
                .unwrap()
                .fix
                .as_ref()
                .unwrap()
                .arguments,
            ["gofmt", "-w", "."]
        );
    }
}
#[test]
fn served_plugin_reports_invalid_manifests_and_missing_projects() {
    let plugin = plugin();
    let host = crate::prepared(TestHost::new(files(true, false)));
    let context = plugin.context(Profile::Development);
    let err = plugin
        .analyze(&host, &context, &["app"])
        .refused("invalid-manifest");
    assert_eq!(err.path, "app/go.mod");
    assert!(plugin
        .analyze(&host, &context, &["absent"])
        .answered()
        .analyses[0]
        .projects
        .is_empty());
}
#[test]
fn served_plugin_arranges_local_dependencies_using_the_pinned_tool() {
    let plugin = plugin();
    let host = crate::prepared(TestHost::new(files(false, false)));
    let unpinned = plugin.context(Profile::Development);
    let pinned = unpinned.clone().tool("go", "1.27.3");
    let handed = Handoff {
        coordinate: Some(Coordinate {
            ecosystem: "go".into(),
            name: "example.com/dep".into(),
        }),
        into: ".frontseat/go/example.com/dep".into(),
    };
    let got = plugin
        .arrange(
            &host,
            &pinned,
            "app",
            &["compile"],
            std::slice::from_ref(&handed),
        )
        .answered()
        .files;
    assert_eq!(got.len(), 1);
    assert_eq!(got[0].path, "app/go.work");
    assert_eq!(got[0].content,b"go 1.27.3\n\nuse .\n\nreplace (\n\texample.com/dep => ./.frontseat/go/example.com/dep\n)\n");
    plugin
        .arrange(&host, &unpinned, "app", &[], std::slice::from_ref(&handed))
        .refused("unpinned-tool");
    // A module of the repository handed where its directory is needs no
    // go.work: its go.mod's replacement, or its repository's go.work,
    // finds it there.
    let in_place = Handoff {
        into: "../dep".into(),
        ..handed.clone()
    };
    assert!(plugin
        .arrange(&host, &unpinned, "app", &["compile"], &[in_place])
        .answered()
        .files
        .is_empty());
    // Where the repository has a go.work, what is written is that one,
    // each path led from the module, with its go.work.sum beside it, and
    // the module required by its coordinate alone replaced.
    let escaped = crate::prepared(TestHost::new(
        Files::new()
            .with("app/go.mod", "module example.com/hello\n")
            .with(
                "go.work",
                "go 1.27\nuse \"./\\x61pp\"\nreplace \"example.com/\\x78\" => \"\\x2e/\\x78\"\n",
            ),
    ));
    let arranged = plugin
        .arrange(
            &escaped,
            &pinned,
            "app",
            &["compile"],
            std::slice::from_ref(&handed),
        )
        .answered()
        .files;
    let rewritten = crate::prepared(TestHost::new(
        Files::new().with("app/go.work", arranged[0].content.clone()),
    ));
    let data = pinned
        .repository(&rewritten)
        .metadata("app/go.work")
        .unwrap()
        .unwrap();
    let json: serde_json::Value = serde_json::from_slice(&data).unwrap();
    assert_eq!(json["Use"][0]["DiskPath"], "../app");
    assert_eq!(json["Replace"][0]["Old"]["Path"], "example.com/x");
    assert_eq!(json["Replace"][0]["New"]["Path"], "../x");
    let files = Files::new()
        .with("app/go.mod", "module example.com/hello\n")
        .with("go.work", "go 1.27\n\nuse (\n\t./app\n\t\"./lib\" // the library\n)\n\nreplace example.com/x => ./x\ngodebug panicnil=1\n")
        .with("go.work.sum", "a.com/x v1.0.0 h1:A=\n");
    let got = plugin
        .arrange(
            &crate::prepared(TestHost::new(files)),
            &pinned,
            "app",
            &["compile"],
            &[handed],
        )
        .answered()
        .files;
    let written: Vec<(&str, String)> = got
        .iter()
        .map(|file| {
            (
                file.path.as_str(),
                String::from_utf8(file.content.clone()).unwrap(),
            )
        })
        .collect();
    assert_eq!(
        written,
        [
            ("app/go.work.sum", "a.com/x v1.0.0 h1:A=\n".to_string()),
            ("app/go.work", "go 1.27\ngodebug panicnil=1\nuse \"../app\"\nuse \"../lib\"\nreplace \"example.com/x\" => \"../x\"\n\nreplace (\n\texample.com/dep => ./.frontseat/go/example.com/dep\n)\n".to_string()),
        ]
    );
}

/// A module's programs are linked with the version where the `version`
/// option names the variables that say it: the compile alone is given
/// it, and where the option names none, nothing is.
#[test]
fn served_plugin_links_the_version_where_the_option_names_its_variables() {
    let plugin = plugin();
    let host = crate::prepared(TestHost::new(files(false, true)));
    let written = crate::programs::written("versioned", MODULE);
    let actions =
        |context: &frontseat_plugin_test::TestContext| written.planned(&plugin, context, "app").1;
    let named = plugin.context(Profile::Production).option(
        "version",
        Value::StringList(vec![
            "example.com/hello/internal/build.Version=version".to_string(),
            "example.com/hello/internal/build.Commit=commit".to_string(),
        ]),
    );
    let versioned: Vec<_> = actions(&named)
        .into_iter()
        .filter(|action| action.versioned)
        .collect();
    assert_eq!(versioned.len(), 1, "only the compile is versioned");
    assert_eq!(versioned[0].name, "compile");
    assert_eq!(
        versioned[0].command.as_ref().unwrap().arguments,
        [
            "sh",
            "-ec",
            RUN_WITH_CACHE,
            "go-cache",
            "go",
            "install",
            "-trimpath",
            "-ldflags=-X example.com/hello/internal/build.Version={frontseat.version} -X example.com/hello/internal/build.Commit={frontseat.commit}",
            "./...",
        ]
    );
    // Control: with no variable named, the compile is as it was.
    let plain = actions(&plugin.context(Profile::Production));
    assert!(plain.iter().all(|action| !action.versioned));
    let compile = plain
        .iter()
        .find(|action| action.name == "compile")
        .unwrap();
    assert_eq!(
        compile.command.as_ref().unwrap().arguments,
        [
            "sh",
            "-ec",
            RUN_WITH_CACHE,
            "go-cache",
            "go",
            "install",
            "-trimpath",
            "./..."
        ]
    );
    // A variable that is none, or set to nothing a release has, is the
    // module's author's mistake.
    for wrong in [
        "example.com/hello/internal/build.Version",
        "example.com/hello/internal/build.Version=date",
        "Version=version",
        "example.com/hello/internal/build.Version -X main.other=version",
        "main.version=version,main.version=tag",
    ] {
        let context = plugin.context(Profile::Production).option(
            "version",
            Value::StringList(wrong.split(',').map(str::to_string).collect()),
        );
        let err = plugin
            .analyze(&host, &context, &["app"])
            .refused("invalid-version-variable");
        assert_eq!(err.path, "app/go.mod", "{wrong}");
    }
}

/// What a module ships is each of its programs, made for each platform
/// its entity ships for: a package for a program and a platform, built
/// for that system and named for both, given the version where the
/// module's variables are named, in both profiles.
/// A module with no declared platforms ships no program.
#[test]
fn served_plugin_packages_each_program_for_each_platform_it_ships_for() {
    let plugin = plugin();
    let written = crate::programs::written("packaged", MODULE);
    let packages = |context: &frontseat_plugin_test::TestContext| -> Vec<Action> {
        written
            .planned(&plugin, context, "app")
            .1
            .iter()
            .filter(|action| action.is_package())
            .cloned()
            .collect()
    };
    let shipped = |profile| {
        plugin
            .context(profile)
            .platform("linux/amd64")
            .platform("darwin/arm64")
            .option(
                "version",
                Value::StringList(vec!["main.version=version".to_string()]),
            )
    };
    let (_, plan) = written.answered_with(&plugin, &shipped(Profile::Production), "app", &[]);
    let Some(frontseat_plugin::wire::planned_interface::Choice::Keep(interface)) =
        plan.planned_interface.and_then(|i| i.choice)
    else {
        panic!("the Go package must provide the binary it built");
    };
    for arch in ["linux-amd64", "darwin-arm64"] {
        let file = format!("_package/hello-{arch}");
        let provision = interface
            .provides
            .iter()
            .find(|p| {
                p.coordinate
                    .as_ref()
                    .is_some_and(|c| c.ecosystem == "file" && c.name == format!("app/{file}"))
            })
            .expect("file coordinate of the shipped binary");
        assert_eq!(
            provision.artifacts,
            [OutputRef {
                action: format!("package/hello-{arch}"),
                output: file
            }]
        );
    }
    let made = packages(&shipped(Profile::Production));
    assert_eq!(
        made.iter().map(|a| a.name.as_str()).collect::<Vec<_>>(),
        ["package/hello-linux-amd64", "package/hello-darwin-arm64"]
    );
    // Each is given what the module is built with, compiled for its
    // platform, and not what was compiled for the worker's: one layer
    // for each platform, built as the package is, from what the
    // worker listed.
    let planned = written
        .planned(&plugin, &shipped(Profile::Production), "app")
        .1;
    let worker = planned
        .iter()
        .find(|action| action.name == "compile-dependencies")
        .unwrap();
    for (package, platform) in made.iter().zip([("linux", "amd64"), ("darwin", "arm64")]) {
        let name = format!("compile-dependencies-{}-{}", platform.0, platform.1);
        let given: Vec<&Input> = package
            .inputs
            .iter()
            .filter(|input| planned.iter().any(|a| **input == Input::output(&a.name)))
            .collect();
        assert_eq!(given, [&Input::output(&name)], "{}", package.name);
        let layer = planned.iter().find(|action| action.name == name).unwrap();
        let (command, plain) = (
            layer.command.as_ref().unwrap(),
            worker.command.as_ref().unwrap(),
        );
        assert_eq!(command.arguments[4..], plain.arguments[4..]);
        let mut environment = plain.environment.clone();
        environment.insert("GOOS".into(), platform.0.into());
        environment.insert("GOARCH".into(), platform.1.into());
        assert_eq!(command.environment, environment);
        // Its standard library is the one compiled for its platform.
        let std = Input::output(format!("compile/std-{}-{}", platform.0, platform.1));
        let inputs: Vec<Input> = worker
            .inputs
            .iter()
            .map(|input| {
                if *input == Input::output("compile/std") {
                    std.clone()
                } else if *input == Input::output("~/built-with/packages") {
                    Input::output("~/built-with/external")
                } else {
                    input.clone()
                }
            })
            .collect();
        assert_eq!(layer.inputs, inputs);
        assert_eq!(layer.outputs, worker.outputs);
        assert!(!layer.versioned && !layer.is_package());
    }
    let linux = &made[0];
    let command = linux.command.as_ref().unwrap();
    assert_eq!(
        command.arguments,
        [
            "sh",
            "-ec",
            RUN_WITH_CACHE,
            "go-cache",
            "go",
            "build",
            "-trimpath",
            "-ldflags=-X main.version={frontseat.version}",
            "-o",
            "_package/hello-linux-amd64",
            ".",
        ]
    );
    assert_eq!(command.environment["GOOS"], "linux");
    assert_eq!(command.environment["GOARCH"], "amd64");
    assert_eq!(command.environment["CGO_ENABLED"], "0");
    assert!(linux.versioned && linux.as_test().is_none() && linux.as_check().is_none());
    assert_eq!(
        linux
            .outputs
            .iter()
            .map(|o| (o.path.as_str(), o.optional))
            .collect::<Vec<_>>(),
        [("_package/hello-linux-amd64", false)]
    );
    assert_eq!(
        made[1].command.as_ref().unwrap().environment["GOOS"],
        "darwin"
    );
    assert_eq!(packages(&shipped(Profile::Development)), made);
    // A module that ships for no platform has no package, and nothing
    // compiled for one.
    for profile in [Profile::Development, Profile::Production] {
        assert!(packages(&plugin.context(profile)).is_empty());
        let planned = written.planned(&plugin, &plugin.context(profile), "app").1;
        let layers = planned
            .iter()
            .filter(|action| action.name.starts_with("compile-dependencies"))
            .count();
        assert_eq!(layers, if profile == Profile::Production { 1 } else { 2 });
    }
}

#[test]
fn local_replacements_require_the_named_module_at_the_exact_discovered_path() {
    let plugin = plugin();
    let context = plugin.context(Profile::Development);
    for (path, module, accepted) in [
        ("../lib", "example.org/lib", true),
        ("../lib", "example.org/other", false),
        ("../missing", "example.org/lib", false),
        ("../testdata/lib", "example.org/lib", false),
        ("../../lib", "example.org/lib", false),
    ] {
        let manifest = format!("module example.org/app\nrequire example.org/lib v0.0.0\nreplace (\n example.org/lib => {path}\n)\n");
        let mut files = Files::new()
            .with("app/go.mod", manifest)
            .with("app/go.sum", "example.org/lib v0.0.0 h1:old\n")
            .with("lib/go.mod", format!("module {module}\n"));
        if !accepted {
            files = files
                .with("testdata/lib/go.mod", "module example.org/lib\n")
                .with("decoy/go.mod", "module example.org/lib\n");
        }
        let result = plugin.analyze(&crate::prepared(TestHost::new(files)), &context, &["app"]);
        if accepted {
            let answer = result.answered();
            let project = &answer.analyses[0].projects[0];
            assert_eq!(
                project.requires[0].coordinate.as_ref().unwrap().name,
                "example.org/lib"
            );
            assert!(!project
                .actions
                .iter()
                .any(|action| action.name.starts_with("fetch/")));
        } else {
            let error = result.refused("invalid-local-replacement");
            assert_eq!((error.path.as_str(), error.line), ("app/go.mod", 4));
        }
    }
}

#[test]
fn a_replacement_alone_adds_no_requirement() {
    let plugin = plugin();
    let files = Files::new()
        .with(
            "app/go.mod",
            "module example.org/app\nreplace example.org/lib => ../lib\n",
        )
        .with("lib/go.mod", "module example.org/lib\n");
    let answer = plugin
        .analyze(
            &crate::prepared(TestHost::new(files)),
            &plugin.context(Profile::Development),
            &["app"],
        )
        .answered();
    assert!(answer.analyses[0].projects[0].requires.is_empty());
}

/// The shared builds of the standard library a module of the repository
/// at `root` declares, as Analyze says them in a context.
fn std_of(
    plugin: &TestPlugin<impl Plugin>,
    context: &frontseat_plugin_test::TestContext,
    root: &str,
) -> Vec<Action> {
    let mut files = files(false, true);
    files = files
        .with("kit/go.mod", "module example.com/kit\n\ngo 1.21\n")
        .with("kit/kit.go", "package kit\n");
    let host = crate::prepared(TestHost::new(files));
    let got = plugin.analyze(&host, context, &[root]).answered();
    got.analyses[0].projects[0]
        .actions
        .iter()
        .filter(|action| action.is_shared_build())
        .cloned()
        .collect()
}

/// Two modules of a repository built with the same flags declare the
/// standard library alike, whatever else of them differs (their go
/// directive, what they require), so that the host takes one action of
/// the repository for both and runs it once. Each compiles it with the
/// flags its layer has: plain, unoptimized for a development build, and
/// for each platform the module ships for, which its command says; and
/// a module built with other tags is given another, by another name, as
/// is a library unoptimized or for another platform: none is fed a
/// library compiled otherwise. The control is the two modules alike.
#[test]
fn modules_built_alike_share_one_standard_library_and_no_other() {
    let plugin = plugin();
    let development = plugin.context(Profile::Development).platform("linux/amd64");
    let app = std_of(&plugin, &development, "app");
    let core = std_of(&plugin, &development, "kit");
    // The control: alike, action for action.
    assert_eq!(app, core);
    let names: Vec<&str> = app.iter().map(|a| a.name.as_str()).collect();
    assert_eq!(
        names,
        [
            "compile/std",
            "compile/std-unoptimized",
            "compile/std-linux-amd64"
        ]
    );
    for std in &app {
        let command = std.command.as_ref().unwrap();
        assert_eq!(std.tools, ["go"]);
        assert_eq!(std.outputs, [Output::required("~/.cache/go-build/")]);
        assert!(std.inputs.is_empty(), "{} reads {:?}", std.name, std.inputs);
        // Told what its key must hold, as the layers are, and nothing
        // of how a module would be fetched or installed; and that it
        // takes no workspace, in its script.
        let told: Vec<&str> = command.environment.keys().map(String::as_str).collect();
        let platform = ["GOARCH", "GOOS"];
        assert_eq!(
            told.iter()
                .filter(|name| !platform.contains(name))
                .collect::<Vec<_>>(),
            [&"CGO_ENABLED", &"GODEBUG", &"GOMAXPROCS"],
            "{}",
            std.name
        );
        assert_eq!(command.environment["CGO_ENABLED"], "0");
        assert_eq!(command.environment["GODEBUG"], "goindex=0");
        assert_eq!(command.environment["GOMAXPROCS"], "4");
        assert_eq!(std.resources.as_ref().unwrap().cpu, 4);
        assert!(command.arguments[2].contains("GOWORK=off \"$@\" std"));
        // As every layer compiles: -trimpath, and the build tags.
        assert_eq!(
            command.arguments[4..8],
            ["-tags=", "go", "build", "-trimpath"]
        );
        assert_eq!(command.arguments[8], "-tags=");
        let unoptimized = command.arguments.iter().any(|a| a == "-gcflags=all=-N -l");
        assert_eq!(unoptimized, std.name.starts_with("compile/std-unoptimized"));
        let platform = (
            command.environment.get("GOOS").map(String::as_str),
            command.environment.get("GOARCH").map(String::as_str),
        );
        match std.name.rsplit_once("linux-") {
            Some((_, arch)) => assert_eq!(platform, (Some("linux"), Some(arch)), "{}", std.name),
            None => assert_eq!(platform, (None, None), "{}", std.name),
        }
    }
    // Each layer of a module starts from the one compiled as it is.
    let written = crate::programs::written("shared-std", MODULE);
    let (_, planned) = written.planned(&plugin, &development, "app");
    for (layer, std) in [
        ("compile-dependencies", "compile/std"),
        (
            "compile-dependencies-unoptimized",
            "compile/std-unoptimized",
        ),
    ] {
        let layer = planned.iter().find(|a| a.name == layer).unwrap();
        let read: Vec<&Input> = layer
            .inputs
            .iter()
            .filter(|input| {
                matches!(&input.kind, Some(frontseat_plugin::wire::input::Kind::Output(name)) if name.starts_with("compile/std"))
            })
            .collect();
        assert_eq!(read, [&Input::output(std)], "{}", layer.name);
    }
    // A production build compiles nothing unoptimized.
    let production = std_of(&plugin, &plugin.context(Profile::Production), "app");
    assert!(production
        .iter()
        .all(|std| !std.name.contains("unoptimized")));
    // Other tags, in any order and said twice, are another library, by
    // another name, compiled with them.
    let tagged = |tags: &[&str]| {
        plugin.context(Profile::Development).option(
            "tags",
            Value::StringList(tags.iter().map(|t| t.to_string()).collect()),
        )
    };
    let netgo = std_of(&plugin, &tagged(&["purego", "netgo", "netgo"]), "kit");
    assert_eq!(netgo[0].name, "compile/std+netgo+purego");
    assert_eq!(
        netgo[0].command.as_ref().unwrap().arguments[8],
        "-tags=netgo,purego"
    );
    assert_ne!(netgo[0], app[0]);
    assert_eq!(netgo, std_of(&plugin, &tagged(&["netgo", "purego"]), "app"));
    // A tag no name of an action may hold leaves the library to each
    // layer to compile.
    assert!(std_of(&plugin, &tagged(&["a,b"]), "app").is_empty());
    // Nor may a name be longer than the host takes of a shared action's
    // (1024 bytes): a library whose name would be is left to the layer
    // to compile, and the others, of shorter names, are shared. The
    // control is the plain library of the same tag, whose name fits.
    let long = "t".repeat(1024 - "compile/std+".len());
    let fitting = std_of(&plugin, &tagged(&[&long]), "app");
    let names: Vec<&str> = fitting.iter().map(|std| std.name.as_str()).collect();
    assert_eq!(names, [format!("compile/std+{long}")], "{names:?}");
    assert!(names.iter().all(|name| name.len() <= 1024));
}
