//! How a module is built as its checkout builds it (`crate::work`): what
//! it is handed and where, what it reads of the fetches, and what is
//! written for what no checkout builds. Each held to what the go command
//! says, where it is asked.

use crate::work::{rebased, up_to};
use frontseat_plugin::prelude::*;

fn workspace_project(
    plugin: &frontseat_plugin_test::TestPlugin<impl frontseat_plugin::Plugin>,
    written: &frontseat_plugin_test::Written,
    go: &str,
    worker: &str,
) -> (
    frontseat_plugin_test::TestContext,
    frontseat_plugin_test::TestHost,
    Project,
) {
    let context = written.context(
        plugin
            .context(Profile::Production)
            .tool("go", go)
            .execution_platform(worker),
    );
    let host = plugin.prepare(written.host());
    let mut analysis = plugin.analyze(&host, &context, &["app"]).answered();
    (context, host, analysis.analyses[0].projects.remove(0))
}

#[test]
fn workspace_packages_use_the_versions_selected_and_staged_by_go() {
    use crate::go_command_tests::{fetched, named};
    use crate::vet_tests::{evaluated, left_of};
    let written = crate::programs::written(
        "selected-workspace",
        &[
            ("app/go.mod", "module example.org/app\ngo 1.24\nrequire example.org/x v1.0.0\n"),
            ("app/main.go", "package main\nimport _ \"example.org/x\"\nfunc main() {}\n"),
            ("lib/go.mod", "module example.org/lib\ngo 1.24\nrequire example.org/x v1.1.0\nrequire example.org/y v1.2.0\n"),
        ],
    );
    let (go, worker) = crate::vet_tests::go_host(&written);
    let work = written.repository.canonicalize().unwrap().join("go.work");
    std::fs::write(
        &work,
        format!(
            "go {go}\nuse (\n ./app\n ./lib\n)\nreplace example.org/y => example.org/fork v1.3.0\n"
        ),
    )
    .unwrap();
    fetched(
        &written,
        "example.org/x",
        "v1.0.0",
        &[("x.go", "package x\n")],
    );
    fetched(
        &written,
        "example.org/x",
        "v1.1.0",
        &[("x.go", "package x\nimport _ \"example.org/y\"\n")],
    );
    fetched(
        &written,
        "example.org/fork",
        "v1.3.0",
        &[("y.go", "package y\n")],
    );
    let listed = crate::programs::go_command(&written.kept, "go")
        .args(["list", "-deps", "."])
        .env("GOWORK", &work)
        .env("GOMODCACHE", written.kept.join("path/pkg/mod"))
        .env("GOSUMDB", "off")
        .current_dir(written.repository.join("app"))
        .output()
        .unwrap();
    assert!(
        listed.status.success(),
        "{}",
        String::from_utf8_lossy(&listed.stderr)
    );
    let plugin = crate::test_plugin();
    let (context, host, project) = workspace_project(&plugin, &written, &go, &worker);
    let project = &project;
    let (os, arch) = worker.split_once('/').unwrap();
    let evaluate = |name: &str| {
        left_of(
            name,
            evaluated(&written, project, named(&project.actions, name), &[]),
        )
    };
    let modules = evaluate(crate::work::MODULES);
    let graph = evaluate(&crate::graph::evaluation(os, arch));
    let plan = |results: &[_]| plugin.plan(&host, &context, "app", results).answered();
    let good = plan(&[modules.clone(), graph.clone()]);
    named(&good.actions, "lint/.");
    named(&good.actions, "link/app");
    let deps = named(&good.actions, crate::vet::VET_DEPENDENCIES);
    for input in [
        Input::source("../go.work"),
        Input::source("../lib/go.mod"),
        Input::output(crate::work::GATHERED),
        Input::output("fetch/example.org/x@v1.1.0"),
        Input::output("fetch/example.org/fork@v1.3.0"),
    ] {
        assert!(
            deps.inputs.contains(&input),
            "missing {input:?} in {:?}",
            deps.inputs
        );
    }
    assert!(!deps
        .inputs
        .contains(&Input::output("fetch/example.org/x@v1.0.0")));
    let listing = String::from_utf8(modules.content).unwrap();
    for (from, to) in [
        ("Vv1.1.0\0", "Vv1.0.0\0"),
        ("Vv1.2.0\0", "Vv1.2.1\0"),
        ("Rexample.org/fork\0", "Rexample.org/else\0"),
        ("rv1.3.0\0", "rv1.3.1\0"),
        ("/lib\0", "/absent\0"),
    ] {
        assert!(listing.contains(from), "{listing:?}");
        let other = left_of(crate::work::MODULES, listing.replace(from, to).into_bytes());
        let refused = plan(&[other, graph.clone()]);
        named(&refused.actions, "lint");
        named(&refused.actions, "compile");
    }
    named(&plan(std::slice::from_ref(&graph)).actions, "lint");
    // The package listing still names y, but a go.mod-only lock cannot
    // stage its archive, even when the workspace selected that version.
    let sum = written.repository.join("go.work.sum");
    let held = std::fs::read_to_string(&sum).unwrap();
    let without_archive: String = held
        .split_inclusive('\n')
        .filter(|line| !line.starts_with("example.org/fork v1.3.0 "))
        .collect();
    assert_ne!(held, without_archive);
    std::fs::write(sum, without_archive).unwrap();
    let other = crate::prepared(written.host());
    let original = left_of(crate::work::MODULES, listing.into_bytes());
    let refused = plugin
        .plan(&other, &context, "app", &[original, graph])
        .answered();
    named(&refused.actions, "lint");
}

