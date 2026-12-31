//! The differential spec of vetting apart (`crate::vet`) against the go
//! command it is given: a module admitted to it, planned from what its
//! graph's evaluation says, each action of it run over what its inputs
//! select and what the actions it reads left, as a worker is given them,
//! and held to `go vet` run over the whole module: what each finds, and
//! the configuration each vet is told. And which modules are admitted,
//! and which keep today's lint, by name, each with its control.

use crate::go_command_tests::{alone, fetched, left, lock, named, whole};
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::Evaluation;
use frontseat_plugin_test::Written;
use std::collections::{BTreeMap, BTreeSet};
use std::path::{Path, PathBuf};

/// A module whose program prints through a printf wrapper of a fetched
/// module, which vet knows for one only by what it learnt of that
/// module, and whose package has tests of its own and external ones,
/// each with what vet finds: a wrong verb through the wrapper, in the
/// package, in its tests and in its external tests.
const FINDS: &[(&str, &str)] = &[
    (
        "app/go.mod",
        "module example.com/v\n\ngo 1.24\n\nrequire example.com/p v1.0.0\n",
    ),
    (
        "app/main.go",
        "package main\n\nimport (\n\t\"example.com/p\"\n\t\"example.com/v/lib\"\n)\n\nfunc main() { println(p.Logf(\"%d\", \"x\"), lib.F()) }\n",
    ),
    (
        "app/lib/lib.go",
        "package lib\n\nimport \"fmt\"\n\nfunc F() string { return fmt.Sprintf(\"%s\", 1) }\n",
    ),
    (
        "app/lib/lib_test.go",
        "package lib\n\nimport \"testing\"\n\nfunc TestF(t *testing.T) { t.Errorf(\"%d\", \"s\") }\n",
    ),
    (
        "app/lib/x_test.go",
        "package lib_test\n\nimport (\n\t\"fmt\"\n\t\"testing\"\n\n\t\"example.com/v/lib\"\n)\n\nfunc TestX(t *testing.T) { _ = fmt.Sprintf(\"%q\", lib.F) }\n",
    ),
];

/// The same module, with nothing for vet to find: the control.
const CLEAN: &[(&str, &str)] = &[
    (
        "app/main.go",
        "package main\n\nimport (\n\t\"example.com/p\"\n\t\"example.com/v/lib\"\n)\n\nfunc main() { println(p.Logf(\"%s\", \"x\"), lib.F()) }\n",
    ),
    (
        "app/lib/lib.go",
        "package lib\n\nimport \"fmt\"\n\nfunc F() string { return fmt.Sprintf(\"%d\", 1) }\n",
    ),
    (
        "app/lib/lib_test.go",
        "package lib\n\nimport \"testing\"\n\nfunc TestF(t *testing.T) { t.Errorf(\"%s\", \"s\") }\n",
    ),
    (
        "app/lib/x_test.go",
        "package lib_test\n\nimport (\n\t\"fmt\"\n\t\"testing\"\n\n\t\"example.com/v/lib\"\n)\n\nfunc TestX(t *testing.T) { _ = fmt.Sprintf(\"%s\", lib.F()) }\n",
    ),
];

/// The fetched module whose function wraps fmt.Sprintf.
const WRAPPER: &[(&str, &str)] = &[(
    "p.go",
    "package p\n\nimport \"fmt\"\n\nfunc Logf(format string, args ...any) string { return fmt.Sprintf(format, args...) }\n",
)];

