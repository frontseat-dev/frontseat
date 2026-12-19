//! A module's `//go:generate` directives, run by the go command and by
//! nothing else. Whether a module has any is said by the listing it has
//! already: each first listing of a module says, before any package,
//! each Go file beneath the module that holds a line the go command takes
//! for a directive (`searched!`), by the go command's own test of a line
//! (`isGoGenerate` of its generate package, go1.27.1: `//go:generate` and
//! a space or a tab, at the line's start). A module
//! where one of them is a file `go generate ./...` reaches (`reached`) is
//! given one action that runs them all in place (`go generate ./...`),
//! whose result is what it changed among the module's files
//! (`Action::changes`), and which only `frontseat generate` runs. What a
//! directive says is read by the go command alone, when that action
//! runs: a malformed one fails it, and nothing else.
//!
//! The files searched are a superset of those the go command scans: every
//! Go file beneath the module, whatever its build constraints, a link to
//! one too. Where none is reached, `go generate ./...` would run nothing;
//! where one is that the go command passes by (a constraint excludes it
//! under the `generate` tag, the go.mod's `ignore` names its directory),
//! the action runs and changes nothing.

use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::literal;

/// The shell that says, before a module's first listing runs, each Go
/// file beneath the module (a link to one too) that holds a line
/// beginning `//go:generate` and a space or a tab: a `W`, its path as
/// find names it (`./a/b.go`) and a NUL. Each name goes from find to the
/// shell that tests it as an argument, and is printed with its NUL, so a
/// name that holds a newline is one name. One grep is asked of each batch
/// find gives, and each file of a batch apart only where any of it holds
/// such a line. A file grep cannot read fails the listing, and is never
/// taken for one that holds none; a link that leads to no file is passed
/// by, as it holds no line. Of what every worker's image holds, and of
/// a macOS's alike, which the plugin's own tests run it on.
macro_rules! searched {
    () => {
        concat!(
            "find . -name '*.go' \\( -type f -o -type l \\) -exec sh -c '",
            "grep -qs -e \"^//go:generate[ \t]\" \"$@\"; [ $? -ne 1 ] || exit 0; ",
            "for go in \"$@\"; do [ -f \"$go\" ] || continue; ",
            "if grep -q -e \"^//go:generate[ \t]\" \"$go\"; then printf \"W%s\\0\" \"$go\"; ",
            "elif [ $? -ne 1 ]; then exit 2; fi; done",
            "' directives {} +\n",
        )
    };
}

/// Each file a module's first listing said holds a directive line, as it
/// said it, first of all, before the first package it says (`P` of a graph, `D` of a
/// plain listing), in the order said. A name that is not UTF-8 is read
/// with what it cannot say replaced: it is a name still, and is taken as
/// one `go generate ./...` may reach.
pub(super) fn named(content: &[u8]) -> Vec<String> {
    content
        .split(|byte| *byte == 0)
        .map(|item| item.strip_prefix(b"\n").unwrap_or(item))
        .take_while(|item| !item.starts_with(b"P") && !item.starts_with(b"D"))
        .filter_map(|item| item.strip_prefix(b"W"))
        .map(|name| String::from_utf8_lossy(name).into_owned())
        .collect()
}

/// What a first listing printed after the files it said hold a directive
/// line, which begin it: the rest, read as its shell and the go command
/// wrote it,
/// whatever bytes a name said before them holds.
pub(super) fn listed(content: &[u8]) -> &[u8] {
    let mut rest = content;
    while let Some(after) = rest.strip_prefix(b"W") {
        match after.iter().position(|byte| *byte == 0) {
            Some(end) => rest = &after[end + 1..],
            None => return &[],
        }
    }
    rest
}

/// Whether `go generate ./...`, run where the module is, may reach any of
/// the files its listing named (`named`): one beneath the module, as the
/// go command's pattern walks it (`go help packages`; `matchPackages` of
/// its modload package, go1.27.1), and so not beneath a
/// module nested in it (`nested`, each a directory of the module), nor
/// beneath a directory named `vendor` (one so named that holds Go files
/// is a package the pattern names, its own directories are not), nor a
/// directory named `testdata`, nor a file or a directory whose name begins
/// with `_` or `.`. What the module's own directory is
/// named is none of it.
pub(super) fn reached(named: &[String], nested: &[String]) -> bool {
    named.iter().any(|name| {
        let Some(within) = name.strip_prefix("./") else {
            return false;
        };
        let parts: Vec<&str> = within.split('/').collect();
        let Some((file, directories)) = parts.split_last() else {
            return false;
        };
        let passed = |part: &&str| part.starts_with('_') || part.starts_with('.');
        let above = &directories[..directories.len().saturating_sub(1)];
        if passed(file)
            || directories
                .iter()
                .any(|part| passed(part) || *part == "testdata")
            || above.contains(&"vendor")
        {
            return false;
        }
        !nested.iter().any(|directory| {
            within
                .strip_prefix(directory.as_str())
                .is_some_and(|rest| rest.starts_with('/'))
        })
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
/// (`offline`). It is given what the module's listing is given
/// (`crate::inputs::LISTED`, which takes what is generated into the
/// module) and all of the module whole besides, a fixture's files too,
/// since a directive may read anything of it, less each module nested in
/// it; what its compile is given beside it (`beside`: the fetches, the
/// workspace above it, the modules handed); and every go.mod and archive
/// its lock locks (`whole`), since a directive may run any package of any
/// module it requires (`go tool`, `go run`), as a test may run the go
/// command over its module. A directive may run anything, so it is given
/// every tool the repository pins, the go command first: what is not
/// pinned is not there.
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
    let module = std::iter::once(Input::source_all("**")).chain(
        nested
            .iter()
            .map(|directory| Input::source(format!("!{}/**", literal(directory)))),
    );
    Action {
        tools,
        ..Action::new(frontseat_plugin::kinds::GENERATE, command)
    }
    .inputs([Input::set(crate::inputs::LISTED)])
    .inputs(module)
    .inputs(beside.iter().cloned())
    .inputs(whole.iter().cloned())
    .changes(changed(nested), "")
}