#[test]
fn a_workspace_import_without_a_requirement_expands_the_listing() {
    use crate::vet_tests::{evaluated, left_of};
    let written = crate::programs::written(
        "workspace-import",
        &[
            ("go.work", "go 1.24\nuse (\n ./app\n ./lib\n)\n"),
            ("app/go.mod", "module example.org/app\ngo 1.24\n"),
            ("app/app.go", "package app\nimport _ \"example.org/lib\"\n"),
            ("lib/go.mod", "module example.org/lib\ngo 1.24\n"),
            ("lib/lib.go", "package lib\nimport _ \"math/bits\"\n"),
        ],
    );
    let plugin = crate::test_plugin();
    let (go, worker) = crate::vet_tests::go_host(&written);
    let (context, host, project) = workspace_project(&plugin, &written, &go, &worker);
    let project = &project;
    let modules = crate::go_command_tests::named(&project.actions, crate::work::MODULES);
    let (os, arch) = worker.split_once('/').unwrap();
    let graph =
        crate::go_command_tests::named(&project.actions, &crate::graph::evaluation(os, arch));
    let mut results = vec![left_of(
        &modules.name,
        evaluated(&written, project, modules, &[]),
    )];
    written.stage(&written.selected(project, graph));
    std::fs::write(written.root.join("lib/lib.go"), []).unwrap();
    let partial = written.run(project, graph, &[]);
    assert!(partial.status.success());
    results.push(left_of(&graph.name, partial.stdout));
    let more = plugin.plan(&host, &context, "app", &results).answered();
    let expanded = more
        .actions
        .iter()
        .find(|a| a.as_evaluation().is_some())
        .expect("expand graph");
    let complete = evaluated(&written, project, expanded, &[]);
    assert!(String::from_utf8_lossy(&complete).contains("Pmath/bits\0"));
    results.push(left_of(&expanded.name, complete));
    let plan = plugin.plan(&host, &context, "app", &results).answered();
    assert!(plan
        .replaced()
        .unwrap()
        .requires
        .iter()
        .any(|r| r.coordinate.as_ref().unwrap().name == "example.org/lib"));
}

#[test]
fn go_environment_must_match_the_execution_worker() {
    let host = frontseat_plugin_test::TestHost::new(frontseat_plugin_test::Files::new());
    let context = crate::test_plugin()
        .context(Profile::Development)
        .execution_platform("linux/arm64")
        .platform("linux/amd64");
    let repo = context.repository(&host);
    for arch in ["arm64", "amd64"] {
        let result = frontseat_plugin::repository::Evaluation {
            root: "app".into(),
            action: crate::work::MODULES.into(),
            content: format!("Wlinux\n{arch}\0").into_bytes(),
            ..Default::default()
        };
        let listed = crate::work::listed(&repo, "app", "app/go.mod", &[result]);
        if arch == "arm64" {
            assert!(listed.unwrap().is_some());
        } else {
            assert!(listed.is_err());
        }
    }
}

#[test]
fn resolved_external_modules_are_reported_without_extra_local_dependencies() {
    let plugin = crate::test_plugin();
    let context = plugin.context(Profile::Development).root("/repo");
    let files = frontseat_plugin_test::Files::new()
        .with("go.work", "go 1.21\n\nuse ./app\n")
        .with(
            "app/go.mod",
            "module example.org/app\n\ngo 1.21\n\nrequire example.org/lib v1.0.0\n",
        )
        .with("app/go.sum", "example.org/lib v1.0.0 h1:A=\n");
    let host = crate::prepared(frontseat_plugin_test::TestHost::new(files));
    for (suffix, external) in [("Mexample.org/lib\0Vv1.0.0\0", true), ("", false)] {
        let modules = crate::vet_tests::left_of(
            crate::work::MODULES,
            format!("Mexample.org/app\0m\0D/repo/app\0{suffix}").into_bytes(),
        );
        let answer = plugin.plan(&host, &context, "app", &[modules]).answered();
        assert_eq!(
            answer
                .replaced()
                .is_some_and(|p| p.requires.iter().any(|r| r.outside)),
            external
        );
    }
}

#[test]
fn workspace_replacement_uses_the_lock_of_the_replacement() {
    let plugin = crate::test_plugin();
    let context = plugin.context(Profile::Development).root("/repo");
    let files = frontseat_plugin_test::Files::new()
        .with(
            "go.work",
            "go 1.21\n\nuse ./app\nreplace example.org/lib => example.org/fork v1.2.3\n",
        )
        .with(
            "app/go.mod",
            "module example.org/app\n\ngo 1.21\n\nrequire example.org/lib v1.0.0\n",
        )
        .with("go.work.sum", "example.org/fork v1.2.3 h1:A=\n");
    let host = crate::prepared(frontseat_plugin_test::TestHost::new(files));
    let modules = crate::vet_tests::left_of(
        crate::work::MODULES,
        b"Mexample.org/app\0m\0D/repo/app\0Mexample.org/lib\0Vv1.0.0\0Rexample.org/fork\0rv1.2.3\0"
            .to_vec(),
    );
    let answer = plugin.plan(&host, &context, "app", &[modules]).answered();
    assert!(answer.replaced().unwrap().requires[0].outside);
}

#[test]
fn a_workspace_never_sets_a_relative_gowork() {
    use crate::work::go_work;
    assert_eq!(go_work("", Some("go.work")), "");
    assert_eq!(go_work("/repo", Some("go.work")), "/repo/go.work");
    assert_eq!(go_work("", None), "off");
    assert_eq!(go_work("/repo", None), "off");
}

