//! The spec of planning a module from what it is built of, whole
//! (`crate::graph`), in place of its own evaluation of a platform
//! (`crate::listed`): where the graph is evaluated for a platform, the
//! module's own evaluation of it is not, and what Plan reads of the
//! module there (its packages, their programs, tests and embeds, and
//! what their tests embed) is what the module's own evaluation, and the
//! further one of what tests embed, said. Held of a module alone and of
//! one of a repository's workspace, with a module of the workspace
//! nested beneath it, whose tests embed files or not: what Plan reads is
//! read before it decides whether the module is built apart, so a
//! module that keeps today's actions reads the same. The control, a
//! module whose repository pins no go that lists the graph, keeps its
//! own evaluation.

use crate::go_command_tests::named;
use crate::vet_tests::{evaluated, go_version, left_of};
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::Evaluation;
use frontseat_plugin_test::TestPlugin;

/// A module of programs, a library, tests internal and external, a
/// package of tests alone, a package whose files no platform builds,
/// what packages and their tests embed, files of one platform, and a
/// program beneath testdata, which no pattern names; and a module nested
/// beneath it.
const MODULE: &[(&str, &str)] = &[
    ("app/go.mod", "module example.com/v\n\ngo 1.24\n"),
    (
        "app/main.go",
        "package main\n\nimport \"example.com/v/lib\"\n\nfunc main() { println(lib.F()) }\n",
    ),
    (
        "app/main_test.go",
        "package main\n\nimport \"testing\"\n\nfunc TestMain1(t *testing.T) {}\n",
    ),
    (
        "app/lib/lib.go",
        "package lib\n\nfunc F() string { return \"1\" }\n",
    ),
    ("app/lib/lib_linux.go", "package lib\n\nconst onLinux = 1\n"),
    ("app/lib/lib_arm64.go", "package lib\n\nconst onArm = 1\n"),
    (
        "app/lib/lib_test.go",
        "package lib\n\nimport \"testing\"\n\nfunc TestF(t *testing.T) {}\n",
    ),
    (
        "app/lib/x_test.go",
        "package lib_test\n\nimport \"testing\"\n\nfunc TestX(t *testing.T) {}\n",
    ),
    ("app/tool/main.go", "package main\n\nfunc main() {}\n"),
    (
        "app/only/only_test.go",
        "package only\n\nimport \"testing\"\n\nfunc TestOnly(t *testing.T) {}\n",
    ),
    (
        "app/ignored/ignored.go",
        "//go:build ignore\n\npackage ignored\n",
    ),
    (
        "app/testdata/fixture/main.go",
        "package main\n\nfunc main() {}\n",
    ),
    (
        "app/nested/go.mod",
        "module example.com/nested\n\ngo 1.24\n",
    ),
    ("app/nested/n.go", "package nested\n\nconst N = 1\n"),
];

/// A package that embeds files, and whose tests do, beside the module:
/// its tests embed what the package embeds too, by a pattern, and its
/// external test file is named before its internal one, which the go
/// command lists after.
const TESTS_EMBED: &[(&str, &str)] = &[
    (
        "app/embedded/e.go",
        "package embedded\n\nimport _ \"embed\"\n\n//go:embed e.txt\nvar E string\n",
    ),
    ("app/embedded/e.txt", "e\n"),
    ("app/embedded/t.txt", "t\n"),
    ("app/embedded/x.txt", "x\n"),
    (
        "app/embedded/e_test.go",
        "package embedded\n\nimport (\n\t_ \"embed\"\n\t\"testing\"\n)\n\n//go:embed t.txt e.t?t\nvar T string\n\nfunc TestE(t *testing.T) {}\n",
    ),
    (
        "app/embedded/a_test.go",
        "package embedded_test\n\nimport (\n\t_ \"embed\"\n\t\"testing\"\n)\n\n//go:embed x.txt\nvar X string\n\nfunc TestX(t *testing.T) {}\n",
    ),
];

/// What Plan reads of a module's listing of a platform, and what its
/// tests embed: each package's directory, program, files embedded and
/// test files.
type Read = (
    Vec<(String, Option<String>, Vec<String>, Vec<String>)>,
    Vec<String>,
);

/// How the graph is had: under a workspace of the repository that uses
/// these, where there is one, and as the go command printed it, or
/// spoilt.
#[derive(Clone, Copy, Default)]
struct Had<'a> {
    uses: Option<&'a str>,
    spoilt: bool,
    /// The platform compared, beside linux/amd64, which the module ships
    /// for; linux/amd64 where none is said.
    platform: Option<(&'a str, &'a str)>,
}

