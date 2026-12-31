//! The differential spec of the plugin against the go command it is
//! given (`spec.frontseat.test.tools`): a module of files written to be
//! hard to build, planned from what `go list` says of it, each action
//! run over what its inputs select, as a worker is given them, and held
//! to the same command run over the whole module.

use frontseat_plugin::prelude::*;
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
    (
        "app/testdata/broken.go",
        "package broken\n\nthis is no Go\n",
    ),
    // A program of each worker's architecture alone, and of Windows
    // alone, by a constraint and by a name.
    (
        "app/armonly/main.go",
        "//go:build arm64\n\npackage main\n\nfunc main() {}\n",
    ),
    (
        "app/amdonly/main_amd64.go",
        "package main\n\nfunc main() {}\n",
    ),
    (
        "app/winonly/main_windows.go",
        "package main\n\nfunc main() {}\n",
    ),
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
    (
        "app/tagged/t.go",
        "//go:build integration\n\npackage tagged\n",
    ),
    (
        "app/tagged/t_test.go",
        "//go:build integration\n\npackage tagged\n\nimport \"testing\"\n\nfunc TestTagged(t *testing.T) {}\n",
    ),
    (
        "app/cgo/c.go",
        "package cgo\n\n// #include <stdio.h>\nimport \"C\"\n",
    ),
    ("app/constrained/c_windows.go", "package constrained\n"),
    // A module nested in it: a module of its own.
    (
        "app/nested/go.mod",
        "module example.com/nested\n\ngo 1.21\n",
    ),
    (
        "app/nested/n.go",
        "package nested\n\nthis is no Go of the module's\n",
    ),
];

/// The platforms of a worker, as the go command names them.
const WORKERS: [(&str, &str); 2] = [("linux", "amd64"), ("linux", "arm64")];

