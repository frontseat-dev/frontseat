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
use crate::vet_tests::{evaluated, go_version};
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
        "package main\n\nimport (\n\t_ \"embed\"\n\n\t\"example.com/v/lib\"\n)\n\n//go:embed version.txt\nvar version string\n\nfunc main() { println(lib.F(), version) }\n",
    ),
    ("app/version.txt", "1\n"),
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
    (
        "app/cmd/tool/main.go",
        "package main\n\nfunc main() {}\n",
    ),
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
    ("app/nested/go.mod", "module example.com/nested\n\ngo 1.24\n"),
    ("app/nested/n.go", "package nested\n\nconst N = 1\n"),
];

/// What its tests embed, beside the module: which keeps today's actions
/// (`crate::graph`), and is planned from its graph all the same.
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
        "package embedded\n\nimport (\n\t_ \"embed\"\n\t\"testing\"\n)\n\n//go:embed t.txt\nvar T string\n\nfunc TestE(t *testing.T) {}\n",
    ),
    (
        "app/embedded/x_test.go",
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

/// The module written, beneath a workspace of the repository where
/// asked, planned with the go the test is given pinned: its project, and
/// what it reads of the module's own evaluation of linux/amd64, run
/// with the further one where it declares it, and of the graph of
/// linux/amd64.
fn both(name: &str, files: &[&[(&str, &str)]], workspace: bool) -> (Project, Read, Read) {
    let all: Vec<(&str, &str)> = files.iter().flat_map(|f| f.iter().copied()).collect();
    let written = crate::programs::written(name, &all);
    let go = go_version(&written);
    if workspace {
        std::fs::write(
            written.repository.join("go.work"),
            format!("go {go}\n\nuse (\n\t./app\n\t./app/nested\n)\n"),
        )
        .unwrap();
    }
    let plugin = TestPlugin::new(crate::served());
    let context = written.context(
        plugin
            .context(Profile::Development)
            .tool("go", &go)
            .platform("linux/amd64"),
    );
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
    let left = |action: &Action, content: Vec<u8>| Evaluation {
        root: "app".into(),
        action: action.name.clone(),
        sha256: "0".repeat(64),
        size: content.len() as u64,
        content,
        path: String::new(),
    };
    let read = |evaluations: &[Evaluation]| {
        crate::listed::read(&repo, "app", &module.path, evaluations, &[]).unwrap()
    };
    // The module's own evaluation, as it was declared before the graph
    // said all of it, and the further one it asks.
    let own = crate::listed::evaluate("linux", "amd64", &[]);
    let mut evaluations = vec![left(&own, evaluated(&written, &project, &own, &[]))];
    let first = read(&evaluations);
    for further in &first.further {
        evaluations.push(left(further, evaluated(&written, &project, further, &[])));
    }
    let before = read(&evaluations);
    assert!(before.complete);
    let graph = named(&project.actions, "evaluate/graph/linux-amd64");
    let after = read(&[left(graph, evaluated(&written, &project, graph, &[]))]);
    assert!(after.complete && after.further.is_empty());
    (project, of(&before), of(&after))
}

/// What Plan reads of a listing of linux/amd64.
fn of(listed: &crate::listed::Listed) -> Read {
    let listing = listed
        .of("linux", "amd64")
        .expect("no listing of linux/amd64");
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
    let (project, before, after) = both("listed-alone", &[MODULE], false);
    let names: Vec<&str> = project.actions.iter().map(|a| a.name.as_str()).collect();
    assert!(!names.contains(&"evaluate/linux-amd64"), "{names:?}");
    assert!(names.contains(&"evaluate/linux-arm64"), "{names:?}");
    // What it reads names every kind of package the module has.
    let directories: Vec<&str> = before.0.iter().map(|p| p.0.as_str()).collect();
    assert_eq!(directories, ["", "cmd/tool", "lib", "only"]);
    assert_eq!(after, before);
}

#[test]
fn a_module_of_a_workspace_is_planned_from_its_graph_as_from_its_own_evaluation() {
    let (project, before, after) = both("listed-workspace", &[MODULE], true);
    let names: Vec<&str> = project.actions.iter().map(|a| a.name.as_str()).collect();
    assert!(!names.contains(&"evaluate/linux-amd64"), "{names:?}");
    assert_eq!(after, before);
}

#[test]
fn a_module_whose_tests_embed_is_planned_from_its_graph_as_from_its_own_evaluations() {
    let (_, before, after) = both("listed-embed", &[MODULE, TESTS_EMBED], true);
    assert_eq!(
        before.1,
        ["embedded/t.txt", "embedded/x.txt"].map(str::to_string)
    );
    assert_eq!(after, before);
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

/// That the reading of a graph is held to something: a graph whose
/// module is another reads none of the module's packages.
#[test]
fn a_graph_of_another_module_lists_none_of_the_modules_packages() {
    let written = crate::programs::written("listed-other-read", MODULE);
    let plugin = TestPlugin::new(crate::served());
    let go = go_version(&written);
    let context = written.context(plugin.context(Profile::Development).tool("go", &go));
    let host = written.host();
    let project = plugin
        .analyze(&host, &context, &["app"])
        .answered()
        .analyses[0]
        .projects[0]
        .clone();
    let graph = named(&project.actions, "evaluate/graph/linux-amd64");
    let content = evaluated(&written, &project, graph, &[]);
    let repo = context.repository(&host);
    let evaluation = Evaluation {
        root: "app".into(),
        action: graph.name.clone(),
        sha256: "0".repeat(64),
        size: content.len() as u64,
        content,
        path: String::new(),
    };
    let read = |module: &str| {
        let listed =
            crate::listed::read(&repo, "app", module, std::slice::from_ref(&evaluation), &[]);
        of(&listed.unwrap()).0.len()
    };
    assert_eq!(read("example.com/other"), 0);
    assert_eq!(read("example.com/v"), 4);
}
