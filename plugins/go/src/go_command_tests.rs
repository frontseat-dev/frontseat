//! The differential spec of the plugin against the go command it is
//! given (`spec.frontseat.test.tools`): a module of files written to be
//! hard to build, planned from what `go list` says of it, each action
//! run over what its inputs select, as a worker is given them, and held
//! to the same command run over the whole module.

use frontseat_plugin::prelude::*;
use frontseat_plugin_test::TestPlugin;
use frontseat_plugin_test::Written;
use std::collections::BTreeMap;
use std::path::Path;

/// A module whose files are hard to build: build constraints, files the
/// go command passes by, `all:` embeds, tests that embed, a package of
/// tests alone, programs of one platform, a nested module and fixtures.
const HARD: &[(&str, &str)] = &[
    ("app/go.mod", "module example.com/hard\n\ngo 1.21\n"),
    (
        "app/main.go",
        "package main\n\nimport (\n\t\"embed\"\n\t_ \"example.com/hard/web\"\n)\n\n//go:embed all:assets\nvar all embed.FS\n\n//go:embed static/*.txt \"with space.txt\"\nvar some embed.FS\n\nfunc main() { _, _ = all, some }\n",
    ),
    ("app/assets/a.txt", "a\n"),
    ("app/assets/.dot.txt", "dot\n"),
    ("app/assets/_under/u.txt", "under\n"),
    ("app/static/s.txt", "s\n"),
    ("app/static/not.css", "not embedded\n"),
    ("app/with space.txt", "space\n"),
    ("app/readme.md", "nothing the go command reads\n"),
    // What the go command passes by: a file named with _ or ., and a
    // fixture, each of which would not build.
    ("app/_skip.go", "package nothing\n\nthis is no Go\n"),
    ("app/.dot.go", "package nothing\n\nthis is no Go\n"),
    ("app/testdata/broken.go", "package broken\n\nthis is no Go\n"),
    // A program of each worker's architecture alone, and of Windows
    // alone, by a constraint and by a name.
    ("app/armonly/main.go", "//go:build arm64\n\npackage main\n\nfunc main() {}\n"),
    ("app/amdonly/main_amd64.go", "package main\n\nfunc main() {}\n"),
    ("app/winonly/main_windows.go", "package main\n\nfunc main() {}\n"),
    // A program named for the element before its major version.
    ("app/tool/v2/main.go", "package main\n\nfunc main() {}\n"),
    // A package of tests alone.
    (
        "app/onlytests/a_test.go",
        "package onlytests\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {}\n",
    ),
    // Tests of one architecture alone.
    ("app/archtest/a.go", "package archtest\n"),
    (
        "app/archtest/a_arm64_test.go",
        "package archtest\n\nimport \"testing\"\n\nfunc TestArm(t *testing.T) {}\n",
    ),
    // A package and its tests that embed, from its fixtures and beside.
    (
        "app/web/web.go",
        "package web\n\nimport \"embed\"\n\n//go:embed all:public\nvar Public embed.FS\n",
    ),
    ("app/web/public/index.html", "<p>hi</p>\n"),
    ("app/web/public/.well.txt", "well\n"),
    (
        "app/web/web_test.go",
        "package web\n\nimport (\n\t_ \"embed\"\n\t\"testing\"\n)\n\n//go:embed testdata/golden.txt\nvar golden string\n\nfunc TestGolden(t *testing.T) { _ = golden }\n",
    ),
    ("app/web/testdata/golden.txt", "golden\n"),
    (
        "app/web/x_test.go",
        "package web_test\n\nimport (\n\t\"embed\"\n\t\"testing\"\n)\n\n//go:embed x*.txt\nvar x embed.FS\n\nfunc TestX(t *testing.T) { _ = x }\n",
    ),
    ("app/web/xfix.txt", "x\n"),
    // What builds behind a tag nobody gave, without cgo, or on Windows
    // alone is no package on a worker.
    ("app/tagged/t.go", "//go:build integration\n\npackage tagged\n"),
    (
        "app/tagged/t_test.go",
        "//go:build integration\n\npackage tagged\n\nimport \"testing\"\n\nfunc TestTagged(t *testing.T) {}\n",
    ),
    ("app/cgo/c.go", "package cgo\n\n// #include <stdio.h>\nimport \"C\"\n"),
    ("app/constrained/c_windows.go", "package constrained\n"),
    // A module nested in it: a module of its own.
    ("app/nested/go.mod", "module example.com/nested\n\ngo 1.21\n"),
    ("app/nested/n.go", "package nested\n\nthis is no Go of the module's\n"),
];