/// A module of FINDS, its files as `files` say beside it, with the
/// fetched module in the go command's module cache and its go.sum
/// written as the go command writes it.
fn written(name: &str, files: &[(&str, &str)]) -> Written {
    let mut all: BTreeMap<&str, &str> = FINDS.iter().copied().collect();
    // Locked with the clean sources, which vet passes.
    all.extend(CLEAN.iter().copied());
    let pairs: Vec<(&str, &str)> = all.into_iter().collect();
    let written = crate::programs::written(name, &pairs);
    fetched(&written, "example.com/p", "v1.0.0", WRAPPER);
    let plugin = crate::test_plugin();
    let context = plugin.context(Profile::Production);
    let (project, _) = written.planned(&plugin, &context, "app");
    alone(&written, &project);
    let work = written.root.join("app/go.work");
    // Locked for a platform vet is not told, so that what the go
    // command learns of the module then is no answer it finds again.
    lock(
        &written,
        &project,
        &[
            ("GOOS", "linux"),
            ("GOARCH", "arm64"),
            ("GOWORK", work.to_str().unwrap()),
        ],
    );
    for (path, content) in files {
        let at = written.repository.join(path);
        std::fs::create_dir_all(at.parent().unwrap()).unwrap();
        std::fs::write(at, content).unwrap();
    }
    written
}

/// The module planned, as a production build has it.
pub(super) fn planned(written: &Written, with: &[(&str, &str)]) -> (Project, Vec<Action>) {
    let plugin = crate::test_plugin();
    let context = plugin
        .context(Profile::Production)
        .tool("go", &go_version(written));
    written.planned_with(&plugin, &context, "app", with)
}

/// What each action left, by its name: kept apart from the root, as the
/// grid keeps an action's outputs.
pub(super) fn kept_of(written: &Written) -> PathBuf {
    written.kept.join("outputs")
}

/// Runs an action as a worker runs it: over what its inputs select of
/// the repository, beside what each action it reads left and the
/// workspace arranged for it, and keeps what it left. Whether it passed
/// and what it printed.
fn run(
    actions: &[Action],
    written: &Written,
    project: &Project,
    action: &Action,
) -> (bool, String) {
    run_under(actions, written, project, action, &|module| {
        std::fs::write(module.join("go.work"), "go 1.24\n\nuse .\n").unwrap();
    })
}

/// Runs an action as `run` does, the workspace arranged for it, and
/// what it is handed, as `arranged` stages them in the module.
pub(super) fn producer<'a>(actions: &'a [Action], name: &str) -> Option<&'a Action> {
    actions
        .iter()
        .find(|a| a.outputs.iter().any(|o| o.path == name))
}

pub(super) fn run_under(
    actions: &[Action],
    written: &Written,
    project: &Project,
    action: &Action,
    arranged: &dyn Fn(&Path),
) -> (bool, String) {
    written.stage(&written.selected(project, action));
    let module = written.root.join(&project.root);
    std::fs::create_dir_all(&module).unwrap();
    arranged(&module);
    for input in &action.inputs {
        if let Some(frontseat_plugin::wire::input::Kind::Output(name)) = &input.kind {
            if let Some(owner) = producer(actions, name) {
                let at = module.join(name);
                std::fs::create_dir_all(at.parent().unwrap()).unwrap();
                std::fs::copy(kept_of(written).join(&owner.name).join(name), at).unwrap();
                continue;
            }
            for (file, content) in left(&kept_of(written).join(name)) {
                let at = module.join(file);
                std::fs::create_dir_all(at.parent().unwrap()).unwrap();
                std::fs::write(at, content).unwrap();
            }
        }
    }
    // This fixture runs without the REAPI host that supplies the ID.
    let mut resolved = action.clone();
    for arg in &mut resolved.command.as_mut().unwrap().arguments {
        if arg == frontseat_plugin::placeholders::ACTION_ID {
            *arg = TEST_ACTION_ID.into();
        }
    }
    let printed = written.run(project, &resolved, &[]);
    for output in &action.outputs {
        if output.path.starts_with("~/") {
            continue;
        }
        let from = module.join(&output.path);
        for (file, content) in left(&from) {
            let at = kept_of(written)
                .join(&action.name)
                .join(&output.path)
                .join(file);
            std::fs::create_dir_all(at.parent().unwrap()).unwrap();
            std::fs::write(at, content).unwrap();
        }
        if from.is_file() {
            let at = kept_of(written).join(&action.name).join(&output.path);
            std::fs::create_dir_all(at.parent().unwrap()).unwrap();
            std::fs::copy(&from, at).unwrap();
        }
    }
    (
        printed.status.success(),
        format!(
            "{}{}",
            String::from_utf8_lossy(&printed.stdout),
            String::from_utf8_lossy(&printed.stderr)
        ),
    )
}

