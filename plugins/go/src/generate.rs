//! A module's `//go:generate` directives, run by the go command and by
//! nothing else: one evaluation of each module says whether it has any
//! (`go generate -n`), and a module that has some is given one action
//! that runs them all in place (`go generate ./...`), whose result is
//! what it changed among the module's files (`Action::changes`). Nothing
//! is read out of what `go generate -n` prints but whether it printed a
//! directive: it joins a directive's words with spaces, and cannot see
//! what an earlier directive would make.

use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{literal, Evaluation};

/// The name of the evaluation that asks the go command whether a module
/// has a directive.
pub(super) fn evaluation() -> String {
    format!("{}/generate", frontseat_plugin::kinds::EVALUATE)
}

/// The evaluation of whether a module has a directive: `go generate -n`
/// over every package of the module, with the tags it is built with,
/// which prints each directive's command to its standard error and runs
/// none. Asked as each action of the module is told (offline, without
/// cgo, which decide which files are scanned), and of the module alone:
/// it reads no package a file imports, so it is given neither what was
/// fetched nor the workspace above it, and reads no vendor directory
/// (`-mod=readonly`), of which it is given no list. It is given the
/// module's files the go command scans whole (`crate::inputs::TESTED`),
/// and, of a go before graphs were pruned that replaces a module by a
/// directory, whose go command reads the go.mod of each module of its
/// graph before it lists anything, the whole repository too.
pub(super) fn evaluate(tags: &[String], whole: bool) -> Action {
    let arguments =
        crate::listed::of_every_package(&["go", "generate", "-n", "-mod=readonly"], tags);
    let command = Command::new(arguments)
        .env("CGO_ENABLED", "0")
        .env("GOPROXY", "off")
        .env("GOSUMDB", "off")
        .env("GOWORK", "off")
        .env("MISE_GO_SET_GOBIN", "false");
    Action::new(evaluation(), command)
        .tool("go")
        .evaluate(ResultSource::stderr())
        .inputs([Input::set(crate::inputs::TESTED)])
        .inputs(whole.then(Input::whole_repository))
}

/// Whether the evaluation of the module at `root` printed a directive:
/// any line that is not one of the go command's own (`go: `), as it says
/// a pattern matched nothing. None where it did not run.
pub(super) fn directed(evaluations: &[Evaluation], root: &str) -> bool {
    crate::graph::left(evaluations, root, &evaluation()).is_some_and(|evaluated| {
        String::from_utf8_lossy(&evaluated.content)
            .lines()
            .any(|line| !line.trim().is_empty() && !line.starts_with("go: "))
    })
}

/// What a module's producer may change: every file of the module, less
/// each module nested in it, which is a module of its own, in which the
/// go command generates nothing.
pub(super) fn changed(nested: &[String]) -> Vec<String> {
    std::iter::once("**".to_string())
        .chain(
            nested
                .iter()
                .map(|directory| format!("!{}/**", literal(directory))),
        )
        .collect()
}

/// The producer of a module with directives: `go generate ./...` where
/// the module is, with the tags it is built with, told as its compile is
/// (`offline`), given all of the module (`crate::inputs::GENERATING`) and
/// what its compile is given beside it (`beside`: the fetches, the
/// workspace above it, the modules handed), and every go.mod and archive
/// its lock locks (`whole`), since a directive may run any package of
/// any module it requires (`go tool`, `go run`), as a test may run the
/// go command over its module. A directive may run anything, so it is
/// given every tool the repository pins, the go command first: what is
/// not pinned is not there.
pub(super) fn producer(
    repo: &Repository,
    nested: &[String],
    command: Command,
    beside: &[Input],
    whole: &[Input],
) -> Action {
    let mut tools = vec!["go".to_string()];
    for tool in repo.tools() {
        if !tools.iter().any(|name| name == tool) {
            tools.push(tool.to_string());
        }
    }
    Action {
        tools,
        ..Action::new(frontseat_plugin::kinds::GENERATE, command)
    }
    .inputs([Input::set(crate::inputs::GENERATING)])
    .inputs(beside.iter().cloned())
    .inputs(whole.iter().cloned())
    .changes(changed(nested), "")
}
