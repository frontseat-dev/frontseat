use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{literal, NOT_FIXTURES};

/// What the go command reads of a module besides what its files embed:
/// its Go files, and with them the assembly beside them, the headers
/// that includes and the objects linked as they are. A directory named
/// testdata is no package's, and nothing in it is compiled. What a
/// module's files embed is the go command's to say, and each action is
/// given it by name, from what its evaluation said (`crate::listed`).
///
/// A module is built without cgo, so C and what goes with it is left
/// out: the go command refuses it there.
const SOURCES: &[&str] = &[
    "go.mod",
    "go.sum",
    "**/*.go",
    "**/*.s",
    "**/*.h",
    "**/*.syso",
    NOT_FIXTURES,
];

/// go/build.matchFile reads Go imports and build constraints in native
/// source headers. Other files can participate in embed glob matching by
/// name. Compilation takes the selected embed files whole.
pub(super) fn placeholders() -> Vec<String> {
    let mut patterns = vec![
        "**".into(),
        "!**/*.{go,c,cc,cpp,cxx,m,h,hh,hpp,hxx,f,F,for,f90,s,S,sx,swig,swigcxx}".into(),
    ];
    patterns.extend(
        crate::work::MODULE_FILES
            .into_iter()
            .chain(["**/mise.toml", "**/mise.lock"])
            .map(|name| format!("!{name}")),
    );
    patterns
}

/// The names of a module's input sets, as its actions read them: what
/// it is checked and tested from, what it is built from, which is that
/// but its tests, and what gofmt reads.
pub(super) const TESTED: &str = "sources";
pub(super) const BUILT: &str = "module";
pub(super) const FORMATTED: &str = "formatted";
/// What is listed of a module: everything of it (`listed`), and what it
/// is built and tested from (`IMPORTED`), each of its Go files but its
/// tests given as far as its imports (`EXCERPTED`), as the go command
/// reads one where it lists packages, so that an edit that keeps a
/// file's imports lists nothing again.
pub(super) const LISTED: &str = "listed";
pub(super) const IMPORTED: &str = "imported";

/// The Go files of a module the go command reads only as far as their
/// imports where it lists packages (`crate::excerpt`): each but a test,
/// which it reads whole for the tests it holds.
pub(super) const EXCERPTED: &[&str] = &["**/*.go", "!**/*_test.go"];

/// `EXCERPTED`, as a set says it.
pub(super) fn excerpted() -> Vec<String> {
    EXCERPTED
        .iter()
        .map(|pattern| pattern.to_string())
        .collect()
}

/// The inputs of a module, by name, less each module nested in it, which
/// is a module of its own: the go command stops at its go.mod.
pub(super) fn input_sets(nested: &[String]) -> Vec<InputSet> {
    // A directory's name is a name, and is written as one.
    let nested = || {
        nested
            .iter()
            .map(|directory| format!("!{}/**", literal(directory)))
    };
    let sources = || SOURCES.iter().map(|v| v.to_string()).chain(nested());
    // What a module that requires this one is built from: what it is
    // compiled from but its tests. What its packages embed, which may be
    // anything of it, its Plan hands by name, as its evaluations said
    // (KeepInterface.files): a change to anything else of it is nothing to
    // what requires it.
    let module = sources().chain(std::iter::once("!**/*_test.go".to_string()));
    // What the go command is asked what a module is made of from: all of
    // it, beneath a directory whose name begins with a dot too, as an
    // embed pattern takes it ("all:static", ".c*/a.json"), since which of
    // its files are built and embedded is the go command's to say; and
    // what a generator writes into it with it.
    let listed = std::iter::once(Input::source_all("**")).chain(nested().map(Input::source));
    vec![
        InputSet {
            name: LISTED.into(),
            inputs: listed.collect(),
            accepts_generated: true,
            excerpted: crate::graph::excerpted(""),
            placeholders: placeholders(),
        },
        InputSet {
            name: IMPORTED.into(),
            inputs: sources().map(Input::source).collect(),
            accepts_generated: true,
            excerpted: excerpted(),
            ..Default::default()
        },
        // What a module is linted, compiled and tested from.
        InputSet {
            name: TESTED.into(),
            inputs: sources().map(Input::source).collect(),
            accepts_generated: true,
            ..Default::default()
        },
        InputSet {
            name: BUILT.into(),
            inputs: module.map(Input::source).collect(),
            accepts_generated: true,
            ..Default::default()
        },
        // What gofmt reads: the module's Go files, a fixture's left out
        // as from every set, and nothing they are built with.
        InputSet {
            name: FORMATTED.into(),
            inputs: ["**/*.go", NOT_FIXTURES]
                .into_iter()
                .map(str::to_string)
                .chain(nested())
                .map(Input::source)
                .collect(),
            accepts_generated: true,
            ..Default::default()
        },
    ]
}