/// The actions that vet the module apart, in an order in which each
/// comes after what it reads.
fn in_order(actions: &[Action]) -> Vec<&Action> {
    ordered(actions, &|name| {
        name == crate::vet::VET_DEPENDENCIES
            || name.starts_with("compile/")
            || name.starts_with("vet-facts/")
            || crate::vet::checks(name)
    })
}

/// The actions whose names `chosen` takes, in an order in which each
/// comes after what it reads of them.
pub(super) fn ordered<'a>(actions: &'a [Action], chosen: &dyn Fn(&str) -> bool) -> Vec<&'a Action> {
    let mut pending: Vec<&Action> = actions.iter().filter(|a| chosen(&a.name)).collect();
    let selected: BTreeSet<_> = pending.iter().map(|a| &a.name).collect();
    let mut ordered: Vec<&Action> = Vec::new();
    while !pending.is_empty() {
        let before = pending.len();
        pending.retain(|action| {
            let ready = action.inputs.iter().all(|input| match &input.kind {
                Some(frontseat_plugin::wire::input::Kind::Output(name)) => {
                    let name = producer(actions, name).map_or(name, |owner| &owner.name);
                    !selected.contains(name) || ordered.iter().any(|done| &done.name == name)
                }
                _ => true,
            });
            if ready {
                ordered.push(action);
            }
            !ready
        });
        assert!(pending.len() < before, "the actions read one another round");
    }
    ordered
}

/// A finding as a check's report says it: where, and what.
fn findings(diagnostics: Vec<Diagnostic>) -> BTreeSet<String> {
    diagnostics
        .into_iter()
        .map(|found| {
            let at = found.source_location.unwrap_or_default();
            format!("{}:{}: {}", at.path, at.line, found.message)
        })
        .collect()
}

/// What `go vet` finds over the whole module, run as the module's lint
/// is, for the platform vet is told apart: what it reports, and the
/// configuration it wrote for each vet it ran, kept (`-work`).
fn vetted_whole(written: &Written, project: &Project) -> (BTreeSet<String>, Vec<String>) {
    written.stage(&whole(written, project));
    let module = written.root.join("app");
    std::fs::write(module.join("go.work"), "go 1.24\n\nuse .\n").unwrap();
    let work = written.kept.join("vetwork");
    let _ = std::fs::remove_dir_all(&work);
    std::fs::create_dir_all(&work).unwrap();
    let printed = crate::programs::go_command(&written.kept, "go")
        .args(["vet", "-trimpath", "-work", "./..."])
        .env("GOOS", "linux")
        .env("GOARCH", "amd64")
        .env("CGO_ENABLED", "0")
        .env("GOWORK", module.join("go.work"))
        .env("GOTMPDIR", &work)
        .current_dir(&module)
        .output()
        .unwrap();
    // Use the Go command's ordinary text output as an independent oracle.
    let found = findings(
        String::from_utf8_lossy(&printed.stderr)
            .lines()
            .filter_map(|line| crate::actions::vet("app", line))
            .collect(),
    );
    assert_eq!(printed.status.success(), found.is_empty(), "{printed:?}");
    let mut configs = Vec::new();
    for (file, content) in left(&work) {
        if file.ends_with("/vet.cfg") {
            configs.push(String::from_utf8(content).unwrap());
        }
    }
    (found, configs)
}