/// app requires middle alone and replaces middle and leaf; middle
/// requires leaf. `go_work` writes a go.work at the repository's root
/// that uses all three.
fn untidy(go_work: bool) -> frontseat_plugin_test::Written {
    let mut files = vec![
        ("leaf/go.mod", "module example.org/leaf\n\ngo 1.21\n"),
        ("leaf/leaf.go", "package leaf\n\nconst Message = \"hello\"\n"),
        ("unused/go.mod", "module example.org/unused\n\ngo 1.21\n"),
        (
            "middle/go.mod",
            "module example.org/middle\n\ngo 1.21\n\nrequire example.org/leaf v0.0.0\n\nreplace example.org/leaf => ../leaf\n",
        ),
        (
            "middle/middle.go",
            "package middle\n\nimport \"example.org/leaf\"\n\nconst Message = leaf.Message\n",
        ),
        (
            "app/go.mod",
            "module example.org/app\n\ngo 1.21\n\nrequire example.org/middle v0.0.0\n\nreplace (\n\texample.org/middle => ../middle\n\texample.org/leaf => ../leaf\n\texample.org/unused => ../unused\n)\n",
        ),
        (
            "app/main.go",
            "package main\n\nimport \"example.org/middle\"\n\nfunc main() { println(middle.Message) }\n",
        ),
    ];
    if go_work {
        files.push((
            "go.work",
            "go 1.21\n\nuse (\n\t./app\n\t./middle\n\t./leaf\n)\n",
        ));
    }
    crate::programs::written(&format!("untidy-{go_work}"), &files)
}

/// A requirement as a Plan says it: path, version, line, from outside.
type Said = (String, String, i32, bool);

/// What the plugin answers when the module at app is planned from what
/// the go command says of it, in a production build of the Go it pins.
fn asked(
    written: &frontseat_plugin_test::Written,
) -> frontseat_plugin_test::Answer<frontseat_plugin::wire::PlanResponse> {
    let plugin = crate::test_plugin();
    let context = plugin
        .context(Profile::Production)
        .tool("go", &crate::vet_tests::go_version(written));
    written.asked(&plugin, &context, "app", &[]).unwrap().1
}

/// What app's Plan says it requires, by path, version, line and whether
/// it is from outside; and the inputs of its compile.
fn planned(written: &frontseat_plugin_test::Written) -> (Vec<Said>, Vec<Input>) {
    let answer = asked(written).answered();
    let requires = answer
        .replaced()
        .map(|replaced| {
            replaced
                .requires
                .iter()
                .map(|r| {
                    (
                        r.coordinate.as_ref().unwrap().name.clone(),
                        r.version.clone(),
                        r.origin.as_ref().unwrap().line,
                        r.outside,
                    )
                })
                .collect()
        })
        .unwrap_or_default();
    let compile = crate::go_command_tests::named(&answer.actions, "compile");
    (requires, compile.inputs.clone())
}

/// A module is handed what the go command builds it with of the
/// repository where its directory is, and required at the line that
/// replaces it, though its go.mod does not require it: as its
/// repository's go.work builds it, where its actions are given that
/// go.work. What it replaces and builds nothing with (unused) is not.
/// The control: built alone, the go command refuses the go.mod as
/// untidy where it lists it, as a checkout's does, and so does the plan.
#[test]
fn a_module_is_handed_what_the_go_command_builds_it_with_where_its_directory_is() {
    let leaf = Input::dependency(coordinate("example.org/leaf"), "{root}");
    let required =
        |path: &str, version: &str, line| (path.to_string(), version.to_string(), line, false);
    let (requires, inputs) = planned(&untidy(true));
    assert_eq!(
        requires,
        [
            required("example.org/middle", "v0.0.0", 5),
            required("example.org/leaf", "", 9)
        ]
    );
    assert!(inputs.contains(&leaf), "{inputs:?}");
    assert!(inputs.contains(&Input::dependency(
        coordinate("example.org/middle"),
        "{root}"
    )));
    assert!(!inputs.contains(&Input::dependency(
        coordinate("example.org/unused"),
        "{root}"
    )));
    assert!(inputs.contains(&Input::source("../go.work")));
    assert!(!inputs
        .iter()
        .any(|input| format!("{input:?}").contains(".frontseat/go")));

    let written = untidy(false);
    let plugin = crate::test_plugin();
    let context = plugin
        .context(Profile::Production)
        .tool("go", &crate::vet_tests::go_version(&written));
    let Err(refused) = written.asked(&plugin, &context, "app", &[]) else {
        panic!("planned what the go command refuses");
    };
    assert!(refused.contains("updates to go.mod needed"), "{refused}");
}

fn coordinate(name: &str) -> Coordinate {
    Coordinate {
        ecosystem: "go".into(),
        name: name.into(),
    }
}

