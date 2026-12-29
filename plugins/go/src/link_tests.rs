//! The differential spec of building a module's programs one package at
//! a time (`crate::link`) against the go command it is given: a module
//! of a repository's workspace, with a program, a library, a module of
//! the workspace it requires and a fetched one, planned from what its
//! graphs' evaluations say, each action run as a worker runs it, and
//! held to `go build` of the module under the workspace arranged for it:
//! each compile and link line to what `go build -a -n` prints, what the
//! program says it was built with to what the go command writes, and the
//! program, byte for byte, to what `go build` makes, but its build ID.

use crate::go_command_tests::{fetched, lock, whole};
use crate::vet_tests::{go_version, kept_of, ordered, run_under};
use frontseat_plugin::prelude::*;
use frontseat_plugin_test::Written;
use std::path::{Path, PathBuf};

fn dynamic_program(
    name: &str,
    target: &str,
    files: &[(&str, &str)],
) -> (Written, Project, Vec<Action>) {
    let written = crate::programs::written(name, files);
    std::fs::write(
        written.repository.join("app/go.mod"),
        "module example.com/app\n\ngo 1.24\n",
    )
    .unwrap();
    let go = go_version(&written);
    std::fs::write(
        written.repository.join("go.work"),
        format!("go {go}\nuse ./app\n"),
    )
    .unwrap();
    let (project, actions) = worker_plan(&written, target);
    (written, project, actions)
}

pub(super) fn worker_plan(written: &Written, target: &str) -> (Project, Vec<Action>) {
    use crate::vet_tests::{evaluated, left_of};
    let (go, worker) = crate::vet_tests::go_host(written);
    let plugin = crate::test_plugin();
    let context = plugin
        .context(Profile::Development)
        .tool("go", &go)
        .execution_platform(&worker)
        .platform(target);
    let host = crate::prepared(written.host());
    let analysis = plugin.analyze(&host, &context, &["app"]).answered();
    let project = &analysis.analyses[0].projects[0];
    let evaluate = |actions: &[Action]| -> Vec<_> {
        actions
            .iter()
            .filter(|a| a.as_evaluation().is_some())
            .map(|a| left_of(&a.name, evaluated(written, project, a, &[])))
            .collect()
    };
    let mut evaluations = evaluate(&project.actions);
    let mut plan = plugin.plan(&host, &context, "app", &evaluations).answered();
    let further = evaluate(&plan.actions);
    if !further.is_empty() {
        evaluations.extend(further);
        plan = plugin.plan(&host, &context, "app", &evaluations).answered();
    }
    (project.clone(), plan.actions)
}

#[test]
fn shipping_for_the_worker_reuses_its_standard_library_and_dependencies() {
    let written = crate::programs::written(
        "native-std",
        &[
            ("app/go.mod", "module example.com/app\n\ngo 1.24\n"),
            (
                "app/main.go",
                "package main\nimport \"fmt\"\nfunc main() { fmt.Println(42) }\n",
            ),
        ],
    );
    let (go, worker) = crate::vet_tests::go_host(&written);
    std::fs::write(
        written.repository.join("go.work"),
        format!("go {go}\nuse ./app\n"),
    )
    .unwrap();
    let other = if worker == "linux/arm64" {
        "linux/amd64"
    } else {
        "linux/arm64"
    };
    for target in [worker.as_str(), other] {
        let (project, actions) = worker_plan(&written, target);
        let suffix = target.replace('/', "-");
        let mut expected = vec![
            "compile/std".to_string(),
            "compile/std-unoptimized".to_string(),
        ];
        let name = if target == worker {
            "compile/std".to_string()
        } else {
            let cross = format!("compile/std-{suffix}");
            expected.push(cross.clone());
            cross
        };
        let libraries: Vec<_> = project
            .actions
            .iter()
            .filter(|a| a.name.starts_with("compile/std"))
            .map(|a| a.name.clone())
            .collect();
        assert_eq!(libraries, expected);
        let target_layer = format!("compile-dependencies-{suffix}");
        let dependencies = if target == worker {
            assert!(!actions.iter().any(|a| a.name == target_layer));
            "compile-dependencies".to_string()
        } else {
            target_layer
        };
        for consumer in [dependencies, format!("link-dependencies/std-{suffix}")] {
            let action = crate::go_command_tests::named(&actions, &consumer);
            assert!(
                action.inputs.contains(&Input::output(&name)),
                "{consumer} needs {name}"
            );
        }
    }
}