/// The platforms of a worker, as the go command names them.
const WORKERS: [(&str, &str); 2] = [("linux", "amd64"), ("linux", "arm64")];

fn named<'a>(actions: &'a [Action], name: &str) -> &'a Action {
    actions
        .iter()
        .find(|action| action.name == name)
        .unwrap_or_else(|| {
            panic!(
                "no {name} among {:?}",
                actions.iter().map(|a| &a.name).collect::<Vec<_>>()
            )
        })
}

/// Each file beneath a directory, by its path relative to it, and what
/// it holds.
fn left(directory: &Path) -> BTreeMap<String, Vec<u8>> {
    fn walk(root: &Path, at: &Path, into: &mut BTreeMap<String, Vec<u8>>) {
        let Ok(entries) = std::fs::read_dir(at) else {
            return;
        };
        for entry in entries.flatten() {
            let path = entry.path();
            if path.is_dir() {
                walk(root, &path, into);
            } else {
                let within = path
                    .strip_prefix(root)
                    .unwrap()
                    .to_str()
                    .unwrap()
                    .to_string();
                into.insert(within, std::fs::read(&path).unwrap());
            }
        }
    }
    let mut found = BTreeMap::new();
    walk(directory, directory, &mut found);
    found
}

/// Runs an action twice, for a platform: over what its inputs select, as
/// a worker is given them, and over the whole repository; each with a
/// GOPATH of its own. Returns, of each, whether it passed, what it
/// printed and what it left beneath where it ran and in its GOPATH.
struct Ran {
    passed: bool,
    printed: String,
    left: BTreeMap<String, Vec<u8>>,
}

fn ran(
    written: &Written,
    project: &Project,
    action: &Action,
    files: &[String],
    os: &str,
    arch: &str,
    run: &str,
) -> Ran {
    written.stage(files);
    let path = written.kept.join(format!("path-{run}"));
    let _ = std::fs::remove_dir_all(&path);
    let printed = written.run(
        project,
        action,
        &[
            ("GOOS", os),
            ("GOARCH", arch),
            ("GOPATH", path.to_str().unwrap()),
        ],
    );
    let mut left = left(&path.join("bin"));
    for (file, content) in self::left(&written.root.join(&project.root)) {
        if file.starts_with("_tests/") || file.starts_with("_package/") {
            left.insert(file, content);
        }
    }
    Ran {
        passed: printed.status.success(),
        printed: String::from_utf8_lossy(&printed.stderr).to_string(),
        left,
    }
}

/// Runs an action over the whole module and over what it is given, on a
/// platform, and holds it to doing the same over each: passing, and
/// leaving the same files. What it did over what it is given.
fn alike(
    written: &Written,
    project: &Project,
    action: &Action,
    whole: &[String],
    given: &[String],
    (os, arch): (&str, &str),
) -> Ran {
    let name = &action.name;
    let there = ran(written, project, action, whole, os, arch, "whole");
    let here = ran(written, project, action, given, os, arch, "given");
    assert!(
        there.passed,
        "{name} over the whole module on {os}/{arch}: {}",
        there.printed
    );
    assert!(here.passed, "{name} on {os}/{arch}: {}", here.printed);
    assert_eq!(here.left, there.left, "{name} on {os}/{arch}");
    here
}

/// Every file of the repository beneath a project, as a worker given all
/// of it would have it.
fn whole(written: &Written, project: &Project) -> Vec<String> {
    left(&written.repository.join(&project.root))
        .into_keys()
        .map(|file| frontseat_plugin::repository::join(&project.root, &file))
        .collect()
}