/// What a workspace may fetch is what any go.sum of the repository and
/// its go.work.sum lock, each once.
#[test]
fn a_workspace_fetches_what_any_of_its_sums_locks() {
    let plugin = crate::test_plugin();
    let context = plugin.context(Profile::Development);
    let files = frontseat_plugin_test::Files::new()
        .with("go.work", "go 1.21\n\nuse ./app\n")
        .with(
            "go.work.sum",
            "github.com/evanphx/json-patch v5.9.11+incompatible h1:I=\n",
        )
        .with(
            "app/go.mod",
            "module example.org/app\n\nrequire example.org/lib v0.0.0\n",
        )
        .with(
            "app/go.sum",
            "a.com/x v1.0.0 h1:A=\nexample.org/lib v0.0.0 h1:L=\n",
        )
        .with("lib/go.mod", "module example.org/lib\n")
        .with(
            "lib/go.sum",
            "a.com/x v1.0.0 h1:A=\nb.com/y v1.0.0/go.mod h1:B=\n",
        );
    let answer = plugin
        .analyze(
            &crate::prepared(frontseat_plugin_test::TestHost::new(files)),
            &context,
            &["app"],
        )
        .answered();
    let mut fetches: Vec<&str> = answer.analyses[0].projects[0]
        .actions
        .iter()
        .map(|a| a.name.as_str())
        .filter(|name| name.starts_with("fetch/"))
        .collect();
    fetches.sort_unstable();
    assert_eq!(
        fetches,
        [
            "fetch/a.com/x@v1.0.0",
            "fetch/a.com/x@v1.0.0/go.mod",
            "fetch/b.com/y@v1.0.0/go.mod",
            // What a go.sum locks of a module of the repository too: the
            // checkout fetches the version it locks where the workspace
            // does not use the module.
            "fetch/example.org/lib@v0.0.0",
            "fetch/example.org/lib@v0.0.0/go.mod",
            "fetch/github.com/evanphx/json-patch@v5.9.11+incompatible",
            "fetch/github.com/evanphx/json-patch@v5.9.11+incompatible/go.mod",
        ]
    );
}

#[test]
fn a_workspace_replacement_is_selected_for_the_required_version() {
    let plugin = crate::test_plugin();
    let raw = "go 1.21
use ./app
replace a.com/m => b.com/m v1.2.0
replace a.com/m v1.0.0 => c.com/m v1.3.0
replace a.com/m v1.1.0 => ./local
replace a.com/n v1.0.0 => b.com/n v1.0.0
";
    let host = plugin.prepare(frontseat_plugin_test::TestHost::new(
        frontseat_plugin_test::Files::new().with("go.work", raw),
    ));
    let context = plugin.context(Profile::Development);
    let work = crate::work::of(&context.repository(&host), "app")
        .unwrap()
        .unwrap();
    assert_eq!(
        work.replacement("a.com/m", "v1.0.0"),
        Some(("c.com/m", "v1.3.0"))
    );
    assert_eq!(
        work.replacement("a.com/m", "v1.2.0"),
        Some(("b.com/m", "v1.2.0"))
    );
    assert_eq!(work.replacement("a.com/m", "v1.1.0"), None);
    assert_eq!(work.replacement("a.com/n", "v1.1.0"), None);
}

/// A go.work led from a module beneath it names what it named: a `use`
/// relative however it is written, a `replace` by a directory, a quoted
/// path with a space, and an absolute directory.
#[test]
fn a_go_work_led_from_a_module_names_what_it_named() {
    assert_eq!(up_to("a/b", ""), "../..");
    assert_eq!(up_to("a/b", "a"), "..");
    assert_eq!(up_to("a", "a"), ".");
    let raw = "go 1.21\n\nuse (\n\t.\n\t./x\n\tapp // app, not ./x\n\t\"./with space\"\n\t/abs/y\n)\nuse ./z\nreplace a.com/m => ../m\nreplace a.com/n v1.0.0 => b.com/n v1.0.0\n";
    let plugin = crate::test_plugin();
    let host = plugin.prepare(frontseat_plugin_test::TestHost::new(
        frontseat_plugin_test::Files::new().with("go.work", raw),
    ));
    let context = plugin.context(Profile::Development);
    let workspace = crate::work::of(&context.repository(&host), "app")
        .unwrap()
        .unwrap();
    for (up, paths, local) in [
        (
            "..",
            ["..", "../x", "../app", "../with space", "/abs/y", "../z"],
            "../../m",
        ),
        (
            ".",
            [".", "./x", "./app", "./with space", "/abs/y", "./z"],
            "../m",
        ),
    ] {
        let host = plugin.prepare(frontseat_plugin_test::TestHost::new(
            frontseat_plugin_test::Files::new()
                .with("app/go.work", rebased(&workspace, up).unwrap()),
        ));
        let data = context
            .repository(&host)
            .metadata("app/go.work")
            .unwrap()
            .unwrap();
        let json: serde_json::Value = serde_json::from_slice(&data).unwrap();
        let uses: Vec<_> = json["Use"]
            .as_array()
            .unwrap()
            .iter()
            .map(|v| v["DiskPath"].as_str().unwrap())
            .collect();
        assert_eq!(uses, paths);
        assert_eq!(json["Replace"][0]["New"]["Path"], local);
        assert_eq!(json["Replace"][1]["Old"]["Version"], "v1.0.0");
        assert_eq!(json["Replace"][1]["New"]["Path"], "b.com/n");
        assert_eq!(json["Replace"][1]["New"]["Version"], "v1.0.0");
    }
}