#[test]
fn a_program_only_on_the_target_platform_has_no_missing_layers() {
    let target_os = if cfg!(target_os = "macos") {
        "linux"
    } else {
        "darwin"
    };
    let (_, project, actions) = dynamic_program(
        "target-only",
        &format!("{target_os}/arm64"),
        &[(
            &format!("app/cmd/demo/main_{target_os}.go"),
            "package main\nfunc main() {}\n",
        )],
    );
    crate::go_command_tests::named(&actions, &format!("package/demo-{target_os}-arm64"));
    for action in &actions {
        for input in &action.inputs {
            if let Some(frontseat_plugin::wire::input::Kind::Output(name)) = &input.kind {
                assert!(
                    actions
                        .iter()
                        .chain(&project.actions)
                        .any(|a| &a.name == name)
                        || crate::vet_tests::producer(&actions, name).is_some(),
                    "{} needs {name}",
                    action.name
                );
            }
        }
    }
}

#[test]
fn packaged_programs_are_linked_from_archives_on_dynamic_workers() {
    let (written, project, mut actions) = dynamic_program(
        "moving-worker",
        "linux/arm64",
        &[
            (
                "app/cmd/demo/main.go",
                "package main\nimport \"example.com/app/lib\"\nimport \"runtime\"\nfunc main() { println(runtime.GOROOT(), lib.Value) }\n",
            ),
            ("app/lib/lib.go", "package lib\nconst Value = 42\n"),
        ],
    );
    // Tool activation on the worker sets GOROOT after planning.
    let go = crate::programs::go_command(&written.kept, "go")
        .args(["env", "GOROOT"])
        .output()
        .unwrap();
    assert!(go.status.success());
    let goroot = String::from_utf8(go.stdout).unwrap();
    let goroot = goroot.trim();
    for action in actions.iter_mut().filter(|a| a.is_package()) {
        action
            .command
            .as_mut()
            .unwrap()
            .environment
            .insert("GOROOT".into(), goroot.into());
    }
    assert!(!actions
        .iter()
        .any(|a| a.name == "link-dependencies/linux-arm64"));
    let archives = crate::go_command_tests::named(&actions, "link-dependencies/std-linux-arm64");
    assert!(!archives.command.as_ref().unwrap().arguments[2].contains("$(dirname"));
    let package = crate::go_command_tests::named(&actions, "package/demo-linux-arm64");
    assert!(package.inputs.iter().all(|input| matches!(
        &input.kind,
        Some(frontseat_plugin::wire::input::Kind::Output(_))
    )));
    assert!(actions.iter().any(|a| a.name == "compile"));
    let compile = crate::go_command_tests::named(&actions, "compile/cmd/demo@linux-arm64");
    let library = crate::go_command_tests::named(&actions, "compile/lib@linux-arm64");
    let runtime = "_go/linux-arm64/pkg/runtime.a";
    assert!(compile.inputs.contains(&Input::output(runtime)));
    assert!(!compile
        .inputs
        .contains(&Input::output("link-dependencies/linux-arm64")));
    assert!(!library.inputs.iter().any(|i| matches!(
        &i.kind,
        Some(frontseat_plugin::wire::input::Kind::Output(_))
    )));
    assert!(!format!("{compile:?}").contains(written.root.to_str().unwrap()));
    for action in ordered(&actions, &|name| {
        name.starts_with("compile/")
            || name.starts_with("link-dependencies/")
            || name == package.name
    }) {
        let (ok, printed) = run_under(&actions, &written, &project, action, &|_| {});
        assert!(ok, "{}: {printed}", action.name);
    }
    let binary = std::fs::read(
        kept_of(&written)
            .join(&package.name)
            .join(&package.outputs[0].path),
    )
    .unwrap();
    let bytes = String::from_utf8_lossy(&binary);
    assert!(bytes.contains("example.com/app/cmd/demo/main.go"));
    assert!(!bytes.contains(written.root.to_str().unwrap()));
    assert!(!bytes.contains(goroot));
}