/// A program is named as the go command names it, wherever it would
/// install it: with GOBIN set, as a repository's own environment may set
/// it, the programs offered and packaged for each platform are those
/// offered without it, Windows among them.
#[test]
fn a_program_is_named_wherever_the_go_command_would_install_it() {
    let written = crate::programs::written("gobin", HARD);
    let plugin = TestPlugin::new(crate::served());
    let context = plugin
        .context(Profile::Production)
        .platform("linux/arm64")
        .platform("windows/amd64");
    let programs = |with: &[(&str, &str)]| -> Vec<String> {
        let (_, actions) = written.planned_with(&plugin, &context, "app", with);
        let mut names: Vec<String> = actions
            .iter()
            .filter(|action| action.is_program() || action.name.starts_with("package/"))
            .map(|action| action.name.clone())
            .collect();
        names.sort();
        names
    };
    let without = programs(&[]);
    assert!(
        without.iter().any(|name| name.ends_with("-windows-amd64")),
        "{without:?}"
    );
    let gobin = written.kept.join("gobin");
    assert_eq!(programs(&[("GOBIN", gobin.to_str().unwrap())]), without);
}

/// Each action of a module that the go command builds, run over what it
/// is given, does as the same command does over the whole module, on
/// each worker: it passes or fails alike, and leaves the same programs,
/// test programs and packages, byte for byte, so that it was given every
/// file it reads, what is embedded among them. A program is offered and
/// packaged for each platform the go command builds it for, and for no
/// other, and a test program is required where the go command builds it
/// on every worker. The control: the compile given its sources alone,
/// without what they embed, does not build.
#[test]
fn plans_what_the_go_command_builds_and_gives_each_action_what_it_reads() {
    let written = crate::programs::written("hard", HARD);
    let plugin = TestPlugin::new(crate::served());
    let context = plugin
        .context(Profile::Production)
        .platform("linux/arm64")
        .platform("windows/amd64");
    let (project, actions) = written.planned(&plugin, &context, "app");
    let evaluations: Vec<&str> = project
        .actions
        .iter()
        .filter(|action| action.as_evaluation().is_some())
        .map(|action| action.name.as_str())
        .collect();
    assert_eq!(
        evaluations,
        [
            "evaluate/linux-amd64",
            "evaluate/linux-arm64",
            "evaluate/windows-amd64"
        ]
    );
    // The tests that embed were evaluated again, to resolve what they
    // embed, on each worker.
    for (os, arch) in WORKERS {
        named(&actions, &format!("evaluate/tests/{os}-{arch}"));
    }
    let whole = whole(&written, &project);
    // The programs offered are those the go command installs on a
    // worker of either architecture, by the names it gives them.
    let mut installed = std::collections::BTreeSet::new();
    let compile = named(&actions, "compile");
    let given = written.selected(&project, compile);
    for (os, arch) in WORKERS {
        let there = ran(&written, &project, compile, &whole, os, arch, "whole");
        let here = ran(&written, &project, compile, &given, os, arch, "given");
        assert!(there.passed, "{}", there.printed);
        assert!(here.passed, "the compile on {os}/{arch}: {}", here.printed);
        assert_eq!(here.left, there.left, "the compile on {os}/{arch}");
        installed.extend(
            there
                .left
                .keys()
                .map(|file| file.rsplit('/').next().unwrap().to_string()),
        );
    }
    let offered: std::collections::BTreeSet<String> = actions
        .iter()
        .filter(|action| action.is_program())
        .map(|action| action.name.strip_prefix("run/").unwrap().to_string())
        .collect();
    assert_eq!(offered, installed);
    assert_eq!(
        offered.iter().map(String::as_str).collect::<Vec<_>>(),
        ["amdonly", "armonly", "hard", "tool"]
    );
    // The control: without what it embeds, the compile does not build.
    let sources: Vec<String> = given
        .iter()
        .filter(|file| file.ends_with(".go") || file.ends_with("go.mod"))
        .cloned()
        .collect();
    assert!(!ran(&written, &project, compile, &sources, "linux", "amd64", "sources").passed);
    // vet and the test programs read what the tests embed too.
    for name in ["lint", "compile-tests"] {
        let action = named(&actions, name);
        let given = written.selected(&project, action);
        for (os, arch) in WORKERS {
            let here = alike(&written, &project, action, &whole, &given, (os, arch));
            if name != "compile-tests" {
                continue;
            }
            // Each program the go command left is one the action may
            // leave, and each it must leave it left.
            for program in here.left.keys() {
                assert!(
                    action.outputs.iter().any(|output| &output.path == program),
                    "{program} is left and not declared"
                );
            }
            for output in action.outputs.iter().filter(|output| !output.optional) {
                assert!(
                    here.left.contains_key(&output.path),
                    "{} is required and not left on {os}/{arch}",
                    output.path
                );
            }
        }
    }
    let outputs: Vec<(&str, bool)> = named(&actions, "compile-tests")
        .outputs
        .iter()
        .map(|output| (output.path.as_str(), output.optional))
        .collect();
    assert_eq!(
        outputs,
        [
            ("_tests/0/archtest.test", true),
            ("_tests/0/onlytests.test", false),
            ("_tests/0/web.test", false)
        ]
    );
    // A test whose program the build may not leave has nothing to do
    // without it; one whose program it leaves is always run.
    let tests: Vec<(&str, bool)> = actions
        .iter()
        .filter_map(|action| Some((action.name.as_str(), action.as_test()?.idle_without_inputs)))
        .collect();
    assert_eq!(
        tests,
        [
            ("test/archtest", true),
            ("test/onlytests", false),
            ("test/web", false)
        ]
    );
    // What ships: each program for each platform the go command builds
    // it for, and for no other.
    let packaged: Vec<&str> = actions
        .iter()
        .filter(|action| action.is_package())
        .map(|action| action.name.as_str())
        .collect();
    assert_eq!(
        packaged,
        [
            "package/armonly-linux-arm64",
            "package/hard-linux-arm64",
            "package/tool-linux-arm64",
            "package/amdonly-windows-amd64",
            "package/hard-windows-amd64",
            "package/tool-windows-amd64",
            "package/winonly-windows-amd64"
        ]
    );
    for directory in ["", "armonly", "amdonly", "winonly", "tool/v2"] {
        for (os, arch) in [("linux", "arm64"), ("windows", "amd64")] {
            let built = crate::programs::go_command(&written.kept)
                .args([
                    "build",
                    "-o",
                    written.kept.join("probe").to_str().unwrap(),
                    &format!("./{directory}"),
                ])
                .envs([("GOOS", os), ("GOARCH", arch), ("CGO_ENABLED", "0")])
                .current_dir(written.repository.join("app"))
                .output()
                .unwrap();
            let program = crate::programs::test_named("example.com/hard", directory).unwrap();
            let name = format!("package/{program}-{os}-{arch}");
            assert_eq!(
                packaged.contains(&name.as_str()),
                built.status.success(),
                "{name}: {}",
                String::from_utf8_lossy(&built.stderr)
            );
            if let Some(package) = actions.iter().find(|action| action.name == name) {
                let given = written.selected(&project, package);
                let there = ran(&written, &project, package, &whole, os, arch, "whole");
                let here = ran(&written, &project, package, &given, os, arch, "given");
                assert!(here.passed && there.passed, "{name}: {}", here.printed);
                assert_eq!(here.left, there.left, "{name}");
            }
        }
    }
}