/// A configuration as it is held to the go command's: where what vet
/// reads and writes is kept is the action's to say, so the values of
/// PackageFile and PackageVetx, VetxOutput, Stdout and VetxOnly are left
/// out; their keys are not.
fn held(config: &str, root: &Path) -> String {
    let mut out = String::new();
    let mut within = false;
    for line in config.lines() {
        if line.starts_with("\t\"PackageFile\"") || line.starts_with("\t\"PackageVetx\"") {
            within = true;
        } else if line.starts_with('\t') && !line.starts_with("\t\t") {
            within = false;
        }
        let kept_elsewhere = (within && line.starts_with("\t\t"))
            || line.starts_with("\t\"VetxOutput\"")
            || line.starts_with("\t\"Stdout\"")
            || line.starts_with("\t\"VetxOnly\"");
        let line = if kept_elsewhere {
            line.split(": ").next().unwrap_or(line).to_string()
        } else {
            line.replace(root.to_str().unwrap(), "<root>")
        };
        out.push_str(&line);
        out.push('\n');
    }
    out
}

/// The configuration's package and files, by which one of the go
/// command's is found for one of the plugin's.
fn identity(config: &str) -> String {
    let id = config
        .lines()
        .find(|line| line.starts_with("\t\"ID\""))
        .unwrap_or_default();
    let files: Vec<&str> = config
        .lines()
        .skip_while(|line| !line.starts_with("\t\"GoFiles\""))
        .take_while(|line| !line.starts_with("\t\"NonGoFiles\""))
        .collect();
    format!("{id}{}", files.join(""))
}

/// The module planned and vetted apart, each action as a worker runs
/// it: whether each check passed, and what they found together; and the
/// configuration each vet was told.
fn vetted_apart(
    written: &Written,
    project: &Project,
    actions: &[Action],
) -> (BTreeMap<String, bool>, BTreeSet<String>, Vec<String>) {
    let _ = std::fs::remove_dir_all(kept_of(written));
    let mut passed = BTreeMap::new();
    let mut found = BTreeSet::new();
    let mut configs = Vec::new();
    for action in in_order(actions) {
        let (ok, printed) = run(actions, written, project, action);
        for file in &action.files {
            if file.path.ends_with("vet.cfg") {
                configs.push(String::from_utf8(file.content.clone()).unwrap());
            }
        }
        if crate::vet::checks(&action.name) {
            assert!(ok, "{}: {printed}", action.name);
            let report = Printed::new(0, printed.into_bytes(), Vec::new());
            let diagnostics = crate::actions::report(
                written.root.to_str().unwrap(),
                "app",
                &action.name,
                &report,
            )
            .unwrap();
            passed.insert(action.name.clone(), diagnostics.is_empty());
            found.extend(findings(diagnostics));
        } else {
            assert!(ok, "{}: {printed}", action.name);
        }
    }
    (passed, found, configs)
}

#[test]
fn a_helper_importing_the_module_root_is_copied_for_its_external_tests() {
    let written = written("vet-root-copy", &[
        ("app/main.go", "package v\nfunc F() {}\n"),
        ("app/main_test.go", "package v\nfunc Internal() {}\n"),
        ("app/helper/helper.go", "package helper\nimport \"example.com/v\"\nfunc Call() { v.F() }\n"),
        ("app/x_test.go", "package v_test\nimport (\"testing\"; \"example.com/v/helper\")\nfunc TestX(t *testing.T) { helper.Call() }\n"),
    ]);
    let (project, actions) = planned(&written, &[]);
    let copy = named(&actions, "compile/helper@for");
    let tested = named(&actions, "compile/.@test");
    let export = tested
        .outputs
        .iter()
        .find(|o| o.path.ends_with(".x"))
        .unwrap();
    assert!(copy.inputs.contains(&Input::output(&export.path)));
    let external = named(&actions, "lint/.@xtest");
    assert!(external
        .inputs
        .contains(&Input::output("vet-facts/helper@for")));
    let (passed, apart, _) = vetted_apart(&written, &project, &actions);
    assert!(passed.values().all(|ok| *ok));
    assert_eq!(apart, vetted_whole(&written, &project).0);
}