/// The module, its library, the module of the workspace it requires and
/// the program of all of them and of a fetched module; and tests of the
/// program and of the library, internal and external.
const LINKED: &[(&str, &str)] = &[
    (
        "app/go.mod",
        "module example.com/v\n\ngo 1.24\n\nrequire (\n\texample.com/b v0.0.0\n\texample.com/p v1.0.0\n)\n",
    ),
    (
        "app/main.go",
        "package main\n\nimport (\n\t\"example.com/b\"\n\t\"example.com/p\"\n\t\"example.com/v/lib\"\n)\n\nvar version = \"none\"\n\nfunc main() { println(p.Logf(\"%s\", b.V), lib.F(), version) }\n",
    ),
    (
        "app/lib/lib.go",
        "package lib\n\nimport \"fmt\"\n\nfunc F() string { return fmt.Sprintf(\"%d\", 1) }\n",
    ),
    (
        "app/main_test.go",
        "package main\n\nimport \"testing\"\n\nfunc TestRun(t *testing.T) { main() }\n",
    ),
    (
        "app/lib/lib_test.go",
        "package lib\n\nimport \"testing\"\n\nfunc TestF(t *testing.T) {\n\tif F() != \"1\" {\n\t\tt.Fatal(F())\n\t}\n}\n",
    ),
    (
        "app/lib/x_test.go",
        "package lib_test\n\nimport (\n\t\"testing\"\n\n\t\"example.com/p\"\n\t\"example.com/v/lib\"\n)\n\nfunc TestX(t *testing.T) { t.Log(p.Logf(\"%s\", lib.F())) }\n",
    ),
    ("b/go.mod", "module example.com/b\n\ngo 1.24\n"),
    ("b/b.go", "package b\n\nconst V = \"b\"\n"),
];

/// The module written, in a workspace of the repository for the Go the
/// test is given, its fetched module fetched; planned as a development
/// build that ships for linux/amd64, linux/arm64 and darwin/arm64, its version linked
/// in; built in the repository's workspace, as its checkout is, the
/// module of the workspace handed where its directory is; its go.sum
/// written as the go command writes it.
struct Module {
    written: Written,
    project: Project,
    actions: Vec<Action>,
}

impl Module {
    fn new(name: &str) -> Self {
        let written = crate::programs::written(name, LINKED);
        let go = go_version(&written);
        std::fs::write(
            written.repository.join("go.work"),
            format!("go {go}\n\nuse (\n\t./app\n\t./b\n)\n\nreplace example.com/b v0.0.0 => ./b\n"),
        )
        .unwrap();
        fetched(
            &written,
            "example.com/p",
            "v1.0.0",
            &[(
                "p.go",
                "package p\n\nimport \"fmt\"\n\nfunc Logf(format string, args ...any) string { return fmt.Sprintf(format, args...) }\n",
            )],
        );
        let plugin = crate::test_plugin();
        let context = plugin
            .context(Profile::Development)
            .tool("go", &go)
            .platform("linux/amd64")
            .platform("linux/arm64")
            .platform("darwin/arm64")
            .option(
                "version",
                Value::StringList(vec!["main.version=version".to_string()]),
            );
        let (project, _) = written.planned(&plugin, &context, "app");
        // b is the workspace's, handed where its directory is: nothing is
        // arranged for it.
        let handed = Handoff {
            into: "../b".into(),
            ..crate::go_command_tests::handed_b()
        };
        assert!(plugin
            .arrange(
                &crate::prepared(written.host()),
                &context,
                "app",
                &[],
                &[handed]
            )
            .answered()
            .files
            .is_empty());
        let mut module = Self {
            written,
            project,
            actions: Vec::new(),
        };
        module
            .written
            .stage(&whole(&module.written, &module.project));
        module.arrange(&module.module());
        let work = module.work();
        lock(
            &module.written,
            &module.project,
            &[("GOWORK", work.to_str().unwrap())],
        );
        let (project, actions) = module.written.planned_with(&plugin, &context, "app", &[]);
        module.project = project;
        module.actions = actions;
        module
    }

    fn module(&self) -> PathBuf {
        self.written.root.join("app")
    }

    /// The repository's go.work, which an action of the module is
    /// given, and the module of the workspace where its directory is,
    /// beside what is staged.
    fn arrange(&self, module: &Path) {
        let root = module.parent().unwrap();
        for file in ["go.mod", "b.go"] {
            let at = root.join("b").join(file);
            std::fs::create_dir_all(at.parent().unwrap()).unwrap();
            std::fs::copy(self.written.repository.join("b").join(file), at).unwrap();
        }
        std::fs::copy(
            self.written.repository.join("go.work"),
            root.join("go.work"),
        )
        .unwrap();
    }

    /// The repository's go.work where the module is staged.
    fn work(&self) -> PathBuf {
        self.written.root.join("go.work")
    }