/// What a module's two ways of planning read: the project, what it reads
/// of its own evaluation of linux/amd64 and of the further one it asks;
/// what it reads of the graph of linux/amd64, and of each evaluation
/// that asks further; and those, by name.
struct Both {
    /// The names of the actions its analysis declares.
    names: Vec<String>,
    before: Read,
    after: Read,
    asked: Vec<String>,
}

/// The module written, beneath a workspace of the repository where
/// asked, planned with the go the test is given pinned, both ways.
fn both(name: &str, files: &[&[(&str, &str)]], had: Had) -> Both {
    let all: Vec<(&str, &str)> = files.iter().flat_map(|f| f.iter().copied()).collect();
    let written = crate::programs::written(name, &all);
    let go = go_version(&written);
    if let Some(uses) = had.uses {
        std::fs::write(
            written.repository.join("go.work"),
            format!("go {go}\n\nuse (\n{uses})\n"),
        )
        .unwrap();
    }
    let (os, arch) = had.platform.unwrap_or(("linux", "amd64"));
    let plugin = TestPlugin::new(crate::served());
    let mut context = plugin
        .context(Profile::Development)
        .tool("go", &go)
        .platform("linux/amd64");
    if (os, arch) != ("linux", "amd64") {
        context = context.platform(&format!("{os}/{arch}"));
    }
    let context = written.context(context);
    let host = written.host();
    let project = plugin
        .analyze(&host, &context, &["app"])
        .answered()
        .analyses[0]
        .projects[0]
        .clone();
    let repo = context.repository(&host);
    let raw = repo.text("app/go.mod").unwrap().unwrap();
    let module = crate::manifest::Module::read(&repo, "app", "app/go.mod", &raw).unwrap();
    let left = |action: &Action, content: Vec<u8>| left_of(&action.name, content);
    let read = |evaluations: &[Evaluation]| {
        crate::listed::read(
            &repo,
            "app",
            &module.path,
            evaluations,
            &crate::graph::Graphs::new("app", evaluations),
            &[],
            None,
        )
        .unwrap()
    };
    // Each evaluation read asks, run, until none asks more.
    let further = |mut evaluations: Vec<Evaluation>, asked: &mut Vec<String>| loop {
        let listed = read(&evaluations);
        if listed.complete {
            return listed;
        }
        for action in &listed.further {
            if !evaluations.iter().any(|e| e.action == action.name) {
                asked.push(action.name.clone());
                evaluations.push(left(action, evaluated(&written, &project, action, &[])));
            }
        }
    };
    // The module's own evaluation, as it was declared before the graph
    // said all of it, and the further one it asks.
    let own = crate::listed::evaluate(os, arch, &[], None, true);
    let before = further(
        vec![left(&own, evaluated(&written, &project, &own, &[]))],
        &mut Vec::new(),
    );
    let graph = named(&project.actions, &format!("evaluate/graph/{os}-{arch}"));
    let mut printed = evaluated(&written, &project, graph, &[]);
    if had.spoilt {
        printed.splice(0..0, *b"Zspoilt\0");
    }
    let mut asked = Vec::new();
    let after = further(vec![left(graph, printed)], &mut asked);
    Both {
        names: project.actions.iter().map(|a| a.name.clone()).collect(),
        before: of(&before, os, arch),
        after: of(&after, os, arch),
        asked,
    }
}

/// The workspace of the module and the one nested beneath it.
const BOTH_USED: Had = Had {
    uses: Some("\t./app\n\t./app/nested\n"),
    spoilt: false,
    platform: None,
};

/// What Plan reads of a listing of a platform.
fn of(listed: &crate::listed::Listed, os: &str, arch: &str) -> Read {
    let listing = listed.of(os, arch).expect("no listing of the platform");
    let packages = listing
        .packages
        .iter()
        .map(|p| {
            (
                p.directory.clone(),
                p.program.clone(),
                p.embeds.clone(),
                p.tests.clone(),
            )
        })
        .collect();
    (packages, listed.test_embeds.clone())
}

#[test]
fn a_module_alone_is_planned_from_its_graph_as_from_its_own_evaluation() {
    let both = both("listed-alone", &[MODULE], Had::default());
    let names = &both.names;
    assert!(
        !names.iter().any(|n| n == "evaluate/linux-amd64"),
        "{names:?}"
    );
    assert!(
        names.iter().any(|n| n == "evaluate/linux-arm64"),
        "{names:?}"
    );
    // What it reads names every kind of package the module has, and
    // the graph alone says it.
    let directories: Vec<&str> = both.before.0.iter().map(|p| p.0.as_str()).collect();
    assert_eq!(directories, ["", "lib", "only", "tool"]);
    assert_eq!(both.asked, [""; 0]);
    assert_eq!(both.after, both.before);
}