/// What vet finds of a module vetted apart is what `go vet` finds of it
/// whole: a wrong verb given a printf wrapper of a fetched module, which
/// vet knows for one only by what it learnt of that module apart, one in
/// the package, one in its tests and one in its external tests; and each
/// configuration vet is told is the one the go command writes for that
/// package, but where what it reads is kept. The control is the module
/// with nothing to find: every check passes, and `go vet` finds nothing
/// either. The module's lint is no more, and the module is compiled, its
/// tests compiled, as before.
#[test]
fn what_vet_finds_of_each_package_apart_is_what_go_vet_finds_of_the_module() {
    let mut learnt = Vec::new();
    for (name, files, finds) in [("apart-finds", FINDS, true), ("apart-clean", CLEAN, false)] {
        let written = written(name, files);
        let (project, actions) = planned(&written, &[]);
        let names: Vec<&str> = actions.iter().map(|a| a.name.as_str()).collect();
        for expected in [
            "vet-dependencies",
            "compile/lib",
            "compile/lib@test",
            "vet-facts/lib",
            "vet-facts/lib@test",
            "lint/.",
            "lint/lib",
            "lint/lib@xtest",
            "compile",
            "compile-tests",
        ] {
            assert!(
                names.contains(&expected),
                "{name}: no {expected} among {names:?}"
            );
        }
        assert!(!names.contains(&"lint"), "{name}: {names:?}");
        let layer = crate::go_command_tests::named(&actions, "compile-dependencies");
        let script = &layer.command.as_ref().unwrap().arguments[2];
        assert!(!script.contains("go vet -json"));
        assert!(script.contains("go test -c"));
        let (passed, apart, told) = vetted_apart(&written, &project, &actions);
        let (whole, configs) = vetted_whole(&written, &project);
        assert_eq!(apart, whole, "{name}");
        assert_eq!(!whole.is_empty(), finds, "{name}: {whole:?}");
        assert_eq!(passed.values().all(|ok| *ok), !finds, "{name}: {passed:?}");
        if finds {
            assert_eq!(whole.len(), 4, "{whole:?}");
        }
        let theirs: BTreeMap<String, &String> = configs
            .iter()
            .map(|config| (identity(config), config))
            .collect();
        for config in &told {
            let Some(go) = theirs.get(&identity(config)) else {
                panic!(
                    "{name}: the go command vetted nothing as {}",
                    identity(config)
                );
            };
            assert_eq!(
                held(config, &written.root),
                held(go, &written.root),
                "{name}"
            );
        }
        learnt.push(left(&kept_of(&written).join("vet-dependencies")));
    }
    // What was learnt from outside is the same bytes whichever run made
    // it, wherever the module was: both import the same from outside.
    assert!(!learnt[0].is_empty());
    assert_eq!(learnt[0], learnt[1]);
}

/// What the graph's evaluation leaves for its Plan, the test mains the
/// go command made, and what it prints, are the same bytes whichever run
/// made them.
#[test]
fn what_the_graph_leaves_is_the_same_whichever_run_made_it() {
    let written = written("graph-twice", &[]);
    let (project, _) = planned(&written, &[]);
    let graph = named(&project.actions, "evaluate/graph/linux-amd64");
    let mut runs = Vec::new();
    for _ in 0..2 {
        let printed = evaluated(&written, &project, graph, &[]);
        // Of what the go command left, what is handed to Plan: what it
        // made, by the directory's pattern.
        let mut filled = left(&written.root.join("app/_evaluated"));
        filled.retain(|file, _| file.ends_with("-d"));
        assert!(!filled.is_empty(), "no test main was left");
        runs.push((printed, filled));
    }
    assert_eq!(runs[0], runs[1]);
}

/// What an evaluation of the module at app left, as the host hands it to
/// Plan.
pub(super) fn left_of(action: &str, content: Vec<u8>) -> Evaluation {
    Evaluation {
        root: "app".into(),
        action: action.into(),
        sha256: "0".repeat(64),
        size: content.len() as u64,
        content,
        path: String::new(),
    }
}