    /// Runs, in order, what compiles and links its programs, and its
    /// packages too where `packages`; and says what it ran.
    fn built(&self, packages: bool) -> Vec<&Action> {
        let built = ordered(&self.actions, &|name| {
            name.starts_with("link")
                || name.starts_with("compile/")
                || packages && name.starts_with("package/")
                || name == crate::vet::VET_DEPENDENCIES
        });
        for action in &built {
            let (ok, printed) = self.run(action);
            assert!(ok, "{}: {printed}", action.name);
        }
        built
    }

    fn run(&self, action: &Action) -> (bool, String) {
        run_under(
            &self.actions,
            &self.written,
            &self.project,
            action,
            &|module| self.arrange(module),
        )
    }

    /// The go command, as the module's actions are run, on the module
    /// staged whole under the workspace arranged for it, for a platform.
    fn go(&self, platform: (&str, &str), arguments: &[&str]) -> std::process::Output {
        self.written.stage(&whole(&self.written, &self.project));
        self.arrange(&self.module());
        crate::programs::go_command(&self.written.kept, "go")
            .args(arguments)
            .env("GOOS", platform.0)
            .env("GOARCH", platform.1)
            .env("CGO_ENABLED", "0")
            .env("GOWORK", self.work())
            .current_dir(self.module())
            .output()
            .unwrap()
    }

    fn action(&self, name: &str) -> &Action {
        crate::go_command_tests::named(&self.actions, name)
    }
}

/// An argument of a compile or a link as it is held to the go command's:
/// where what it reads and writes is kept, its build ID and how many
/// functions it compiles at once are the action's to say; the go
/// command's directory of work is no part of a trimmed path; a file of
/// the module is named from it.
fn held(before: Option<&str>, argument: &str, module: &str) -> String {
    let argument = argument.trim_matches('"');
    if matches!(before, Some("-o" | "-importcfg")) {
        return "<file>".into();
    }
    if before == Some("-buildid") || argument.starts_with("-buildid=") {
        return "<id>".into();
    }
    if argument.starts_with("-c=") {
        return "-c=<n>".into();
    }
    if before == Some("-trimpath") {
        let trimmed = argument.split(';').next().unwrap_or_default();
        // A test main's directory, of work or told.
        if let Some((from, to)) = trimmed.split_once("=>") {
            if from.starts_with("$WORK") || from.ends_with("/_go/") {
                return format!("<work>/=>{to}");
            }
        }
        return trimmed.replace(module, "<module>");
    }
    if argument.starts_with("$WORK") || argument.contains("/_go/") || argument.contains("/_vet/") {
        return "<file>".into();
    }
    if let Some(tool) = ["compile", "link"]
        .into_iter()
        .find(|tool| argument.ends_with(&format!("/{tool}")))
    {
        return tool.into();
    }
    match argument.strip_prefix(&format!("{module}/")) {
        Some(file) => format!("./{file}"),
        None => argument.to_string(),
    }
}

/// A command line, each argument held (`held`).
fn line(arguments: &[String], module: &str) -> String {
    let mut out = Vec::new();
    let mut before: Option<&str> = None;
    for argument in arguments {
        if argument != "-buildid" {
            out.push(held(before, argument, module));
        }
        before = Some(argument.as_str());
    }
    out.join(" ")
}

/// What `go build -n` printed of a command, split as its shell would:
/// at spaces, but within double quotes.
fn split(printed: &str) -> Vec<String> {
    let mut out = Vec::new();
    let mut word = String::new();
    let mut quoted = false;
    for c in printed.chars() {
        match c {
            '"' => {
                quoted = !quoted;
                word.push(c);
            }
            ' ' if !quoted => {
                if !word.is_empty() {
                    out.push(std::mem::take(&mut word));
                }
            }
            c => word.push(c),
        }
    }
    if !word.is_empty() {
        out.push(word);
    }
    out
}