pub(super) fn named<'a>(actions: &'a [Action], name: &str) -> &'a Action {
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
pub(super) fn left(directory: &Path) -> BTreeMap<String, Vec<u8>> {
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
pub(super) fn whole(written: &Written, project: &Project) -> Vec<String> {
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
    let plugin = crate::test_plugin();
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
    let plugin = crate::test_plugin();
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
    // What the module is built with is listed and compiled on either
    // worker, and two runs of the compile leave the same cache, file
    // for file, whenever each ran: the go command's own differ, in
    // when it says each package was compiled.
    for (os, arch) in WORKERS {
        let with = [("GOOS", os), ("GOARCH", arch)];
        written.stage(&written.selected(&project, named(&actions, "list-dependencies")));
        let standin = built_with(&written, &project, &actions, &with);
        assert!(standin["packages"].lines().any(|path| path == "embed"));
        let layer = named(&actions, "compile-dependencies");
        assert_eq!(written.selected(&project, layer), [""; 0]);
        let runs: Vec<_> = (0..2)
            .map(|_| compiled_apart(&written, &project, layer, &standin, &with))
            .collect();
        assert!(runs[0].len() > 100, "{}", runs[0].len());
        assert!(!runs[0].contains_key("trim.txt"));
        assert!(runs[0] == runs[1], "two runs on {os}/{arch} differ");
    }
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
            let built = crate::programs::go_command(&written.kept, "go")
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
    let plugin = crate::test_plugin();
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
                    &format!(
                        "package main\n\nimport _ \"embed\"\n\n//go:embed {embedded}\nvar x string\n\nfunc main() {{ _ = x }}\n"
                    ),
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
    let plugin = crate::test_plugin();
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
    let plugin = crate::test_plugin();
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
    let plugin = crate::test_plugin();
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

/// A module whose packages `-deps -test` could say otherwise of than
/// `-find`: an import of nothing there is, a module replaced with a
/// directory, a tool, a test of another package beside its own, an
/// import of tests alone, and a directory the go command passes by that
/// a package imports.
const ODD: &[(&str, &str)] = &[
    (
        "app/go.mod",
        "module example.com/odd\n\ngo 1.24\n\ntool example.com/odd/gen\n\nrequire example.com/local v0.0.0\n\nreplace example.com/local => ./local\n",
    ),
    (
        "app/odd.go",
        "package odd\n\nimport _ \"example.com/local\"\n",
    ),
    (
        "app/odd_test.go",
        "package odd_test\n\nimport (\n\t\"net/url\"\n\t\"testing\"\n)\n\nfunc TestOdd(t *testing.T) { _ = url.Parse }\n",
    ),
    (
        "app/broken/b.go",
        "package broken\n\nimport _ \"example.com/absent/x\"\n",
    ),
    (
        "app/gen/main.go",
        "package main\n\nimport _ \"example.com/odd/_passed\"\n\nfunc main() {}\n",
    ),
    ("app/_passed/p.go", "package passed\n"),
    ("app/windows/w_windows.go", "package windows\n"),
    ("app/cgo/c.go", "package cgo\n\nimport \"C\"\n"),
    ("app/local/go.mod", "module example.com/local\n\ngo 1.24\n"),
    ("app/local/l.go", "package local\n\nimport _ \"strings\"\n"),
];

/// A module that keeps what it requires in its vendor directory.
const VENDORED: &[(&str, &str)] = &[
    (
        "app/go.mod",
        "module example.com/vendored\n\ngo 1.24\n\nrequire example.com/dep v1.0.0\n",
    ),
    (
        "app/v.go",
        "package vendored\n\nimport _ \"example.com/dep\"\n",
    ),
    (
        "app/vendor/modules.txt",
        "# example.com/dep v1.0.0\n## explicit\nexample.com/dep\n",
    ),
    (
        "app/vendor/example.com/dep/d.go",
        "package dep\n\nimport _ \"sort\"\n",
    ),
];

/// Where the module that stands in for a module is left, and read: in
/// the action's home, as the test keeps it.
fn standin_of(written: &Written) -> std::path::PathBuf {
    written.kept.join("home/built-with")
}

/// Where what compiles apart says it leaves the build cache, in the
/// action's home: what a worker keeps of it and hands the actions given
/// it, whatever the go command was told.
fn cache_of(written: &Written) -> std::path::PathBuf {
    written.kept.join("home/.cache/go-build")
}

/// Runs what lists what a module is built with over what is staged, and
/// says what it left: each file of the module that stands in for it.
fn built_with(
    written: &Written,
    project: &Project,
    actions: &[Action],
    with: &[(&str, &str)],
) -> BTreeMap<String, String> {
    let list = named(actions, "list-dependencies");
    let _ = std::fs::remove_dir_all(standin_of(written));
    let printed = written.run(project, list, with);
    assert!(
        printed.status.success(),
        "{}",
        String::from_utf8_lossy(&printed.stderr)
    );
    left(&standin_of(written))
        .into_iter()
        .map(|(file, content)| (file, String::from_utf8(content).unwrap()))
        .collect()
}

/// Runs what compiles what a module is built with, given the module
/// that stands in for it and the standard packages used by the fixture,
/// and says what the cache then holds.
fn compiled_apart(
    written: &Written,
    project: &Project,
    layer: &Action,
    standin: &BTreeMap<String, String>,
    with: &[(&str, &str)],
) -> BTreeMap<String, Vec<u8>> {
    written.stage(&[]);
    let at = standin_of(written);
    let _ = std::fs::remove_dir_all(&at);
    std::fs::create_dir_all(&at).unwrap();
    // A workspace above it, as a repository's own is above an action's
    // home, of which the module that stands in is no part: what
    // compiles apart is told to take none.
    std::fs::write(written.kept.join("home/go.work"), "go 1.24\n").unwrap();
    for (file, content) in standin {
        std::fs::write(at.join(file), content).unwrap();
    }
    let cache = cache_of(written);
    let _ = std::fs::remove_dir_all(&cache);
    let compile = || {
        let printed = written.run(project, layer, with);
        assert!(
            printed.status.success(),
            "{}: {}",
            layer.name,
            String::from_utf8_lossy(&printed.stderr)
        );
    };
    if layer
        .inputs
        .contains(&Input::output("~/built-with/external"))
    {
        // Seed only the standard packages needed by the fixture. Reuse
        // the layer's go list so the target decides which ones exist.
        let library = standin["packages"]
            .lines()
            .filter(|path| standard(path))
            .collect::<Vec<_>>()
            .join("\n");
        std::fs::remove_file(at.join("packages")).unwrap();
        std::fs::write(at.join("external"), library).unwrap();
        compile();
        std::fs::write(at.join("external"), &standin["external"]).unwrap();
    }
    compile();
    left(&cache)
}

/// The packages the go command compiles when it is asked this of the
/// module staged, with the build cache there is: each `-p` it hands
/// its compiler.
pub(super) fn compiles(
    written: &Written,
    project: &Project,
    asked: &[&str],
    with: &[(&str, &str)],
) -> std::collections::BTreeSet<String> {
    let out = written.kept.join("out");
    std::fs::create_dir_all(&out).unwrap();
    let printed = crate::programs::go_command(&written.kept, "go")
        .args(asked)
        .args(["-trimpath", "-x", "./..."])
        .env("CGO_ENABLED", "0")
        .env("GOSUMDB", "off")
        .envs(with.iter().copied())
        .current_dir(written.root.join(&project.root))
        .output()
        .unwrap();
    let printed_errors = String::from_utf8_lossy(&printed.stderr).to_string();
    assert!(printed.status.success(), "{asked:?}: {printed_errors}");
    handed_its_compiler(&printed_errors)
}

/// Each package a go command told to print what it runs (`-x`) handed
/// its compiler, by its `-p`.
fn handed_its_compiler(printed: &str) -> std::collections::BTreeSet<String> {
    printed
        .lines()
        .filter(|line| line.contains("/compile -o "))
        .filter_map(|line| line.split(" -p ").nth(1))
        .filter_map(|rest| rest.split(' ').next())
        .map(str::to_string)
        .collect()
}

/// Each directory, beside the module staged, in which a go command told
/// to print what it runs (`-x`) ran vet: a package of the standard
/// library's or of a fetched module's that it analysed. A vet it says
/// nowhere for is said as `?`.
fn vetted_beside(printed: &str, module: &Path) -> std::collections::BTreeSet<String> {
    // The module where it is, wherever a link above it leads.
    let real = std::fs::canonicalize(module).unwrap();
    let within = |directory: &str| {
        Path::new(directory).starts_with(module) || Path::new(directory).starts_with(&real)
    };
    vetted_in(printed)
        .into_iter()
        .filter_map(|at| match at {
            Some(directory) if within(directory) => None,
            Some(directory) => Some(directory.to_string()),
            None => Some("?".to_string()),
        })
        .collect()
}

/// The directory in which a go command told to print what it runs
/// (`-x`) ran each vet, where it says one. The go command says where it
/// runs a command where that is not where it ran the one before (`cd`).
fn vetted_in(printed: &str) -> Vec<Option<&str>> {
    let mut at = None;
    let mut vetted = Vec::new();
    for line in printed.lines() {
        if let Some(directory) = line.strip_prefix("cd ") {
            at = Some(directory);
        } else if line.contains("/vet ") && line.ends_with("/vet.cfg") {
            vetted.push(at);
        }
    }
    vetted
}

/// An action of the module, run as it is planned over the module
/// staged, with the build cache there is: its own go command, told
/// besides to print what it runs. Whether it passed and what it
/// printed.
fn action_printed(
    written: &Written,
    project: &Project,
    action: &Action,
    with: &[(&str, &str)],
) -> (bool, String) {
    let mut traced = with.to_vec();
    traced.push(("GOFLAGS", "-x"));
    let printed = written.run(project, action, &traced);
    (
        printed.status.success(),
        String::from_utf8_lossy(&printed.stderr).to_string(),
    )
}

/// The packages an action of the module compiles, run as it is planned
/// over the module staged, with the build cache there is
/// (`action_printed`), and the directories beside the module where it
/// ran vet (`vetted_beside`); it passes.
fn action_compiles_and_vets(
    written: &Written,
    project: &Project,
    action: &Action,
    with: &[(&str, &str)],
) -> (
    std::collections::BTreeSet<String>,
    std::collections::BTreeSet<String>,
) {
    let (passed, printed) = action_printed(written, project, action, with);
    assert!(passed, "{}: {printed}", action.name);
    let module = written.root.join(&project.root);
    (
        handed_its_compiler(&printed),
        vetted_beside(&printed, &module),
    )
}

/// The packages an action of the module compiles (`action_compiles_and_vets`).
fn action_compiles(
    written: &Written,
    project: &Project,
    action: &Action,
    with: &[(&str, &str)],
) -> std::collections::BTreeSet<String> {
    action_compiles_and_vets(written, project, action, with).0
}

/// A module as a fetch leaves it in the go command's module cache: its
/// go.mod, a hash for its archive, and its files unpacked.
pub(super) fn fetched(written: &Written, module: &str, version: &str, files: &[(&str, &str)]) {
    let cache = written.kept.join("path/pkg/mod");
    let download = cache.join(format!("cache/download/{module}/@v"));
    std::fs::create_dir_all(&download).unwrap();
    let manifest = format!("module {module}\n\ngo 1.21\n");
    std::fs::write(download.join(format!("{version}.mod")), &manifest).unwrap();
    std::fs::write(
        download.join(format!("{version}.ziphash")),
        format!("h1:{}=\n", "A".repeat(43)),
    )
    .unwrap();
    let unpacked = cache.join(format!("{module}@{version}"));
    for (file, content) in files.iter().chain(&[("go.mod", manifest.as_str())]) {
        let at = unpacked.join(file);
        std::fs::create_dir_all(at.parent().unwrap()).unwrap();
        std::fs::write(at, content).unwrap();
    }
}

/// A module that requires a module of the workspace, b, and through it
/// alone a fetched module, t, one of whose packages is internal; both
/// import another, u, which b requires at a later version than the
/// module does. Its tests import what nothing else of it does, and so
/// does a file of it that is built for one system alone.
const THROUGH: &[(&str, &str)] = &[
    (
        "app/go.mod",
        "module example.com/a\n\ngo 1.24\n\nrequire (\n\texample.com/b v0.0.0\n\texample.com/u v1.0.0\n)\n",
    ),
    (
        "app/main.go",
        "package main\n\nimport (\n\t\"example.com/b\"\n\t\"example.com/u\"\n)\n\nfunc main() { println(b.V, u.V) }\n",
    ),
    (
        "app/main_test.go",
        "package main\n\nimport (\n\t\"encoding/json\"\n\t\"testing\"\n)\n\nfunc TestA(t *testing.T) { _ = json.Valid }\n",
    ),
    (
        "app/x_test.go",
        "package main_test\n\nimport (\n\t\"net/url\"\n\t\"testing\"\n)\n\nfunc TestX(t *testing.T) { _ = url.Parse }\n",
    ),
    (
        "app/only_darwin.go",
        "package main\n\nimport _ \"hash/adler32\"\n",
    ),
];

/// The module of the workspace THROUGH requires, as it is handed it.
const HANDED: &str = ".frontseat/go/example.com/b";

/// The module `example.com/b`, handed where a workspace's is.
pub(super) fn handed_b() -> Handoff {
    Handoff {
        coordinate: Some(Coordinate {
            ecosystem: "go".into(),
            name: "example.com/b".into(),
        }),
        into: HANDED.into(),
    }
}
const HANDED_MANIFEST: &str = "module example.com/b\n\ngo 1.24\n\nrequire (\n\texample.com/t v1.0.0\n\texample.com/u v1.1.0\n)\n";
const HANDED_SOURCE: &str =
    "package b\n\nimport (\n\t\"example.com/t\"\n\t\"example.com/u\"\n)\n\nconst V = t.V + u.V\n";

/// Hands a module the module of the workspace it requires, b, where it
/// is handed it, under the go.work the plugin arranges of both.
fn hand(module: &Path, manifest: &str, source: &str) {
    std::fs::create_dir_all(module.join(HANDED)).unwrap();
    std::fs::write(module.join(HANDED).join("go.mod"), manifest).unwrap();
    std::fs::write(module.join(HANDED).join("b.go"), source).unwrap();
    std::fs::write(
        module.join("go.work"),
        format!("go 1.24\n\nuse .\n\nreplace (\n\texample.com/b => ./{HANDED}\n)\n"),
    )
    .unwrap();
}

/// A module planned as a production build has it, and where the
/// go.work of its workspace is.
fn planned_alone(written: &Written) -> (Project, Vec<Action>, std::path::PathBuf) {
    let plugin = crate::test_plugin();
    let context = plugin.context(Profile::Production);
    let (project, actions) = written.planned(&plugin, &context, "app");
    (project, actions, written.root.join("app/go.work"))
}

/// Stages a module whole, alone in its workspace: handed no module,
/// under a go.work as the plugin arranges one of it.
pub(super) fn alone(written: &Written, project: &Project) {
    written.stage(&whole(written, project));
    std::fs::write(written.root.join("app/go.work"), "go 1.24\n\nuse .\n").unwrap();
}

/// What an action of a module is told on a worker, under the go.work
/// the plugin arranges for it.
fn on_a_worker(work: &Path) -> [(&'static str, &str); 3] {
    [
        ("GOOS", "linux"),
        ("GOARCH", "amd64"),
        ("GOWORK", work.to_str().unwrap()),
    ]
}

/// Writes the go.sum of the module staged at `app`, as the go command
/// writes the sums of what it reads of the module cache where a
/// workspace has none.
pub(super) fn lock(written: &Written, project: &Project, with: &[(&str, &str)]) {
    compiles(written, project, &["vet"], with);
    // Beside the go.work the go command was told.
    let work = with
        .iter()
        .find(|(name, _)| *name == "GOWORK")
        .map(|(_, work)| std::path::PathBuf::from(format!("{work}.sum")))
        .unwrap_or_else(|| written.root.join("app/go.work.sum"));
    std::fs::copy(work, written.repository.join("app/go.sum")).unwrap();
}

/// What a module is built with is what the go command builds it with
/// where it is built: among the modules of the workspace it is handed,
/// under the go.work the plugin arranges. A package reached through a
/// handed module alone is listed, an internal one and those of the
/// tests too, and each fetched module at the version the workspace
/// resolves it to, which a handed module may raise. Compiled from what
/// was listed and nothing of the workspace, it leaves a cache in which
/// each of the module's builds finds every package of the standard
/// library and of a fetched module: none is compiled again. The
/// control is the same cache made of the version the module's own
/// go.mod names, in which the build finds no such package of u.
///
/// What is listed is the same bytes for as long as the packages are:
/// a change to the source of the module or of a handed module that
/// changes none leaves it as it was, and an import of another package
/// does not.
/// THROUGH as its actions are given it, planned as a development build
/// that ships for two platforms besides a worker's: its files, the
/// module it is handed where it is handed it, and the workspace of both
/// as the plugin arranges it, for the go command the test is given.
struct Through {
    written: Written,
    project: Project,
    actions: Vec<Action>,
    module: std::path::PathBuf,
    work: std::path::PathBuf,
    arranged: Vec<u8>,
}

impl Through {
    /// THROUGH, with what it fetches fetched and its go.sum written as
    /// the go command writes it.
    fn new(name: &str) -> Self {
        let written = crate::programs::written(name, THROUGH);
        fetched(
            &written,
            "example.com/t",
            "v1.0.0",
            &[
                (
                    "t.go",
                    "package t\n\nimport _ \"example.com/t/internal/deep\"\n\nconst V = \"t\"\n",
                ),
                ("internal/deep/d.go", "package deep\n"),
                ("extra/e.go", "package extra\n"),
            ],
        );
        for version in ["v1.0.0", "v1.1.0"] {
            let source = format!("package u\n\nconst V = \"{version}\"\n");
            fetched(&written, "example.com/u", version, &[("u.go", &source)]);
        }
        let plugin = crate::test_plugin();
        let context = plugin
            .context(Profile::Development)
            .platform("linux/arm64")
            .platform("darwin/arm64")
            .option(
                "version",
                Value::StringList(vec!["main.version=version".to_string()]),
            );
        let (project, actions) = written.planned(&plugin, &context, "app");
        let module = written.root.join("app");
        let work = module.join("go.work");
        let version = crate::programs::go_command(&written.kept, "go")
            .args(["env", "GOVERSION"])
            .output()
            .unwrap();
        let version = String::from_utf8(version.stdout).unwrap();
        let pinned = context
            .clone()
            .tool("go", version.trim().trim_start_matches("go"));
        let handed = handed_b();
        let arranged = plugin
            .arrange(
                &crate::prepared(written.host()),
                &pinned,
                "app",
                &[],
                &[handed],
            )
            .answered()
            .files;
        assert_eq!(arranged[0].path, "app/go.work");
        let through = Self {
            written,
            project,
            actions,
            module,
            work,
            arranged: arranged[0].content.clone(),
        };
        through.stage(THROUGH[1].1, HANDED_SOURCE);
        lock(&through.written, &through.project, &through.with());
        through
    }

    /// Stages the module whole, its main.go as given, and the module it
    /// is handed, of the source given.
    fn stage(&self, source: &str, handed: &str) {
        self.written.stage(&whole(&self.written, &self.project));
        std::fs::write(self.module.join("main.go"), source).unwrap();
        self.handed(handed);
    }

    /// The module it is handed, of the source given, and the workspace
    /// of both, beside what is staged.
    fn handed(&self, handed: &str) {
        hand(&self.module, HANDED_MANIFEST, handed);
        std::fs::write(&self.work, &self.arranged).unwrap();
    }

    /// What its actions are told on a worker (`on_a_worker`).
    fn with(&self) -> [(&'static str, &str); 3] {
        on_a_worker(&self.work)
    }
}

#[test]
fn what_a_module_is_built_with_through_its_workspace_is_compiled_once_and_found() {
    let through = Through::new("through");
    let Through {
        written,
        project,
        actions,
        module,
        work,
        ..
    } = &through;
    let (written, project, actions, module) = (written, project, &actions[..], module);
    let with = through.with();
    let stage = |source: &str, handed: &str| through.stage(source, handed);
    let source = THROUGH[1].1;

    stage(source, HANDED_SOURCE);
    let standin = built_with(written, project, actions, &with);
    let packages: Vec<&str> = standin["packages"].lines().collect();
    for path in [
        "example.com/t",
        "example.com/t/internal/deep",
        "example.com/u",
        "encoding/json",
        "net/url",
        "runtime",
        "testing",
    ] {
        assert!(packages.contains(&path), "{path} of {packages:?}");
    }
    assert!(
        !packages.iter().any(|path| path.starts_with("example.com/a")
            || path.starts_with("example.com/b")
            || path.starts_with("vendor/")
            || path.contains(' ')),
        "{packages:?}"
    );
    assert!(packages.is_sorted(), "{packages:?}");
    let required: Vec<&str> = standin["go.mod"]
        .lines()
        .filter(|line| line.starts_with("require") || line.starts_with("replace"))
        .collect();
    assert_eq!(
        required,
        [
            "require example.com/t v1.0.0",
            "require example.com/u v1.1.0"
        ]
    );
    assert_eq!(
        standin.keys().collect::<Vec<_>>(),
        ["external", "go.mod", "go.sum", "packages"]
    );

    // A change to a function's body, in the module and in the module it
    // is handed, lists the same; an import of another package does not.
    stage(
        &source.replace("println(b.V, u.V)", "println(u.V, b.V)"),
        &HANDED_SOURCE.replace("t.V + u.V", "u.V + t.V"),
    );
    assert!(built_with(written, project, actions, &with) == standin);
    stage(
        source,
        &HANDED_SOURCE.replace("import (", "import (\n\t_ \"example.com/t/extra\""),
    );
    let more = built_with(written, project, actions, &with);
    assert!(more["packages"]
        .lines()
        .any(|path| path == "example.com/t/extra"));

    // Each build of the module, over the cache compiled from what was
    // listed, compiles the module and the one it is handed, and no
    // package that was listed.
    let layer = named(actions, "compile-dependencies");
    let apart = [("GOOS", "linux"), ("GOARCH", "amd64")];
    let builds = |standin: &BTreeMap<String, String>| {
        compiled_apart(written, project, layer, standin, &apart);
        stage(source, HANDED_SOURCE);
        let out = written.kept.join("out");
        let mut compiled = std::collections::BTreeSet::new();
        for asked in [
            &["build"][..],
            &["vet"][..],
            &["test", "-c", "-o", out.to_str().unwrap()][..],
        ] {
            compiled.extend(compiles(written, project, asked, &with));
        }
        compiled
    };
    let compiled = builds(&standin);
    assert!(compiled.contains("example.com/b"), "{compiled:?}");
    let again: Vec<&String> = compiled
        .iter()
        .filter(|path| packages.contains(&path.as_str()))
        .collect();
    assert!(again.is_empty(), "compiled again: {again:?}");

    // And so does each action of the module that is given one, run as
    // it is planned: its lint and its tests' compile over what
    // compile-dependencies left, and its compile, which leaves the
    // compiler's optimisations off, over what
    // compile-dependencies-unoptimized did. A cache that held nothing,
    // or one made with other flags than the action's own, would be
    // seen here. The control is the compile over the cache its lint is
    // given, of which it takes nothing.
    //
    // Lint and the tests' compile find, besides, what vet learnt of each
    // package listed, and vet none of them: what each vets is the
    // module's and the one it is handed. Over a cache that holds what
    // vet learnt of none, the control, each vets them all.
    let unoptimized = named(actions, "compile-dependencies-unoptimized");
    for (layer, consumers, found) in [
        (layer, &["lint", "compile-tests"][..], true),
        (unoptimized, &["compile"][..], true),
        (layer, &["compile"][..], false),
    ] {
        for consumer in consumers {
            compiled_apart(written, project, layer, &standin, &apart);
            stage(source, HANDED_SOURCE);
            let (compiled, vetted) =
                action_compiles_and_vets(written, project, named(actions, consumer), &with);
            assert!(
                vetted.is_empty(),
                "{consumer} over what {} left vetted {vetted:?}",
                layer.name
            );
            assert!(
                compiled.contains("example.com/b"),
                "{consumer}: {compiled:?}"
            );
            let again = compiled
                .iter()
                .filter(|path| packages.contains(&path.as_str()))
                .count();
            assert_eq!(
                again == 0,
                found,
                "{consumer} over what {} left compiled {compiled:?}",
                layer.name
            );
        }
    }
    for consumer in ["lint", "compile-tests"] {
        compiled_apart(written, project, unoptimized, &standin, &apart);
        stage(source, HANDED_SOURCE);
        let (_, vetted) =
            action_compiles_and_vets(written, project, named(actions, consumer), &with);
        assert!(
            vetted.len() > 10,
            "{consumer} over what {} left vetted {vetted:?}",
            unoptimized.name
        );
    }
    // Only what lint and the tests' compile are given from outside keeps
    // what vet learns: neither the development compile's nor a
    // package's, and nothing that compiles the workspace's.
    for (name, vets) in [
        ("compile-dependencies", true),
        ("compile-dependencies-unoptimized", false),
        ("compile-dependencies-linux-arm64", false),
        ("compile-dependencies-darwin-arm64", false),
        ("compile-workspace", false),
        ("compile-workspace-unoptimized", false),
        ("compile-workspace-linux-arm64", false),
        ("compile-workspace-darwin-arm64", false),
    ] {
        let script = &named(actions, name).command.as_ref().unwrap().arguments[2];
        assert_eq!(script.contains("go vet"), vets, "{name}");
        assert_eq!(script.contains("go test"), vets, "{name}");
    }

    // A package is built for the platform it names, and is given what
    // the module is built with compiled for that platform, from the
    // same list: over it, it compiles the module and the one it is
    // handed, and no package that was listed, and leaves the very
    // program it leaves with no cache at all, the version it is told
    // among its flags. What only that platform's build of the module
    // is built with, which the worker did not list, it compiles
    // itself. The control is the package over what the worker's
    // platform compiled, of which it takes nothing.
    let told = [("GOWORK", work.to_str().unwrap())];
    for platform in ["linux-arm64", "darwin-arm64"] {
        let package = named(actions, &format!("package/a-{platform}"));
        let own = named(actions, &format!("compile-dependencies-{platform}"));
        let made = || std::fs::read(module.join(format!("_package/a-{platform}"))).unwrap();
        let _ = std::fs::remove_dir_all(written.kept.join("cache"));
        stage(source, HANDED_SOURCE);
        let compiled = action_compiles(written, project, package, &told);
        assert!(compiled.contains("runtime"), "{platform}: {compiled:?}");
        let alone = made();
        for (layer, of, found) in [(own, &[][..], true), (layer, &apart[..], false)] {
            compiled_apart(written, project, layer, &standin, of);
            stage(source, HANDED_SOURCE);
            let compiled = action_compiles(written, project, package, &told);
            assert!(
                compiled.contains("example.com/b"),
                "{platform}: {compiled:?}"
            );
            assert_eq!(
                compiled.contains("hash/adler32"),
                platform == "darwin-arm64",
                "{platform}: {compiled:?}"
            );
            let again = compiled
                .iter()
                .filter(|path| packages.contains(&path.as_str()))
                .count();
            assert_eq!(
                again == 0,
                found,
                "{} over what {} left compiled {compiled:?}",
                package.name,
                layer.name
            );
            assert!(made() == alone, "{} over {}", package.name, layer.name);
        }
    }

    // The control: the version the module's own go.mod names. The go
    // command does not take the workspace's u from it.
    let mut lower = standin.clone();
    lower.insert(
        "go.mod".into(),
        standin["go.mod"].replace("example.com/u v1.1.0", "example.com/u v1.0.0"),
    );
    let unlocked = lower.clone();
    lower.insert(
        "go.sum".into(),
        format!(
            "{}example.com/u v1.0.0 h1:{}=\n",
            standin["go.sum"],
            "A".repeat(43)
        ),
    );
    let compiled = builds(&lower);
    assert!(compiled.contains("example.com/u"), "{compiled:?}");
    assert!(!compiled.contains("example.com/t"), "{compiled:?}");

    // What the go command cannot load, here a module its go.sum does
    // not lock, fails nothing and is left out: the cache holds every
    // other package listed, and each build of the module compiles that
    // one and no other.
    let compiled = builds(&unlocked);
    assert!(compiled.contains("example.com/u"), "{compiled:?}");
    let again: Vec<&String> = compiled
        .iter()
        .filter(|path| packages.contains(&path.as_str()) && *path != "example.com/u")
        .collect();
    assert!(again.is_empty(), "compiled again: {again:?}");
}

/// What a go command is told, besides what its action says.
type Told<'a> = &'a [(&'a str, &'a str)];

/// What `list-dependencies` left of the packages of the workspace a
/// module is built with, in the action's home.
fn built_in_workspace(written: &Written) -> String {
    std::fs::read_to_string(written.kept.join("home/built-with-workspace")).unwrap()
}

#[test]
fn a_module_handed_after_evaluation_is_listed_in_the_arranged_workspace() {
    let through = Through::new("graph-handoff");
    let (_, actions) = crate::link_tests::worker_plan(&through.written, "linux/arm64");
    through.stage(THROUGH[1].1, HANDED_SOURCE);
    let list = named(&actions, "list-dependencies");
    assert!(list
        .command
        .as_ref()
        .unwrap()
        .arguments
        .iter()
        .any(|a| a == "-deps"));
    assert_eq!(
        built_with(
            &through.written,
            &through.project,
            &actions,
            &through.with()
        ),
        built_with(
            &through.written,
            &through.project,
            &through.actions,
            &through.with()
        )
    );
}

#[test]
fn the_worker_graph_supplies_the_same_dependencies_as_go_list() {
    let through = Through::new("graph-list");
    let written = &through.written;
    let with = [("GOWORK", through.work.to_str().unwrap())];
    let expected = built_with(written, &through.project, &through.actions, &with);
    let sibling = written.repository.join("app/b");
    std::fs::create_dir_all(&sibling).unwrap();
    std::fs::write(sibling.join("go.mod"), HANDED_MANIFEST).unwrap();
    std::fs::write(sibling.join("b.go"), HANDED_SOURCE).unwrap();
    std::fs::rename(
        written.repository.join("app/go.sum"),
        sibling.join("go.sum"),
    )
    .unwrap();
    std::fs::write(
        written.repository.join("app/go.work"),
        "go 1.24\nuse (\n .\n ./b\n)\nreplace example.com/b v0.0.0 => ./b\n",
    )
    .unwrap();
    let (project, actions) = crate::link_tests::worker_plan(written, "linux/arm64");
    let list = named(&actions, "list-dependencies");
    assert!(!list
        .command
        .as_ref()
        .unwrap()
        .arguments
        .iter()
        .any(|a| a == "-deps"));
    assert!(!list.inputs.contains(&Input::set(crate::inputs::IMPORTED)));
    written.stage(&written.selected(&project, list));
    let got = built_with(written, &project, &actions, &[]);

    assert_eq!(built_in_workspace(written), "example.com/b\n");
    assert!(got["external"].lines().any(|p| p == "example.com/t"));
    assert!(!got["go.sum"].is_empty());
    assert_eq!(got, expected);
}

#[test]
fn adding_a_standard_import_preserves_the_external_package_list() {
    let through = Through::new("standard-import");
    let read = |source: &str| {
        through.stage(source, HANDED_SOURCE);
        built_with(
            &through.written,
            &through.project,
            &through.actions,
            &through.with(),
        )
    };
    let before = read(THROUGH[1].1);
    let after = read(
        &THROUGH[1]
            .1
            .replacen("import (", "import (\n _ \"encoding/ascii85\"", 1),
    );
    assert_ne!(before["packages"], after["packages"]);
    assert_eq!(before["external"], after["external"]);
    assert!(before["external"].lines().any(|p| p == "example.com/t"));
    let layer = named(&through.actions, "compile-dependencies-linux-arm64");
    assert!(layer
        .inputs
        .contains(&Input::output("~/built-with/external")));
    assert!(!layer
        .inputs
        .contains(&Input::output("~/built-with/packages")));
}

#[test]
fn workspace_listing_keeps_other_main_modules_and_excludes_the_consumer() {
    let through = Through::new("workspace-main");
    let written = &through.written;
    std::fs::write(
        &through.work,
        format!(
            "go 1.24\n\nuse (\n\t.\n\t./{HANDED}\n)\n\nreplace example.com/b v0.0.0 => ./{HANDED}\n"
        ),
    )
    .unwrap();
    let outside = built_with(written, &through.project, &through.actions, &through.with());
    assert_eq!(built_in_workspace(written), "example.com/b\n");
    assert!(outside["packages"].lines().any(|p| p == "example.com/t"));
}

/// Runs what compiles the packages of the workspace THROUGH is built
/// with (`layer`) over what `over` compiled from outside, given the
/// module's go.mod and go.sum, the module it is handed, of the source
/// given, and nothing else of the module, and says what the cache then
/// holds.
fn compiled_over(
    through: &Through,
    (over, layer): (&Action, &Action),
    standin: &BTreeMap<String, String>,
    handed: &str,
    (apart, with): (Told, Told),
) -> BTreeMap<String, Vec<u8>> {
    let (written, project) = (&through.written, &through.project);
    compiled_apart(written, project, over, standin, apart);
    written.stage(&["app/go.mod".to_string(), "app/go.sum".to_string()]);
    through.handed(handed);
    let printed = written.run(project, layer, with);
    assert!(
        printed.status.success(),
        "{}: {}",
        layer.name,
        String::from_utf8_lossy(&printed.stderr)
    );
    left(&cache_of(written))
}

/// What a module is built with of the other modules of its workspace is
/// compiled once, over what it is built with from outside, where the
/// module is built and of nothing of the module but its go.mod and
/// go.sum: the same cache whatever the module's source is. Over it,
/// after an edit to the module, each action of the module compiles the
/// module, and no package of the module it is handed nor of what was
/// listed; lint and the tests' compile vet the module it is handed, and
/// nothing else beside the module. The control is each over the cache
/// compiled from outside alone, which compiles the module it is handed
/// again.
#[test]
fn what_a_module_is_built_with_of_its_workspace_is_compiled_once_and_found() {
    let through = Through::new("workspace");
    let (written, project, actions) = (&through.written, &through.project, &through.actions[..]);
    let with = through.with();
    let apart = [("GOOS", "linux"), ("GOARCH", "amd64")];
    let source = THROUGH[1].1;
    let edited = source.replace("println(b.V, u.V)", "println(u.V, b.V)");
    through.stage(source, HANDED_SOURCE);
    let standin = built_with(written, project, actions, &with);
    let listed: Vec<&str> = standin["packages"].lines().collect();
    assert_eq!(built_in_workspace(written), "example.com/b\n");
    // An edit that changes no import lists the same.
    through.stage(&edited, &HANDED_SOURCE.replace("t.V + u.V", "u.V + t.V"));
    assert!(built_with(written, project, actions, &with) == standin);
    assert_eq!(built_in_workspace(written), "example.com/b\n");
    for (over, layer, consumers) in [
        (
            "compile-dependencies",
            "compile-workspace",
            &["lint", "compile-tests"][..],
        ),
        (
            "compile-dependencies-unoptimized",
            "compile-workspace-unoptimized",
            &["compile"][..],
        ),
    ] {
        let (over, layer) = (named(actions, over), named(actions, layer));
        let layers = (over, layer);
        let cache = compiled_over(&through, layers, &standin, HANDED_SOURCE, (&apart, &with));
        let from_outside = compiled_apart(written, project, over, &standin, &apart);
        assert!(cache.len() > from_outside.len(), "{}", layer.name);
        for consumer in consumers {
            for found in [true, false] {
                if found {
                    compiled_over(&through, layers, &standin, HANDED_SOURCE, (&apart, &with));
                } else {
                    compiled_apart(written, project, over, &standin, &apart);
                }
                through.stage(&edited, HANDED_SOURCE);
                let action = named(actions, consumer);
                let (passed, printed) = action_printed(written, project, action, &with);
                assert!(passed, "{consumer}: {printed}");
                let compiled = handed_its_compiler(&printed);
                assert_eq!(
                    compiled.contains("example.com/b"),
                    !found,
                    "{consumer} over what {} left compiled {compiled:?}",
                    if found { &layer.name } else { &over.name }
                );
                assert!(
                    !compiled.iter().any(|path| listed.contains(&path.as_str())),
                    "{consumer}: {compiled:?}"
                );
                let handed = vetted_in(&printed)
                    .into_iter()
                    .flatten()
                    .any(|at| at.contains(HANDED));
                // What vet learns of the module it is handed it learns
                // itself, over either cache.
                assert_eq!(handed, *consumer != "compile", "{consumer}");
                assert!(
                    vetted_beside(&printed, &through.module).is_empty(),
                    "{consumer}: {printed}"
                );
            }
        }
    }
    // The module's source is no part of it: staged whole, and another,
    // it leaves the same; and so does the cache it is given dated as a
    // worker dates every file an action is given, of which it makes
    // alike only what it wrote or used.
    let layers = (
        named(actions, "compile-dependencies"),
        named(actions, "compile-workspace"),
    );
    let alone = compiled_over(&through, layers, &standin, HANDED_SOURCE, (&apart, &with));
    for given_dated in [false, true] {
        std::fs::remove_dir_all(cache_of(written)).unwrap();
        compiled_apart(written, project, layers.0, &standin, &apart);
        if given_dated {
            dated_as_given(&cache_of(written));
        }
        through.stage(&edited, HANDED_SOURCE);
        let printed = written.run(project, layers.1, &with);
        assert!(printed.status.success());
        assert!(
            left(&cache_of(written)) == alone,
            "dated as given: {given_dated}"
        );
    }
}

/// Dates each file beneath a directory 2000-01-01, as a worker dates
/// every file an action is given.
fn dated_as_given(directory: &Path) {
    let given = std::time::UNIX_EPOCH + std::time::Duration::from_secs(946_684_800);
    for file in left(directory).keys() {
        std::fs::File::options()
            .write(true)
            .open(directory.join(file))
            .unwrap()
            .set_modified(given)
            .unwrap();
    }
}

/// A cache of the workspace compiled before a module of it changed
/// makes no other program: the go command keeps a package by all it was
/// compiled from, so a package of the module compiles the module that
/// changed itself, and leaves the very program it leaves with no cache
/// at all. The control is the program of the module as it was, which is
/// another; and over the cache compiled of the module as it is, the
/// package compiles none of it.
#[test]
fn a_cache_of_the_workspace_compiled_before_it_changed_makes_the_same_program() {
    let through = Through::new("stale");
    let (written, project, actions) = (&through.written, &through.project, &through.actions[..]);
    let source = THROUGH[1].1;
    let changed = HANDED_SOURCE.replace("t.V + u.V", "u.V + t.V");
    through.stage(source, HANDED_SOURCE);
    let standin = built_with(written, project, actions, &through.with());
    let package = named(actions, "package/a-linux-arm64");
    let layers = (
        named(actions, "compile-dependencies-linux-arm64"),
        named(actions, "compile-workspace-linux-arm64"),
    );
    let work = through.work.to_str().unwrap();
    let told = [("GOWORK", work)];
    let made = || std::fs::read(through.module.join("_package/a-linux-arm64")).unwrap();
    let program = |handed: &str, cache: Option<&str>| {
        let _ = std::fs::remove_dir_all(cache_of(written));
        if let Some(compiled) = cache {
            compiled_over(&through, layers, &standin, compiled, (&[], &told));
        }
        through.stage(source, handed);
        (action_compiles(written, project, package, &told), made())
    };
    let (_, alone) = program(&changed, None);
    let (_, before) = program(HANDED_SOURCE, None);
    assert!(before != alone);
    let (compiled, stale) = program(&changed, Some(HANDED_SOURCE));
    assert!(compiled.contains("example.com/b"), "{compiled:?}");
    assert!(stale == alone);
    let (compiled, fresh) = program(&changed, Some(&changed));
    assert!(!compiled.contains("example.com/b"), "{compiled:?}");
    assert!(compiled.contains("main"), "{compiled:?}");
    assert!(fresh == alone);
}

/// A library that imports nothing, with a file behind a tag that does.
const LONE: &[(&str, &str)] = &[
    ("app/go.mod", "module example.com/lone\n\ngo 1.24\n"),
    ("app/lone.go", "package lone\n"),
    (
        "app/tagged.go",
        "//go:build integration\n\npackage lone\n\nimport _ \"encoding/hex\"\n",
    ),
];

/// What is odd of a module fails nothing of what lists and compiles
/// what it is built with, and is said by the module's own actions as
/// it is without them: an import of nothing there is, a package that
/// needs cgo or another system, a tool. What a
/// module reaches through one its go.mod replaces with a directory is
/// listed, and nothing of that directory. A module built with nothing
/// lists nothing and compiles nothing; with the tag one of its files
/// is behind, it is built with what that file imports.
#[test]
fn what_is_odd_of_a_module_fails_nothing_of_what_is_listed_and_compiled_apart() {
    for (name, files, tags, with, without) in [
        ("hard", HARD, "", vec!["embed", "testing"], vec![]),
        (
            "odd",
            ODD,
            "",
            vec!["net/url", "strings", "testing"],
            vec!["example.com/local", "example.com/absent/x", "C"],
        ),
        ("lone", LONE, "", vec![], vec!["encoding/hex"]),
        ("tagged", LONE, "integration", vec!["encoding/hex"], vec![]),
    ] {
        let written = crate::programs::written(&format!("apart-{name}"), files);
        let plugin = crate::test_plugin();
        let mut context = plugin.context(Profile::Production);
        if !tags.is_empty() {
            context = context.option(crate::plugin::TAGS, vec![tags.to_string()]);
        }
        let (project, actions) = written.planned(&plugin, &context, "app");
        let work = written.root.join("app/go.work");
        let with_work = [
            ("GOOS", "linux"),
            ("GOARCH", "arm64"),
            ("GOWORK", work.to_str().unwrap()),
        ];
        written.stage(&whole(&written, &project));
        std::fs::write(&work, "go 1.24\n\nuse .\n").unwrap();
        let standin = built_with(&written, &project, &actions, &with_work);
        let packages: Vec<&str> = standin["packages"].lines().collect();
        for path in &with {
            assert!(packages.contains(path), "{name}: {path} of {packages:?}");
        }
        for path in &without {
            assert!(!packages.contains(path), "{name}: {path}");
        }
        assert!(
            !packages.iter().any(|path| path.starts_with("example.com/")),
            "{name}: {packages:?}"
        );
        if name == "lone" {
            assert_eq!(packages, [""; 0]);
        }
        let layer = named(&actions, "compile-dependencies");
        let cache = compiled_apart(
            &written,
            &project,
            layer,
            &standin,
            &[("GOOS", "linux"), ("GOARCH", "arm64")],
        );
        assert_eq!(cache.len() > 100, !packages.is_empty(), "{name}");
    }
}

/// A module built with a package of its own library's and one of a
/// fetched module.
const FETCHES: &[(&str, &str)] = &[
    (
        "app/go.mod",
        "module example.com/a\n\ngo 1.24\n\nrequire example.com/t v1.0.0\n",
    ),
    (
        "app/a.go",
        "package a\n\nimport (\n\t_ \"example.com/t\"\n\t_ \"net/url\"\n)\n",
    ),
];

/// A directory copied, but for each directory beneath it of a name
/// `passed` names.
fn copied(from: &Path, to: &Path, passed: &[&str]) {
    std::fs::create_dir_all(to).unwrap();
    for entry in std::fs::read_dir(from).unwrap().flatten() {
        let (path, name) = (entry.path(), entry.file_name());
        if path.is_dir() && !passed.iter().any(|passed| name == *passed) {
            copied(&path, &to.join(name), passed);
        } else if path.is_file() {
            std::fs::copy(&path, to.join(name)).unwrap();
        }
    }
}

/// The go command's own library and tools at another place, the
/// library's files written there now, and one of them said to have
/// been written at yet another time: the go command told it is there
/// (`GOROOT`) reads its library from it.
fn elsewhere(written: &Written) -> std::path::PathBuf {
    // Neither the go command's own source nor a test's files are read
    // to build a package.
    let copy = |from: &Path, to: &Path| copied(from, to, &["testdata", "cmd"]);
    let real = crate::programs::go_command(&written.kept, "go")
        .args(["env", "GOROOT"])
        .output()
        .unwrap();
    let real = std::path::PathBuf::from(String::from_utf8(real.stdout).unwrap().trim());
    let there = written.kept.join("goroot");
    let _ = std::fs::remove_dir_all(&there);
    copy(&real.join("src"), &there.join("src"));
    for whole in ["pkg", "lib", "VERSION", "go.env"] {
        std::os::unix::fs::symlink(real.join(whole), there.join(whole)).unwrap();
    }
    // Its owner may date a file it cannot write, as the library's
    // files are where the go command is installed read-only.
    let touched = std::fs::File::open(there.join("src/net/url/url.go")).unwrap();
    let then = std::time::UNIX_EPOCH + std::time::Duration::from_secs(1_000_000_000);
    touched.set_modified(then).unwrap();
    there
}

/// What is compiled apart is the same bytes wherever the go command's
/// library and the modules it fetched are, whenever their files were
/// written and whatever the time zone: an action given it is the same
/// action whichever worker compiled it. So is what vet learnt of each
/// package, which it holds beside. The go command would keep,
/// among what it compiled, what it read of each directory by the
/// directory's path and its files' times; what compiles apart tells it
/// to keep none. The control is the same told nothing, whose cache is
/// another in each place.
#[test]
fn what_is_compiled_apart_is_the_same_wherever_the_go_command_and_the_modules_are() {
    let plugin = crate::test_plugin();
    let context = plugin.context(Profile::Production);
    let compiled = |place: &str, moved: bool, told: bool| {
        let written = crate::programs::written(place, FETCHES);
        fetched(
            &written,
            "example.com/t",
            "v1.0.0",
            &[("t.go", "package t\n\nimport _ \"strings\"\n")],
        );
        let (project, actions) = written.planned(&plugin, &context, "app");
        let work = written.root.join("app/go.work");
        let stage = || alone(&written, &project);
        let goroot = moved.then(|| elsewhere(&written));
        let mut with = on_a_worker(&work).to_vec();
        if let Some(goroot) = &goroot {
            with.push(("GOROOT", goroot.to_str().unwrap()));
            with.push(("TZ", "Asia/Tokyo"));
        }
        stage();
        lock(&written, &project, &with);
        stage();
        let standin = built_with(&written, &project, &actions, &with);
        let mut layer = named(&actions, "compile-dependencies").clone();
        if !told {
            let told = &mut layer.command.as_mut().unwrap().environment;
            assert_eq!(told.remove("GODEBUG").as_deref(), Some("goindex=0"));
        }
        let apart: Vec<(&str, &str)> = with
            .iter()
            .copied()
            .filter(|(name, _)| *name != "GOWORK")
            .collect();
        let cache = compiled_apart(&written, &project, &layer, &standin, &apart);
        assert!(cache.len() > 100, "{place}: {}", cache.len());
        // What vet learnt of each package is among it: the module's
        // lint, over it, vets none of them.
        stage();
        let lint = named(&actions, "lint");
        let (_, vetted) = action_compiles_and_vets(&written, &project, lint, &with);
        assert!(vetted.is_empty(), "{place}: {vetted:?}");
        (standin, cache)
    };
    let here = compiled("alike-here", false, true);
    let there = compiled("alike-there", true, true);
    assert!(here.0 == there.0, "{:?} and {:?}", here.0, there.0);
    let differing: Vec<&String> = here
        .1
        .keys()
        .chain(there.1.keys())
        .filter(|file| here.1.get(*file) != there.1.get(*file))
        .collect();
    assert!(differing.is_empty(), "{differing:?}");

    let here = compiled("alike-here-untold", false, false);
    let there = compiled("alike-there-untold", true, false);
    assert!(here.1 != there.1);
}

/// A module built with packages of a fetched module, t, that the go
/// command says something of: one it cannot load, one that imports the
/// module itself and so is built again for the module's tests, and
/// with a package of its own library's that is built with a copy the
/// library keeps of another module.
const SAID_OF: &[(&str, &str)] = &[
    (
        "app/go.mod",
        "module example.com/a\n\ngo 1.24\n\nrequire example.com/t v1.0.0\n",
    ),
    ("app/a.go", "package a\n\nimport _ \"net\"\n"),
    (
        "app/other/o.go",
        "package other\n\nimport _ \"example.com/t/broken\"\n",
    ),
    ("app/a_test.go", "package a\n"),
    (
        "app/x_test.go",
        "package a_test\n\nimport _ \"example.com/t/back\"\n",
    ),
];

/// What is listed names no package the go command could not load, none
/// by the name of a package built again for a test, and none the go
/// command's library keeps of another module, each of which the go
/// command lists beside the others: the list is of what can be
/// compiled apart, by the names the go command takes, in the order of
/// their bytes, which the list is told to sort by.
#[test]
fn what_is_listed_is_what_can_be_compiled_apart_by_name() {
    let written = crate::programs::written("said-of", SAID_OF);
    fetched(
        &written,
        "example.com/t",
        "v1.0.0",
        &[
            ("t.go", "package t\n"),
            (
                "broken/b.go",
                "package broken\n\nimport _ \"example.com/t/nowhere\"\n",
            ),
            (
                "back/back.go",
                "package back\n\nimport _ \"example.com/a\"\n",
            ),
        ],
    );
    let (project, actions, work) = planned_alone(&written);
    let with = on_a_worker(&work);
    let stage = || alone(&written, &project);
    // t requires the module, as a module that imports it does.
    let requires = "module example.com/t\n\ngo 1.21\n\nrequire example.com/a v0.0.0\n";
    for manifest in [
        "cache/download/example.com/t/@v/v1.0.0.mod",
        "example.com/t@v1.0.0/go.mod",
    ] {
        std::fs::write(written.kept.join("path/pkg/mod").join(manifest), requires).unwrap();
    }
    // The sums of what was fetched, written by a go command that can
    // build the module: without the import of what cannot be loaded.
    stage();
    std::fs::remove_file(written.root.join("app/other/o.go")).unwrap();
    lock(&written, &project, &with);
    stage();
    // What the go command lists of them, asked plainly: each is there.
    let plainly = crate::programs::go_command(&written.kept, "go")
        .args(["list", "-e", "-deps", "-test", "./..."])
        .envs(with)
        .current_dir(written.root.join("app"))
        .output()
        .unwrap();
    let plainly = String::from_utf8(plainly.stdout).unwrap();
    for listed in [
        "example.com/t/broken",
        "example.com/t/back [example.com/a.test]",
        "vendor/golang.org/x/net/dns/dnsmessage",
    ] {
        assert!(
            plainly.lines().any(|line| line == listed),
            "{listed}: {plainly}"
        );
    }
    let list = named(&actions, "list-dependencies");
    let told = &list.command.as_ref().unwrap().environment;
    assert_eq!(told.get("LC_ALL").map(String::as_str), Some("C"));
    let standin = built_with(&written, &project, &actions, &with);
    let packages: Vec<&str> = standin["packages"].lines().collect();
    assert!(packages.contains(&"net"), "{packages:?}");
    let unnamed: Vec<&&str> = packages
        .iter()
        .filter(|path| {
            path.starts_with("example.com/") || path.contains(' ') || path.starts_with("vendor/")
        })
        .collect();
    assert!(unnamed.is_empty(), "{unnamed:?}");
    assert!(
        packages
            .windows(2)
            .all(|pair| pair[0].as_bytes() < pair[1].as_bytes()),
        "{packages:?}"
    );
}

/// A module built, with a tag, with a package of a fetched module that
/// is a package only with the tag.
const TAGGED: &[(&str, &str)] = &[
    (
        "app/go.mod",
        "module example.com/a\n\ngo 1.24\n\nrequire example.com/t v1.0.0\n",
    ),
    (
        "app/a.go",
        "//go:build integration\n\npackage a\n\nimport _ \"example.com/t\"\n",
    ),
];

/// What compiles apart loads the packages listed with the module's
/// tags, as it builds them: a package that is one only with a tag is
/// compiled, and the module's lint, which has the tag, finds it
/// compiled, and what vet learnt of it.
#[test]
fn what_is_compiled_apart_is_loaded_with_the_modules_tags() {
    let written = crate::programs::written("tagged-apart", TAGGED);
    fetched(
        &written,
        "example.com/t",
        "v1.0.0",
        &[("t.go", "//go:build integration\n\npackage t\n")],
    );
    let plugin = crate::test_plugin();
    let context = plugin
        .context(Profile::Production)
        .option(crate::plugin::TAGS, vec!["integration".to_string()]);
    let (project, actions) = written.planned(&plugin, &context, "app");
    let lint = named(&actions, "lint");
    let stage = || alone(&written, &project);
    let work = written.root.join("app/go.work");
    let with = on_a_worker(&work);
    stage();
    assert!(written.run(&project, lint, &with).status.success());
    std::fs::copy(
        written.root.join("app/go.work.sum"),
        written.repository.join("app/go.sum"),
    )
    .unwrap();
    stage();
    let standin = built_with(&written, &project, &actions, &with);
    assert_eq!(standin["packages"], "example.com/t\n");
    let layer = named(&actions, "compile-dependencies");
    let apart = [("GOOS", "linux"), ("GOARCH", "amd64")];
    compiled_apart(&written, &project, layer, &standin, &apart);
    stage();
    // A lint compiles what the module is built with, and reads the
    // module's own packages; and vets none of the others, what vet
    // learnt of them having been learnt with the tag written as lint
    // writes it.
    let (compiled, vetted) = action_compiles_and_vets(&written, &project, lint, &with);
    assert!(compiled.is_empty(), "{compiled:?}");
    assert!(vetted.is_empty(), "{vetted:?}");
}

/// An action that is to fetch nothing says so itself: asked for a
/// module no fetch left, it is told the go command looks nowhere for
/// one, whatever whoever runs it was told.
#[test]
fn an_action_asked_for_a_module_that_was_not_fetched_looks_nowhere_for_it() {
    let written = crate::programs::written("not-fetched", FETCHES);
    let plugin = crate::test_plugin();
    let context = plugin.context(Profile::Production);
    let (project, actions) = written.planned(&plugin, &context, "app");
    written.stage(&whole(&written, &project));
    let sums = format!(
        "example.com/t v1.0.0 h1:{hash}=\nexample.com/t v1.0.0/go.mod h1:{hash}=\n",
        hash = "A".repeat(43)
    );
    std::fs::write(written.root.join("app/go.sum"), sums).unwrap();
    for name in ["compile", "lint", "list-dependencies"] {
        let mut action = named(&actions, name).clone();
        if name == "list-dependencies" {
            // Without -e, the go command says what it could not list.
            let arguments = &mut action.command.as_mut().unwrap().arguments;
            arguments.retain(|argument| argument != "-e");
        }
        let ran = written.run(
            &project,
            &action,
            &[("GOWORK", "off"), ("GOFLAGS", "-mod=mod")],
        );
        let printed = String::from_utf8_lossy(&ran.stderr).to_string();
        assert!(printed.contains("GOPROXY=off"), "{name}: {printed}");
    }
}

/// A go command that ends as the test says, where it is asked what the
/// test names (`list`, `build`, `vet` or `test`, in `ENDS`: the word, a dash, and a
/// status or `killed`), and is the test's own go command otherwise: a
/// directory to find it in before any other.
fn ending(written: &Written) -> String {
    let real = crate::programs::go_command(&written.kept, "go")
        .args(["env", "GOROOT"])
        .output()
        .unwrap();
    let real = format!("{}/bin/go", String::from_utf8(real.stdout).unwrap().trim());
    let bin = written.kept.join("ending");
    std::fs::create_dir_all(&bin).unwrap();
    let script = format!(
        concat!(
            "#!/bin/sh\n",
            "case \"$1-$ENDS\" in\n",
            "list-list-killed | build-build-killed | vet-vet-killed | test-test-killed) kill -KILL $$ ;;\n",
            "list-list-* | build-build-* | vet-vet-* | test-test-*) echo \"go: ends $ENDS\" >&2; exit \"${{ENDS##*-}}\" ;;\n",
            "esac\n",
            "exec {real} \"$@\"\n",
        ),
        real = real
    );
    std::fs::write(bin.join("go"), script).unwrap();
    use std::os::unix::fs::PermissionsExt;
    std::fs::set_permissions(bin.join("go"), std::fs::Permissions::from_mode(0o755)).unwrap();
    format!(
        "{}:{}",
        bin.to_str().unwrap(),
        std::env::var("PATH").unwrap()
    )
}

/// What lists and what compiles apart pass by a go command that could
/// not list or build (it ends with 1), leaving what there is, and are
/// failed by one that ended otherwise: with another status, ended from
/// outside, or not there. Nothing is kept of an action that failed, so
/// what was listed or compiled in part by a go command that was ended
/// is not found by every build after it. So is what vets what was
/// compiled, as the module's lint and as its tests' compile vet. Each is the go command where
/// the script itself runs it, before a build and as a build, and where
/// xargs does, whichever xargs it is.
#[test]
fn a_go_command_that_could_not_list_or_build_is_passed_by_and_one_ended_otherwise_is_not() {
    // The dependency layer only runs go test for a module with tests.
    let mut files = LONE.to_vec();
    files.push((
        "app/lone_test.go",
        "package lone\nimport \"testing\"\nfunc TestLone(t *testing.T) {}\n",
    ));
    let written = crate::programs::written("passed-by", &files);
    let plugin = crate::test_plugin();
    let context = plugin.context(Profile::Production);
    let (project, actions) = written.planned(&plugin, &context, "app");
    let path = ending(&written);
    let run = |name: &str, with: &[(&str, &str)], command: Option<&[&str]>| {
        let mut action = named(&actions, name).clone();
        if let Some(command) = command {
            let arguments = &mut action.command.as_mut().unwrap().arguments;
            // The command it is given, after the script and its name,
            // and the tags what compiles is given first.
            arguments.truncate(if name == "list-dependencies" { 4 } else { 5 });
            arguments.extend(command.iter().map(|word| word.to_string()));
        }
        written.stage(&whole(&written, &project));
        let at = standin_of(&written);
        let _ = std::fs::remove_dir_all(&at);
        if name != "list-dependencies" {
            std::fs::create_dir_all(&at).unwrap();
            std::fs::write(at.join("packages"), "errors\n").unwrap();
            std::fs::write(at.join("go.mod"), "module frontseat.invalid/built-with\n").unwrap();
        }
        let ran = written.run(&project, &action, with);
        (
            ran.status.success(),
            String::from_utf8_lossy(&ran.stderr).to_string(),
        )
    };
    // The command each is given, in the go command's place.
    for (name, command, passes) in [
        ("list-dependencies", &["sh", "-c", "exit 1"][..], true),
        ("list-dependencies", &["sh", "-c", "exit 2"][..], false),
        ("list-dependencies", &["sh", "-c", "exit 3"][..], false),
        (
            "list-dependencies",
            &["sh", "-c", "kill -KILL $$"][..],
            false,
        ),
        (
            "list-dependencies",
            &["a-command-that-is-not-there"][..],
            false,
        ),
        ("compile-dependencies", &["sh", "-c", "exit 1"][..], true),
        ("compile-dependencies", &["sh", "-c", "exit 2"][..], false),
        ("compile-dependencies", &["sh", "-c", "exit 255"][..], false),
        (
            "compile-dependencies",
            &["sh", "-c", "kill -KILL $$"][..],
            false,
        ),
        (
            "compile-dependencies",
            &["a-command-that-is-not-there"][..],
            false,
        ),
    ] {
        let (passed, printed) = run(name, &[], Some(command));
        assert_eq!(passed, passes, "{name} given {command:?}: {printed}");
    }
    // And the go command itself, ending so where each asks it.
    for (name, ends, passes) in [
        ("list-dependencies", "none", true),
        ("list-dependencies", "list-1", true),
        ("list-dependencies", "list-2", false),
        ("list-dependencies", "list-killed", false),
        ("compile-dependencies", "none", true),
        ("compile-dependencies", "list-1", true),
        ("compile-dependencies", "list-2", false),
        ("compile-dependencies", "list-killed", false),
        ("compile-dependencies", "build-1", true),
        ("compile-dependencies", "build-2", false),
        ("compile-dependencies", "build-killed", false),
        ("compile-dependencies", "vet-1", true),
        ("compile-dependencies", "vet-2", false),
        ("compile-dependencies", "vet-killed", false),
        ("compile-dependencies", "test-1", true),
        ("compile-dependencies", "test-2", false),
        ("compile-dependencies", "test-killed", false),
    ] {
        let (passed, printed) = run(name, &[("PATH", &path), ("ENDS", ends)], None);
        assert_eq!(passed, passes, "{name} whose go {ends}: {printed}");
    }
    // Where no package was listed the go command is asked to list,
    // build and vet nothing: one that would fail the action is not run. (An
    // xargs that runs nothing where it is handed nothing, as BSD's,
    // shows nothing here.)
    let empty = standin_of(&written).join("packages");
    for ends in ["list-2", "build-2", "vet-2", "test-2"] {
        let layer = named(&actions, "compile-dependencies");
        written.stage(&[]);
        std::fs::write(&empty, "").unwrap();
        let ran = written.run(&project, layer, &[("PATH", &path), ("ENDS", ends)]);
        assert!(ran.status.success(), "nothing listed, a go that {ends}");
    }
    // What is passed by leaves what the action is to leave: a module
    // that stands in, of no package, and a cache.
    run(
        "list-dependencies",
        &[("PATH", &path), ("ENDS", "list-1")],
        None,
    );
    let standin = left(&standin_of(&written));
    assert_eq!(standin["packages"], b"");
    assert!(standin.contains_key("go.mod"));
    run(
        "compile-dependencies",
        &[("PATH", &path), ("ENDS", "build-1")],
        None,
    );
    assert!(cache_of(&written).is_dir());
}

fn cache_case(name: &str) -> (Written, Project, Vec<Action>) {
    let written = crate::programs::written(name, LONE);
    let plugin = crate::test_plugin();
    let context = plugin.context(Profile::Production);
    let (project, actions) = written.planned(&plugin, &context, "app");
    (written, project, actions)
}

fn fixed_date_entry(cache: &Path) -> std::path::PathBuf {
    std::fs::create_dir_all(cache.join("00")).unwrap();
    let entry = cache.join("00/package-d");
    std::fs::File::create(&entry)
        .unwrap()
        .set_modified(std::time::UNIX_EPOCH)
        .unwrap();
    entry
}

fn cache_inputs() -> BTreeMap<String, String> {
    BTreeMap::from([
        ("packages".to_string(), "errors\n".to_string()),
        (
            "go.mod".to_string(),
            "module frontseat.invalid/built-with\n\ngo 1.24\n".to_string(),
        ),
    ])
}

#[test]
fn the_standard_library_keeps_entries_with_a_workers_fixed_time() {
    let (written, project, _) = cache_case("standard-fixed-time");
    written.stage(&[]);
    let mut library = crate::actions::standard_library(Profile::Development, &[], &[]);
    // Compile just one package. Model an entry written on the worker
    // before Go closes the cache and decides whether to trim it.
    let args = &mut library[0].command.as_mut().unwrap().arguments;
    args.truncate(5);
    args.extend(["sh", "-c", "exec go build -trimpath errors"].map(String::from));
    let cache = cache_of(&written);
    let entry = fixed_date_entry(&cache);
    let ran = written.run(&project, &library[0], &[]);
    assert!(
        ran.status.success(),
        "{}",
        String::from_utf8_lossy(&ran.stderr)
    );
    assert!(entry.exists(), "Go trimmed the standard library cache");
    assert!(
        left(&cache).keys().any(|name| name.ends_with("-a")),
        "Go produced no cache index entries: {}",
        String::from_utf8_lossy(&ran.stderr)
    );
    assert!(!cache.join("trim.txt").exists());
}

/// A recording worker may report the same modification time for every
/// file, including newly written Go cache entries.
#[test]
fn cache_entries_are_normalized_even_with_a_fixed_modification_time() {
    let (written, project, actions) = cache_case("fixed-cache-time");
    let layer = named(&actions, "compile-dependencies");
    let cache = compiled_apart(&written, &project, layer, &cache_inputs(), &[]);
    let (name, expected) = cache.iter().find(|(name, _)| name.ends_with("-a")).unwrap();
    let entry = cache_of(&written).join(name);
    let mut bytes = expected.clone();
    let timestamp = bytes.len() - 21;
    bytes[timestamp..][..20].copy_from_slice(b" 1798465934000000000");
    std::fs::write(&entry, bytes).unwrap();
    std::fs::File::open(&entry)
        .unwrap()
        .set_modified(std::time::UNIX_EPOCH)
        .unwrap();
    // No compilation should refresh this entry before normalization.
    std::fs::write(standin_of(&written).join("packages"), "").unwrap();
    let ran = written.run(&project, layer, &[]);
    assert!(
        ran.status.success(),
        "{}",
        String::from_utf8_lossy(&ran.stderr)
    );
    assert_eq!(std::fs::read(entry).unwrap(), *expected);
}

/// An entry of the build cache that is not as the go command is known
/// to write one, as another go command's may be, fails nothing: it is
/// said, and no cache is left, so that the module's own actions compile
/// everything, as they do without one. The control is the cache of the
/// go command the test is given, which is left.
#[test]
fn a_cache_whose_entries_are_not_known_is_left_empty_and_fails_nothing() {
    let (written, project, actions) = cache_case("unknown-entries");
    let layer = named(&actions, "compile-dependencies");
    let standin = cache_inputs();
    let cache = compiled_apart(&written, &project, layer, &standin, &[]);
    assert!(cache.len() > 10, "{}", cache.len());

    let (name, valid) = cache.iter().find(|(name, _)| name.ends_with("-a")).unwrap();
    let mut blank_time = valid.clone();
    blank_time[valid.len() - 2] = b' ';
    for malformed in [
        b"v2 of another go command\n".to_vec(),
        [valid.as_slice(), b"extra\n"].concat(),
        blank_time,
    ] {
        written.stage(&[]);
        std::fs::write(standin_of(&written).join("packages"), "").unwrap();
        let entry = cache_of(&written).join(name);
        std::fs::create_dir_all(entry.parent().unwrap()).unwrap();
        std::fs::write(entry, malformed).unwrap();
        let ran = written.run(&project, layer, &[]);
        let printed = String::from_utf8_lossy(&ran.stderr);
        assert!(ran.status.success(), "{printed}");
        assert!(printed.contains("so none is left"), "{printed}");
        assert!(cache_of(&written).is_dir());
        assert!(left(&cache_of(&written)).is_empty());
    }
}

/// A repository's mise environment is applied after the action's own.
/// Producers and consumers must still agree on the staged cache path.
/// The control leaves the same cache without repository settings.
#[test]
fn what_is_compiled_apart_is_left_where_it_says_whatever_the_repository_says_of_a_cache() {
    let (written, project, actions) = cache_case("cache-said");
    let layer = named(&actions, "compile-dependencies");
    assert_eq!(layer.outputs[0].path, "~/.cache/go-build/");
    let standin = cache_inputs();
    let control = compiled_apart(&written, &project, layer, &standin, &[]);
    assert!(control.len() > 10, "{}", control.len());
    let said = written.kept.join("said");
    for name in ["GOCACHE", "XDG_CACHE_HOME"] {
        let _ = std::fs::remove_dir_all(&said);
        let told = [(name, said.to_str().unwrap())];
        // As a repository's environment is set: after the action's own,
        // and after what the test's go command is started with.
        let cache = compiled_apart(&written, &project, layer, &standin, &told);
        assert!(
            cache.keys().eq(control.keys()),
            "{name}: {} entries where it says, of {}",
            cache.len(),
            control.len()
        );
        assert!(!said.exists(), "{name}: written where the repository said");
        alone(&written, &project);
        let work = written.root.join("app/go.work");
        let told = [told[0], ("GOWORK", work.to_str().unwrap())];
        for consumer in ["lint", "compile"] {
            let cache = cache_of(&written);
            let entry = fixed_date_entry(&cache);
            let _ = std::fs::remove_file(cache.join("trim.txt"));
            let ran = written.run(&project, named(&actions, consumer), &told);
            assert!(
                ran.status.success(),
                "{consumer} told {name}: {}",
                String::from_utf8_lossy(&ran.stderr)
            );
            assert!(entry.exists(), "{consumer} trimmed the staged cache");
            assert!(
                !said.exists(),
                "{consumer} used {name} instead of the staged build cache"
            );
        }
    }
}

/// A module one of whose packages embeds a file at the path the module
/// that stands in for a module was once left at, beneath the module.
const EMBEDS_THE_NAME: &[(&str, &str)] = &[
    ("app/go.mod", "module example.com/named\n\ngo 1.24\n"),
    (
        "app/named.go",
        "package named\n\nimport _ \"embed\"\n\n//go:embed _built-with/packages\nvar Packages string\n",
    ),
    ("app/_built-with/packages", "the module's own\n"),
];

/// Nothing a module holds is where what lists what it is built with
/// writes: a module that holds, and embeds, a file of any name is
/// listed and built as it is without, its files as they were handed.
/// An action is handed its files to read, and one written over fails.
#[test]
fn what_is_listed_is_left_where_no_file_of_the_module_is() {
    let written = crate::programs::written("embeds-the-name", EMBEDS_THE_NAME);
    let (project, actions, work) = planned_alone(&written);
    let with = on_a_worker(&work);
    let list = named(&actions, "list-dependencies");
    let given = written.selected(&project, list);
    assert!(
        given.iter().any(|file| file == "app/_built-with/packages"),
        "{given:?}"
    );
    written.stage(&given);
    std::fs::write(&work, "go 1.24\n\nuse .\n").unwrap();
    let own = written.root.join("app/_built-with/packages");
    let mut handed = std::fs::metadata(&own).unwrap().permissions();
    handed.set_readonly(true);
    std::fs::set_permissions(&own, handed).unwrap();
    let standin = built_with(&written, &project, &actions, &with);
    assert!(standin["packages"].lines().any(|path| path == "embed"));
    assert_eq!(std::fs::read(&own).unwrap(), b"the module's own\n");
    assert_eq!(
        left(&written.root.join("app/_built-with"))
            .keys()
            .collect::<Vec<_>>(),
        ["packages"]
    );
    let compiled = action_compiles(&written, &project, named(&actions, "compile"), &with);
    assert!(compiled.contains("example.com/named"), "{compiled:?}");
}

/// A module that requires a module of the workspace, b, and a fetched
/// module, t, one of whose packages imports b: a package the module
/// that stands in for this one cannot load, since it holds nothing of
/// the workspace.
const BACK: &[(&str, &str)] = &[
    (
        "app/go.mod",
        "module example.com/a\n\ngo 1.24\n\nrequire (\n\texample.com/b v0.0.0\n\texample.com/t v1.0.0\n)\n",
    ),
    (
        "app/a.go",
        "package a\n\nimport (\n\t_ \"example.com/t\"\n\t_ \"example.com/t/back\"\n\t_ \"example.com/t/over\"\n)\n",
    ),
];

/// A package of a fetched module that imports a package of the
/// workspace, and one that imports it, are left out of what is
/// compiled apart, where nothing of the workspace is: every other
/// package listed is compiled, and the module's build compiles those
/// two, the workspace's and its own, and nothing else.
#[test]
fn a_fetched_package_that_imports_one_of_the_workspace_is_left_to_the_modules_own_build() {
    let written = crate::programs::written("back", BACK);
    fetched(
        &written,
        "example.com/t",
        "v1.0.0",
        &[
            ("t.go", "package t\n\nimport _ \"strings\"\n"),
            (
                "back/back.go",
                "package back\n\nimport _ \"example.com/b\"\n",
            ),
            (
                "over/over.go",
                "package over\n\nimport _ \"example.com/t/back\"\n",
            ),
        ],
    );
    let module = written.root.join("app");
    let work = module.join("go.work");
    let with = on_a_worker(&work);
    let plugin = crate::test_plugin();
    let context = plugin.context(Profile::Production);
    let (project, actions) = written.planned(&plugin, &context, "app");
    let stage = || {
        written.stage(&whole(&written, &project));
        hand(&module, "module example.com/b\n\ngo 1.24\n", "package b\n");
    };
    stage();
    lock(&written, &project, &with);
    stage();
    let standin = built_with(&written, &project, &actions, &with);
    let packages: Vec<&str> = standin["packages"].lines().collect();
    for path in ["example.com/t", "example.com/t/back", "strings"] {
        assert!(packages.contains(&path), "{path} of {packages:?}");
    }
    let layer = named(&actions, "compile-dependencies");
    let apart = [("GOOS", "linux"), ("GOARCH", "amd64")];
    compiled_apart(&written, &project, layer, &standin, &apart);
    stage();
    let compiled = compiles(&written, &project, &["build"], &with);
    assert_eq!(
        compiled.iter().map(String::as_str).collect::<Vec<_>>(),
        [
            "example.com/a",
            "example.com/b",
            "example.com/t/back",
            "example.com/t/over"
        ]
    );
}

/// A module whose own code vet finds wrong only by what it learns of a
/// fetched module: t's `Logf` hands its arguments to `fmt.Printf`, and
/// the module calls it with an argument its format does not take. Its
/// tests are of that package. Another of its packages imports one of
/// t's that does not compile, which nothing can vet.
const FINDS: &[(&str, &str)] = &[
    (
        "app/go.mod",
        "module example.com/a\n\ngo 1.24\n\nrequire example.com/t v1.0.0\n",
    ),
    (
        "app/a.go",
        "package a\n\nimport \"example.com/t\"\n\nfunc A() { t.Logf(\"%d\", \"s\") }\n",
    ),
    (
        "app/a_test.go",
        "package a\n\nimport \"testing\"\n\nfunc TestA(tt *testing.T) { A() }\n",
    ),
    (
        "app/other/o.go",
        "package other\n\nimport _ \"example.com/t/bad\"\n",
    ),
];

/// What vet finds of a module is what it finds without what was
/// compiled apart. Lint reports JSON and test compilation fails identically
/// over what `compile-dependencies` left and over no cache at all. Over
/// what was left, neither vets a package of the standard library or of
/// a fetched module: what vet learnt of t, by which it finds the
/// module's call wrong, was learnt apart. A package that does not
/// compile, and cannot be vetted, fails nothing of what compiles apart.
/// The control is each over no cache, which vets them.
#[test]
fn what_vet_finds_is_the_same_over_what_vet_learnt_apart() {
    let written = crate::programs::written("vet-finds", FINDS);
    fetched(
        &written,
        "example.com/t",
        "v1.0.0",
        &[
            (
                "t.go",
                "package t\n\nimport \"fmt\"\n\nfunc Logf(format string, args ...any) { fmt.Printf(format, args...) }\n",
            ),
            ("bad/b.go", "package bad\n\nvar X int = \"s\"\n"),
        ],
    );
    let (project, actions, work) = planned_alone(&written);
    let with = on_a_worker(&work);
    let stage = || alone(&written, &project);
    // The sums of what was fetched, written by a go command whose vet
    // finds nothing of the module.
    stage();
    std::fs::write(
        written.root.join("app/a.go"),
        "package a\n\nimport \"example.com/t\"\n\nfunc A() { t.Logf(\"%s\", \"s\") }\n",
    )
    .unwrap();
    std::fs::remove_file(written.root.join("app/other/o.go")).unwrap();
    lock(&written, &project, &with);
    stage();
    let standin = built_with(&written, &project, &actions, &with);
    assert!(
        standin["packages"]
            .lines()
            .any(|path| path == "example.com/t/bad"),
        "{standin:?}"
    );
    let layer = named(&actions, "compile-dependencies");
    let apart = [("GOOS", "linux"), ("GOARCH", "amd64")];
    compiled_apart(&written, &project, layer, &standin, &apart);
    let cache = cache_of(&written);
    let kept = written.kept.join("compiled-apart");
    let _ = std::fs::remove_dir_all(&kept);
    copied(&cache, &kept, &[]);
    // Over what was compiled apart, or over no cache: whether it passed
    // and each line it said, in order, run as planned; and where beside
    // the module it ran vet, run so again told to print what it runs.
    let fresh = |apart: bool| {
        let _ = std::fs::remove_dir_all(&cache);
        if apart {
            copied(&kept, &cache, &[]);
        }
        stage();
        // The dependency layer saw the broken import. Remove it before
        // comparing findings, since a compiler failure invalidates JSON vet output.
        std::fs::remove_file(written.root.join("app/other/o.go")).unwrap();
    };
    let ran = |consumer: &str, apart: bool| {
        let action = named(&actions, consumer);
        fresh(apart);
        let printed = written.run(&project, action, &with);
        let mut said: Vec<String> = if consumer == "lint" {
            let report = Printed::new(
                printed.status.code().unwrap(),
                printed.stdout,
                printed.stderr,
            );
            crate::actions::report("", "app", consumer, &report)
                .unwrap()
                .into_iter()
                .map(|finding| {
                    let at = finding.source_location.unwrap();
                    format!("{}:{}: {}", at.path, at.line, finding.message)
                })
                .collect()
        } else {
            String::from_utf8_lossy(&printed.stderr)
                .lines()
                .map(str::to_string)
                .collect()
        };
        said.sort();
        fresh(apart);
        let (_, told) = action_printed(&written, &project, action, &with);
        let vetted = vetted_beside(&told, &written.root.join("app"));
        (printed.status.code(), said, vetted)
    };
    for consumer in ["lint", "compile-tests"] {
        let (ended, said, vetted) = ran(consumer, true);
        let (control_ended, control_said, control_vetted) = ran(consumer, false);
        // go vet -json reports findings on success. go test exits with a failure.
        assert_eq!(
            ended,
            Some(i32::from(consumer != "lint")),
            "{consumer}: {said:?}"
        );
        assert_eq!(ended, control_ended, "{consumer}");
        assert_eq!(said, control_said, "{consumer}");
        assert!(
            said.iter().any(|line| line.contains("a.go:5:")
                && line.contains("Logf format %d has arg \"s\" of wrong type string")),
            "{consumer}: {said:?}"
        );
        assert!(vetted.is_empty(), "{consumer}: {vetted:?}");
        assert!(control_vetted.len() > 10, "{consumer}: {control_vetted:?}");
    }
}

/// Whether a package is the standard library's: its path has no dot in
/// its first element, as no module's has but one of the go command's.
fn standard(package: &str) -> bool {
    !package.split('/').next().unwrap_or_default().contains('.')
}

/// A layer given the standard library compiled as it is (`compile/std`)
/// leaves it whole in the cache it leaves, what the module uses and what
/// it does not, though each entry is dated as what an action is given
/// is; and lint, given that cache, compiles no package of the library.
/// The go command, as it ends, trims a cache it was not told it trimmed
/// lately of every entry older than five days it did not use, and a
/// worker that gives an action its files from the grid's store dates no
/// entry anew when it is used: so a layer that let it trim would leave
/// none of the library, and every action given it would compile it
/// again. The control is the go command, run over the same library as
/// the layer runs it but not told so, which removes what it did not use.
#[test]
fn a_layer_keeps_the_standard_library_it_is_given_and_compiles_none_of_it() {
    let through = Through::new("standard");
    let Through {
        written,
        project,
        actions,
        ..
    } = &through;
    let with = through.with();
    let source = THROUGH[1].1;
    let apart = [("GOOS", "linux"), ("GOARCH", "amd64")];
    through.stage(source, HANDED_SOURCE);
    let standin = built_with(written, project, actions, &with);
    let library = crate::actions::standard_library(Profile::Development, &[], &[]);
    assert_eq!(library[0].name, "compile/std");
    // The library, compiled where it is compiled, into a cache of
    // nothing, dated as what an action is given.
    let compiled = || {
        written.stage(&[]);
        let cache = cache_of(written);
        let _ = std::fs::remove_dir_all(&cache);
        let printed = written.run(project, &library[0], &apart);
        assert!(
            printed.status.success(),
            "{}",
            String::from_utf8_lossy(&printed.stderr)
        );
        dated_as_given(&cache);
        let held = left(&cache);
        assert!(held.len() > 300, "the library holds {} entries", held.len());
        held
    };
    let given = compiled();
    // The layer, over it, in the module that stands in.
    let at = standin_of(written);
    let _ = std::fs::remove_dir_all(&at);
    std::fs::create_dir_all(&at).unwrap();
    for (file, content) in &standin {
        std::fs::write(at.join(file), content).unwrap();
    }
    let layer = named(actions, "compile-dependencies");
    let printed = written.run(project, layer, &apart);
    assert!(
        printed.status.success(),
        "{}",
        String::from_utf8_lossy(&printed.stderr)
    );
    let left_by_layer = left(&cache_of(written));
    let lost: Vec<&String> = given
        .keys()
        .filter(|entry| !left_by_layer.contains_key(*entry))
        .collect();
    assert!(
        lost.is_empty(),
        "the layer lost {} of the library: {lost:?}",
        lost.len()
    );
    through.stage(source, HANDED_SOURCE);
    let again: Vec<String> = action_compiles(written, project, named(actions, "lint"), &with)
        .into_iter()
        .filter(|package| standard(package))
        .collect();
    assert!(
        again.is_empty(),
        "lint compiled the library again: {again:?}"
    );
    // The control: the go command not told it trimmed the cache lately.
    let given = compiled();
    let printed = crate::programs::go_command(&written.kept, "go")
        .args(["build", "-trimpath", "-tags="])
        .arg("encoding/json")
        .env("CGO_ENABLED", "0")
        .env("GOWORK", "off")
        .env("GOCACHE", cache_of(written))
        .envs(apart)
        .current_dir(&at)
        .output()
        .unwrap();
    assert!(
        printed.status.success(),
        "{}",
        String::from_utf8_lossy(&printed.stderr)
    );
    let trimmed = left(&cache_of(written));
    assert!(
        given.keys().any(|entry| !trimmed.contains_key(entry)),
        "the go command, not told it trimmed the cache, removed nothing"
    );
}

/// A module that vendors is built as the go command builds it by
/// default: from its vendor directory, which each action is given whole,
/// fetching nothing and compiling nothing of it apart; its compile, run
/// over what it selects, builds. The control: the same module without its
/// vendor directory fetches nothing it could build from (its go.sum locks
/// nothing), and its compile, offline, fails as a checkout's would.
#[test]
fn a_module_that_vendors_is_built_from_its_vendor_directory() {
    let plan = |files: &[(&str, &str)], name: &str| {
        let written = crate::programs::written(name, files);
        let (project, actions) = crate::vet_tests::planned(&written, &[]);
        let compile = named(&actions, "compile").clone();
        let (built, printed) =
            crate::vet_tests::run_under(&[], &written, &project, &compile, &|_| {});
        (project, actions, compile, built, printed)
    };
    let (project, actions, compile, built, printed) = plan(VENDORED, "vendored-built");
    assert!(built, "{printed}");
    assert!(!project.actions.iter().any(|a| a.name.starts_with("fetch/")));
    assert!(compile.inputs.contains(&Input::source("vendor/**")));
    assert!(!actions
        .iter()
        .any(|a| a.name.starts_with("compile-dependencies")));
    // Nothing of the repository is built with it but itself: no graph
    // of modules is asked.
    assert!(!project
        .actions
        .iter()
        .any(|a| a.name == crate::work::MODULES));

    let unvendored: Vec<(&str, &str)> = VENDORED
        .iter()
        .copied()
        .filter(|(path, _)| !path.starts_with("app/vendor/"))
        .collect();
    let (_, _, compile, built, printed) = plan(&unvendored, "unvendored");
    assert!(!built, "{printed}");
    assert!(!compile.inputs.contains(&Input::source("vendor/**")));
}

/// A workspace that vendors beside its go.work (`go work vendor`) builds
/// each of its modules from there: an action is given the vendor
/// directory and the go.work above the module, and the module of the
/// workspace where its directory is, and fetches nothing; the go command
/// of the checkout builds the module from what is there, offline. The
/// control: a go.work of a go before workspaces vendored is no vendor
/// directory the go command reads, and nothing of it is given.
#[test]
fn a_workspace_that_vendors_builds_its_modules_from_there() {
    let files = |go: &'static str| {
        vec![
            ("go.work", go),
            ("lib/go.mod", "module example.org/lib\n\ngo 1.21\n"),
            ("lib/l.go", "package lib\n\nconst M = \"l\"\n"),
            (
                "app/go.mod",
                "module example.org/app\n\ngo 1.21\n\nrequire (\n\texample.org/lib v0.0.0\n\texample.com/dep v1.0.0\n)\n",
            ),
            (
                "app/main.go",
                "package main\n\nimport (\n\t\"example.org/lib\"\n\t_ \"example.com/dep\"\n)\n\nfunc main() { println(lib.M) }\n",
            ),
            (
                "vendor/modules.txt",
                "## workspace\n# example.org/lib v0.0.0 => ./lib\n## explicit; go 1.21\n# example.com/dep v1.0.0\n## explicit\nexample.com/dep\n",
            ),
            ("vendor/example.com/dep/d.go", "package dep\n"),
        ]
    };
    let vendored =
        "go 1.22\n\nuse (\n\t./app\n\t./lib\n)\n\nreplace example.org/lib v0.0.0 => ./lib\n";
    let written = crate::programs::written("workspace-vendored", &files(vendored));
    let (project, actions) = crate::vet_tests::planned(&written, &[]);
    let compile = named(&actions, "compile");
    assert!(!project.actions.iter().any(|a| a.name.starts_with("fetch/")));
    for input in ["../vendor/**", "../go.work"] {
        assert!(
            compile.inputs.contains(&Input::source(input)),
            "{input}: {:?}",
            compile.inputs
        );
    }
    assert!(compile.inputs.contains(&Input::dependency(
        Coordinate {
            ecosystem: "go".into(),
            name: "example.org/lib".into(),
        },
        "{root}",
    )));
    // As the checkout's go command builds it, offline.
    let built = crate::programs::go_command(&written.kept, "go")
        .args(["build", "-o", "/dev/null", "."])
        .env_remove("GOWORK")
        .current_dir(written.repository.join("app"))
        .output()
        .unwrap();
    assert!(
        built.status.success(),
        "{}",
        String::from_utf8_lossy(&built.stderr)
    );
}

/// Which vendor directory the go command builds a module from by
/// default, as `crate::work::vendored` says, is the one it does: told
/// nothing, the go command refuses to say a graph of modules (`go list
/// -m all`) exactly where it builds from a vendor directory. Each case
/// a module at app, alone or in a workspace at the root.
#[test]
fn which_vendor_directory_the_go_command_builds_from() {
    let module =
        |go: &str| format!("module example.org/app\n\n{go}\nrequire example.com/dep v1.0.0\n");
    let listed = "# example.com/dep v1.0.0\n## explicit\nexample.com/dep\n";
    let for_workspace = "## workspace\n# example.com/dep v1.0.0\n## explicit\nexample.com/dep\n";
    let work = "go 1.22\n\nuse ./app\n";
    let cases: Vec<(&str, Vec<(&str, String)>)> = vec![
        (
            "alone go 1.14",
            vec![
                ("app/go.mod", module("go 1.14\n")),
                ("app/vendor/modules.txt", listed.into()),
            ],
        ),
        (
            "alone go 1.13",
            vec![
                ("app/go.mod", module("go 1.13\n")),
                ("app/vendor/modules.txt", listed.into()),
            ],
        ),
        (
            "alone no go",
            vec![
                ("app/go.mod", module("")),
                ("app/vendor/modules.txt", listed.into()),
            ],
        ),
        (
            "alone no modules.txt",
            vec![
                ("app/go.mod", module("go 1.21\n")),
                ("app/vendor/example.com/dep/d.go", "package dep\n".into()),
            ],
        ),
        (
            "alone a workspaces",
            vec![
                ("app/go.mod", module("go 1.21\n")),
                ("app/vendor/modules.txt", for_workspace.into()),
            ],
        ),
        (
            "a workspaces",
            vec![
                ("go.work", work.into()),
                ("app/go.mod", module("go 1.21\n")),
                ("vendor/modules.txt", for_workspace.into()),
            ],
        ),
        (
            "a workspace a modules",
            vec![
                ("go.work", work.into()),
                ("app/go.mod", module("go 1.21\n")),
                ("vendor/modules.txt", listed.into()),
            ],
        ),
        (
            "a workspace the modules own",
            vec![
                ("go.work", work.into()),
                ("app/go.mod", module("go 1.21\n")),
                ("app/vendor/modules.txt", listed.into()),
            ],
        ),
    ];
    let mut seen = std::collections::BTreeSet::new();
    for (case, files) in cases {
        let files: Vec<(&str, &str)> = files.iter().map(|(p, c)| (*p, c.as_str())).collect();
        let written =
            crate::programs::written(&format!("vendor-{}", case.replace(' ', "-")), &files);
        let plugin = crate::test_plugin();
        let context = written.context(plugin.context(Profile::Production));
        let host = crate::prepared(written.host());
        let repo = context.repository(&host);
        let raw = repo.metadata("app/go.mod").unwrap().unwrap();
        let parsed = crate::manifest::Module::read(&repo, "app", "app/go.mod", &raw).unwrap();
        let workspace = crate::work::of(&repo, "app").unwrap();
        let said = crate::work::vendored(&repo, "app", &parsed, workspace.as_ref())
            .unwrap()
            .is_some();
        let asked = crate::programs::go_command(&written.kept, "go")
            .args(["list", "-m", "all"])
            .env_remove("GOWORK")
            .current_dir(written.repository.join("app"))
            .output()
            .unwrap();
        let printed = String::from_utf8_lossy(&asked.stderr);
        let does = printed.contains("using the vendor directory")
            || printed.contains("inconsistent vendoring");
        assert_eq!(said, does, "{case}: {printed}");
        seen.insert(said);
    }
    // Some cases build from a vendor directory and some do not.
    assert_eq!(seen.len(), 2);
}

/// What an action of a module of a workspace is given of the module
/// cache (`crate::work::narrowed`) is what the go command reads to build
/// it, held to the go command itself. app imports x/v2 and y and requires
/// unused, which it imports nothing of; lib, of the same workspace,
/// requires x at v2.0.0+incompatible, a module whose path is a prefix of
/// x/v2, which the go command downloads to see whether it holds x/v2.
/// The archives app's compile is given are those three and not unused;
/// built with every go.mod and those archives alone, offline, the go
/// command builds app; without any one of them, it does not.
#[test]
fn what_an_action_is_given_of_the_module_cache_is_what_the_go_command_reads() {
    let written = crate::programs::written(
        "narrowed",
        &[
            ("go.work", "go 1.24\n\nuse (\n\t./app\n\t./lib\n)\n"),
            (
                "lib/go.mod",
                "module example.org/lib\n\ngo 1.24\n\nrequire example.com/x v2.0.0+incompatible\n",
            ),
            ("lib/l.go", "package lib\n"),
            (
                "app/go.mod",
                "module example.org/app\n\ngo 1.24\n\nrequire (\n\texample.com/unused v1.0.0\n\texample.com/x/v2 v2.0.0\n\texample.com/y v1.0.0\n)\n",
            ),
            (
                "app/main.go",
                "package main\n\nimport (\n\tx \"example.com/x/v2\"\n\t\"example.com/y\"\n)\n\nfunc main() { println(x.V, y.V) }\n",
            ),
        ],
    );
    fetched(
        &written,
        "example.com/x/v2",
        "v2.0.0",
        &[("x.go", "package x\n\nconst V = 2\n")],
    );
    fetched(
        &written,
        "example.com/y",
        "v1.0.0",
        &[("y.go", "package y\n\nconst V = 1\n")],
    );
    fetched(
        &written,
        "example.com/unused",
        "v1.0.0",
        &[("u.go", "package unused\n")],
    );
    // A module of before modules: no go.mod of its own, and no x/v2 in it.
    let cache = written.kept.join("path/pkg/mod");
    let download = cache.join("cache/download/example.com/x/@v");
    std::fs::create_dir_all(&download).unwrap();
    std::fs::write(
        download.join("v2.0.0+incompatible.mod"),
        "module example.com/x\n",
    )
    .unwrap();
    std::fs::write(
        download.join("v2.0.0+incompatible.ziphash"),
        format!("h1:{}=\n", "B".repeat(43)),
    )
    .unwrap();
    let unpacked = cache.join("example.com/x@v2.0.0+incompatible");
    std::fs::create_dir_all(&unpacked).unwrap();
    std::fs::write(unpacked.join("x.go"), "package x\n").unwrap();
    // The go.work.sum, as the go command writes it of the cache.
    let repository = written.repository.canonicalize().unwrap();
    let go = |modcache: &Path| {
        crate::programs::go_command(&written.kept, "go")
            .args(["build", "-o", "/dev/null", "."])
            .env("GOWORK", repository.join("go.work"))
            .env("GOMODCACHE", modcache)
            .env("GOSUMDB", "off")
            .env("GOFLAGS", "")
            .current_dir(repository.join("app"))
            .output()
            .unwrap()
    };
    let built = go(&cache);
    assert!(
        built.status.success(),
        "{}",
        String::from_utf8_lossy(&built.stderr)
    );

    let (_, actions) = crate::vet_tests::planned(&written, &[]);
    let compile = named(&actions, "compile");
    let mut archives = archives_read(compile);
    archives.sort();
    assert_eq!(
        archives,
        [
            "example.com/x/v2@v2.0.0",
            "example.com/x@v2.0.0+incompatible",
            "example.com/y@v1.0.0"
        ]
    );
    assert!(compile
        .inputs
        .contains(&Input::output(crate::work::GATHERED)));

    // Every go.mod, and those archives alone: the go command builds app.
    let narrowed = |without: Option<&str>| {
        let at = written.kept.join(format!(
            "narrowed-{}",
            without.unwrap_or("none").replace('/', "-")
        ));
        let _ = std::fs::remove_dir_all(&at);
        copy_tree(&cache.join("cache"), &at.join("cache"));
        for archive in archives
            .iter()
            .filter(|archive| Some(archive.as_str()) != without)
        {
            copy_tree(&cache.join(archive), &at.join(archive));
        }
        at
    };
    let built = go(&narrowed(None));
    assert!(
        built.status.success(),
        "{}",
        String::from_utf8_lossy(&built.stderr)
    );
    // And without any one of them, it does not.
    for archive in &archives {
        let built = go(&narrowed(Some(archive)));
        assert!(!built.status.success(), "built without {archive}");
    }
}

/// What an evaluation of a module of a workspace is given of the module
/// cache is what the go command reads to list its packages, held to the
/// go command itself, where a module it imports is locked by the
/// go.work.sum alone: app imports p, which app's go.sum does not lock and
/// the workspace's go.work.sum does, as `go work sync` leaves it. Its
/// module listing needs only metadata. Package listings get p's archive; the go command, given every
/// go.mod and the archives an evaluation is, offline, lists p's package;
/// without p's archive, it does not.
#[test]
fn what_an_evaluation_is_given_of_the_module_cache_is_what_the_go_command_reads() {
    let mut files = vec![
        ("go.work", "go 1.24\n\nuse ./app\n".to_string()),
        (
            "app/go.mod",
            "module example.org/app\n\ngo 1.24\n\nrequire example.com/p v1.0.0\n".to_string(),
        ),
        ("app/go.sum", String::new()),
        (
            "app/main.go",
            "package main\n\nimport \"example.com/p\"\n\nfunc main() { println(p.V) }\n"
                .to_string(),
        ),
    ];
    let borrowed: Vec<(&str, &str)> = files.iter().map(|(p, c)| (*p, c.as_str())).collect();
    let written = crate::programs::written("evaluated", &borrowed);
    fetched(
        &written,
        "example.com/p",
        "v1.0.0",
        &[("p.go", "package p\n\nconst V = 1\n")],
    );
    let cache = written.kept.join("path/pkg/mod");
    std::fs::write(
        cache.join("cache/download/example.com/p/@v/v1.0.0.info"),
        "{\"Version\":\"v1.0.0\"}\n",
    )
    .unwrap();
    // The go.work.sum, as the go command says the module's go.mod in the
    // cache.
    let said = crate::programs::go_command(&written.kept, "go")
        .args(["mod", "download", "-json", "example.com/p@v1.0.0"])
        .env("GOWORK", "off")
        .env("GOMODCACHE", &cache)
        .env("GOPROXY", "off")
        .env("GOSUMDB", "off")
        .env("GOFLAGS", "")
        .current_dir(&written.kept)
        .output()
        .unwrap();
    let said = String::from_utf8_lossy(&said.stdout).into_owned();
    let field = |name: &str| {
        said.lines()
            .find_map(|line| line.trim().strip_prefix(&format!("\"{name}\": \"")))
            .map(|rest| rest.trim_end_matches(',').trim_end_matches('"'))
            .unwrap_or_else(|| panic!("no {name} in {said}"))
            .to_string()
    };
    // Of the archive, what the cache says it was: no archive is there to
    // say it again.
    let archive =
        std::fs::read_to_string(cache.join("cache/download/example.com/p/@v/v1.0.0.ziphash"))
            .unwrap();
    let work_sum = format!(
        "example.com/p v1.0.0 {}\nexample.com/p v1.0.0/go.mod {}\n",
        archive.trim(),
        field("GoModSum")
    );
    std::fs::write(written.repository.join("go.work.sum"), &work_sum).unwrap();
    files.push(("go.work.sum", work_sum));
    let repository = written.repository.canonicalize().unwrap();
    let offline = |modcache: &Path| {
        let mut go = crate::programs::go_command(&written.kept, "go");
        go.env("GOWORK", repository.join("go.work"))
            .env("GOMODCACHE", modcache)
            .env("GOPROXY", "off")
            .env("GOSUMDB", "off")
            .env("GOFLAGS", "")
            .current_dir(repository.join("app"));
        go
    };
    let list = |modcache: &Path| {
        offline(modcache)
            .args([
                "list",
                "-deps",
                "-e",
                "-f",
                "{{.ImportPath}} {{with .Error}}{{.Err}}{{end}}",
                ".",
            ])
            .output()
            .unwrap()
    };
    let lists_p = |modcache: &Path| {
        let listed = list(modcache);
        let printed = String::from_utf8_lossy(&listed.stdout).into_owned()
            + &String::from_utf8_lossy(&listed.stderr);
        (
            listed.status.success()
                && printed
                    .lines()
                    .any(|line| line.trim_end() == "example.com/p"),
            printed,
        )
    };
    let (listed, printed) = lists_p(&cache);
    assert!(listed, "{printed}");

    let mut host = frontseat_plugin_test::Files::new();
    for (path, content) in &files {
        host = host.with(path, content.as_str());
    }
    let go = crate::vet_tests::go_version(&written);
    for evaluation in crate::work_tests::evaluations_of(host, &go) {
        let archives = archives_read(&evaluation);
        // Every go.mod, and the archives the evaluation is given.
        let given = written
            .kept
            .join(format!("evaluated-{}", evaluation.name.replace('/', "-")));
        let _ = std::fs::remove_dir_all(&given);
        copy_tree(&cache.join("cache"), &given.join("cache"));
        for archive in &archives {
            copy_tree(&cache.join(archive), &given.join(archive));
        }
        if evaluation.name == crate::work::MODULES {
            assert!(archives.is_empty());
            for (args, expected) in [
                (&["list", "-m", "all"][..], "example.com/p v1.0.0"),
                (
                    &["mod", "graph"][..],
                    "example.org/app example.com/p@v1.0.0",
                ),
            ] {
                let result = offline(&given).args(args).output().unwrap();
                assert!(result.status.success(), "{result:?}");
                let stdout = String::from_utf8_lossy(&result.stdout);
                assert!(stdout.lines().any(|line| line == expected), "{stdout}");
            }
            continue;
        }
        let (listed, printed) = lists_p(&given);
        assert!(
            listed,
            "{} is not given what lists p: {archives:?}\n{printed}",
            evaluation.name
        );
    }
    // And without p's archive, the go command does not list it.
    let without = written.kept.join("evaluated-without");
    let _ = std::fs::remove_dir_all(&without);
    copy_tree(&cache.join("cache"), &without.join("cache"));
    let (listed, printed) = lists_p(&without);
    assert!(!listed, "{printed}");
}

/// The modules whose archive an action reads, as `module@version`.
fn archives_read(action: &Action) -> Vec<String> {
    action
        .inputs
        .iter()
        .filter_map(|input| match &input.kind {
            Some(frontseat_plugin::wire::input::Kind::Output(name)) => name
                .strip_prefix("fetch/")
                .filter(|name| !name.ends_with("/go.mod"))
                .map(str::to_string),
            _ => None,
        })
        .collect()
}

/// Copies a directory whole.
fn copy_tree(from: &Path, to: &Path) {
    std::fs::create_dir_all(to).unwrap();
    for entry in std::fs::read_dir(from).unwrap() {
        let entry = entry.unwrap();
        let at = to.join(entry.file_name());
        if entry.file_type().unwrap().is_dir() {
            copy_tree(&entry.path(), &at);
        } else {
            std::fs::copy(entry.path(), at).unwrap();
        }
    }
}
