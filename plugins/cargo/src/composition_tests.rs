use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::Evaluation;
use frontseat_plugin::toml::Value;
use frontseat_plugin::wire::PlanResponse;
use frontseat_plugin_test::{Answer, Files, TestContext, TestHost, TestPlugin, Written};

/// The fixture workspace, which the conformance harness reads too
/// (testdata/valid): two packages, hello depending on greet by path,
/// greet on one locked crate through the workspace's dependencies.
fn valid() -> Files {
    Files::from_dir(concat!(env!("CARGO_MANIFEST_DIR"), "/testdata/valid"))
        .expect("the fixture is beside the plugin")
}

/// The fixture's lock, as cargo wrote it.
const LOCK: &str = include_str!(concat!(
    env!("CARGO_MANIFEST_DIR"),
    "/testdata/valid/Cargo.lock"
));

fn plugin() -> TestPlugin<impl Plugin> {
    TestPlugin::new(crate::served())
}

/// A context of a repository that pins these tools.
fn context(tools: &[(&str, &str)]) -> TestContext {
    tools.iter().fold(
        plugin().context(Profile::Development),
        |context, (name, version)| context.tool(name, version),
    )
}

/// What the plugin finds under a root, asked as the host asks it.
fn analyze(host: &TestHost, context: &TestContext, root: &str) -> Result<Analysis, Error> {
    plugin()
        .analyze(host, context, &[root])
        .result
        .map(|mut got| got.analyses.remove(0))
}

/// A repository written to disk, each evaluation run by the cargo the
/// test is given (`spec.frontseat.test.tools`), with a home of its own.
fn written(name: &str, files: &Files) -> Written {
    Written::of(&format!("cargo-{name}"), files).starting(|kept, program| {
        let mut command = std::process::Command::new(program);
        command
            .env("CARGO_HOME", kept.join("home"))
            .env_remove("CARGO_TARGET_DIR")
            .env_remove("CARGO_BUILD_BUILD_DIR");
        command
    })
}

/// A package planned as the host plans it: analyzed, its evaluations
/// run by cargo, and planned from what they printed; or the evaluation
/// that failed, with what cargo said.
fn asked(
    name: &str,
    files: &Files,
    context: &TestContext,
    root: &str,
) -> Result<(Project, Answer<PlanResponse>), String> {
    written(name, files).asked(&plugin(), context, root, &[])
}

/// A package's analysis, and what its Plan answered.
fn planned(
    name: &str,
    files: &Files,
    context: &TestContext,
    root: &str,
) -> (Project, PlanResponse) {
    let (project, answer) = asked(name, files, context, root).unwrap();
    (project, answer.answered())
}

/// The names of actions.
fn names(actions: &[Action]) -> Vec<&str> {
    actions.iter().map(|a| a.name.as_str()).collect()
}

/// Whether an action's command is given an argument.
fn argues(action: &Action, argument: &str) -> bool {
    action
        .command
        .as_ref()
        .is_some_and(|command| command.arguments.iter().any(|a| a == argument))
}

/// What a Plan says a package requires, by name and the line it is on.
fn required(plan: &PlanResponse) -> Vec<(&str, i32)> {
    plan.replaced()
        .expect("the Plan replaces what Analyze said")
        .requires
        .iter()
        .map(|r| {
            (
                r.coordinate.as_ref().unwrap().name.as_str(),
                r.origin.as_ref().unwrap().line,
            )
        })
        .collect()
}

/// What the plugin finds of hello in a repository of these files, with
/// rust pinned.
fn analyze_hello(files: Files) -> Result<Analysis, Error> {
    analyze(
        &TestHost::new(files),
        &context(&[("rust", "1.99.1")]),
        "hello",
    )
}

#[test]
fn a_package_is_a_project_requiring_what_it_depends_on_by_path() {
    let host = TestHost::new(valid());
    let repo = context(&[("rust", "1.99.1")]);
    assert_eq!(plugin().describe().name, "cargo");
    let got = analyze(&host, &repo, "hello").unwrap();
    assert_eq!(got.projects.len(), 1);
    let project = &got.projects[0];
    // What it requires is cargo's to say, once it is asked.
    assert!(project.requires.is_empty());
    let (_, plan) = planned("requiring", &valid(), &repo, "hello");
    assert_eq!(
        (
            project.name.as_str(),
            project.kind.as_str(),
            project.manifest.as_str()
        ),
        ("hello", "cargo-package", "hello/Cargo.toml")
    );
    assert_eq!(
        project.provides[0].coordinate.as_ref().unwrap().name,
        "hello"
    );
    assert_eq!(required(&plan), [("greet", 7)]);
    let interface = plan.replaced().unwrap();
    assert_eq!(
        interface.requires[0].origin.as_ref().unwrap().path,
        "hello/Cargo.toml"
    );
    // At the version its lock holds it at.
    assert_eq!(interface.requires[0].version, "0.1.0");
    assert_eq!(
        interface.provides[0].coordinate.as_ref().unwrap().name,
        "hello"
    );
    // Built in place: nothing is written for it.
    assert!(project.workspace_files.is_empty() && !project.always_arranged);
    assert_eq!(
        names(&project.actions),
        ["fetch/cfg-if@1.0.0", "fetch/itoa@1.0.18", "evaluate"]
    );
    // cargo is asked of the package's workspace, its members alone, given
    // the whole repository and kept by what it was seen to read of it.
    let evaluate = &project.actions[2];
    assert!(evaluate.as_evaluation().is_some());
    assert_eq!(
        evaluate.inputs,
        [
            Input::repository_discovery(
                Vec::new(),
                [
                    "**",
                    "!**/*.toml",
                    "!**/.cargo/config",
                    "!**/Cargo.lock",
                    "!**/mise.lock",
                    "!**/rust-toolchain"
                ]
                .map(String::from)
                .to_vec()
            ),
            Input::source(".cargo/config.toml"),
            Input::source(".cargo/config")
        ]
    );
    assert_eq!(evaluate.tools, ["rust"]);
    assert_eq!(
        evaluate.command.as_ref().unwrap().arguments,
        [
            "cargo",
            "metadata",
            "--no-deps",
            "--offline",
            "--format-version",
            "1"
        ]
    );
    assert_eq!(names(&plan.actions), ["compile", "test", "lint", "format"]);
    // Each crate of the lock the package depends on is a shared fetch of
    // its own: it downloads the crate's archive by the lock's checksum,
    // unpacks it into cargo's home, and writes the checksum file cargo's
    // directory source reads beside it, with the configuration that
    // points cargo there; it runs no tool and reads no source.
    let itoa = &project.actions[1];
    assert!(itoa.as_shared_fetch().is_some() && itoa.command.is_none() && itoa.tools.is_empty());
    assert!(itoa.inputs.is_empty());
    assert_eq!(itoa.as_shared_fetch().unwrap().downloads.len(), 1);
    assert_eq!(
        (
            itoa.as_shared_fetch().unwrap().downloads[0].url.as_str(),
            itoa.as_shared_fetch().unwrap().downloads[0].sha256.as_str(),
            itoa.as_shared_fetch().unwrap().downloads[0].into.as_str()
        ),
        (
            "https://static.crates.io/crates/itoa/1.0.18/download",
            "8f42a60cbdf9a97f5d2305f08a87dc4e09308d1276d28c869c684d7777685682",
            "~/.cargo/vendor/"
        )
    );
    let files: Vec<(&str, &str)> = itoa
        .files
        .iter()
        .map(|f| (f.path.as_str(), std::str::from_utf8(&f.content).unwrap()))
        .collect();
    assert_eq!(
        files,
        [
            (
                "~/.cargo/vendor/itoa-1.0.18/.cargo-checksum.json",
                "{\"files\":{},\"package\":\"8f42a60cbdf9a97f5d2305f08a87dc4e09308d1276d28c869c684d7777685682\"}"
            ),
            (
                "~/.cargo/config.toml",
                "[source.crates-io]\nreplace-with = \"vendored\"\n\n[source.vendored]\ndirectory = \".cargo/vendor\"\n"
            ),
        ]
    );
    let outputs: Vec<&str> = itoa.outputs.iter().map(|o| o.path.as_str()).collect();
    assert_eq!(
        outputs,
        ["~/.cargo/vendor/itoa-1.0.18/", "~/.cargo/config.toml"]
    );
    // Each action that runs cargo is given the whole repository, and is
    // kept by what it was seen to read of it.
    for action in &plan.actions {
        assert!(
            action.inputs.contains(&Input::dependencies("{root}"))
                && action.inputs.contains(&Input::whole_repository()),
            "{}",
            action.name
        );
        assert_eq!(action.inputs[0], Input::set("package"));
        assert_eq!(action.tools, vec!["rust".to_string()]);
        // Nothing names the proxy's registry: the crates are in the home.
        assert!(
            !action
                .command
                .as_ref()
                .unwrap()
                .arguments
                .iter()
                .any(|a| a == "--config"),
            "{}",
            action.name
        );
    }
    let format = plan.actions.iter().find(|a| a.name == "format").unwrap();
    assert!(
        format.as_check().is_some()
            && format.as_check().unwrap().fix.is_some()
            && format.as_check().unwrap().rewrites == ["**/*.rs"]
            && format.inputs
                == [
                    Input::set("package"),
                    Input::dependencies("{root}"),
                    Input::whole_repository()
                ]
    );
    let compile = plan.actions.iter().find(|a| a.name == "compile").unwrap();
    assert!(
        argues(compile, "--offline")
            && compile.inputs
                == [
                    Input::set("package"),
                    Input::output("fetch/cfg-if@1.0.0"),
                    Input::output("fetch/itoa@1.0.18"),
                    Input::dependencies("{root}"),
                    Input::whole_repository()
                ]
    );
    assert_eq!(
        project.input_sets[0].inputs,
        [
            Input::source("**"),
            Input::source(".cargo/config.toml"),
            Input::source(".cargo/config"),
            Input::source("!target/**")
        ]
    );
    // greet inherits itoa from the workspace, a version: nothing of the repository.
    let (_, greet) = planned("requiring-greet", &valid(), &repo, "greet");
    assert!(required(&greet).is_empty());
    // The root is a workspace alone: no project.
    assert!(analyze(&host, &repo, "").unwrap().projects.is_empty());
}

