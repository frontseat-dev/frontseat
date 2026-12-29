//! A module's programs, as the go command names them, and how each is
//! run; and what the go command names a package's test program.

use crate::actions::{COMPILE, PROGRAMS};
use frontseat_plugin::prelude::*;

/// A module written to disk for a test, its evaluations run by the go
/// command the test is given (`go_command`).
#[cfg(test)]
pub(super) fn written(name: &str, files: &[(&str, &str)]) -> frontseat_plugin_test::Written {
    frontseat_plugin_test::Written::new(&format!("go-{name}"), files).starting(|kept, program| {
        // A shell that runs the go command runs it as told the same.
        if program == "go" || program == "sh" {
            as_planned(kept, program)
        } else {
            std::process::Command::new(program)
        }
    })
}

/// A go command, or a shell that runs one, as an action or an
/// evaluation is run: told where it keeps what it keeps, its home among
/// it, since an action's is its own, and nothing else of the go
/// command's that whoever runs the tests was told. What a command is to
/// be told to fetch nothing and take no workspace, it says itself, and
/// is held to here.
#[cfg(test)]
fn as_planned(kept: &std::path::Path, program: &str) -> std::process::Command {
    let home = kept.join("home");
    std::fs::create_dir_all(&home).unwrap();
    let mut go = std::process::Command::new(program);
    go.env("GOTOOLCHAIN", "local")
        .env_remove("GOWORK")
        .env_remove("GOPROXY")
        .env_remove("GOBIN")
        .env_remove("GOFLAGS")
        .env("HOME", home)
        .env_remove("GOCACHE")
        .env_remove("XDG_CACHE_HOME")
        .env("GOPATH", kept.join("path"));
    go
}

/// The go command a differential test holds the plugin to, as the
/// test is given it: it fetches nothing, takes no other toolchain and
/// no workspace, and keeps what it keeps where an action run for the
/// test does.
#[cfg(test)]
pub(super) fn go_command(kept: &std::path::Path, program: &str) -> std::process::Command {
    let mut go = as_planned(kept, program);
    go.env("GOCACHE", kept.join("home/.cache/go-build"))
        .envs([("GOWORK", "off"), ("GOPROXY", "off")]);
    go
}

/// The tests a test file declares, by name: each function at the start
/// of a line named `Test` and then no lower-case letter, as the go
/// command names a test, `TestMain` left out. A name is read from where
/// a declaration would stand and not from the file's syntax: one read
/// that is no test names nothing a test program has, and a test that is
/// not read is run all the same (see `crate::actions`), so neither
/// leaves a test out.
pub(super) fn test_names(source: &str, into: &mut std::collections::BTreeSet<String>) {
    for line in source.lines() {
        let Some(rest) = line.strip_prefix("func Test") else {
            continue;
        };
        let more = rest
            .find(|c: char| !(c.is_alphanumeric() || c == '_'))
            .unwrap_or(rest.len());
        let name = &line["func ".len().."func Test".len() + more];
        if rest.chars().next().is_none_or(|c| !c.is_lowercase()) && name != "TestMain" {
            into.insert(name.to_string());
        }
    }
}

/// What the go command names the test program of a directory of a
/// module, before `.test`: the last element of the package's import
/// path, or the one before it where the last is a major version such as
/// v2 (cmd/go's testBinaryName and DefaultExecName). `go list` says it
/// of no package it is not asked to build the tests of (`-find` and
/// `-test` do not go together), so it is said here. It is written in a
/// path and no action's name, so it may hold what the go command lets a
/// directory of a package hold beside letters and digits (`c++`, `a~b`);
/// "@", which it does not, parts a shard's name from its package's.
pub(super) fn test_named(module: &str, directory: &str) -> Option<String> {
    let path = if directory.is_empty() {
        module.to_string()
    } else {
        format!("{module}/{directory}")
    };
    let name = exec_name(&path)?;
    named(name, true).then(|| name.to_string())
}

/// What the go command names the program it builds of a package, by the
/// package's import path: its last element, or the one before it where
/// the last is a major version such as v2 (the go command's
/// DefaultExecName).
pub(super) fn exec_name(import_path: &str) -> Option<&str> {
    let mut elements = import_path.rsplit('/');
    let last = elements.next()?;
    let name = if version_element(last) && last != import_path {
        elements.next()?
    } else {
        last
    };
    (!name.is_empty()).then_some(name)
}

/// Whether a program's name is one of letters, digits, `.`, `_` and
/// `-`, and, in a path alone, `~` and `+`: a program is named in an
/// action's name and in a path, and one named otherwise is not offered.
pub(super) fn named(name: &str, in_a_path: bool) -> bool {
    !name.is_empty()
        && name != "."
        && name != ".."
        && name.chars().all(|c| {
            c.is_ascii_alphanumeric()
                || matches!(c, '.' | '_' | '-')
                || (in_a_path && matches!(c, '~' | '+'))
        })
}

/// Whether a path element is a major version as the go command reads
/// one: v2 and up, with no leading zero.
fn version_element(element: &str) -> bool {
    let Some(digits) = element.strip_prefix('v') else {
        return false;
    };
    !digits.is_empty()
        && digits.chars().all(|c| c.is_ascii_digit())
        && !digits.starts_with('0')
        && digits != "1"
}