/// Runs an evaluation over what it selects, its directory cleared, and
/// says what it printed.
pub(super) fn evaluated(
    written: &Written,
    project: &Project,
    action: &Action,
    with: &[(&str, &str)],
) -> Vec<u8> {
    written.stage(&written.selected(project, action));
    let printed = written.run(project, action, with);
    assert!(
        printed.status.success(),
        "{}",
        String::from_utf8_lossy(&printed.stderr)
    );
    printed.stdout
}

/// Whether the module is vetted apart, from what its graph's evaluation
/// says when it is run over what it selects: or why not, by name.
fn admitted(written: &Written, with: &[(&str, &str)], go: &str) -> Result<(), String> {
    let (project, _) = planned(written, with);
    let graph = named(&project.actions, "evaluate/graph/linux-amd64");
    let content = evaluated(written, &project, graph, with);
    let plugin = crate::test_plugin();
    let context = written.context(plugin.context(Profile::Production).tool("go", go));
    let host = crate::prepared(written.host());
    let repo = context.repository(&host);
    let raw = repo.metadata("app/go.mod").unwrap().unwrap();
    let module = crate::manifest::Module::read(&repo, "app", "app/go.mod", &raw).unwrap();
    let evaluations = [left_of(&graph.name, content)];
    match crate::vet::apart(
        &repo,
        "app",
        &module,
        &crate::graph::Graphs::new("app", &evaluations),
    )
    .unwrap()
    {
        Ok(_) => Ok(()),
        Err(fallback) => Err(fallback.reason.to_string()),
    }
}

/// The go command's version, as a go.work writes it.
pub(super) fn go_version(written: &Written) -> String {
    go_host(written).0
}

/// Ask the same tool that will run the evaluations. GOHOSTOS and
/// GOHOSTARCH describe the worker even when a build targets another OS.
pub(super) fn go_host(written: &Written) -> (String, String) {
    let output = crate::programs::go_command(&written.kept, "go")
        .args(["env", "GOVERSION", "GOHOSTOS", "GOHOSTARCH"])
        .output()
        .unwrap();
    assert!(
        output.status.success(),
        "{}",
        String::from_utf8_lossy(&output.stderr)
    );
    let values = String::from_utf8(output.stdout).unwrap();
    let mut lines = values.lines();
    let version = lines.next().unwrap().trim_start_matches("go");
    let os = lines.next().unwrap();
    let arch = lines.next().unwrap();
    (version.to_owned(), format!("{os}/{arch}"))
}