/// A crate from a git repository or another registry is one only cargo
/// can fetch: the package keeps one fetch of its whole lock, by cargo,
/// through the proxy's registry, which every action of it then names.
#[test]
fn a_lock_with_a_crate_cargo_alone_can_fetch_is_fetched_whole() {
    let files = valid().with("Cargo.lock", from_git());
    let host = TestHost::new(files.clone());
    let repo = context(&[("rust", "1.99.1")]);
    let got = analyze(&host, &repo, "hello").unwrap();
    assert_eq!(names(&got.projects[0].actions), ["fetch", "evaluate"]);
    let (_, plan) = planned("whole", &files, &repo, "hello");
    assert_eq!(names(&plan.actions), ["compile", "test", "lint", "format"]);
    let fetch = &got.projects[0].actions[0];
    assert!(fetch.is_fetch());
    assert_eq!(fetch.tools, ["rust"]);
    assert_eq!(
        fetch.command.as_ref().unwrap().arguments,
        [
            "cargo",
            "fetch",
            "--locked",
            "--config",
            "source.crates-io.replace-with=\"frontseat\""
        ]
    );
    let compile = &plan.actions[0];
    assert_eq!(
        compile.inputs,
        [
            Input::set("package"),
            Input::output("fetch"),
            Input::dependencies("{root}")
        ]
    );
    assert!(argues(compile, "--config"));
    // greet depends on itoa alone, from crates.io: its crates are fetched
    // one by one all the same.
    let greet = analyze(&host, &repo, "greet").unwrap();
    assert_eq!(greet.projects[0].actions[0].name, "fetch/itoa@1.0.18");
}

#[test]
fn production_compiles_in_release() {
    let production = plugin().context(Profile::Production).tool("rust", "1.99.1");
    let (_, plan) = planned("production", &valid(), &production, "hello");
    let compile = plan.actions.iter().find(|a| a.name == "compile").unwrap();
    assert!(argues(compile, "--release"));
    let resources = compile.resources.as_ref().unwrap();
    assert_eq!(resources.cpu, 4);
    assert_eq!(
        compile.command.as_ref().unwrap().environment["CARGO_BUILD_JOBS"],
        resources.cpu.to_string()
    );
    assert_eq!(
        compile.command.as_ref().unwrap().environment["CARGO_BUILD_DEP_INFO_BASEDIR"],
        "../"
    );
    assert_eq!(compile.depfiles.len(), 1);
    assert_eq!(compile.depfiles[0].file, ".frontseat-cargo/release/hello.d");
    assert_eq!(compile.depfiles[0].target, ".frontseat-cargo/release/hello");
    let binaries = plan
        .actions
        .iter()
        .find(|a| a.name == "package/native")
        .unwrap();
    assert!(binaries.is_package());
    assert_eq!(binaries.inputs, [Input::output("compile")]);
    assert_eq!(
        binaries.outputs,
        [Output::required(".frontseat-cargo/ship/hello")]
    );
    let (_, library) = planned("production-library", &valid(), &production, "greet");
    assert!(!library.actions.iter().any(Action::is_package));
    let lib = library
        .actions
        .iter()
        .find(|a| a.name == "compile")
        .unwrap();
    assert_eq!(lib.depfiles[0].file, ".frontseat-cargo/release/libgreet.d");
    assert_eq!(
        lib.depfiles[0].target,
        ".frontseat-cargo/release/libgreet.rlib"
    );
}

/// The fixture's lock with cfg-if from a git repository: a crate cargo
/// alone can fetch, which hello locks and greet does not.
fn from_git() -> String {
    LOCK.replace(
        "source = \"registry+https://github.com/rust-lang/crates.io-index\"\nchecksum = \"baf1de4339761588bc0619e3cbc0120ee582ebb74b53b4efbf79117bd2da40fd\"",
        "source = \"git+https://github.com/rust-lang/cfg-if?rev=abc#abc\"",
    )
}

/// A package of a workspace whose lock holds crates of crates.io alone
/// is built by cargo in the workspace as it is: nothing is written, and
/// it fetches every crate the lock holds, which cargo reads to resolve
/// the workspace whole, though greet depends on itoa alone. The
/// control: where the lock holds a crate cargo alone can fetch, greet is
/// written a workspace and a lock of its own.
#[test]
fn a_package_of_a_workspace_locked_from_crates_io_is_built_in_place() {
    let host = TestHost::new(valid());
    let repo = context(&[("rust", "1.99.1")]);
    let greet = analyze(&host, &repo, "greet").unwrap();
    assert_eq!(
        names(&greet.projects[0].actions),
        ["fetch/cfg-if@1.0.0", "fetch/itoa@1.0.18", "evaluate"]
    );
    let (_, plan) = planned("in-place", &valid(), &repo, "greet");
    let compile = &plan.actions[0];
    assert!(compile.inputs.contains(&Input::whole_repository()));
    assert_eq!(
        compile.inputs,
        [
            Input::set("package"),
            Input::output("fetch/cfg-if@1.0.0"),
            Input::output("fetch/itoa@1.0.18"),
            Input::dependencies("{root}"),
            Input::whole_repository()
        ]
    );
    // cargo chooses the package by where it runs, its own directory.
    assert_eq!(
        compile.command.as_ref().unwrap().arguments,
        ["cargo", "build", "--locked", "--offline"]
    );
    // What cargo builds is kept beneath a directory no listing takes, and
    // never in a target directory the repository may hold.
    assert_eq!(
        compile.command.as_ref().unwrap().environment["CARGO_TARGET_DIR"],
        ".frontseat-cargo"
    );
    assert!(plugin()
        .arrange(&host, &repo, "greet", &[], &[])
        .answered()
        .files
        .is_empty());
    let narrowed = TestHost::new(valid().with("Cargo.lock", from_git()));
    let (_, narrowed_plan) = planned(
        "in-place-narrowed",
        &valid().with("Cargo.lock", from_git()),
        &repo,
        "greet",
    );
    assert_eq!(
        plugin()
            .arrange(&narrowed, &repo, "greet", &[], &[])
            .answered()
            .files
            .len(),
        2
    );
    let greet = analyze(&narrowed, &repo, "greet").unwrap();
    assert!(greet.projects[0].always_arranged);
    assert!(narrowed_plan
        .actions
        .iter()
        .all(|a| !a.inputs.contains(&Input::whole_repository())));
}