#[test]
fn a_module_of_a_workspace_is_planned_from_its_graph_as_from_its_own_evaluation() {
    let both = both("listed-workspace", &[MODULE], BOTH_USED);
    let names = &both.names;
    assert!(
        !names.iter().any(|n| n == "evaluate/graph/worker"),
        "{names:?}"
    );
    assert!(
        !names.iter().any(|n| n == "evaluate/linux-amd64"),
        "{names:?}"
    );
    assert_eq!(both.asked, [""; 0]);
    assert_eq!(both.after, both.before);
}

/// A module that embeds files, or whose tests do, is listed by its own
/// evaluations: the graph keeps the go command's cache beneath the
/// module, where a pattern may match it.
#[test]
fn a_module_that_embeds_is_listed_by_its_own_evaluations() {
    let both = both("listed-embed", &[MODULE, TESTS_EMBED], BOTH_USED);
    // What a package and its tests both embed is what its tests embed.
    assert_eq!(
        both.before.1,
        ["embedded/e.txt", "embedded/t.txt", "embedded/x.txt"].map(str::to_string)
    );
    assert_eq!(
        both.asked,
        ["evaluate/linux-amd64", "evaluate/tests/linux-amd64"]
    );
    assert_eq!(both.after, both.before);
}

/// A workspace that does not use the module is none of the module's,
/// which is built alone: its graph is listed of the module alone, and
/// says all of it, so no evaluation of its own is asked.
#[test]
fn a_module_its_workspace_does_not_use_is_listed_alone() {
    let had = Had {
        uses: Some("\t./app/nested\n"),
        ..Had::default()
    };
    let both = both("listed-unused", &[MODULE], had);
    assert_eq!(both.asked, [""; 0]);
    assert!(!both.after.0.is_empty());
    assert_eq!(both.after, both.before);
}

/// A graph that cannot be read says nothing of the module: its own
/// evaluation of the platform is asked, and says it.
#[test]
fn a_graph_that_cannot_be_read_has_the_modules_own_evaluation_asked() {
    let had = Had {
        spoilt: true,
        ..Had::default()
    };
    let both = both("listed-spoilt", &[MODULE], had);
    assert_eq!(both.asked, ["evaluate/linux-amd64"]);
    assert_eq!(both.after, both.before);
}

/// Under a workspace, the graph of each other platform the module ships
/// for says what its own evaluation of it said.
#[test]
fn a_module_is_planned_from_its_graph_of_each_platform_it_ships_for() {
    for platform in [("darwin", "arm64"), ("linux", "arm64")] {
        let had = Had {
            platform: Some(platform),
            ..BOTH_USED
        };
        let both = both(&format!("listed-{}", platform.0), &[MODULE], had);
        let own = format!("evaluate/{}-{}", platform.0, platform.1);
        assert!(!both.names.contains(&own), "{:?}", both.names);
        assert_eq!(both.asked, [""; 0]);
        assert_eq!(both.after, both.before);
    }
}

/// A program the go command cannot link for a platform without cgo is
/// listed in the graph with no module: what the graph lists of the
/// module is not all of it, and the module's own evaluation is asked.
#[test]
fn a_module_whose_graph_lists_a_package_of_no_module_is_listed_by_its_own_evaluation() {
    let had = Had {
        platform: Some(("ios", "arm64")),
        ..BOTH_USED
    };
    let both = both("listed-ios", &[MODULE], had);
    assert_eq!(both.asked, ["evaluate/ios-arm64"]);
    assert!(
        both.after.0.iter().any(|p| p.1.is_some()),
        "{:?}",
        both.after
    );
    assert_eq!(both.after, both.before);
}

/// The control: where the repository pins no go that lists the graph,
/// the module keeps its own evaluation of every platform.
#[test]
fn a_module_with_no_graph_keeps_its_own_evaluation() {
    let written = crate::programs::written("listed-unpinned", MODULE);
    let plugin = TestPlugin::new(crate::served());
    let context = written.context(plugin.context(Profile::Development));
    let project = plugin
        .analyze(&written.host(), &context, &["app"])
        .answered()
        .analyses[0]
        .projects[0]
        .clone();
    let names: Vec<&str> = project.actions.iter().map(|a| a.name.as_str()).collect();
    assert!(names.contains(&"evaluate/linux-amd64"), "{names:?}");
    assert!(
        !names.iter().any(|n| n.starts_with("evaluate/graph/")),
        "{names:?}"
    );
}