/// A module of the repository that the workspace does not use is no
/// reason not to fetch what a go.sum locks of its path: the checkout
/// fetches the version published. What the module's go.mod replaces by
/// a directory is not fetched, unless the go.work replaces it again.
#[test]
fn what_a_sum_locks_is_fetched_whatever_the_repository_holds_of_its_path() {
    let plugin = crate::test_plugin();
    let context = plugin.context(Profile::Development);
    let fetches = |work: &str| {
        let files = frontseat_plugin_test::Files::new()
            .with("go.work", work)
            .with(
                "app/go.mod",
                "module example.org/app\n\nrequire (\n\texample.org/lib v1.0.0\n\texample.org/near v1.0.0\n)\n\nreplace example.org/near => ../near\n",
            )
            .with("app/go.sum", "example.org/lib v1.0.0 h1:L=\nexample.org/near v1.0.0 h1:N=\n")
            .with("lib/go.mod", "module example.org/lib\n")
            .with("near/go.mod", "module example.org/near\n");
        let answer = plugin
            .analyze(
                &crate::prepared(frontseat_plugin_test::TestHost::new(files)),
                &context,
                &["app"],
            )
            .answered();
        let mut names: Vec<String> = answer.analyses[0].projects[0]
            .actions
            .iter()
            .map(|a| a.name.clone())
            .filter(|name| name.starts_with("fetch/"))
            .collect();
        names.sort();
        names
    };
    assert_eq!(
        fetches("go 1.21\n\nuse ./app\n"),
        [
            "fetch/example.org/lib@v1.0.0",
            "fetch/example.org/lib@v1.0.0/go.mod"
        ]
    );
    assert_eq!(
        fetches(
            "go 1.21\n\nuse ./app\n\nreplace example.org/near v1.0.0 => example.org/near v1.0.0\n"
        ),
        [
            "fetch/example.org/lib@v1.0.0",
            "fetch/example.org/lib@v1.0.0/go.mod",
            "fetch/example.org/near@v1.0.0",
            "fetch/example.org/near@v1.0.0/go.mod"
        ]
    );
}

/// A go.work beside the module's go.mod is given to its actions: their
/// sets do not select it.
#[test]
fn a_go_work_beside_the_module_is_given_to_its_actions() {
    let written = crate::programs::written(
        "work-beside",
        &[
            ("app/go.work", "go 1.21\n\nuse .\n"),
            ("app/go.mod", "module example.org/app\n\ngo 1.21\n"),
            ("app/main.go", "package main\n\nfunc main() {}\n"),
        ],
    );
    let answer = asked(&written).answered();
    let compile = crate::go_command_tests::named(&answer.actions, "compile");
    assert!(
        compile.inputs.contains(&Input::source("go.work")),
        "{:?}",
        compile.inputs
    );
    assert!(!compile.inputs.contains(&Input::source("go.mod")));
}

/// What a module requires by its coordinate alone cannot be said beside
/// what the go command named it is built with: refused by name, at the
/// line that replaces what it builds with. The control is the same
/// module requiring what it builds with (`a_module_is_handed_...`).
#[test]
fn a_coordinate_alone_beside_what_the_go_mod_does_not_require_is_refused() {
    let mut files: Vec<(&str, &str)> = vec![
        ("leaf/go.mod", "module example.org/leaf\n\ngo 1.21\n"),
        ("leaf/leaf.go", "package leaf\n\nconst Message = \"hello\"\n"),
        ("greeting/go.mod", "module example.com/greeting\n\ngo 1.21\n"),
        (
            "middle/go.mod",
            "module example.org/middle\n\ngo 1.21\n\nrequire example.org/leaf v0.0.0\n\nreplace example.org/leaf => ../leaf\n",
        ),
        ("middle/middle.go", "package middle\n\nimport \"example.org/leaf\"\n\nconst Message = leaf.Message\n"),
        (
            "app/go.mod",
            "module example.org/app\n\ngo 1.21\n\nrequire (\n\texample.org/middle v0.0.0\n\texample.com/greeting v0.0.0\n)\n\nreplace (\n\texample.org/middle => ../middle\n\texample.org/leaf => ../leaf\n)\n",
        ),
        ("app/main.go", "package main\n\nimport \"example.org/middle\"\n\nfunc main() { println(middle.Message) }\n"),
    ];
    files.push((
        "go.work",
        "go 1.21\n\nuse (\n\t./app\n\t./middle\n\t./leaf\n)\n",
    ));
    let written = crate::programs::written("alone-untidy", &files);
    let error = asked(&written).refused("requirement-not-served");
    assert_eq!((error.path.as_str(), error.line), ("app/go.mod", 12));
}

/// GOFLAGS that change what the go command builds from are refused by
/// name; others are not.
#[test]
fn goflags_that_change_what_is_built_from_are_refused() {
    for flags in ["-mod=mod", "-trimpath -modfile=x.mod", "-mod=vendor"] {
        let error = crate::work::plain_flags("app/go.mod", flags).unwrap_err();
        assert_eq!(error.reason, "goflags-not-served", "{flags}");
    }
    crate::work::plain_flags("app/go.mod", "-trimpath -modcacherw").unwrap();
}