#[test]
fn the_workspace_manifest_is_narrowed_to_the_packages_present() {
    let host = TestHost::new(valid().with("Cargo.lock", from_git()));
    let repo = context(&[("rust", "1.99.1")]);
    let handed = [Handoff {
        coordinate: Some(Coordinate {
            ecosystem: "cargo".into(),
            name: "greet".into(),
        }),
        into: "../greet".into(),
    }];
    let files = plugin()
        .arrange(&host, &repo, "hello", &["compile"], &handed)
        .answered()
        .files;
    assert_eq!(files.len(), 2);
    assert_eq!(
        (files[0].path.as_str(), files[1].path.as_str()),
        ("Cargo.toml", "Cargo.lock")
    );
    // Both packages present: the lock is the whole lock, as cargo wrote it.
    assert_eq!(
        String::from_utf8(files[1].content.clone()).unwrap(),
        from_git()
    );
    let content = String::from_utf8(files[0].content.clone()).unwrap();
    let table: frontseat_plugin::repository::TomlTable = content.parse().unwrap();
    let workspace = table["workspace"].as_table().unwrap();
    let members: Vec<&str> = workspace["members"]
        .as_array()
        .unwrap()
        .iter()
        .map(|v| v.as_str().unwrap())
        .collect();
    assert_eq!(members, ["greet", "hello"]);
    assert_eq!(
        workspace["package"]["edition"],
        Value::String("2021".into())
    );
    assert_eq!(workspace["dependencies"]["itoa"], Value::String("1".into()));
    assert!(workspace.get("exclude").is_none());
    // Alone, a package's manifest names only it, and its lock holds it
    // and what it depends on: hello is gone, itoa stays with greet.
    let alone = plugin()
        .arrange(&host, &repo, "greet", &[], &[])
        .answered()
        .files;
    let table: frontseat_plugin::repository::TomlTable =
        String::from_utf8(alone[0].content.clone())
            .unwrap()
            .parse()
            .unwrap();
    assert_eq!(table["workspace"]["members"].as_array().unwrap().len(), 1);
    let lock = String::from_utf8(alone[1].content.clone()).unwrap();
    assert!(
        lock.contains("name = \"greet\"")
            && lock.contains("name = \"itoa\"")
            && !lock.contains("name = \"hello\""),
        "{lock}"
    );
    assert!(
        lock.starts_with("# This file is automatically @generated by Cargo.\n")
            && lock
                .ends_with("8f42a60cbdf9a97f5d2305f08a87dc4e09308d1276d28c869c684d7777685682\"\n"),
        "{lock}"
    );
}

#[test]
fn a_repository_pinning_no_rust_is_refused_at_arrange() {
    let host = TestHost::new(valid());
    let err = plugin()
        .arrange(&host, &context(&[]), "hello", &[], &[])
        .refused("unpinned-tool");
    assert_eq!(err.path, "hello/Cargo.toml");
}

#[test]
fn findings_are_read_from_what_clippy_and_rustfmt_print() {
    let host = TestHost::new(valid());
    let repo = context(&[("rust", "1.99.1")]);
    let plugin = plugin();
    let lint = plugin
        .report(&host, &repo, "hello", "lint", &Printed::new(101, Vec::new(), b"    Checking hello v0.1.0\nhello/src/main.rs:2:9: warning: unused variable: `x`\nwarning: `hello` (bin \"hello\") generated 1 warning\nerror: could not compile `hello` (bin \"hello\") due to 1 previous error; 1 warning emitted\n".to_vec()))
        .answered()
        .diagnostics;
    assert_eq!(lint.len(), 1);
    assert_eq!(
        (lint[0].rule_id.as_str(), lint[0].message.as_str()),
        ("cargo/clippy", "unused variable: `x`")
    );
    let at = lint[0].source_location.as_ref().unwrap();
    assert_eq!((at.path.as_str(), at.line), ("hello/src/main.rs", 2));
    let format = plugin
        .report(&host, &repo, "hello", "format", &Printed::new(1, b"Diff in /work/repo/hello/src/main.rs:1:\n-fn main(){}\n+fn main() {}\nDiff in /work/repo/hello/src/main.rs:4:\n-x\n+y\n".to_vec(), Vec::new()))
        .answered()
        .diagnostics;
    assert_eq!(format.len(), 1);
    assert_eq!(
        (
            format[0].rule_id.as_str(),
            format[0].source_location.as_ref().unwrap().path.as_str()
        ),
        ("cargo/format", "hello/src/main.rs")
    );
}

#[test]
fn a_malformed_manifest_is_refused_with_its_line() {
    let files = valid().with("hello/Cargo.toml", "[package\nname = \"hello\"\n");
    let err = analyze_hello(files).unwrap_err();
    assert_eq!(
        (err.reason.as_str(), err.path.as_str()),
        ("invalid-toml", "hello/Cargo.toml")
    );
    assert!(err.line >= 1, "{err:?}");
}

#[test]
fn a_package_without_a_lock_is_refused() {
    let files = valid().without("Cargo.lock");
    assert_eq!(analyze_hello(files).unwrap_err().reason, "missing-lock");
}

/// The fixture's workspace manifest, with `members` and whatever else of
/// `[workspace]` is given in place of its own members.
fn workspace(table: &str) -> String {
    format!(
        "[workspace]\nresolver = \"2\"\n{table}\n[workspace.package]\nedition = \"2021\"\nversion = \"0.1.0\"\n[workspace.dependencies]\nitoa = \"1\"\n"
    )
}

/// Whether a package is a member of the workspace above it is cargo's to
/// say: one the workspace neither has nor excludes is refused by cargo
/// when it is asked, in its own words, which say how to exclude it.
#[test]
fn a_package_beneath_a_workspace_that_is_no_member_is_refused_by_cargo() {
    let files = valid().with("Cargo.toml", workspace("members = [\"greet\"]"));
    let failed = asked(
        "no-member",
        &files,
        &context(&[("rust", "1.99.1")]),
        "hello",
    )
    .expect_err("cargo refuses a package that is no member");
    assert!(failed.contains("workspace.exclude"), "{failed}");
}

/// A package another member depends on by path, beneath the workspace's
/// root, is a member as cargo has it, though `members` does not name it
/// (`Workspace::find_path_deps`): it is planned in the workspace, from
/// its lock. The control: one no member depends on is refused by cargo.
#[test]
fn a_package_a_member_depends_on_by_path_is_a_member_as_cargo_has_it() {
    let files = valid().with("Cargo.toml", workspace("members = [\"hello\"]"));
    let repo = context(&[("rust", "1.99.1")]);
    let (project, plan) = planned("path-member", &files, &repo, "greet");
    assert_eq!(project.name, "greet");
    assert_eq!(
        names(&plan.actions),
        [
            "compile",
            "test",
            "lint",
            "format",
            "compile-dependencies/native",
            "evaluate/resolved"
        ]
    );
    // Built in its workspace, from its lock, as a member is.
    assert!(plan
        .actions
        .iter()
        .filter(|a| a.as_evaluation().is_none())
        .all(|a| a.inputs.contains(&Input::whole_repository())));
    let alone = files.with(
        "hello/Cargo.toml",
        "[package]\nname = \"hello\"\nedition.workspace = true\nversion.workspace = true\n\n[dependencies]\ncfg-if = \"1\"\n",
    );
    let failed = asked("path-member-control", &alone, &repo, "greet")
        .expect_err("cargo refuses a package that is no member");
    assert!(failed.contains("workspace.exclude"), "{failed}");
}