/// Each program built apart, for the worker and for each platform the
/// module ships for, is the program the go command builds of it, but its
/// build ID: each package of the module is compiled as the go command
/// compiles it, the program linked as it links it, told what it was
/// built with as it tells it, and made of the same bytes; and the go
/// command says the same of both (`go version -m`). The module's compile
/// and the go command's packages are no more; a run is given the
/// program its link left.
#[test]
fn a_program_built_apart_is_the_program_the_go_command_builds() {
    let module = Module::new("link-apart");
    let std = module.action("link-dependencies/std-linux-arm64");
    let modules = module.action("link-dependencies/linux-arm64");
    assert_eq!(std.inputs, [Input::output("compile/std-linux-arm64")]);
    assert_eq!(std.command.as_ref().unwrap().environment["GOWORK"], "off");
    let package = module.action("package/v-linux-arm64");
    for (owner, other, path) in [
        (std, modules, "runtime"),
        (modules, std, "example.com/p"),
        (modules, std, "example.com/b"),
    ] {
        let archive = format!("_go/linux-arm64/pkg/{path}.a");
        assert!(owner.outputs.iter().any(|o| o.path == archive));
        assert!(!other.outputs.iter().any(|o| o.path == archive));
        assert!(package.inputs.contains(&Input::output(&owner.name)));
    }
    let names: Vec<&str> = module.actions.iter().map(|a| a.name.as_str()).collect();
    for expected in [
        "link/v",
        "package/v-linux-amd64",
        "package/v-linux-arm64",
        "package/v-darwin-arm64",
        "link-dependencies/linux-amd64",
        "link-dependencies/linux-arm64",
        "compile/lib",
        "compile/.@linux-arm64",
        "lint/.",
    ] {
        assert!(names.contains(&expected), "no {expected} among {names:?}");
    }
    assert!(!names.contains(&"compile"), "{names:?}");
    let run = module.action("run/v");
    assert_eq!(run.inputs, [Input::output("link/v")]);
    let built = module.built(true);
    for link in built.iter().filter(|a| {
        (a.name.starts_with("link/") || a.name.starts_with("package/"))
            && !a.name.ends_with("@test")
    }) {
        let mut flags = vec!["-trimpath", "-ldflags=-X main.version={frontseat.version}"];
        if link.name.starts_with("link/") {
            flags.push("-gcflags=all=-N -l");
        }
        let mut asked = vec!["build"];
        asked.extend(&flags);
        held_to_the_go_command(&module, link, &asked, ".", "a.out");
    }
}

/// Each test program built apart is the program `go test -c` builds of
/// its package, but its build ID, as a program is held
/// (`a_program_built_apart_is_the_program_the_go_command_builds`): of a
/// library's tests, internal and external, which import a fetched
/// module, and of a program's; each test is given the program its link
/// left, and `go test -c` builds nothing.
#[test]
fn a_test_program_built_apart_is_the_program_go_test_builds() {
    let module = Module::new("link-tests");
    let names: Vec<&str> = module.actions.iter().map(|a| a.name.as_str()).collect();
    assert!(
        !names.iter().any(|name| name.starts_with("compile-tests")),
        "{names:?}"
    );
    module.built(false);
    for (directory, package, name) in [(".", ".", "v"), ("lib", "./lib", "lib")] {
        let link = module.action(&format!("link/{directory}@test"));
        let test = module.action(&format!("test/{directory}"));
        let program = &link.outputs[0].path;
        assert!(program.ends_with(&format!("/{name}.test")), "{program}");
        assert_eq!(test.inputs[0], Input::output(program), "{}", test.name);
        held_to_the_go_command(
            &module,
            link,
            &["test", "-c", "-trimpath"],
            package,
            &format!("{name}.test"),
        );
    }
}