/// A module at its repository's root is where the go command names its
/// packages, at the root every action runs at: it is planned as one
/// beneath a directory is, its program offered by the name the go
/// command gives it. The control is the module beneath a directory.
#[test]
fn a_module_at_its_repositorys_root_is_planned_from_what_the_go_command_says() {
    const TOP: &[(&str, &str)] = &[
        ("go.mod", "module example.com/top\n\ngo 1.24\n"),
        ("main.go", "package main\n\nfunc main() {}\n"),
        (
            "main_test.go",
            "package main\n\nimport \"testing\"\n\nfunc TestTop(t *testing.T) {}\n",
        ),
    ];
    let plugin = TestPlugin::new(crate::served());
    let context = plugin.context(Profile::Development);
    let beneath: Vec<(String, &str)> = TOP
        .iter()
        .map(|(path, content)| (format!("app/{path}"), *content))
        .collect();
    let beneath: Vec<(&str, &str)> = beneath
        .iter()
        .map(|(path, content)| (path.as_str(), *content))
        .collect();
    // The module's own package is tested by "test/.".
    for (name, files, root) in [("top", TOP, ""), ("top-beneath", &beneath[..], "app")] {
        let written = crate::programs::written(name, files);
        let (_, actions) = written.planned(&plugin, &context, root);
        let names: Vec<&str> = actions.iter().map(|action| action.name.as_str()).collect();
        for want in ["compile", "test/.", "run/top"] {
            assert!(names.contains(&want), "{name}: {want} not among {names:?}");
        }
    }
}

