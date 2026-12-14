//! How a module is built as its checkout builds it (`crate::work`): what
//! it is handed and where, what it reads of the fetches, and what is
//! written for what no checkout builds. Each held to what the go command
//! says, where it is asked.

use crate::manifest::{Locked, Module};
use crate::work::{fetch_inputs, rebased, up_to, Listed, Of};
use frontseat_plugin::prelude::*;
use frontseat_plugin_test::TestPlugin;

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

/// What app's Plan says it requires, by path, version, line and whether
/// it is from outside; and the inputs of its compile.
fn planned(written: &frontseat_plugin_test::Written) -> (Vec<Said>, Vec<Input>) {
    let plugin = TestPlugin::new(crate::served());
    let context = plugin
        .context(Profile::Production)
        .tool("go", &crate::vet_tests::go_version(written));
    let (_, answer) = written.answered_with(&plugin, &context, "app", &[]);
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
/// The control: built alone, the go command lists leaf too (and then
/// refuses the go.mod as untidy, as a checkout's does), so it is handed
/// alike, and no go.work is given.
#[test]
fn a_module_is_handed_what_the_go_command_builds_it_with_where_its_directory_is() {
    let leaf = || Input::dependency(coordinate("example.org/leaf"), "{root}");
    let required =
        |path: &str, version: &str, line| (path.to_string(), version.to_string(), line, false);
    for go_work in [true, false] {
        let (requires, inputs) = planned(&untidy(go_work));
        assert_eq!(
            requires,
            [
                required("example.org/middle", "v0.0.0", 5),
                required("example.org/leaf", "", 9)
            ],
            "go.work {go_work}"
        );
        assert!(inputs.contains(&leaf()), "go.work {go_work}: {inputs:?}");
        assert!(inputs.contains(&Input::dependency(
            coordinate("example.org/middle"),
            "{root}"
        )));
        assert!(!inputs.contains(&Input::dependency(
            coordinate("example.org/unused"),
            "{root}"
        )));
        assert_eq!(inputs.contains(&Input::source("../go.work")), go_work);
        assert!(!inputs
            .iter()
            .any(|input| format!("{input:?}").contains(".frontseat/go")));
    }
}

fn coordinate(name: &str) -> Coordinate {
    Coordinate {
        ecosystem: "go".into(),
        name: name.into(),
    }
}

/// In a workspace, an action reads all of each fetch of a module the go
/// command builds, and only the go.mod and info of one it reads to
/// choose versions; built alone, or where the go command named nothing,
/// all of each.
#[test]
fn an_action_reads_all_of_what_it_builds_and_the_go_mod_of_what_it_chooses_by() {
    let locked = Locked::parse(
        "go.work.sum",
        "rsc.io/sampler v1.3.0 h1:A=\nrsc.io/sampler v1.3.0/go.mod h1:B=\nrsc.io/sampler v1.99.99 h1:C=\nx.com/r v1.0.0 h1:D=\n",
    )
    .unwrap();
    let listed = Listed {
        modules: vec![
            Of {
                path: "rsc.io/sampler".into(),
                version: "v1.99.99".into(),
                ..Of::default()
            },
            Of {
                path: "x.com/old".into(),
                version: "v0.1.0".into(),
                replace: Some(("x.com/r".into(), "v1.0.0".into())),
                ..Of::default()
            },
        ],
        goflags: String::new(),
    };
    let names = |inputs: Vec<Input>| -> Vec<String> {
        inputs.iter().map(|input| format!("{input:?}")).collect()
    };
    let read = names(fetch_inputs(&locked, Some(&listed)));
    assert!(read
        .iter()
        .any(|i| i.contains("fetch/rsc.io/sampler@v1.99.99")));
    assert!(read.iter().any(|i| i.contains("fetch/x.com/r@v1.0.0")));
    assert!(read
        .iter()
        .any(|i| i.contains("rsc.io/sampler/@v/v1.3.0.mod")));
    assert!(!read
        .iter()
        .any(|i| i.contains("fetch/rsc.io/sampler@v1.3.0")));
    assert!(!read.iter().any(|i| i.contains("v1.3.0.zip")));
    // The control: with nothing named, all of each.
    let whole = names(fetch_inputs(&locked, None));
    assert!(whole
        .iter()
        .any(|i| i.contains("fetch/rsc.io/sampler@v1.3.0")));
}

/// What a workspace may fetch is what any go.sum of the repository and
/// its go.work.sum lock, each once, and no module of the repository.
#[test]
fn a_workspace_fetches_what_any_of_its_sums_locks() {
    let plugin = TestPlugin::new(crate::served());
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
            &frontseat_plugin_test::TestHost::new(files),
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
            "fetch/b.com/y@v1.0.0/go.mod",
            "fetch/github.com/evanphx/json-patch@v5.9.11+incompatible",
        ]
    );
}

/// A go.work led from a module beneath it names what it named.
#[test]
fn a_go_work_led_from_a_module_names_what_it_named() {
    assert_eq!(up_to("a/b", ""), "../..");
    assert_eq!(up_to("a/b", "a"), "..");
    assert_eq!(up_to("a", "a"), ".");
    let raw = "go 1.21\n\nuse (\n\t.\n\t./x\n\t/abs/y\n)\nreplace a.com/m => ../m\nreplace a.com/n v1.0.0 => b.com/n v1.0.0\n";
    assert_eq!(
        rebased(raw, ".."),
        "go 1.21\n\nuse (\n\t..\n\t../x\n\t/abs/y\n)\nreplace a.com/m => ../../m\nreplace a.com/n v1.0.0 => b.com/n v1.0.0\n"
    );
    assert_eq!(rebased(raw, "."), raw);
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
    let _ = Module::parse("app/go.mod", "module a.com/x\n").unwrap();
}