/// A module keeps today's lint, and is still planned, wherever what is
/// vetted apart would not be what the go command vets, or is not built
/// here yet: each said by name, of the module as the go command lists
/// it. The control of each is the module admitted beside it (`FINDS`,
/// clean), whose lint is no more.
#[test]
fn a_module_keeps_its_lint_by_name_where_it_is_not_vetted_apart() {
    let written = written("admission", &[]);
    let go = go_version(&written);
    assert_eq!(admitted(&written, &[], &go), Ok(()));
    let assembly = "#include \"textflag.h\"\n\nTEXT ·f(SB),NOSPLIT,$0\n\tRET\n";
    let cases: Vec<(&str, Vec<(String, String)>)> = vec![
        (
            "not-go",
            vec![
                ("app/lib/f_amd64.s".into(), assembly.into()),
                ("app/lib/f.go".into(), "package lib\n\nfunc f()\n".into()),
            ],
        ),
        (
            "replaced",
            vec![
                (
                    "app/go.mod".into(),
                    "module example.com/v\n\ngo 1.24\n\nrequire example.com/p v1.0.0\n\nreplace example.com/p => ./p\n".into(),
                ),
                ("app/p/go.mod".into(), "module example.com/p\n\ngo 1.24\n".into()),
                ("app/p/p.go".into(), WRAPPER[0].1.into()),
            ],
        ),
        (
            "profile",
            vec![("app/default.pgo".into(), "not a profile\n".into())],
        ),
        (
            "go-version",
            vec![
                ("app/go.mod".into(), "module example.com/v\n\ngo 1.16\n".into()),
                (
                    "app/main.go".into(),
                    "package main\n\nimport \"example.com/v/lib\"\n\nfunc main() { println(lib.F()) }\n".into(),
                ),
            ],
        ),
        (
            "workspace",
            vec![(
                "go.work".into(),
                format!("go {go}\n\ntoolchain go{go}\n\nuse ./app\n"),
            )],
        ),
        (
            "incomplete",
            vec![(
                "app/lib/missing.go".into(),
                "package lib\n\nimport _ \"example.com/v/nowhere\"\n".into(),
            )],
        ),
        (
            "embeds",
            vec![
                (
                    "app/lib/embed.go".into(),
                    "package lib\n\nimport _ \"embed\"\n\n//go:embed lib.txt\nvar text string\n".into(),
                ),
                ("app/lib/lib.txt".into(), "text\n".into()),
            ],
        ),
        (
            "godebug",
            vec![(
                "app/lib/debugged.go".into(),
                "//go:debug panicnil=1\n\npackage lib\n".into(),
            )],
        ),
        (
            "imports-the-module",
            vec![
                ("go.work".into(), format!("go {go}\n\nuse (\n\t./app\n\t./b\n)\n")),
                (
                    "app/go.mod".into(),
                    "module example.com/v\n\ngo 1.24\n\nrequire example.com/b v0.0.0\n".into(),
                ),
                (
                    "app/main.go".into(),
                    "package main\n\nimport \"example.com/b\"\n\nfunc main() { println(b.G()) }\n".into(),
                ),
                ("b/go.mod".into(), "module example.com/b\n\ngo 1.24\n".into()),
                (
                    "b/b.go".into(),
                    "package b\n\nimport \"example.com/v/lib\"\n\nfunc G() string { return lib.F() }\n".into(),
                ),
            ],
        ),
    ];
    for (reason, files) in cases {
        eprintln!("the module whose fallback is {reason}");
        let changed = crate::programs::written(&format!("admission-{reason}"), &[]);
        copy_dir(&written.repository, &changed.repository);
        copy_dir(&written.kept.join("path"), &changed.kept.join("path"));
        for (path, content) in &files {
            let at = changed.repository.join(path);
            std::fs::create_dir_all(at.parent().unwrap()).unwrap();
            std::fs::write(at, content).unwrap();
        }
        assert_eq!(
            admitted(&changed, &[], &go),
            Err(reason.to_string()),
            "{reason}"
        );
        let (_, actions) = planned(&changed, &[]);
        let names: Vec<&str> = actions.iter().map(|a| a.name.as_str()).collect();
        assert!(names.contains(&"lint"), "{reason}: {names:?}");
        assert!(
            !names.iter().any(|n| n.starts_with("vet")),
            "{reason}: {names:?}"
        );
    }
    // What the go command is told otherwise than the actions built apart
    // repeat: a flag of the environment's. The control is the module
    // told nothing, admitted above.
    assert_eq!(
        admitted(&written, &[("GOFLAGS", "-ldflags=-X=main.mode=told")], &go),
        Err("told".to_string())
    );
    // A workspace of the repository the module is built under alike, for
    // the Go the repository pins, is admitted.
    let worked = crate::programs::written("admission-worked", &[]);
    copy_dir(&written.repository, &worked.repository);
    copy_dir(&written.kept.join("path"), &worked.kept.join("path"));
    std::fs::write(
        worked.repository.join("go.work"),
        format!("go {go}\n\nuse ./app\n"),
    )
    .unwrap();
    assert_eq!(admitted(&worked, &[], &go), Ok(()));
}

/// Copies every file beneath one directory to another.
fn copy_dir(from: &Path, to: &Path) {
    for (file, content) in left(from) {
        let at = to.join(file);
        std::fs::create_dir_all(at.parent().unwrap()).unwrap();
        std::fs::write(at, content).unwrap();
    }
}

pub(super) const TEST_ACTION_ID: &str =
    "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef";