/// What a package embeds from beneath a directory whose name begins with
/// a dot is given to each action that reads it: the module is evaluated
/// given all of itself (`source_all`), so the go command resolves the
/// pattern there as over the whole module, and the compile, vet and the
/// tests, whose own embed is beneath one too, build as over the whole
/// module, given each file by name; no further evaluation is asked. The
/// control: a pattern that matches nothing still fails, as the go command
/// fails it over the whole module.
#[test]
fn what_is_embedded_from_beneath_a_dot_directory_is_given_to_what_reads_it() {
    let module = |name: &str, embedded: &str| {
        crate::programs::written(
            name,
            &[
                ("app/go.mod", "module example.com/dotted\n\ngo 1.21\n"),
                (
                    "app/main.go",
                    &format!("package main\n\nimport _ \"embed\"\n\n//go:embed {embedded}\nvar x string\n\nfunc main() {{ _ = x }}\n"),
                ),
                (
                    "app/main_test.go",
                    "package main\n\nimport (\n\t_ \"embed\"\n\t\"testing\"\n)\n\n//go:embed .golden/g.txt\nvar g string\n\nfunc TestG(t *testing.T) { _ = g }\n",
                ),
                ("app/.well-known/x.json", "{}\n"),
                ("app/.golden/g.txt", "golden\n"),
            ],
        )
    };
    let plugin = TestPlugin::new(crate::served());
    let context = plugin.context(Profile::Development);
    let written = module("dotted", ".well-known/x.json");
    let (project, actions) = written.planned(&plugin, &context, "app");
    let further: Vec<&str> = actions
        .iter()
        .filter(|action| action.as_evaluation().is_some())
        .map(|action| action.name.as_str())
        .filter(|name| !name.starts_with("evaluate/tests/"))
        .collect();
    assert!(further.is_empty(), "{further:?}");
    alike_everywhere(
        &written,
        &project,
        &actions,
        &["compile", "lint", "compile-tests"],
    );
    // The control: what names nothing is planned, and fails as the go
    // command fails it.
    let written = module("dotted-missing", ".well-known/missing.json");
    let (project, actions) = written.planned(&plugin, &context, "app");
    let compile = named(&actions, "compile");
    let whole = self::whole(&written, &project);
    let given = written.selected(&project, compile);
    for run in [&whole, &given] {
        let failed = ran(
            &written, &project, compile, run, "linux", "amd64", "missing",
        );
        assert!(!failed.passed);
        assert!(
            failed.printed.contains("no matching files found"),
            "{}",
            failed.printed
        );
    }
}

/// Runs each action of these names over what it is given and over the
/// whole module, on each worker, and holds it to doing the same.
fn alike_everywhere(written: &Written, project: &Project, actions: &[Action], names: &[&str]) {
    let whole = whole(written, project);
    for name in names {
        let action = named(actions, name);
        let given = written.selected(project, action);
        for (os, arch) in WORKERS {
            alike(written, project, action, &whole, &given, (os, arch));
        }
    }
}

/// Plans the module at `app` for development, holds the actions of these
/// names to building alike over what they are given and over the whole
/// module, and says what its compile is given.
fn compiled_alike(written: &Written, names: &[&str]) -> Vec<String> {
    let plugin = TestPlugin::new(crate::served());
    let context = plugin.context(Profile::Development);
    let (project, actions) = written.planned(&plugin, &context, "app");
    alike_everywhere(written, &project, &actions, names);
    written.selected(&project, named(&actions, "compile"))
}

/// What the go command embeds beneath a directory whose name begins with
/// a dot that no part of a pattern names is given to what reads it: a
/// wildcard that matches one (".c*/a.json"), a pattern whose match holds
/// one (`static/*`, which takes `static/.hidden` whole), and `all:`,
/// which takes what is beneath one at any depth (`all:static`,
/// `all:.cfg`). Each compile and vet builds as over the whole module. The
/// control is a file beneath such a directory that nothing embeds, which
/// no action but the evaluations is given.
#[test]
fn what_a_wildcard_or_all_embeds_beneath_a_dot_directory_is_given_to_what_reads_it() {
    let written = crate::programs::written(
        "dotted-wild",
        &[
            ("app/go.mod", "module example.com/wild\n\ngo 1.21\n"),
            (
                "app/main.go",
                "package main\n\nimport \"embed\"\n\n//go:embed .c*/a.json static/* all:deep all:.cfg\nvar x embed.FS\n\nfunc main() { _ = x }\n",
            ),
            ("app/.cfg/a.json", "{}\n"),
            ("app/.cfg/.inner/y.txt", "inner\n"),
            ("app/static/s.txt", "s\n"),
            ("app/static/.hidden/h.txt", "hidden\n"),
            ("app/deep/d.txt", "d\n"),
            ("app/deep/.well-known/x/.y/z.txt", "z\n"),
            ("app/.cache/unread.txt", "nothing embeds it\n"),
        ],
    );
    let given = compiled_alike(&written, &["compile", "lint"]);
    for embedded in [
        "app/.cfg/a.json",
        "app/.cfg/.inner/y.txt",
        "app/static/.hidden/h.txt",
        "app/deep/.well-known/x/.y/z.txt",
    ] {
        assert!(
            given.iter().any(|file| file == embedded),
            "{embedded} is not among {given:?}"
        );
    }
    assert!(
        !given.iter().any(|file| file == "app/.cache/unread.txt"),
        "{given:?}"
    );
}