/// What each action of a module of a workspace is given of the module
/// cache grows with what the go command builds it with, and not with
/// what the go.work.sum locks besides: twenty modules of a workspace,
/// whose go.work.sum locks ten modules none of them requires, or a
/// thousand, give each action of one the same files, counted through
/// what gathers them (`crate::work::GATHERED`). Each action waits for
/// as many actions either way. (A test is given every module locked,
/// as the spec after this says; this module has none.)
#[test]
fn what_an_action_is_given_does_not_grow_with_the_go_work_sum() {
    let given = |locked: usize| {
        let mut files: Vec<(String, String)> = Vec::new();
        let mut uses = String::new();
        for i in 0..20 {
            files.push((
                format!("m{i:02}/go.mod"),
                format!("module example.org/m{i:02}\n\ngo 1.21\n"),
            ));
            files.push((format!("m{i:02}/m.go"), "package m\n".to_string()));
            uses.push_str(&format!("\t./m{i:02}\n"));
        }
        files.push((
            "app/go.mod".into(),
            "module example.org/app\n\ngo 1.21\n".into(),
        ));
        files.push((
            "app/main.go".into(),
            "package main\n\nfunc main() {}\n".into(),
        ));
        files.push((
            "go.work".into(),
            format!("go 1.21\n\nuse (\n\t./app\n{uses})\n"),
        ));
        let sums: String = (0..locked)
            .map(|i| {
                format!("example.com/dep{i} v1.0.0 h1:A=\nexample.com/dep{i} v1.0.0/go.mod h1:B=\n")
            })
            .collect();
        files.push(("go.work.sum".into(), sums));
        let files: Vec<(&str, &str)> = files
            .iter()
            .map(|(p, c)| (p.as_str(), c.as_str()))
            .collect();
        let written = crate::programs::written(&format!("given-{locked}"), &files);
        let answer = asked(&written).answered();
        let gathered = answer
            .actions
            .iter()
            .find(|action| action.name == crate::work::GATHERED)
            .map_or(0, |action| action.inputs.len());
        answer
            .actions
            .iter()
            .filter(|action| action.name != crate::work::GATHERED)
            .map(|action| {
                let files: usize = action
                    .inputs
                    .iter()
                    .map(|input| match &input.kind {
                        Some(frontseat_plugin::wire::input::Kind::Output(name))
                            if name == crate::work::GATHERED =>
                        {
                            gathered
                        }
                        Some(frontseat_plugin::wire::input::Kind::Output(name))
                            if name.contains("fetch/") || name.contains("go/pkg/mod") =>
                        {
                            1
                        }
                        _ => 0,
                    })
                    .sum();
                (action.name.clone(), files)
            })
            .collect::<Vec<_>>()
    };
    assert_eq!(given(10), given(1000));
}

/// What a test of a module of a workspace is given of the module cache
/// is every go.mod and every archive the workspace locks, its go.work.sum
/// and each go.sum of it, through the one action that gathers them
/// (`crate::work::GATHERED_WHOLE`): a test may run the go command over its
/// module or the workspace (`go mod tidy`, `go list -deps -test`), which
/// reads modules no package of the module imports. The control: the
/// compile of the same module is given none of those archives, narrowed
/// to what its packages may be built with.
#[test]
fn a_test_is_given_every_go_mod_and_archive_its_workspace_locks() {
    let written = tested_module("tested-whole", 3, true);
    let answer = asked(&written).answered();
    let test = crate::go_command_tests::named(&answer.actions, "test/.");
    let whole = crate::go_command_tests::named(&answer.actions, crate::work::GATHERED_WHOLE);
    let compile = crate::go_command_tests::named(&answer.actions, "compile");
    assert!(test
        .inputs
        .contains(&Input::output(crate::work::GATHERED_WHOLE)));
    for i in 0..3 {
        let module = format!("example.com/dep{i}@v1.0.0");
        for fetch in [format!("fetch/{module}"), format!("fetch/{module}/go.mod")] {
            assert!(
                whole.inputs.contains(&Input::output(fetch.clone())),
                "the test is not given {fetch}: {:?}",
                whole.inputs
            );
        }
        let archive = Input::output(format!("fetch/{module}"));
        assert!(!compile.inputs.contains(&archive), "{:?}", compile.inputs);
    }
}

/// A module that has tests, of a workspace or built alone, whose lock
/// holds `locked` modules, each a go.mod and an archive.
fn tested_module(name: &str, locked: usize, workspace: bool) -> frontseat_plugin_test::Written {
    let sums: String = (0..locked)
        .map(|i| {
            format!("example.com/dep{i} v1.0.0 h1:A=\nexample.com/dep{i} v1.0.0/go.mod h1:B=\n")
        })
        .collect();
    let mut files = vec![
        ("app/go.mod", "module example.org/app\n\ngo 1.21\n"),
        ("app/main.go", "package main\n\nfunc main() {}\n"),
        (
            "app/main_test.go",
            "package main\n\nimport \"testing\"\n\nfunc TestMain(t *testing.T) {}\n",
        ),
    ];
    if workspace {
        files.push(("go.work", "go 1.21\n\nuse ./app\n"));
        files.push(("go.work.sum", &sums));
    } else {
        files.push(("app/go.sum", &sums));
    }
    crate::programs::written(name, &files)
}

/// What a test waits for of the fetches is one action, whatever the lock
/// holds and whether its module is built in a workspace or alone: the
/// action that gathers them all (`crate::work::GATHERED_WHOLE`), which
/// reads each. So a build's plan, which says what each action waits
/// for, grows with what is locked once for a module, and not once for
/// each of its tests. The control: what gathers them reads each fetch,
/// as many as the lock holds.
#[test]
fn what_a_test_waits_for_of_the_fetches_does_not_grow_with_the_lock() {
    for workspace in [true, false] {
        let waits = |locked: usize| {
            let written = tested_module(
                &format!("tests-wait-{locked}-{workspace}"),
                locked,
                workspace,
            );
            let answer = asked(&written).answered();
            let test = crate::go_command_tests::named(&answer.actions, "test/.");
            let whole =
                crate::go_command_tests::named(&answer.actions, crate::work::GATHERED_WHOLE);
            let outputs = |action: &Action| {
                action
                    .inputs
                    .iter()
                    .filter(|input| {
                        matches!(&input.kind,
                            Some(frontseat_plugin::wire::input::Kind::Output(name))
                                if name.starts_with("fetch/") || name.starts_with("gather-modules"))
                    })
                    .count()
            };
            (outputs(test), outputs(whole))
        };
        assert_eq!(waits(3), (1, 6), "built in a workspace: {workspace}");
        assert_eq!(waits(300), (1, 600), "built in a workspace: {workspace}");
    }
}