/// A package the workspace excludes is no member of it, and is the root
/// of its own where no workspace above it has it, as cargo has it: it is
/// built alone, from a lock of its own.
#[test]
fn a_package_the_workspace_excludes_is_built_as_a_package_of_its_own() {
    for exclude in ["hello", "hello/"] {
        let files = valid()
            .with(
                "Cargo.toml",
                workspace(&format!("members = [\"greet\"]\nexclude = [\"{exclude}\"]")),
            )
            .with(
                "hello/Cargo.toml",
                "[package]\nname = \"hello\"\nversion = \"0.1.0\"\nedition = \"2021\"\n",
            )
            .with(
                "hello/Cargo.lock",
                "version = 4\n\n[[package]]\nname = \"hello\"\nversion = \"0.1.0\"\n",
            );
        let (project, plan) = planned(
            &format!("excluded-{}", exclude.len()),
            &files,
            &context(&[("rust", "1.99.1")]),
            "hello",
        );
        assert_eq!(project.name, "hello", "{exclude}");
        // Its own root: no workspace manifest is written for it.
        assert!(!project.always_arranged, "{exclude}");
        assert!(project.workspace_files.is_empty(), "{exclude}");
        assert!(required(&plan).is_empty(), "{exclude}");
    }
}

/// A package the nearest workspace above it excludes is looked for
/// further up, as cargo looks (`WorkspaceConfig::get_ws_root`): where a
/// workspace there has it, it is that one's member, and is fetched from
/// that one's lock. The control: excluded by the one above it too, it is
/// a package of its own, from its own lock.
#[test]
fn a_package_its_nearest_workspace_excludes_is_a_member_of_one_above_as_cargo_has_it() {
    let files = valid()
        .with(
            "Cargo.toml",
            workspace("members = [\"greet\", \"hello\", \"inner/solo\"]"),
        )
        .with("inner/Cargo.toml", "[workspace]\nexclude = [\"solo\"]\n")
        .with(
            "inner/solo/Cargo.toml",
            "[package]\nname = \"solo\"\nversion = \"0.1.0\"\nedition = \"2021\"\n",
        )
        .with("inner/solo/src/lib.rs", "")
        .with(
            "inner/solo/Cargo.lock",
            "version = 4\n\n[[package]]\nname = \"solo\"\nversion = \"0.1.0\"\n",
        );
    let repo = context(&[("rust", "1.99.1")]);
    let lock = LOCK.replace(
        "[[package]]\nname = \"itoa\"",
        "[[package]]\nname = \"solo\"\nversion = \"0.1.0\"\n\n[[package]]\nname = \"itoa\"",
    );
    let (project, plan) = planned(
        "above",
        &files.clone().with("Cargo.lock", lock),
        &repo,
        "inner/solo",
    );
    // A member of the root's workspace: fetched from its lock, which
    // holds crates of crates.io alone, and built there in place.
    assert_eq!(
        names(&project.actions),
        ["fetch/cfg-if@1.0.0", "fetch/itoa@1.0.18", "evaluate"]
    );
    assert!(plan.actions[0].inputs.contains(&Input::whole_repository()));
    let alone = files.with(
        "Cargo.toml",
        workspace("members = [\"greet\", \"hello\"]\nexclude = [\"inner\"]"),
    );
    let (project, _) = planned("above-control", &alone, &repo, "inner/solo");
    assert_eq!(names(&project.actions), ["evaluate"]);
}

/// An entry of `exclude` is joined to its root as written, as cargo
/// joins it (`WorkspaceRootConfig::is_excluded`): a `.` part is no part,
/// and a `..` part is not resolved, so an entry that climbs holds
/// nothing. The package such an entry names is no member of the root
/// above, and cargo, asked, refuses it as no member of its own.
#[test]
fn an_exclusion_is_joined_to_its_root_as_cargo_joins_it() {
    let files = |exclude: &str| {
        valid()
            .with(
                "Cargo.toml",
                workspace("members = [\"greet\", \"hello\", \"inner/solo\"]"),
            )
            .with(
                "inner/Cargo.toml",
                format!("[workspace]\nexclude = [\"{exclude}\"]\n"),
            )
            .with(
                "inner/solo/Cargo.toml",
                "[package]\nname = \"solo\"\nversion = \"0.1.0\"\nedition = \"2021\"\n",
            )
            .with("inner/solo/src/lib.rs", "")
            .with("inner/Cargo.lock", "version = 4\n")
    };
    let repo = context(&[("rust", "1.99.1")]);
    let climbing = files("../inner/solo");
    let analysis = analyze(&TestHost::new(climbing.clone()), &repo, "inner/solo").unwrap();
    // Not excluded: inner's, whose lock fetches nothing.
    assert_eq!(names(&analysis.projects[0].actions), ["evaluate"]);
    let failed = asked("climbing", &climbing, &repo, "inner/solo")
        .expect_err("cargo refuses a package that is no member");
    assert!(failed.contains("workspace.exclude"), "{failed}");
    // The control: written plainly, it is excluded, and a member of the
    // root's workspace, fetched from its lock.
    let plain = analyze(&TestHost::new(files("./solo/")), &repo, "inner/solo").unwrap();
    assert_eq!(
        names(&plain.projects[0].actions),
        ["fetch/cfg-if@1.0.0", "fetch/itoa@1.0.18", "evaluate"]
    );
}

/// A package a member depends on by path that the workspace excludes is
/// one cargo does not read when it says what the workspace's members are
/// (`--no-deps`), so it is asked of that package too, by a further
/// evaluation, before the member is planned to require it. The control:
/// a member depended on by path is read by the first.
#[test]
fn a_package_depended_on_by_path_that_the_workspace_excludes_is_read_by_cargo() {
    let files = valid()
        .with(
            "Cargo.toml",
            workspace("members = [\"hello\"]\nexclude = [\"greet\"]"),
        )
        .with(
            "greet/Cargo.toml",
            "[package]\nname = \"greet\"\nversion = \"0.1.0\"\nedition = \"2021\"\n",
        );
    let repo = context(&[("rust", "1.99.1")]);
    let (_, plan) = planned("excluded-dependency", &files, &repo, "hello");
    assert_eq!(required(&plan), [("greet", 7)]);
    let further = plan
        .actions
        .iter()
        .find(|a| a.name == "evaluate/path/greet")
        .expect("a further evaluation of what cargo did not read");
    assert_eq!(
        further.command.as_ref().unwrap().arguments,
        [
            "cargo",
            "metadata",
            "--no-deps",
            "--offline",
            "--format-version",
            "1",
            "--manifest-path",
            "../greet/Cargo.toml"
        ]
    );
    let (_, member) = planned("excluded-dependency-control", &valid(), &repo, "hello");
    assert!(member.actions.iter().all(|a| a.as_evaluation().is_none()));
}

/// A package that is also the root of a workspace with members, as
/// cargo says them, is refused by name. The control: a package at its
/// workspace's root with no other member is built.
#[test]
fn a_package_at_the_root_of_a_workspace_with_members_is_refused_by_name() {
    let top = "[package]\nname = \"top\"\nversion = \"0.1.0\"\nedition = \"2021\"\n\n[workspace]\n";
    let files = Files::new()
        .with(
            "Cargo.toml",
            format!("{top}\n[dependencies]\nbelow = {{ path = \"below\" }}\n"),
        )
        .with("src/lib.rs", "")
        .with(
            "below/Cargo.toml",
            "[package]\nname = \"below\"\nversion = \"0.1.0\"\nedition = \"2021\"\n",
        )
        .with("below/src/lib.rs", "")
        .with(
            "Cargo.lock",
            "version = 4\n\n[[package]]\nname = \"below\"\nversion = \"0.1.0\"\n\n[[package]]\nname = \"top\"\nversion = \"0.1.0\"\ndependencies = [\n \"below\",\n]\n",
        );
    let repo = context(&[("rust", "1.99.1")]);
    // below is a member only as a path dependency beneath the root.
    let (_, answer) = asked("root-package", &files, &repo, "").unwrap();
    assert_eq!(
        answer
            .refused("package-at-a-workspace-root-not-served")
            .path,
        "Cargo.toml"
    );
    let alone = Files::new()
        .with("Cargo.toml", top)
        .with("src/lib.rs", "")
        .with(
            "Cargo.lock",
            "version = 4\n\n[[package]]\nname = \"top\"\nversion = \"0.1.0\"\n",
        );
    let (_, plan) = planned("root-package-control", &alone, &repo, "");
    assert_eq!(names(&plan.actions), ["compile", "test", "lint", "format"]);
}