/// The programs of a platform that are offered, each by its name and the
/// directory of its package, in the order of their names: those the go
/// command names, one to a name, of a name that may be offered.
pub(super) fn offered<'a>(
    programs: impl Iterator<Item = (&'a str, &'a str)>,
) -> Vec<(String, String)> {
    let mut named: Vec<(String, String)> = programs
        .filter(|(name, _)| self::named(name, false))
        .map(|(name, directory)| (name.to_string(), directory.to_string()))
        .collect();
    named.sort();
    named.dedup();
    let all = named.clone();
    named.retain(|(name, _)| all.iter().filter(|(other, _)| other == name).count() == 1);
    named
}

/// A program action for each program of a module, `run/<name>`: the
/// program the compile left where the go command keeps programs, run as
/// it is. Two directories the go command names alike leave one program
/// between them, whichever it built last: neither is offered, since
/// which it is nobody can say.
pub(super) fn programs(offered: &[(String, String)]) -> Vec<Action> {
    offered
        .iter()
        .map(|(name, _)| program(name, PROGRAMS, COMPILE.to_string()))
        .collect()
}

/// A program action for each program of a module built apart
/// (`crate::link`) that a link leaves for the worker: the program where
/// its link left it, run as it is.
pub(super) fn linked(offered: &[(String, String)], linked: &crate::link::Linked) -> Vec<Action> {
    offered
        .iter()
        .filter_map(|(name, _)| Some(program(name, crate::link::PROGRAMS, linked.linking(name)?)))
        .collect()
}

/// The program of a name, left in `at` by the action `by`, run as it is.
fn program(name: &str, at: &str, by: String) -> Action {
    Action {
        name: format!("{}/{name}", frontseat_plugin::kinds::RUN),
        command: Some(Command {
            arguments: vec![format!("{at}{name}")],
            ..Default::default()
        }),
        // All the action left: the program, and nothing else.
        inputs: vec![Input::output(by)],
        kind: Some(ActionKind::Program(Default::default())),
        ..Default::default()
    }
}

#[cfg(test)]
mod tests {
    use super::{offered, programs, test_named};
    use frontseat_plugin::Input;

    #[test]
    fn a_shell_can_write_to_its_home_before_go_runs() {
        let workspace = super::written("fresh-home", &[]);
        let status = super::as_planned(&workspace.kept, "sh")
            .args(["-c", r#": > "$HOME/told""#])
            .status()
            .unwrap();
        assert!(status.success());
        assert!(workspace.kept.join("home/told").is_file());
    }

    #[test]
    fn the_tests_a_file_declares_are_read_by_name() {
        let source = "package x\n\nimport \"testing\"\n\nfunc TestA(t *testing.T) {}\nfunc Test(t *testing.T) {}\nfunc Test_b(t *testing.T) {}\nfunc TestÄ(t *testing.T) {}\nfunc Test9(t *testing.T) {}\n\tfunc TestIndented(t *testing.T) {}\nfunc Testable() {}\nfunc TestMain(m *testing.M) {}\nfunc (s *S) TestMethod() {}\nfunc BenchmarkA(b *testing.B) {}\nfunc ExampleA() {}\n// func TestRemarked(t *testing.T) {}\n";
        let mut read = std::collections::BTreeSet::new();
        super::test_names(source, &mut read);
        let names: Vec<&str> = read.iter().map(String::as_str).collect();
        // Testable begins as a test and is none, by the letter after
        // Test; what is indented, a method, a benchmark, an example and
        // a remark are not read, and are run by the last shard if they
        // are tests.
        assert_eq!(names, ["Test", "Test9", "TestA", "Test_b", "TestÄ"]);
    }

    #[test]
    fn a_test_program_is_named_as_the_go_command_names_it() {
        assert_eq!(test_named("example.com/app", "").as_deref(), Some("app"));
        assert_eq!(
            test_named("example.com/app", "cmd/serve").as_deref(),
            Some("serve")
        );
        assert_eq!(test_named("example.com/app/v2", "").as_deref(), Some("app"));
        assert_eq!(
            test_named("example.com/app", "cmd/tool/v3").as_deref(),
            Some("tool")
        );
        // v1 and v0 are names like any other, as the go command has it.
        assert_eq!(
            test_named("example.com/app", "cmd/v1").as_deref(),
            Some("v1")
        );
        assert_eq!(test_named("example.com/app", "c++").as_deref(), Some("c++"));
        assert_eq!(test_named("example.com/app", "cmd/a b"), None);
    }

    #[test]
    fn each_program_is_run_as_the_compile_left_it_and_two_named_alike_are_not_offered() {
        let offered = offered(
            [
                ("serve", "cmd/serve"),
                ("serve", "tools/serve"),
                ("greet", "cmd/greet"),
                ("a b", "cmd/a b"),
            ]
            .into_iter(),
        );
        assert_eq!(offered, [("greet".to_string(), "cmd/greet".to_string())]);
        let offered = programs(&offered);
        let greet = &offered[0];
        assert_eq!(greet.name, "run/greet");
        assert_eq!(
            greet.command.as_ref().unwrap().arguments,
            ["~/go/bin/greet"]
        );
        assert_eq!(greet.inputs, [Input::output("compile")]);
        assert!(greet.is_program());
        assert!(greet.outputs.is_empty() && greet.tools.is_empty());
    }
}