/// What gathers every fetch for the tests and what gathers the go.mods
/// for the rest are two actions, kept apart: their commands differ where
/// they gather the very same fetches, a lock of go.mods alone. The
/// controls: what gathers every fetch of the same fetches is kept alike,
/// the lock read in a workspace or by a module built alone, and otherwise
/// where the fetches are others.
#[test]
fn what_gathers_every_fetch_is_kept_apart_from_what_gathers_the_go_mods() {
    let raw = "a.com/x v1.0.0/go.mod h1:A=\nb.com/y v1.2.0/go.mod h1:B=\n";
    // As a workspace locks them: the go.mod of each is fetched
    // (`crate::work::locked`), and no archive.
    let mut held = crate::manifest::Locked::parse("go.work.sum", raw).unwrap();
    for entry in &mut held.entries {
        entry.go_mod = true;
        entry.archive = false;
    }
    let mods = crate::work::gathered(&crate::work::narrowed(&held, None, None));
    let whole = crate::work::gathered_whole(&held).unwrap();
    assert_eq!(mods.inputs, whole.inputs);
    assert_ne!(mods.command, whole.command);
    // As a module built alone locks them, by its go.sum's lines alone.
    let alone = crate::manifest::Locked::parse("go.sum", raw).unwrap();
    assert_eq!(
        crate::work::gathered_whole(&alone).unwrap().command,
        whole.command
    );
    let other = crate::manifest::Locked::parse("go.sum", "a.com/x v1.0.0/go.mod h1:A=\n").unwrap();
    assert_ne!(
        crate::work::gathered_whole(&other).unwrap().command,
        whole.command
    );
}

/// What gathers the fetches of a workspace reads none of them, and is
/// kept by what it is seen to read: so its command names each, and two
/// workspaces that lock other modules gather otherwise. The control: two
/// that lock the same gather alike.
#[test]
fn what_gathers_the_fetches_is_kept_by_which_it_gathers() {
    // As a workspace locks them: the go.mod of each is fetched, its
    // line locked or not (`crate::work::locked`).
    let locked = |raw: &str| {
        let mut locked = crate::manifest::Locked::parse("go.work.sum", raw).unwrap();
        for entry in &mut locked.entries {
            entry.go_mod = true;
        }
        locked
    };
    let command = |raw: &str| {
        let held = locked(raw);
        crate::work::gathered(&crate::work::narrowed(&held, None, None))
            .command
            .unwrap()
            .arguments
    };
    let one = "a.com/x v1.0.0 h1:A=\n";
    let two = "a.com/x v1.0.0 h1:A=\nb.com/y v2.0.0+incompatible h1:B=\n";
    assert_ne!(command(one), command(two));
    assert_eq!(command(two), command(two));
    assert!(command(two).contains(&"fetch/b.com/y@v2.0.0+incompatible/go.mod".to_string()));
}

/// A go.work above a module that does not use it is no workspace of the
/// module, which is built alone; one that uses it, however the use is
/// written, is.
#[test]
fn only_a_go_work_that_uses_a_module_is_its_workspace() {
    let plugin = crate::test_plugin();
    let context = plugin.context(Profile::Development);
    for (work, used) in [
        ("go 1.21\n\nuse ./other\n", false),
        ("go 1.21\n\nuse (\n\t./other\n\t./a/app\n)\n", true),
        ("go 1.21\n\nuse a/app // bare\n", true),
        ("go 1.21\n\nuse \"./a/app/\"\n", true),
        ("go 1.21\n\nuse \"./a/\\x61pp\"\n", true),
        ("go 1.21\n\nuse ./a\n", false),
    ] {
        let files = frontseat_plugin_test::Files::new()
            .with("go.work", work)
            .with("a/app/go.mod", "module example.org/app\n");
        let host = crate::prepared(frontseat_plugin_test::TestHost::new(files));
        let repo = context.repository(&host);
        assert_eq!(
            crate::work::of(&repo, "a/app").unwrap().is_some(),
            used,
            "{work}"
        );
    }
}

#[test]
fn go_reports_the_workspace_settings_that_affect_compilation() {
    let plugin = crate::test_plugin();
    let context = plugin.context(Profile::Development);
    for (directive, custom) in [
        ("", false),
        ("toolchain go1.27.3", true),
        ("godebug panicnil=1", true),
    ] {
        let host = plugin.prepare(frontseat_plugin_test::TestHost::new(
            frontseat_plugin_test::Files::new()
                .with("go.work", format!("go 1.27\n{directive}\nuse ./app\n")),
        ));
        let workspace = crate::work::of(&context.repository(&host), "app")
            .unwrap()
            .unwrap();
        assert_eq!(workspace.go.as_deref(), Some("1.27"));
        assert_eq!(workspace.custom_settings(), custom);
    }
}