/// What an evaluation of hello left, written as given, for a Plan asked
/// of it in the fixture: the host, the context, and where the fixture is
/// as cargo names it.
fn told(name: &str) -> (Written, TestHost, TestContext, String) {
    let written = written(name, &valid());
    let context = written.context(context(&[("rust", "1.99.1")]));
    let host = written.host();
    let at = written.root.to_str().unwrap().to_string();
    (written, host, context, at)
}

/// hello's evaluation, leaving what is given.
fn left(content: String) -> [Evaluation; 1] {
    [Evaluation {
        root: "hello".into(),
        action: "evaluate".into(),
        sha256: "0".repeat(64),
        size: content.len() as u64,
        content: content.into_bytes(),
        path: String::new(),
    }]
}

/// What cargo prints of hello alone, at `at`, its workspace's root at
/// `workspace`, depending on what is given.
fn hello_said(at: &str, workspace: &str, dependencies: &str) -> String {
    format!(
        "{{\"packages\":[{{\"id\":\"hello\",\"name\":\"hello\",\"manifest_path\":\"{at}/hello/Cargo.toml\",\"dependencies\":[{dependencies}],\"targets\":[]}}],\"workspace_members\":[\"hello\"],\"workspace_root\":\"{workspace}\"}}"
    )
}