/// An embed pattern beneath a directory whose name begins with a dot is
/// read as the go command reads it, whatever the host's pattern language
/// makes of it: braces are themselves (`{a}.json` is a file of that name)
/// and a class that begins with `!` holds the `!` (`[!]x` is the file
/// `!x`). The go command resolves it, over all of the module, and each
/// file is given by its name, so the compile builds as over the whole
/// module. The control is a file beside, `a.json`, which the braces do
/// not name and which the compile is not given.
#[test]
fn an_embed_pattern_beneath_a_dot_directory_is_read_as_the_go_command_reads_it() {
    let written = crate::programs::written(
        "dotted-spelled",
        &[
            ("app/go.mod", "module example.com/spelled\n\ngo 1.21\n"),
            (
                "app/main.go",
                "package main\n\nimport \"embed\"\n\n//go:embed .cfg/{a}.json .cfg/[!]x\nvar x embed.FS\n\nfunc main() { _ = x }\n",
            ),
            ("app/.cfg/{a}.json", "{}\n"),
            ("app/.cfg/a.json", "not embedded\n"),
            ("app/.cfg/!x", "x\n"),
        ],
    );
    let given = compiled_alike(&written, &["compile"]);
    assert!(
        given.iter().any(|file| file == "app/.cfg/{a}.json"),
        "{given:?}"
    );
    assert!(given.iter().any(|file| file == "app/.cfg/!x"), "{given:?}");
    assert!(
        !given.iter().any(|file| file == "app/.cfg/a.json"),
        "{given:?}"
    );
}

/// A module that requires this one is handed, besides what it compiles,
/// each file its packages embed, by name, as the go command resolved it
/// on any platform, beneath a directory whose name begins with a dot
/// too, and none its tests alone embed: the Plan keeps what Analyze said
/// the module provides and requires, and hands those beside it. The
/// control is Analyze, which names none.
#[test]
fn a_module_hands_what_its_packages_embed_by_name_to_what_requires_it() {
    let written = crate::programs::written(
        "handed-embeds",
        &[
            ("app/go.mod", "module example.com/handed\n\ngo 1.21\n"),
            (
                "app/lib.go",
                "package handed\n\nimport \"embed\"\n\n//go:embed .well-known/x.json all:static\nvar X embed.FS\n",
            ),
            (
                "app/lib_test.go",
                "package handed\n\nimport (\n\t_ \"embed\"\n\t\"testing\"\n)\n\n//go:embed .golden/g.txt\nvar g string\n\nfunc TestG(t *testing.T) { _ = g }\n",
            ),
            ("app/.well-known/x.json", "{}\n"),
            ("app/static/.h/s.txt", "s\n"),
            ("app/.golden/g.txt", "golden\n"),
            ("app/README.md", "no package reads me\n"),
        ],
    );
    let plugin = TestPlugin::new(crate::served());
    let context = plugin.context(Profile::Development);
    let (analyzed, answered) = written.answered_with(&plugin, &context, "app", &[]);
    assert!(analyzed.provides[0].files.is_empty());
    let kept = answered
        .kept()
        .expect("the Plan keeps what Analyze said of the module");
    assert_eq!(kept.files.len(), 1);
    assert_eq!(
        kept.files[0].coordinate, analyzed.provides[0].coordinate,
        "the files go with what the module provides"
    );
    assert_eq!(
        kept.files[0].files,
        [".well-known/x.json", "static/.h/s.txt"]
    );
}