/// Module graph discovery needs only .mod and .info. Package discovery
/// still needs every potential source archive, including workspace-only pins.
#[test]
fn only_package_discovery_stages_workspace_archives() {
    let sums: String = (0..10)
        .map(|i| {
            format!("example.com/dep{i} v1.0.0 h1:A=\nexample.com/dep{i} v1.0.0/go.mod h1:B=\n")
        })
        .collect();
    let files = frontseat_plugin_test::Files::new()
        .with("go.work", "go 1.27.3\n\nuse ./app\n")
        .with("go.work.sum", sums)
        .with(
            "app/go.mod",
            "module example.org/app\n\ngo 1.27\n\nrequire a.com/x v1.0.0\n",
        )
        .with(
            "app/go.sum",
            "a.com/x v1.0.0 h1:X=\na.com/x v1.0.0/go.mod h1:Y=\n",
        );
    for evaluation in evaluations_of(files, "1.27.3") {
        for module in (0..10)
            .map(|i| format!("example.com/dep{i}@v1.0.0"))
            .chain(["a.com/x@v1.0.0".to_string()])
        {
            assert!(
                evaluation
                    .inputs
                    .contains(&Input::output(format!("fetch/{module}/go.mod"))),
                "missing {module} metadata in {}",
                evaluation.name
            );
            assert_eq!(
                evaluation
                    .inputs
                    .contains(&Input::output(format!("fetch/{module}"))),
                evaluation.name != crate::work::MODULES,
                "unexpected archive selection for {module} in {}",
                evaluation.name
            );
        }
    }
}

/// The evaluations Analyze declares for the module at app of a
/// repository of files, with the Go it pins: at least one.
pub(super) fn evaluations_of(files: frontseat_plugin_test::Files, go: &str) -> Vec<Action> {
    let plugin = crate::test_plugin();
    let context = plugin.context(Profile::Development).tool("go", go);
    let answer = plugin
        .analyze(
            &crate::prepared(frontseat_plugin_test::TestHost::new(files)),
            &context,
            &["app"],
        )
        .answered();
    let evaluations: Vec<Action> = answer.analyses[0].projects[0]
        .actions
        .iter()
        .filter(|action| action.as_evaluation().is_some())
        .cloned()
        .collect();
    assert!(!evaluations.is_empty());
    evaluations
}

#[test]
fn module_discovery_selects_manifests_and_vendor_metadata_without_sources() {
    let plugin = crate::test_plugin();
    let files = frontseat_plugin_test::Files::new()
        .with("go.work", "go 1.23\nuse ./app\n")
        .with("app/go.mod", "module example.org/app\ngo 1.23\n")
        .with("other/go.mod", "module example.org/other\n")
        .with("go.work.sum", "")
        .with("app/go.sum", "")
        .with("app/main.go", "package main")
        .with("vendor/modules.txt", "")
        .with("notes.md", "");
    let projects = plugin
        .analyze_pinning(files.clone(), &[("go", "1.27.4")], &["app"])
        .projects();
    let project = &projects[0];
    let modules = project
        .actions
        .iter()
        .find(|a| a.name == crate::work::MODULES)
        .unwrap();
    assert_eq!(
        files.selected(project, modules),
        [
            "app/go.mod",
            "app/go.sum",
            "go.work",
            "go.work.sum",
            "other/go.mod",
            "vendor/modules.txt"
        ]
    );
}

#[test]
fn equivalent_workspaces_stage_identical_go_inputs() {
    use frontseat_plugin_test::{Files, TestHost};
    let plugin = crate::test_plugin();
    let context = plugin.context(Profile::Development);
    let stage = |raw: &str| {
        let host = plugin.prepare(TestHost::new(Files::new().with("go.work", raw)));
        let workspace = crate::work::of(&context.repository(&host), "app")
            .unwrap()
            .unwrap();
        rebased(&workspace, "..").unwrap()
    };
    let staged = stage("go 1.27\ntoolchain go1.27.3\ngodebug panicnil=1\nuse ./app\nreplace example.org/a => \"./lib (generated)\"\n");
    assert_eq!(staged, stage("go 1.27\n\n// notes\nuse (\n \"./\\x61pp\" // name\n)\nreplace (\n example.org/a => \"./lib (generated)\"\n)\ngodebug panicnil=1\ntoolchain go1.27.3\n"));
    let host = plugin.prepare(TestHost::new(Files::new().with("app/go.work", staged)));
    let bytes = context
        .repository(&host)
        .metadata("app/go.work")
        .unwrap()
        .unwrap();
    let parsed: serde_json::Value = serde_json::from_slice(&bytes).unwrap();
    assert_eq!(parsed["Toolchain"], "go1.27.3");
    assert_eq!(parsed["Godebug"][0]["Key"], "panicnil");
    assert_eq!(parsed["Godebug"][0]["Value"], "1");
    assert_eq!(parsed["Use"][0]["DiskPath"], "../app");
    assert_eq!(parsed["Replace"][0]["New"]["Path"], "../lib (generated)");
}

#[test]
fn incomplete_workspace_metadata_cannot_silently_drop_settings() {
    use frontseat_plugin_test::{Files, TestHost};
    let plugin = crate::test_plugin();
    let context = plugin.context(Profile::Development).tool("go", "1.26.0");
    for line in [
        "toolchain go1.26.0",
        "godebug (\n panicnil=1\n)",
        "godebug(\n panicnil=1\n)",
        "// toolchain example",
    ] {
        let host =
            TestHost::new(Files::new().with("go.work", format!("go 1.26\n{line}\nuse ./app\n")))
                .with_metadata(
                    Files::new().with("go.work", r#"{"Go":"1.26","Use":[{"DiskPath":"./app"}]}"#),
                );
        let workspace = crate::work::of(&context.repository(&host), "app")
            .unwrap()
            .unwrap();
        assert_eq!(workspace.custom_settings(), !line.starts_with("//"));
        assert_eq!(rebased(&workspace, "..").is_err(), !line.starts_with("//"));
    }
}