/// A program the module's actions linked (`link`) held to what the go
/// command `asked` (`build` or `test -c`, and its flags) makes of the
/// package `package`, by the name it links it by (`linked_as`): each
/// compile of the module's and the link to what it prints with `-a -n`,
/// what it says it was built with to what it writes, and the program,
/// but its build ID, byte for byte.
fn held_to_the_go_command(
    module: &Module,
    link: &Action,
    asked: &[&str],
    package: &str,
    linked_as: &str,
) {
    let at = module.module();
    let at = at.to_str().unwrap();
    let command = link.command.as_ref().unwrap();
    let platform = (
        command.environment["GOOS"].as_str(),
        command.environment["GOARCH"].as_str(),
    );
    // What the go command runs, of the module's packages.
    let mut printing = asked.to_vec();
    printing.extend(["-a", "-n", "-o", "/nowhere/v", package]);
    let printed = module.go(platform, &printing);
    let printed = String::from_utf8(printed.stderr).unwrap();
    let mut theirs: Vec<String> = Vec::new();
    for printed in printed.lines() {
        let words = split(printed.trim_start_matches("GOROOT='' "));
        if words.is_empty() {
            continue;
        }
        let own = words
            .windows(2)
            .any(|w| w[0] == "-p" && (w[1] == "main" || w[1].starts_with("example.com/v")));
        if (words[0].ends_with("/compile") && own) || words[0].ends_with("/link") {
            theirs.push(line(&words, at));
        }
    }
    let mut ours: Vec<String> = link
        .inputs
        .iter()
        .filter_map(|input| match &input.kind {
            Some(frontseat_plugin::wire::input::Kind::Output(name))
                if name.starts_with("compile/") =>
            {
                Some(module.action(name))
            }
            _ => None,
        })
        .chain([link])
        .map(|action| {
            // After `go tool`, and after the shell that starts the
            // linker, by the name it is given.
            let arguments = &action.command.as_ref().unwrap().arguments;
            assert!(arguments
                .windows(2)
                .any(|w| w == ["-buildid", "{frontseat.action_id}"]));
            let from = if action.name.starts_with("compile/") {
                2
            } else {
                3
            };
            line(&arguments[from..], at)
        })
        .collect();
    theirs.sort();
    ours.sort();
    assert_eq!(ours, theirs, "{}", link.name);
    // What the program is told it was built with.
    let modinfo = |text: &str| -> String {
        text.lines()
            .find(|l| l.starts_with("modinfo "))
            .unwrap_or_default()
            .to_string()
    };
    let told = String::from_utf8(link.files[0].content.clone()).unwrap();
    assert_eq!(modinfo(&told), modinfo(&printed), "{}", link.name);
    // The program, but its build ID: linked again with the go
    // command's, it is the same bytes.
    // Named as the program built apart, which a Mach-O program's
    // signature names it by.
    let out = link.outputs[0].path.clone();
    let want = module
        .written
        .kept
        .join("want")
        .join(Path::new(&out).file_name().unwrap());
    std::fs::create_dir_all(want.parent().unwrap()).unwrap();
    let mut making = asked.to_vec();
    making.extend(["-o", want.to_str().unwrap(), package]);
    let made = module.go(platform, &making);
    assert!(
        made.status.success(),
        "{}",
        String::from_utf8_lossy(&made.stderr)
    );
    let id = crate::programs::go_command(&module.written.kept, "go")
        .args(["tool", "buildid", want.to_str().unwrap()])
        .output()
        .unwrap();
    let id = String::from_utf8(id.stdout).unwrap();
    let ours = kept_of(&module.written).join(&link.name).join(&out);
    let actual = crate::programs::go_command(&module.written.kept, "go")
        .arg("tool")
        .arg("buildid")
        .arg(&ours)
        .output()
        .unwrap();
    assert!(actual.status.success());
    assert_eq!(
        String::from_utf8(actual.stdout).unwrap().trim(),
        crate::vet_tests::TEST_ACTION_ID
    );
    let version = |program: &Path| {
        let printed = crate::programs::go_command(&module.written.kept, "go")
            .args(["version", "-m", program.to_str().unwrap()])
            .output()
            .unwrap();
        let printed = String::from_utf8(printed.stdout).unwrap();
        printed.lines().skip(1).collect::<Vec<_>>().join("\n")
    };
    assert_eq!(version(&ours), version(&want), "{}", link.name);
    // The program, but the name the go command links it by (`a.out`,
    // which a Mach-O program's signature holds) and its build ID: linked
    // again by that name with the build ID the go command linked it
    // with, which it then writes again of what it made (`go tool
    // buildid -w`), as it does, it is the same bytes.
    let parts: Vec<&str> = id.trim().split('/').collect();
    let linked_with = format!("{}/{}/{}/{}", parts[0], parts[1], parts[2], parts[0]);
    let mut again = link.clone();
    let renamed = Path::new(&out).with_file_name(linked_as);
    let renamed = renamed.to_str().unwrap();
    let command = again.command.as_mut().unwrap();
    let mut output = false;
    for argument in &mut command.arguments {
        if argument == frontseat_plugin::placeholders::ACTION_ID {
            argument.clone_from(&linked_with);
        } else if output {
            *argument = module.module().join(renamed).to_str().unwrap().to_string();
        }
        output = argument == "-o";
    }
    again.outputs[0].path = renamed.to_string();
    let (ok, printed) = module.run(&again);
    assert!(ok, "{printed}");
    let ours = kept_of(&module.written).join(&link.name).join(renamed);
    let rewritten = crate::programs::go_command(&module.written.kept, "go")
        .args(["tool", "buildid", "-w", ours.to_str().unwrap()])
        .output()
        .unwrap();
    assert!(rewritten.status.success());
    assert!(
        std::fs::read(&ours).unwrap() == std::fs::read(&want).unwrap(),
        "{} is not the program the go command builds",
        link.name
    );
}