#[test]
fn cargo_paths_are_relative_to_each_dynamic_worker_root() {
    let (_written, host, context, _) = told("dynamic");
    let context = context.root("");
    for at in ["/worker/one", "/worker/two/hello"] {
        let plan = |path: &str| {
            let dependency = format!(r#"{{"name":"greet","path":"{path}"}}"#);
            plugin().plan(
                &host,
                &context,
                "hello",
                &left(hello_said(at, at, &dependency)),
            )
        };
        let accepted = plan(&format!("{at}/greet")).answered();
        assert!(host.reads().iter().any(|read| matches!(read,frontseat_plugin_test::Read::File{path,found:true} if path=="greet/Cargo.toml")));
        assert_eq!(names(&accepted.actions), ["evaluate/path/greet"]);
        for outside in [format!("{at}-other/greet"), format!("{at}/../greet")] {
            plan(&outside).refused("dependency-outside-repository");
        }
    }
}

#[test]
fn dynamic_metadata_requires_an_unambiguous_manifest_at_the_package_path() {
    let (_written, host, context, _) = told("dynamic-manifest");
    let context = context.root("");
    let valid = hello_said("/worker/project", "/worker/project", "");
    let mut duplicate: serde_json::Value = serde_json::from_str(&valid).unwrap();
    let member = duplicate["packages"][0].clone();
    duplicate["packages"].as_array_mut().unwrap().push(member);
    let secondary = |path: &str| {
        let mut value: serde_json::Value = serde_json::from_str(&valid).unwrap();
        let mut other = value["packages"][0].clone();
        other["id"] = "other".into();
        other["name"] = "other".into();
        other["manifest_path"] = format!("/worker/project/{path}").into();
        value["packages"].as_array_mut().unwrap().push(other);
        value["workspace_members"]
            .as_array_mut()
            .unwrap()
            .push("other".into());
        value.to_string()
    };
    for content in [
        duplicate.to_string(),
        secondary("hello/Cargo.toml"),
        secondary("otherCargo.toml"),
        secondary("greet/Cargo.toml").replace(r#"["hello","other"]"#, r#"["hello"]"#),
        secondary("bad\0path/Cargo.toml"),
        valid.replace("[\"hello\"]", "[]"),
        valid.replace(r#"["hello"]"#, r#"["hello","hello"]"#),
        valid.replace("/hello/", "/other-hello/"),
        valid.replace("/worker/", "relative/"),
        valid.replace("/worker/", "/worker/./"),
        valid.replace("\"name\":\"hello\"", "\"name\":\"other\""),
    ] {
        plugin()
            .plan(&host, &context, "hello", &left(content))
            .refused("unread-evaluation");
    }
    plugin()
        .plan(&host, &context, "hello", &left(valid))
        .answered();
}

/// The lock a package's crates are fetched from is that of the workspace
/// cargo says it is in, or it is not built: a Plan told by cargo of
/// another root than the one it was fetched from is refused by name. The
/// control: cargo said the root it was fetched from.
#[test]
fn a_package_whose_workspace_cargo_puts_elsewhere_is_refused_by_name() {
    let (_written, host, context, at) = told("elsewhere");
    let refused = plugin()
        .plan(
            &host,
            &context,
            "hello",
            &left(hello_said(&at, &format!("{at}/hello"), "")),
        )
        .refused("workspace-unlike-cargo");
    assert_eq!(refused.path, "hello/Cargo.toml");
    let _ = plugin()
        .plan(&host, &context, "hello", &left(hello_said(&at, &at, "")))
        .answered();
}

/// What an evaluation left that is not as cargo writes it is refused by
/// name, at the package's manifest. The control: what cargo writes.
#[test]
fn an_evaluation_that_is_not_as_cargo_writes_it_is_refused_by_name() {
    let (_written, host, context, at) = told("unread");
    for content in [
        "not json".to_string(),
        hello_said("/elsewhere", &at, ""),
        hello_said(&at, "/elsewhere", ""),
    ] {
        let refused = plugin()
            .plan(&host, &context, "hello", &left(content.clone()))
            .refused("unread-evaluation");
        assert_eq!(refused.path, "hello/Cargo.toml", "{content}");
    }
    let _ = plugin()
        .plan(&host, &context, "hello", &left(hello_said(&at, &at, "")))
        .answered();
}

/// A package that depends by path on one outside the repository is
/// refused by name, the path at fault: no action is given what is there.
/// The control: the same dependency within the repository is asked of
/// cargo.
#[test]
fn a_dependency_by_path_outside_the_repository_is_refused_by_name() {
    let (_written, host, context, at) = told("outside");
    let dependency =
        |path: &str| format!("{{\"name\":\"greet\",\"rename\":null,\"path\":\"{path}\"}}");
    let refused = plugin()
        .plan(
            &host,
            &context,
            "hello",
            &left(hello_said(&at, &at, &dependency("/elsewhere/greet"))),
        )
        .refused("dependency-outside-repository");
    assert_eq!(refused.path, "hello/Cargo.toml");
    assert!(
        refused.help.contains("within its repository"),
        "{refused:?}"
    );
    let plan = plugin()
        .plan(
            &host,
            &context,
            "hello",
            &left(hello_said(&at, &at, &dependency(&format!("{at}/greet")))),
        )
        .answered();
    // cargo is asked of it, as of any package depended on by path that is
    // no member.
    assert_eq!(names(&plan.actions), ["evaluate/path/greet"]);
}

/// Packages that each stand alone, one depending on the other by path,
/// are in no workspace, so cargo, asked of the first, never reads the
/// other's manifest: the other is asked of cargo by a further
/// evaluation before the first is planned to require it. The control: in
/// a workspace that has both, the first's evaluation reads it.
#[test]
fn a_package_depended_on_by_path_from_no_workspace_is_read_by_cargo() {
    let files = Files::new()
        .with(
            "hello/Cargo.toml",
            "[package]\nname = \"hello\"\nversion = \"0.1.0\"\nedition = \"2021\"\n\n[dependencies]\ngreet = { path = \"../greet\" }\n",
        )
        .with("hello/src/main.rs", "fn main() {}\n")
        .with(
            "hello/Cargo.lock",
            "version = 4\n\n[[package]]\nname = \"greet\"\nversion = \"0.1.0\"\n\n[[package]]\nname = \"hello\"\nversion = \"0.1.0\"\ndependencies = [\n \"greet\",\n]\n",
        )
        .with(
            "greet/Cargo.toml",
            "[package]\nname = \"greet\"\nversion = \"0.1.0\"\nedition = \"2021\"\n",
        )
        .with("greet/src/lib.rs", "")
        .with(
            "greet/Cargo.lock",
            "version = 4\n\n[[package]]\nname = \"greet\"\nversion = \"0.1.0\"\n",
        );
    let repo = context(&[("rust", "1.99.1")]);
    let (_, plan) = planned("no-workspace", &files, &repo, "hello");
    assert_eq!(required(&plan), [("greet", 7)]);
    assert!(
        plan.actions.iter().any(|a| a.name == "evaluate/path/greet"),
        "{:?}",
        names(&plan.actions)
    );
    let (_, member) = planned("no-workspace-control", &valid(), &repo, "hello");
    assert!(member.actions.iter().all(|a| a.as_evaluation().is_none()));
}

/// The valid workspace with a member `module`, a package named
/// `my-module` whose manifest ends with what is given.
fn with_module(rest: &str) -> Files {
    valid()
        .with("Cargo.toml", "[workspace]\nresolver = \"2\"\nmembers = [\"greet\", \"hello\", \"module\"]\n[workspace.package]\nedition = \"2021\"\nversion = \"0.1.0\"\n[workspace.dependencies]\nitoa = \"1\"\n")
        .with("module/Cargo.toml", format!("[package]\nname = \"my-module\"\nversion = \"0.1.0\"\nedition = \"2021\"\n\n{rest}"))
        .with("module/src/lib.rs", "pub fn f() {}\n")
        .with("module/examples/first.rs", "")
        .with("module/examples/second.rs", "")
        .with("module/examples/tool.rs", "fn main() {}\n")
}

/// A context that pins rust and the standard library for wasm, with
/// the option `wasm` set as told.
fn wasm_context(wasm: bool) -> TestContext {
    context(&[("rust", "1.99.1"), ("rust-std-wasm32-wasip1", "1.99.1")])
        .option("wasm", frontseat_plugin::Value::Bool(wasm))
}

#[test]
fn wasm_packaging_skips_the_packages_native_binary() {
    let host = with_module("[lib]\ncrate-type = [\"cdylib\"]\n")
        .with("module/src/main.rs", "fn main() {}\n");
    let (_, plan) = planned("mixed", &host, &wasm_context(true), "module");
    let action = |name: &str| plan.actions.iter().find(|a| a.name == name).unwrap();
    let native = action("compile");
    assert!(native
        .depfiles
        .iter()
        .any(|d| d.target.ends_with("/my-module")));
    assert!(!argues(native, "--lib"));
    assert!(argues(action("package/wasm32-wasip1"), "--lib"));
}

#[test]
fn a_cdylib_is_built_for_wasm_where_the_option_says_so() {
    let host = with_module("[lib]\ncrate-type = [\"cdylib\"]\n");
    let (_, got) = planned("cdylib", &host, &wasm_context(true), "module");
    let wasm = got
        .actions
        .iter()
        .find(|a| a.name == "package/wasm32-wasip1")
        .expect("a wasm action");
    assert_eq!(wasm.tools, ["rust", "rust-std-wasm32-wasip1"]);
    assert_eq!(
        wasm.outputs[0].path,
        ".frontseat-cargo/wasm32-wasip1/release/my_module.wasm"
    );
    // The control: the option unset, nothing is built for wasm, whatever
    // the repository pins.
    let (_, got) = planned("cdylib-unset", &host, &wasm_context(false), "module");
    assert!(
        got.actions
            .iter()
            .all(|a| a.name != "package/wasm32-wasip1"),
        "built for wasm with the option unset"
    );
    // A library that is no cdylib is built for no wasm.
    assert!(planned("cdylib-hello", &host, &wasm_context(true), "hello")
        .1
        .actions
        .iter()
        .all(|a| a.name != "package/wasm32-wasip1"));
    // Set, with no standard library for wasm pinned, it is refused, and
    // not built for nothing.
    let unpinned =
        context(&[("rust", "1.99.1")]).option("wasm", frontseat_plugin::Value::Bool(true));
    let (_, answer) = asked("cdylib-unpinned", &host, &unpinned, "module").unwrap();
    let refused = answer.refused("unpinned-tool");
    assert_eq!(
        (refused.reason.as_str(), refused.path.as_str()),
        ("unpinned-tool", "module/Cargo.toml")
    );
}

#[test]
fn a_packages_cdylib_examples_are_built_for_wasm_together() {
    let host = with_module(
        "[[example]]\nname = \"first\"\ncrate-type = [\"cdylib\"]\n\n[[example]]\nname = \"tool\"\n\n[[example]]\nname = \"second\"\ncrate-type = [\"cdylib\"]\n",
    );
    let (_, got) = planned("examples", &host, &wasm_context(true), "module");
    let examples = got
        .actions
        .iter()
        .find(|a| a.name == "compile/wasm32-wasip1-examples")
        .expect("an action that builds the examples for wasm");
    // The package's own compile is a piece of compile beside it, so that
    // the label of the kind is both and each is pointed at alone.
    let compiles: Vec<&str> = names(&got.actions)
        .into_iter()
        .filter(|name| name.starts_with("compile"))
        .collect();
    assert_eq!(
        compiles,
        ["compile/native", "compile/wasm32-wasip1-examples"]
    );
    assert!(argues(examples, "--examples"));
    // An example that is a program is built, and is no module.
    let left: Vec<&str> = examples.outputs.iter().map(|o| o.path.as_str()).collect();
    assert_eq!(
        left,
        [
            ".frontseat-cargo/wasm32-wasip1/release/examples/first.wasm",
            ".frontseat-cargo/wasm32-wasip1/release/examples/second.wasm"
        ]
    );
    // The control: with the option unset, none, and the package's own
    // compile is the kind whole.
    let (_, unset) = planned("examples-unset", &host, &wasm_context(false), "module");
    assert!(unset
        .actions
        .iter()
        .all(|a| a.name != "compile/wasm32-wasip1-examples" && a.name != "compile/native"));
    assert!(unset.actions.iter().any(|a| a.name == "compile"));
}

/// A dependency a package has only on some targets is one all the same:
/// cargo builds it where the target is, and the graph holds it wherever
/// a table of `[target.'cfg(…)']` names it by path, of every kind.
#[test]
fn a_dependency_by_path_for_some_targets_is_required() {
    for table in ["dependencies", "dev-dependencies", "build-dependencies"] {
        let files = valid().with(
            "hello/Cargo.toml",
            format!("[package]\nname = \"hello\"\nedition.workspace = true\nversion.workspace = true\n\n[dependencies]\ncfg-if = \"1\"\n\n[target.'cfg(unix)'.{table}]\ngreet = {{ path = \"../greet\" }}\n"),
        );
        let (_, plan) = planned(
            &format!("for-some-{table}"),
            &files,
            &context(&[("rust", "1.99.1")]),
            "hello",
        );
        assert_eq!(
            required(&plan),
            [("greet", 10)],
            "under [target.'cfg(unix)'.{table}]"
        );
    }
}

/// cargo reads its configuration in the directory it runs in, the
/// package's, and in each directory above it, up to the repository's
/// root: the package's own is a file of its input set, named literally,
/// since no pattern of its files selects what is beneath a directory
/// whose name begins with a dot; each above it that is there is a file
/// of its workspace, a standalone package's as a member's. The control:
/// where there is none, the package names none of its workspace.
#[test]
fn cargos_configuration_of_the_package_and_above_it_is_read_by_its_actions() {
    let standalone = |files: Files| {
        analyze(
            &TestHost::new(
                files
                    .with(
                        "tools/solo/Cargo.toml",
                        "[package]\nname = \"solo\"\nversion = \"0.1.0\"\nedition = \"2021\"\n",
                    )
                    .with(
                        "tools/solo/Cargo.lock",
                        "version = 4\n\n[[package]]\nname = \"solo\"\nversion = \"0.1.0\"\n",
                    )
                    .with("tools/solo/src/main.rs", "fn main() {}\n"),
            ),
            &context(&[("rust", "1.99.1")]),
            "tools/solo",
        )
        .unwrap()
        .projects
        .remove(0)
    };
    let configured = standalone(
        Files::new()
            .with(
                ".cargo/config.toml",
                "[build]\nrustflags = [\"-Dwarnings\"]\n",
            )
            .with("tools/.cargo/config", "[build]\n")
            .with("tools/solo/.cargo/config.toml", "[build]\n"),
    );
    assert_eq!(
        configured.workspace_files,
        ["tools/.cargo/config", ".cargo/config.toml"]
    );
    let package = &configured.input_sets[0].inputs;
    assert!(package.contains(&Input::source(".cargo/config.toml")));
    assert!(standalone(Files::new()).workspace_files.is_empty());
    // A member reads what is above it to the repository's root, the
    // workspace's root among it.
    let member = analyze_hello(valid().with(".cargo/config.toml", "[build]\n")).unwrap();
    assert_eq!(member.projects[0].workspace_files, [".cargo/config.toml"]);
}

#[test]
fn a_legacy_dependency_table_is_located_as_cargo_reads_it() {
    for section in ["", "target.'cfg(unix)'."] {
        for table in [
            "dev-dependencies",
            "dev_dependencies",
            "build-dependencies",
            "build_dependencies",
        ] {
            let table = format!("{section}{table}");
            let files = valid().with(
                "hello/Cargo.toml",
                format!("[package]\nname = \"hello\"\nedition.workspace = true\nversion.workspace = true\n\n[{table}]\ngreet = {{ path = \"../greet\" }}\n"),
            );
            let (_, plan) = planned(
                &format!("legacy-{table}"),
                &files,
                &context(&[("rust", "1.99.1")]),
                "hello",
            );
            assert_eq!(required(&plan), [("greet", 7)], "{table}");
        }
    }
    // Cargo uses the hyphenated table where a pre-2024 manifest spells both.
    let both = valid().with(
        "hello/Cargo.toml",
        "[package]\nname = \"hello\"\nedition.workspace = true\nversion.workspace = true\n\n[dev_dependencies]\ngreet = { path = \"../greet\" }\n\n[dev-dependencies]\ngreet = { path = \"../greet\" }\n",
    );
    let (_, plan) = planned(
        "legacy-both",
        &both,
        &context(&[("rust", "1.99.1")]),
        "hello",
    );
    assert_eq!(required(&plan), [("greet", 10)]);
}

#[test]
fn distinct_paths_of_one_crate_name_are_refused_by_name() {
    let files = |second: &str| {
        Files::new()
            .with(
                "app/Cargo.toml",
                format!("[package]\nname = \"app\"\nversion = \"0.1.0\"\nedition = \"2021\"\n\n[dependencies]\nfirst = {{ package = \"sibling\", path = \"../first\" }}\nsecond = {{ package = \"{second}\", path = \"../second\" }}\n"),
            )
            .with("app/src/lib.rs", "")
            .with(
                "app/Cargo.lock",
                format!("version = 4\n\n[[package]]\nname = \"app\"\nversion = \"0.1.0\"\ndependencies = [\"sibling 1.0.0\", \"{second} 2.0.0\"]\n\n[[package]]\nname = \"sibling\"\nversion = \"1.0.0\"\n\n[[package]]\nname = \"{second}\"\nversion = \"2.0.0\"\n"),
            )
            .with("first/Cargo.toml", "[package]\nname = \"sibling\"\nversion = \"1.0.0\"\nedition = \"2021\"\n")
            .with("first/src/lib.rs", "")
            .with("second/Cargo.toml", format!("[package]\nname = \"{second}\"\nversion = \"2.0.0\"\nedition = \"2021\"\n"))
            .with("second/src/lib.rs", "")
    };
    let repo = context(&[("rust", "1.99.1")]);
    let (_, answer) = asked("same-crate-name", &files("sibling"), &repo, "app").unwrap();
    let refusal = answer.refused("ambiguous-path-dependency-not-served");
    assert!(refusal.message.contains("first") && refusal.message.contains("second"));
    let (_, control) = planned("distinct-crate-names", &files("different"), &repo, "app");
    assert_eq!(required(&control), [("sibling", 7), ("different", 8)]);
}

#[test]
fn cargo_metadata_reads_the_packages_own_configuration() {
    let repo = context(&[("rust", "1.99.1")]);
    for (kind, config) in [
        ("legacy", "hello/.cargo/config"),
        ("toml", "hello/.cargo/config.toml"),
    ] {
        let rejected = valid().with(config, "[build]\ntarget-dir = 42\n");
        let failure = asked(&format!("invalid-{kind}"), &rejected, &repo, "hello")
            .expect_err("native cargo rejects a non-string target directory");
        assert!(failure.contains("build.target-dir"), "{failure}");
        let corrected = valid().with(config, "[build]\ntarget-dir = \"build\"\n");
        let (_, plan) = planned(&format!("valid-{kind}"), &corrected, &repo, "hello");
        assert_eq!(required(&plan), [("greet", 7)]);
    }
}

#[test]
fn library_dependencies_are_built_in_their_consumers_role_and_private_directory() {
    let files = Files::new()
        .with("Cargo.toml", "[workspace]\nmembers=['app','dep']\nresolver='2'\n")
        .with("Cargo.lock", "version = 4\n[[package]]\nname='app'\nversion='0.1.0'\ndependencies=['dep']\n[[package]]\nname='dep'\nversion='0.1.0'\n")
        .with("app/Cargo.toml", "[package]\nname='app'\nversion='0.1.0'\nedition='2021'\n[dependencies]\ndep={path='../dep'}\n")
        .with("dep/Cargo.toml", "[package]\nname='dep'\nversion='0.1.0'\nedition='2021'\n")
        .with("app/src/lib.rs", "const _: () = assert!(dep::VALUE == 1);")
        .with("dep/src/lib.rs", "pub const VALUE: u8 = if option_env!(\"CARGO_PRIMARY_PACKAGE\").is_some() {0} else {1};");
    for (path, content) in [
        ("app/build.rs", "fn main() {}"),
        ("dep/build.rs", "fn main() {}"),
        (".cargo/config.toml", "paths = ['alt']"),
        ("app/.cargo/config", "paths = ['../alt']"),
        ("Cargo.toml", "[workspace]\nmembers=['app','dep']\nresolver='2'\n[patch.crates-io]\ndep={path='dep'}\n"),
        ("Cargo.toml", "[workspace]\nmembers=['app','dep']\nresolver='2'\n[replace]\n'dep:0.1.0'={path='dep'}\n"),
        (
            "dep/Cargo.toml",
            "[package]\nname='dep'\nversion='0.1.0'\nedition='2021'\n[lib]\nproc-macro=true\n",
        ),
    ] {
        let configured = files.clone().with(path, content);
        let (_, plan) = planned(
            "inseparable",
            &configured,
            &context(&[("rust", "1.99.1")]),
            "app",
        );
        assert_eq!(
            names(&plan.actions),
            ["compile", "test", "lint", "format"],
            "{path}"
        );
    }
    let staged = written("library-deps", &files);
    let (project, actions) = staged.planned(&plugin(), &context(&[("rust", "1.99.1")]), "app");
    let producer = actions
        .iter()
        .find(|a| a.name == "compile-dependencies/native")
        .unwrap();
    let mut consumer = actions
        .iter()
        .find(|a| a.name == "compile")
        .unwrap()
        .clone();
    let mut inputs = producer.inputs.clone();
    inputs.push(Input::output(&producer.name));
    assert_eq!(consumer.inputs, inputs);
    assert_eq!(producer.tools, consumer.tools);
    assert_eq!(
        producer.command.as_ref().unwrap().environment,
        consumer.command.as_ref().unwrap().environment
    );
    consumer
        .command
        .as_mut()
        .unwrap()
        .arguments
        .push("--message-format=json".into());
    staged.stage(&staged.selected(&project, producer));
    let run = |action: &Action| {
        let output = staged.run(&project, action, &[]);
        assert!(
            output.status.success(),
            "{}\n{}",
            String::from_utf8_lossy(&output.stderr),
            String::from_utf8_lossy(&output.stdout)
        );
        String::from_utf8(output.stdout).unwrap()
    };
    run(producer);
    let app = staged.root.join("app");
    assert!(!app.join(".frontseat-cargo").exists());
    std::fs::write(
        app.join("src/lib.rs"),
        "const _: () = assert!(dep::VALUE == 1); pub fn changed() {}",
    )
    .unwrap();
    let output = run(&consumer);
    let fresh = |name: &str| {
        output
            .lines()
            .map(|line| serde_json::from_str::<serde_json::Value>(line).unwrap())
            .find(|v| v["reason"] == "compiler-artifact" && v["target"]["name"] == name)
            .unwrap()["fresh"]
            .as_bool()
            .unwrap()
    };
    assert!(fresh("dep"));
    assert!(!fresh("app"));
}

#[test]
fn cargo_keeps_intermediate_files_in_the_actions_private_target_directory() {
    let files = Files::new()
        .with(
            "app/Cargo.toml",
            "[package]\nname = \"app\"\nversion = \"0.1.0\"\nedition = \"2021\"\n",
        )
        .with("app/src/lib.rs", "")
        .with(
            "app/Cargo.lock",
            "version = 4\n\n[[package]]\nname = \"app\"\nversion = \"0.1.0\"\n",
        )
        .with(
            "app/.cargo/config.toml",
            "[build]\nbuild-dir = \"shared\"\n",
        );
    let staged = written("private-build-dir", &files);
    let (project, plan) =
        staged.answered_with(&plugin(), &context(&[("rust", "1.99.1")]), "app", &[]);
    let compile = &plan.actions[0];
    let app = staged.root.join("app");
    let run = |action: &Action| {
        staged.stage(&staged.selected(&project, action));
        let output = staged.run(&project, action, &[]);
        assert!(
            output.status.success(),
            "{}",
            String::from_utf8_lossy(&output.stderr)
        );
    };
    let mut control = compile.clone();
    control
        .command
        .as_mut()
        .unwrap()
        .environment
        .remove("CARGO_BUILD_BUILD_DIR");
    run(&control);
    assert!(app.join("shared").is_dir());
    run(compile);
    assert!(!app.join("shared").exists());
    assert!(app.join(".frontseat-cargo/debug/libapp.rlib").is_file());
}

#[test]
fn a_feature_gated_wasm_example_is_only_kept_if_cargo_builds_it() {
    let files = Files::new()
        .with(
            "example/Cargo.toml",
            r#"
[package]
name = "example"
version = "0.1.0"
edition = "2021"

[features]
selected = []

[[example]]
name = "first"
crate-type = ["cdylib"]
required-features = ["selected"]

[[example]]
name = "second"
crate-type = ["cdylib"]
"#,
        )
        .with("example/src/lib.rs", "")
        .with("example/examples/first.rs", "")
        .with("example/examples/second.rs", "")
        .with(
            "example/Cargo.lock",
            "version = 4\n\n[[package]]\nname = \"example\"\nversion = \"0.1.0\"\n",
        );
    let staged = written("feature-gated-wasm", &files);
    let (project, plan) = staged.answered_with(&plugin(), &wasm_context(true), "example", &[]);
    // The control: Cargo's normal example selection builds only the
    // unconditional example. Explicitly requesting the feature builds both.
    let command = |features: &[&str]| {
        Action::new(
            "native-example-control",
            Command::new(
                [
                    "cargo",
                    "build",
                    "--examples",
                    "--offline",
                    "--locked",
                    "--message-format=json",
                ]
                .into_iter()
                .chain(features.iter().copied()),
            ),
        )
        .inputs([Input::whole_repository()])
    };
    let built = |features: &[&str]| {
        let action = command(features);
        staged.stage(&staged.selected(&project, &action));
        let run = staged.run(&project, &action, &[]);
        assert!(
            run.status.success(),
            "{}",
            String::from_utf8_lossy(&run.stderr)
        );
        String::from_utf8(run.stdout).unwrap()
    };
    let defaults = built(&[]);
    assert!(defaults.contains("\"name\":\"second\""), "{defaults}");
    assert!(!defaults.contains("\"name\":\"first\""), "{defaults}");
    let enabled = built(&["--features", "selected"]);
    assert!(enabled.contains("\"name\":\"first\""), "{enabled}");
    let wasm = plan
        .actions
        .iter()
        .find(|action| action.name == "compile/wasm32-wasip1-examples")
        .unwrap();
    assert_eq!(
        wasm.outputs
            .iter()
            .map(|output| (output.path.rsplit('/').next().unwrap(), output.optional))
            .collect::<Vec<_>>(),
        [("first.wasm", true), ("second.wasm", false)]
    );
}

#[test]
fn shipping_native_binaries_beside_wasm_examples_uses_the_native_compile() {
    let host = with_module("[[example]]\nname = \"first\"\ncrate-type = [\"cdylib\"]\n")
        .with("module/src/main.rs", "fn main() {}\n");
    let c = plugin()
        .context(Profile::Production)
        .tool("rust", "1.99.1")
        .tool("rust-std-wasm32-wasip1", "1.99.1")
        .option("wasm", frontseat_plugin::Value::Bool(true));
    let (_, plan) = planned("native-with-examples", &host, &c, "module");
    let package = plan
        .actions
        .iter()
        .find(|a| a.name == "package/native")
        .unwrap();
    assert_eq!(package.inputs, [Input::output("compile/native")]);
}

#[test]
fn cargo_metadata_binds_a_built_file_to_the_package() {
    let files = valid()
        .with(
            "hello/Cargo.toml",
            r#"[package]
name = "hello"
edition.workspace = true
version.workspace = true

[package.metadata.frontseat]
artifacts = [{ manifest = "tool/go.mod", path = "tool/out/module.wasm" }]
[dependencies]
greet = { path = "../greet" }
cfg-if = "1"
"#,
        )
        .with("hello/tool/go.mod", "module example.org/tool\n");
    let (_, plan) = planned("artifact", &files, &context(&[("rust", "1.99.1")]), "hello");
    let interface = plan.replaced().unwrap();
    assert!(interface
        .requires
        .iter()
        .any(|r| r.coordinate == Some(Coordinate::file("hello/tool/out/module.wasm"))));
}

#[test]
fn only_selecting_a_library_build_resolves_its_registry_graph() {
    let repo = context(&[("rust", "1.99.1")]);
    let (_, plan) = planned("registry-selection", &valid(), &repo, "greet");
    let resolve = plan
        .actions
        .iter()
        .find(|a| a.name == "evaluate/resolved")
        .unwrap();
    assert_eq!(
        resolve.as_evaluation().unwrap().when_selected,
        ["compile", "compile-dependencies/native"]
    );
    assert!(argues(resolve, "--locked") && argues(resolve, "--offline"));
    assert!(!argues(resolve, "--no-deps"));
    assert!(resolve.inputs.contains(&Input::output("fetch/itoa@1.0.18")));
    assert!(names(&plan.actions).contains(&"compile-dependencies/native"));
    assert!(!plan.actions[0]
        .inputs
        .contains(&Input::output("compile-dependencies/native")));
    let (_, binary) = planned("registry-binary", &valid(), &repo, "hello");
    assert!(!names(&binary.actions).contains(&"evaluate/resolved"));
}
