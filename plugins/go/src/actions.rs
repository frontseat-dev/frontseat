use crate::manifest::Entry;
use crate::plugin;
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{join, literal, up_from};
use frontseat_plugin::{kinds, placeholders};

/// What the two profiles mean for the go command. Development leaves the
/// compiler's optimisations and inlining off, so that a debugger sees the
/// program as it is written, given where its source is (a program names
/// its files by their packages). Production is compiled with them.
///
/// A module is installed, which compiles every package of it and leaves
/// each program where the go command keeps programs: go/bin in the
/// action's home. Either way no path of the machine that built it is
/// left in a program, so that one is the same wherever it is built, and
/// whatever is made from it is known by the same name.
fn compile(profile: Profile) -> &'static [&'static str] {
    match profile {
        Profile::Production => &["go", "install", "-trimpath"],
        _ => &["go", "install", "-trimpath", UNOPTIMIZED],
    }
}

/// The linker's flag that sets the variables the `version` option names,
/// each to what the host fills for it; nothing, where it names none. The
/// linker sets a variable where the package that declares it is linked
/// in, and says nothing where it is not, so one list serves every module
/// it is set for.
fn linked_version(variables: &[String], manifest: &str) -> Result<Option<String>, Error> {
    let mut sets = Vec::with_capacity(variables.len());
    for written in variables {
        let wrong = |why: &str| {
            Error::invalid(
                "invalid-version-variable",
                manifest,
                format!("version holds {written:?} for this module, {why}"),
                "Write each as <package>.<variable>=<what>, as github.com/acme/greet/internal/build.Version=version, where <what> is version, tag, commit or unit.",
            )
        };
        let Some((variable, what)) = written.split_once('=') else {
            return Err(wrong("which sets a variable to nothing"));
        };
        let filled = match what {
            "version" => placeholders::VERSION,
            "tag" => placeholders::TAG,
            "commit" => placeholders::COMMIT,
            "unit" => placeholders::UNIT,
            _ => return Err(wrong("which is set to nothing a release has")),
        };
        // A package's path and a variable's name, as the linker reads
        // them: nothing that would end the flag or begin another.
        let named = variable.rsplit_once('.').is_some_and(|(package, name)| {
            !package.is_empty()
                && package
                    .chars()
                    .all(|c| c.is_ascii_alphanumeric() || "._~/-".contains(c))
                && name.starts_with(|c: char| c.is_ascii_alphabetic() || c == '_')
                && name.chars().all(|c| c.is_ascii_alphanumeric() || c == '_')
        });
        if !named {
            return Err(wrong("which names no variable of a package"));
        }
        if variables
            .iter()
            .filter(|other| other.split_once('=').is_some_and(|(v, _)| v == variable))
            .count()
            > 1
        {
            return Err(wrong("which sets a variable set twice"));
        }
        sets.push(format!("-X {variable}={filled}"));
    }
    Ok((!sets.is_empty()).then(|| format!("-ldflags={}", sets.join(" "))))
}

/// Where the go command installs a module's programs, in the action's
/// home: its GOPATH there, which nothing sets to anything else. Each is
/// named after its directory, as the go command names it, and of two it
/// names alike it leaves one.
///
/// Which of a module's packages are programs is the go command's to
/// say, by its build constraints, its go.mod and the worker it runs on,
/// and a module may have none: so the directory is one a compile may
/// not leave.
pub(super) const PROGRAMS: &str = "~/go/bin/";

/// The compiler's optimisations and inlining left off, in every package.
const UNOPTIMIZED: &str = "-gcflags=all=-N -l";

/// The actions of a module that another place names: the compile, whose
/// programs a run is given, and the checks, by the names their findings
/// are asked by.
pub(super) const COMPILE: &str = kinds::COMPILE;
const LINT: &str = kinds::LINT;
use crate::inputs::{BUILT, FORMATTED, IMPORTED, TESTED};
const FORMAT: &str = kinds::FORMAT;
/// What builds the test programs of a module's packages: a compile, of
/// the tests, the first of them by this name and each other a piece of
/// it, `compile-tests/<n>`.
const COMPILE_TESTS: &str = "compile-tests";

/// What the go command said of a module (`crate::listed`), as its
/// actions are planned from it.
#[derive(Clone, Copy)]
pub(super) struct Found<'a> {
    /// The directories of its packages, on any worker.
    pub(super) packages: &'a [String],
    /// The modules nested in it, each a module of its own.
    pub(super) nested: &'a [String],
    /// Its packages that have tests.
    pub(super) tested: &'a [Tested],
    /// Its programs, for each platform its entity ships for.
    pub(super) shipped: &'a [Shipped],
    /// The files its packages embed, within it.
    pub(super) embeds: &'a [String],
    /// The files its packages' tests embed, within it.
    pub(super) test_embeds: &'a [String],
    /// What it is handed of the modules of the workspace it is built
    /// with, each where its go command looks for it (`crate::plugin`).
    pub(super) handed: &'a [Input],
    /// What it reads of each fetch.
    pub(super) fetched: &'a [Input],
    /// What a test it runs reads of each fetch: every go.mod and archive
    /// the module may be built with, narrowed by nothing, since a test
    /// may run the go command over its module or its workspace, which
    /// reads what it reads, whatever the module's packages import: the
    /// one action that gathers them (`crate::work::gathered_whole`).
    pub(super) fetched_whole: &'a [Input],
    /// What it reads of the repository's workspace above it, where it is
    /// built in one (`crate::work::files`).
    pub(super) work: &'a [Input],
    /// Whether the go command builds what it is built with of other
    /// modules from a vendor directory: nothing is then compiled of it
    /// apart, which would be compiled from a module cache it does not
    /// have, and each action compiles it from there.
    pub(super) vendored: bool,
    pub(super) dependencies: Option<&'a str>,
    /// How its packages are vetted one at a time, where they are
    /// (`crate::vet`): its lint is then no more.
    pub(super) apart: Option<&'a crate::vet::Planned>,
    /// How its programs are built one package at a time, where they are
    /// (`crate::link`): its compile and its packages are then no more.
    pub(super) linked: Option<&'a crate::link::Linked>,
}

/// A directory of a module whose package has tests, by the names of
/// those its files declare.
#[derive(Default)]
pub(super) struct Tested {
    /// The directory, within the module; empty for the module's own.
    pub(super) directory: String,
    /// The tests its files declare, by name, in order: read only where
    /// they are cut into shards.
    pub(super) names: std::collections::BTreeSet<String>,
    /// Whether the go command builds its tests on every worker, and so
    /// leaves its test program wherever its tests are compiled.
    pub(super) everywhere: bool,
}

/// The programs of a module the go command builds for a platform its
/// entity ships for, each by the name of its target and its directory.
pub(super) struct Shipped {
    pub(super) os: String,
    pub(super) arch: String,
    pub(super) programs: Vec<(String, String)>,
}

/// Each file named, as an input that names it alone.
fn named(files: &[String]) -> impl Iterator<Item = Input> + '_ {
    files.iter().map(|file| Input::source(literal(file)))
}

/// What lists the packages a module is built with, and where it leaves
/// what it listed: in the action's home, which is the host's own place
/// in an action's root, where no file of a repository is. Beneath the
/// module it would be where a file of the module's may be, which an
/// action is handed and cannot write over.
const LIST_DEPENDENCIES: &str = "list-dependencies";
const MODULE: &str = "~/built-with/go.mod";
const SUMS: &str = "~/built-with/go.sum";
const ALL_PACKAGES: &str = "~/built-with/packages";
const EXTERNAL: &str = "~/built-with/external";

/// What `list-dependencies` leaves beside the module that stands in: the
/// import path of each package of another module of the workspace, or
/// of one the module's go.mod replaces with a directory, that the module
/// and its tests are built with, a line each, sorted. A file of its own,
/// so that what compiles what the module is built with from outside,
/// which reads the module that stands in, is not changed by an import
/// of the workspace.
const BUILT_IN_WORKSPACE: &str = "~/built-with-workspace";

/// What compiles the packages a module is built with, and where it
/// leaves them: the go command's own build cache, in the action's home,
/// where the go command of every action given it looks first.
const COMPILE_DEPENDENCIES: &str = "compile-dependencies";
const COMPILE_DEPENDENCIES_UNOPTIMIZED: &str = "compile-dependencies-unoptimized";

/// What compiles, over one of those caches, the packages of the
/// workspace a module is built with (`BUILT_IN_WORKSPACE`), and leaves
/// the cache with them in it at the same place: each of its own is named
/// as the one it is made over, `compile-workspace` for
/// `compile-dependencies` and so on.
const COMPILE_WORKSPACE: &str = "compile-workspace";
const BUILD_CACHE: &str = "~/.cache/go-build/";

/// What compiles the standard library, once for every module of the
/// repository built with the same flags: a shared build, which belongs to
/// no module (`standard_library`). Each layer of what a module is built
/// with from outside starts from the one compiled with its own flags.
const COMPILE_STD: &str = "compile/std";

/// What `list-dependencies` asks of each package the module's packages
/// and their tests are built with, the module's own among them: a line
/// `P` for a standard package, `E` for a fetched package, and
/// for a fetched module's a line `M`, the module
/// and the version the go command resolved it to. Nothing is
/// written of a package built again for a test (`.ForTest`), which is
/// built from the module's source; of one the go command could not
/// load or that imports one (`.Incomplete`), which the module's own
/// actions say; of one the standard library keeps of another module
/// (`vendor/…`), which the go command builds for what imports it and
/// takes by no name; nor of a package of the module. A package of a
/// module of the workspace or of one replaced with a directory, whose
/// source is the repository's (a go.mod replaces a module with nothing
/// else, `crate::manifest`), is a line `W` and its import path.
const BUILT_WITH_ASKED: &str = concat!(
    "{{if not .ForTest}}{{if not .Incomplete}}",
    r#"{{if .Standard}}{{if ne (printf "%.7s" .ImportPath) "vendor/"}}P {{.ImportPath}}{{end}}"#,
    // Go marks every module named by go.work as Main. Only the
    // consumer itself must stay out of its workspace cache.
    "{{else}}{{with .Module}}{{if .Main}}{{if ne .Path CURRENT_MODULE}}W {{$.ImportPath}}{{end}}{{else}}",
    r#"{{if not .Replace}}E {{$.ImportPath}}{{"\n"}}M {{.Path}} {{.Version}}{{else}}W {{$.ImportPath}}{{end}}"#,
    "{{end}}{{end}}{{end}}{{end}}{{end}}",
);

pub(super) fn dependency_template(module: &str) -> String {
    BUILT_WITH_ASKED.replace("CURRENT_MODULE", &crate::link::quoted(module.as_bytes()))
}

/// Takes the graph's listing or runs go list and leaves, in `built-with` in its
/// home, a module that stands in for this one to what compiles what it
/// is built with: `packages`, the import path of each package listed, a
/// line each; a go.mod that requires each module one of them is of, at
/// the version the go command resolved it to here, among the modules of
/// the workspace this one was handed; and the module's go.sum, whole:
/// which of its lines the go command asks for is the go command's to
/// know (the go.mod of every module it reads to resolve the others,
/// which for a module written before Go 1.17 is all it requires). It
/// holds nothing of the module's source, no path and no time, and is
/// sorted: a change to the source that changes no package the module is
/// built with leaves the same bytes. A shell's, since an action is one
/// command and the go command writes what it lists to its output; no
/// line is a pipe, of which a shell says only how the last command
/// ended.
///
/// The external list omits standard packages already supplied by the
/// shared standard library. Keep the full list for vet and for builds
/// without that library. Merge sums from every workspace module and
/// go.work.sum. A partial listing (exit 1) leaves diagnostics to the
/// module's own actions. Other failures must not populate the cache.
const START_LISTING: &str = concat!("set -e\n", "at=$HOME/built-with\n", "mkdir -p \"$at\"\n",);
const LISTING: &str = concat!(
    "sed -n 's/^E //p' \"$at/listed\" > \"$at/external\"\n",
    "sed -n 's/^[EP] //p' \"$at/listed\" > \"$at/packages\"\n",
    "sort -u -o \"$at/packages\" \"$at/packages\"\n",
    "version=$(go env GOVERSION)\n",
    "printf 'module frontseat.invalid/built-with\\n\\ngo %s\\n\\n' \"${version#go}\" > \"$at/go.mod\"\n",
    "sed -n 's/^M /require /p' \"$at/listed\" >> \"$at/go.mod\"\n",
    "sed -n 's/^W //p' \"$at/listed\" > \"$HOME/built-with-workspace\"\n",
    "rm \"$at/listed\"\n",
    ": > \"$at/sums\"\n",
    "if [ -f go.sum ]; then cat go.sum >> \"$at/sums\"; echo >> \"$at/sums\"; fi\n",
    "work=$(go env GOWORK)\n",
    "if [ -n \"$work\" ] && [ \"$work\" != off ]; then\n",
    "  if [ -f \"$work.sum\" ]; then cat \"$work.sum\" >> \"$at/sums\"; echo >> \"$at/sums\"; fi\n",
    "  go list -m -f '{{.Dir}}/go.sum' > \"$HOME/sums\"\n",
    "  while IFS= read -r sum; do if [ -f \"$sum\" ]; then cat \"$sum\" >> \"$at/sums\"; echo >> \"$at/sums\"; fi; done < \"$HOME/sums\"\n",
    "  rm \"$HOME/sums\"\n",
    "fi\n",
    "sed '/^$/d' \"$at/sums\" > \"$at/lines\"\n",
    "sort -u -o \"$at/go.sum\" \"$at/lines\"\n",
    "rm \"$at/sums\" \"$at/lines\"\n",
);

/// Go has no command to export a deterministic GOCACHE. Its v1 index
/// records the compilation time even for ordinary builds, which never
/// reuse cached test results. Check the exact layout written by
/// cmd/go/internal/cache, then zero only that time. Comparing the record
/// as text preserves full-width decimal fields without numeric conversion.
/// Process a batch per invocation and leave inherited entries untouched.
const NORMALIZE_CACHE: &str = r#"unread=$(find "$cache" -type f -name '*-a' \( ! -size 175c -print -o -exec awk '
    function id(s) { return length(s) == 64 && s ~ /^[0-9a-f]+$/ }
    function decimal(s) {
        return s ~ /^(0|[1-9][0-9]*)$/ && (length(s) < 19 ||
            (length(s) == 19 && "x" s <= "x9223372036854775807"))
    }
    BEGIN {
        for (i = 1; i < ARGC; i++) {
            file = ARGV[i]
            if ((getline < file) != 1) exit 1
            close(file)
            if (NF != 5 || !id($2) || !id($3) || !decimal($4) || !decimal($5) ||
                $0 != sprintf("v1 %s %s %20s %20s", $2, $3, $4, $5)) {
                print file
                exit
            }
            if ($5 != "0") {
                printf "v1 %s %s %20s %20s\n", $2, $3, $4, "0" > file
                if (close(file) != 0) exit 1
            }
        }
    }
' {} + \))
if [ -n "$unread" ]; then
    echo "$0: an entry of the go command's build cache is not as it is known to write one, so none is left: $unread" >&2
    rm -rf "$cache"
    mkdir "$cache"
fi
"#;

/// A go command run by xargs, which says of a command that failed only
/// that one did, and each xargs otherwise: this says which. One that
/// ends with 1 could not list or build something, and is passed by;
/// one that ends otherwise fails the action.
const PASSED_BY: &str = "'\"$@\" || [ $? -eq 1 ]'";

// Go defaults to Library/Caches on macOS. Resolve the staged cache
// against the action's HOME after the repository environment is applied.
// Prevent Go from scanning and deleting fixed-date files on close.
// Consumers publish only their programs or reports, never this marker.
macro_rules! use_build_cache {
    () => {
        r#"export GOCACHE="$HOME/.cache/go-build"; mkdir -p "$GOCACHE"; date +%s > "$GOCACHE/trim.txt"; "#
    };
}

fn with_build_cache(arguments: Vec<String>) -> Vec<String> {
    [
        "sh".into(),
        "-ec".into(),
        concat!(use_build_cache!(), r#"exec "$@""#).into(),
        "go-cache".into(),
    ]
    .into_iter()
    .chain(arguments)
    .collect()
}

// Go keys cached vet facts by flags. Use exactly the same invocation in
// the dependency layer and in module lint, including the output format.
macro_rules! module_vet {
    () => {
        "go vet -json -trimpath"
    };
}

/// What vet learns of each package compiled apart (its facts: which
/// function is a printf wrapper, say), which it reads of every package
/// a package it analyses imports, and the go command keeps in its build
/// cache beside what it compiled: the lines a cache that lint and
/// `compile-tests` are given holds them by, so that neither has vet
/// analyse the standard library or a fetched module again.
///
/// The go command keeps the facts of a package by how it was vetted:
/// whether as a package named to it or as one imported by such a
/// package (Go 1.27.3, `src/cmd/go/internal/work/action.go:874-877`),
/// and by the flags vet is given, which are the analyses `go test` runs
/// rather than all of them, and others for the standard library under
/// `go test`, and which hold the build tags as they are written to `go
/// vet` (`work/exec.go:1349-1411`, `vet/vetflag.go`). So these are what
/// a module that stands in for this one, of one package, has the go
/// command learn: that package imports each package that was compiled
/// and that any package may import (none of an `internal` directory),
/// and is vetted as the module's lint vets and as the module's tests'
/// compile vets, with the build tags written as each writes them; each
/// package it imports, and each those import, is vetted as an import.
/// What it says of itself is nothing, and the program `go test` links
/// of it is no part of what is left.
///
/// A go command that ends with 1 (a package that could not be compiled,
/// and what imports it, is not vetted) is passed by: lint and the
/// tests' compile vet what is not found, as they do without a cache.
/// One that ended otherwise fails the action. Each line, by its number:
///
/// 1. where anything was compiled;
/// 2. to 4. the module that stands in, in the action's home, which is
///    its own and where nothing was before it, requiring what the one
///    listed does, at the same versions;
/// 5. and 6. its one package, of a file of its own and of its tests,
///    which imports each package compiled that may be imported, by a
///    line each;
/// 7. the build tags, as the module's lint and its tests' compile
///    write them: none where there is none;
/// 8. to 10. the package vetted, by `go vet` and by `go test`;
/// 11. what was kept in the action's home is no more.
const VETTED: &str = concat!(
    "if [ -s \"$HOME/loadable\" ]; then\n",
    "v=$HOME/vetted; rm -rf \"$v\"; mkdir \"$v\"\n",
    "cp go.mod \"$v/go.mod\"\n",
    "if [ -f go.sum ]; then cp go.sum \"$v/go.sum\"; fi\n",
    "printf 'package vetted\\n' > \"$v/vetted_test.go\"; printf 'package vetted\\n' > \"$v/vetted.go\"\n",
    "sed -e '/^internal$/d' -e '/^internal\\//d' -e '/\\/internal$/d' -e '/\\/internal\\//d' -e 's/.*/import _ \"&\"/' \"$HOME/loadable\" >> \"$v/vetted.go\"\n",
    "bare=${tags#-tags=}; if [ -n \"$bare\" ]; then set -- -tags \"$bare\"; else set --; fi\n",
    "cd \"$v\"\n",
    module_vet!(),
    " \"$@\" . || [ $? -eq 1 ]\n",
    "go test -c -trimpath \"$@\" -o \"$HOME/vetted-tests/\" . || [ $? -eq 1 ]\n",
    "cd \"$HOME\"; rm -rf \"$v\" \"$HOME/vetted-tests\"\n",
    "fi\n",
);

/// Which packages a cache is compiled of, and where the go command runs
/// to compile them: the lines that say so, of the script that compiles
/// them (`alike_whichever_run`).
///
/// Those a module is built with from outside are listed in the module
/// that stands in (`LISTING`), and compiled there, into the cache of the
/// standard library compiled as they are (`standard_library`).
const FROM_OUTSIDE: &str = "cd \"$HOME/built-with\"\n";

/// The standard library, whole, is compiled where nothing of a module
/// is, the action's home, into a cache of nothing: no go.mod is read, and
/// the go command keeps each package by what it was compiled from alone,
/// which is the same for every module built with the same flags, whatever
/// its go.mod says. It is told to take no workspace, as one of the
/// repository's is above the action's home. A go command that ends with
/// 1 is passed by, as a layer's is: a module's own actions say what is
/// wrong. Nothing is then listed: the library is compiled by name.
const STANDARD: &str = concat!(
    "cd \"$HOME\"\n",
    "GOWORK=off \"$@\" std || [ $? -eq 1 ]\n",
    "listed=\n",
);

/// Those of the workspace are listed beside it (`BUILT_IN_WORKSPACE`),
/// and compiled where the module is, under the workspace arranged for
/// it, as each action of the module compiles them: the go command keeps
/// a package of a module of the workspace by the version the module
/// requires it at, which is that workspace's to say.
const IN_WORKSPACE: &str = "listed=$HOME/built-with-workspace\n";

/// Runs the go build it is given over the packages listed, where `from`
/// says (`FROM_OUTSIDE`, `STANDARD`, `IN_WORKSPACE`), and then makes the go
/// command's build cache the same as any other run's (`COMPILED_AT`): a
/// shell's, since an action is one command, of what every worker's
/// image holds (xargs, find, awk, rm, date), each of which fails
/// it by name where it is not there. No line is a pipe, of which a shell
/// says only how the last command ended. Each line, by its number:
///
/// 1. any step that fails ends the action, failed;
/// 2. and 3. the cache is there, where nothing is built too, and is
///    where this action says it leaves it (`BUILD_CACHE`), which the go
///    command of this shell is told: a repository's environment, set
///    after an action's own, may say where the go command keeps one
///    (`GOCACHE`, `XDG_CACHE_HOME`), and what was left there would be
///    no output of this action, which would fail for want of it;
/// 4. read the build tags and suppress Go's cache cleanup for this action.
///    On a recording worker even new files can appear old enough for
///    DiskCache.Trim to delete when Go closes the cache. Remove the
///    temporary marker before publishing the result.
///
/// then where the go command runs, and what it compiles (`from`);
///
/// 5. where packages are listed, those the go command can load there
///    (`go list -e`, `.Incomplete`), kept in the action's home: a
///    package of a fetched module that imports one of the workspace,
///    and whatever imports it, cannot be in the module that stands in,
///    which holds nothing of the workspace, and the go command builds
///    nothing of a run in which one package does not load. They are
///    compiled by the module's own actions. xargs hands the go command
///    the packages by name, in as many runs as their names need, so
///    that no number of them is more than a command may be given;
/// 6. those are built: the go command given none builds the directory
///    it is in. A build that fails is passed by, as a listing is
///    (`PASSED_BY`), and the cache holds what was compiled: the
///    module's own actions say what does not compile, as they do
///    without a cache, and the go command takes from a cache only what
///    was compiled from what it would compile. What the go command said
///    of it is in what the action printed. A go command that ended
///    otherwise, ended from outside or not there, fails the action:
///    nothing is kept of a failed action, so the next build compiles
///    again, where a cache of part of the packages would be kept, and
///    found, for as long as the module is built with the same. The
///    module's own actions, which wait for this one, are then not run
///    in that build; what ends the go command here ends theirs as
///    well, which compile the same packages and their own;
///
/// then, where it is told to, what vet learns of those packages
/// (`VETTED`);
///
/// 7. what was kept in the action's home is no more;
/// 8. remove trim.txt and normalize the index. The virtual filesystem
///    can report the same modification time for new and inherited files.
///    On an unknown format leave an empty cache for the consuming build.
fn alike_whichever_run(from: &str, vetted: bool) -> String {
    format!(
        concat!(
            "set -e\n",
            "cache=$HOME/.cache/go-build\n",
            "mkdir -p \"$cache\"; export GOCACHE=\"$cache\"\n",
            "tags=$1; shift\n",
            "date +%s > \"$cache/trim.txt\"\n",
            "{from}",
            "if [ -s \"$listed\" ]; then xargs sh -c {passed_by} \"$0\" go list -e \"$tags\" -f '{{{{if not .Incomplete}}}}{{{{.ImportPath}}}}{{{{end}}}}' < \"$listed\" > \"$HOME/loadable\"; fi\n",
            "if [ -s \"$listed\" ]; then xargs sh -c {passed_by} \"$0\" \"$@\" < \"$HOME/loadable\"; fi\n",
            "{vetted}",
            "rm -f \"$HOME/loadable\"\n",
            "rm -f \"$cache/trim.txt\"\n",
            "{normalize}",
        ),
        from = from,
        normalize = NORMALIZE_CACHE,
        passed_by = PASSED_BY,
        vetted = if vetted { VETTED } else { "" },
    )
}

/// Compiles the packages a module is built with, the standard library's
/// and other modules', and leaves the go command's build cache of them,
/// which the module's compile, its tests' compile and its lint are
/// given: each then compiles the module, and what it requires of the
/// workspace, and finds the rest compiled. It reads what
/// `list-dependencies` left and what each fetch left, and no source of
/// the module or of the workspace: a change to the source that changes
/// no package the module is built with is no change to it.
///
/// The go command keeps a compiled package by all it was compiled from
/// (its files' contents, its flags, its compiler and what it imports),
/// so one given a cache made otherwise, with other flags or for other
/// sources, compiles what it does not find there and makes the same
/// program. `flags` are those of the compile it is for, which the cache
/// is kept by too. `vetted` where an action given it vets (`VETTED`):
/// what vet learns of each package is kept beside it.
///
/// The go command also keeps in its build cache what it read of each
/// directory of packages, by where the directory is and, of its own
/// library's, by when each file was written (its module index): what
/// would make the cache another wherever the go command or the modules
/// were at another path or written at another time. This one is told
/// to keep none (`GODEBUG=goindex=0`, the go command's own setting, of
/// this action alone: the module that stands in is the plugin's, and
/// no go.mod of the repository's is read for it). It then reads each
/// directory itself, and compiles the same.
///
/// It is given to actions that leave no cache themselves, and to what
/// compiles the workspace's packages over it, which hands it on
/// (`IN_WORKSPACE`): the go command, as it ends, removes from a cache
/// what it did not use and finds older than five days, once a day, and
/// a file an action is given is dated as no file an action writes is.
/// So an action given a cache more than a day old removes, from its own
/// copy, what it did not use: after it has built, and nothing of what it
/// leaves.
fn compile_dependencies(
    name: &str,
    flags: &[&str],
    tags: &[String],
    fetched: &[Input],
    vetted: bool,
    std: Option<Input>,
) -> Action {
    // A shared standard library already contains every standard package.
    // Vet still needs the exact set of packages for which to learn facts.
    let packages = if vetted || std.is_none() {
        ALL_PACKAGES
    } else {
        EXTERNAL
    };
    let from = format!(
        "{FROM_OUTSIDE}listed={}\n",
        packages.rsplit('/').next().unwrap()
    );
    let mut action = compiling_apart(name, &from, flags, tags, vetted)
        .inputs([MODULE, SUMS, packages].map(Input::output))
        .inputs(std)
        .inputs(fetched.iter().cloned());
    if let Some(command) = action.command.as_mut() {
        command.environment.insert("GOWORK".into(), "off".into());
    }
    action
}

/// Compiles, over the cache `over` left, the packages of the other
/// modules of the workspace that a module is built with
/// (`BUILT_IN_WORKSPACE`), and leaves that cache with them in it, which
/// the module's actions are given in its place: each then compiles the
/// module alone. It runs where the module is, under the workspace
/// arranged for it, as they do, given the module's go.mod and go.sum,
/// what each fetch left and the modules of the workspace it is handed,
/// and no other file of the module: a change to the module that changes
/// none of those is no change to it, and a change to a module of the
/// workspace compiles that module's packages, and what imports them,
/// once for every action of the module.
///
/// What was compiled is kept by all it was compiled from, as every
/// package is: a module of the workspace given otherwise than this one
/// compiled it is compiled again by the action given the cache, and
/// makes the same. It is told to keep no module index, as `over` was
/// (`compile_dependencies`).
///
/// It keeps nothing of what vet learns of those packages: lint and the
/// tests' compile vet them themselves, which costs each about a second
/// for this repository's command line, where learning it here, before
/// either may start, cost six.
fn compile_workspace(
    name: &str,
    over: &str,
    flags: &[&str],
    tags: &[String],
    given: &[&[Input]],
    locked: bool,
) -> Action {
    let manifests: &[String] = &["go.mod".into(), "go.sum".into()];
    compiling_apart(name, IN_WORKSPACE, flags, tags, false)
        .inputs([Input::output(BUILT_IN_WORKSPACE), Input::output(over)])
        .inputs(named(&manifests[..if locked { 2 } else { 1 }]))
        .inputs(given.iter().flat_map(|inputs| inputs.iter().cloned()))
}

/// What compiles a cache apart: the go build of the flags given, of
/// what `from` lists, told to keep no module index, and leaving the
/// cache (`alike_whichever_run`).
fn compiling_apart(
    name: &str,
    from: &str,
    flags: &[&str],
    tags: &[String],
    vetted: bool,
) -> Action {
    compile_resources(Action::new(name, apart(name, from, flags, tags, vetted)))
        .tool("go")
        .output(Output::required(BUILD_CACHE))
}

// The go command derives its default package parallelism from GOMAXPROCS.
// Pin it in the command so embedded and remote builds run the same tool.
pub(super) fn compile_resources(mut action: Action) -> Action {
    const CPU: u32 = 4;
    action
        .command
        .as_mut()
        .unwrap()
        .environment
        .insert("GOMAXPROCS".into(), CPU.to_string());
    action.resources(CPU, 4 << 30)
}

/// Only a known matching worker can supply a target's native library.
/// Without execution information keep every explicit target distinct.
pub(super) fn cross_target<'a>(
    repo: &Repository,
    target: (&'a str, &'a str),
) -> Option<(&'a str, &'a str)> {
    (repo.execution_platform().and_then(|p| p.split_once('/')) != Some(target)).then_some(target)
}

pub(super) fn std_input(
    repo: &Repository,
    platform: Option<(&str, &str)>,
    unoptimized: bool,
    tags: &[String],
) -> Option<Input> {
    std_named(
        platform.and_then(|p| cross_target(repo, p)),
        unoptimized,
        tags,
    )
    .map(Input::output)
}

/// The name of the shared build that compiles the standard library with
/// the flags of a layer: for a platform it is told (`made_for`), or for
/// the worker's where none is; unoptimized or not; and with the build
/// tags a module is built with, which the go command reads of the
/// library's files too (`netgo`, `purego`), sorted and once each, as
/// what they select is the same in any order. None where a tag holds
/// what no name of an action may, which a module's own go command
/// refuses anyway, or where the name would be longer than the host
/// takes: its layers then compile the library themselves.
fn std_named(platform: Option<(&str, &str)>, unoptimized: bool, tags: &[String]) -> Option<String> {
    let mut name = COMPILE_STD.to_string();
    if unoptimized {
        name.push_str("-unoptimized");
    }
    if let Some((os, arch)) = platform {
        name.push_str(&format!("-{os}-{arch}"));
    }
    let mut sorted: Vec<&str> = tags.iter().map(String::as_str).collect();
    sorted.sort_unstable();
    sorted.dedup();
    for tag in sorted {
        if tag.is_empty()
            || !tag
                .chars()
                .all(|c| c.is_ascii_alphanumeric() || c == '_' || c == '.')
        {
            return None;
        }
        name.push('+');
        name.push_str(tag);
    }
    // Nor one longer than the host takes of a shared action's name.
    (name.len() <= SHARED_NAME_AT_MOST).then_some(name)
}

/// The most bytes the host takes of a shared action's name
/// (`SharedNameAtMost`): a library whose name would be longer is left to
/// each layer to compile, as one of a tag no name may hold is.
const SHARED_NAME_AT_MOST: usize = 1024;

/// The shared builds that compile the standard library for a module, as
/// its layers are compiled (`compile_dependencies`): with the go
/// command's own flags, for the worker's platform and for each platform
/// the module's entity ships for, and, in a build that is no production
/// one, unoptimized for the worker's. Each is the same action for every
/// module of the repository built with the same tags, and runs once,
/// where a layer the build needs reads it: a module that ships nothing
/// for a platform reads none of that platform's.
///
/// What makes the go command compile the library otherwise is said in
/// the command, or is the same for every action of the repository: the
/// flags (`-trimpath`, `-gcflags`), the build tags, the system and its
/// architecture, cgo (off, as every action of the module has it), the
/// go command itself (the tool the repository pins) and what the
/// repository's environment says of the go command (`GOFLAGS`,
/// `GOEXPERIMENT`, `GOAMD64`, `GOARM64`), which every action of it is
/// given alike. The go command keeps a package by all of those, so a
/// layer given a library compiled otherwise compiles it again, and makes
/// the same: never another.
pub(super) fn standard_library(
    profile: Profile,
    tags: &[String],
    platforms: &[(&str, &str)],
) -> Vec<Action> {
    let mut variants: Vec<(Option<(&str, &str)>, bool)> = vec![(None, false)];
    if profile != Profile::Production {
        variants.push((None, true));
    }
    variants.extend(platforms.iter().map(|platform| (Some(*platform), false)));
    let mut built = Vec::new();
    for (platform, unoptimized) in variants {
        let Some(name) = std_named(platform, unoptimized, tags) else {
            continue;
        };
        let flags: &[&str] = if unoptimized { &[UNOPTIMIZED] } else { &[] };
        let mut sorted = tags.to_vec();
        sorted.sort_unstable();
        sorted.dedup();
        let mut command = apart(&name, STANDARD, flags, &sorted, false);
        // What compiles the library apart is told only what its key
        // must hold, as each of the actions that read it is told: no
        // module is fetched or installed, so what says how one would be
        // is no part of it, and each variable more is decoded again for
        // every module that declares it.
        command
            .environment
            .retain(|name, _| ALIKE.contains(&name.as_str()));
        let action =
            compile_resources(Action::shared_build(name, command, [BUILD_CACHE])).tool("go");
        built.push(match platform {
            Some((os, arch)) => made_for(action, os, arch),
            None => action,
        });
    }
    built
}

/// What the actions given the standard library are told, and what
/// compiles it is told alike: whether cgo is on, and that the go
/// command keeps no index of a package in the cache it leaves.
const ALIKE: [&str; 2] = ["CGO_ENABLED", "GODEBUG"];

/// The command of what compiles a cache apart (`compiling_apart`).
fn apart(name: &str, from: &str, flags: &[&str], tags: &[String], vetted: bool) -> Command {
    let script = alike_whichever_run(from, vetted);
    // The tags, to what lists and to what builds: none is written as
    // the go command reads none.
    let tags = format!("-tags={}", tags.join(","));
    let arguments: Vec<String> = [
        "sh",
        "-c",
        &script,
        name,
        &tags,
        "go",
        "build",
        "-trimpath",
        &tags,
    ]
    .iter()
    .chain(flags)
    .map(|v| v.to_string())
    .collect();
    offline(arguments).env("GODEBUG", "goindex=0")
}

/// An action whose go command builds for a system it is told, as the go
/// command makes a program for another system.
fn made_for(mut action: Action, os: &str, arch: &str) -> Action {
    if let Some(command) = action.command.as_mut() {
        command.environment.insert("GOOS".into(), os.into());
        command.environment.insert("GOARCH".into(), arch.into());
    }
    action
}

/// A go command that reaches nothing, and is told so, so that a module
/// that was not fetched is said to be missing.
pub(super) fn offline(arguments: Vec<String>) -> Command {
    // Pure Go: with cgo, the go command reaches for whatever C compiler
    // the worker has, which is no input of the action.
    Command::new(arguments)
        .env("CGO_ENABLED", "0")
        .env("GOPROXY", "off")
        .env("GOSUMDB", "off")
        // The go.work the go command finds above the module, as a
        // checkout's does, and none an environment names: one that names
        // one is refused by name where the action is run.
        .env("GOWORK", "")
        // mise points the go command's GOBIN into the directory of
        // the tool itself unless it is told not to. Told so, the go
        // command installs a program where it keeps programs: go/bin
        // in the action's home.
        .env("MISE_GO_SET_GOBIN", "false")
}

/// Where a module's packages are left, beneath it: a directory the go
/// command passes by, as it does every one named with an underscore.
pub(super) const PACKAGES: &str = "_package/";

/// The most bytes the argument that names a shard's tests may hold.
const SELECTION_AT_MOST: usize = 100_000;

/// Where a module's test programs are left, beneath the module: a
/// directory the go command reads no package from, its name beginning
/// with an underscore. Each program is in a directory of a number,
/// since the go command names a test program after its package's
/// directory and writes two of one name nowhere together.
const TESTS: &str = "_tests";

/// Where the modules a module requires of the workspace are placed, each
/// in a directory of its own path, relative to the module.
pub(super) const REQUIRED: &str = ".frontseat/go";

/// What a fetch leaves of the go command's module cache is the files of
/// its own module at its own version, by the cache's own names, and
/// nothing the cache keeps of a module at every version (its list of
/// versions, its locks), which another fetch of another version of it
/// also writes.
///
/// What a module's go.mod fetch leaves: its go.mod and its info, which
/// the go command reads of a module it chooses versions by.
pub(super) fn metadata_kept(entry: &Entry) -> Vec<String> {
    let at = cached_at(entry);
    vec![format!("{at}.info"), format!("{at}.mod")]
}

/// What a module's archive fetch leaves: the archive, its hash and the
/// module unpacked; none where the lock locks its go.mod alone.
pub(super) fn archive_kept(entry: &Entry) -> Vec<String> {
    if !entry.archive {
        return Vec::new();
    }
    let at = cached_at(entry);
    let (module, version) = (escaped(&entry.path), escaped(&entry.version));
    vec![
        format!("{at}.zip"),
        format!("{at}.ziphash"),
        format!("~/go/pkg/mod/{module}@{version}/"),
    ]
}

/// Where the go command keeps what it downloads of a module at a version.
fn cached_at(entry: &Entry) -> String {
    let (module, version) = (escaped(&entry.path), escaped(&entry.version));
    format!("~/go/pkg/mod/cache/download/{module}/@v/{version}")
}

/// A module's path or version as the go command names it in its cache:
/// each capital letter as an exclamation mark and the letter in lower
/// case (golang.org/x/mod/module.EscapePath), so that a cache on a disk
/// that ignores case keeps two modules apart.
fn escaped(name: &str) -> String {
    let mut out = String::with_capacity(name.len());
    for c in name.chars() {
        if c.is_ascii_uppercase() {
            out.push('!');
            out.push(c.to_ascii_lowercase());
        } else {
            out.push(c);
        }
    }
    out
}

/// The module a fetch is in: nothing, for a go it is not worth changing.
const GO_MOD: &[u8] = b"module fetch.invalid\n\ngo 1.21\n";

/// What a fetch is told of the module it fetches: a module of its own
/// that is nothing, and the lines of the project's go.sum that lock what
/// it fetches, so that the go command checks what it fetched against
/// them, and is told nothing else. The module says which go it is for, or
/// the go command writes that into it, and what an action is given cannot
/// be written: any version since modules' graphs were pruned (1.17) will
/// do, and it is one for every fetch, so that it is no part of a project.
///
/// A fetch of a module's archive is told the archive's line alone, and
/// one of its go.mod the go.mod's line. What the archive's fetch leaves of
/// the go.mod is checked against the project's own lock by the go command
/// that reads it from the cache, in an action of the project (Go 1.27.3,
/// `src/cmd/go/internal/modfetch/cache.go`, `readDiskGoMod`), as it is
/// where the go command fetched it itself: so a lock that holds the
/// go.mod's line and one that holds the archive's alone tell the
/// archive's fetch alike, and share it. The go.mod's is that lock's
/// alone: built alone, a module whose lock lacks the go.mod's line is
/// given none, and its go command refuses it before it would read it, as
/// it does itself (`Entry::go_mod`). In a workspace no lock of which
/// holds the go.mod's line, the go.mod's fetch is told none, and the go
/// command takes the go.mod from the cache as it does itself.
fn told(entry: &Entry, archive: bool) -> Vec<File> {
    let of_go_mod = |line: &&str| {
        line.split(' ')
            .nth(1)
            .is_some_and(|version| version.ends_with("/go.mod"))
    };
    let lines: String = entry
        .lines
        .lines()
        .filter(|line| of_go_mod(line) != archive)
        .map(|line| format!("{line}\n"))
        .collect();
    vec![
        File {
            path: "go.mod".into(),
            content: GO_MOD.to_vec(),
            ..Default::default()
        },
        File {
            path: "go.sum".into(),
            content: lines.into_bytes(),
            ..Default::default()
        },
    ]
}

/// The name of the fetch of one module a go.sum locks: a module whose
/// archive is fetched is named for it; one whose go.mod alone is, for
/// that go.mod: each a piece of the kind fetch.
pub(super) fn fetched(entry: &Entry) -> String {
    if entry.archive {
        format!("{}/{}", kinds::FETCH, entry.module)
    } else {
        metadata_fetched(entry)
    }
}

/// The name of the fetch of a module's go.mod alone, which every module
/// whose go.mod is fetched has (`Entry::go_mod`), its archive locked or
/// not.
pub(super) fn metadata_fetched(entry: &Entry) -> String {
    format!("{}/{}/go.mod", kinds::FETCH, entry.module)
}

/// A fetch of one module a lock locks: of its go.mod, or of its archive.
#[derive(Clone, Copy)]
pub(super) enum Fetch {
    GoMod,
    Archive,
}

impl Fetch {
    /// The fetches of a module a lock locks, the one rule of which it
    /// has: of its go.mod where that is fetched (`Entry::go_mod`), and of
    /// its archive where the lock locks that, in that order.
    pub(super) fn of(entry: &Entry) -> impl Iterator<Item = Fetch> {
        let go_mod = entry.go_mod.then_some(Fetch::GoMod);
        let archive = entry.archive.then_some(Fetch::Archive);
        go_mod.into_iter().chain(archive)
    }

    /// Its name, as every action that reads it names it.
    pub(super) fn name(self, entry: &Entry) -> String {
        match self {
            Fetch::GoMod => metadata_fetched(entry),
            Fetch::Archive => fetched(entry),
        }
    }

    /// Its name, and what it leaves.
    pub(super) fn named(self, entry: &Entry) -> (String, Vec<String>) {
        let kept = match self {
            Fetch::GoMod => metadata_kept(entry),
            Fetch::Archive => archive_kept(entry),
        };
        (self.name(entry), kept)
    }
}

/// The names of the fetches of a module a lock locks (`Fetch::of`).
pub(super) fn fetches_of(entry: &Entry) -> impl Iterator<Item = String> + '_ {
    Fetch::of(entry).map(|fetch| fetch.name(entry))
}

/// Fetches one module a go.sum locks into the go command's module cache,
/// which is in the action's home. The go command checks it against the
/// line of the go.sum it is told (`told`), and that is the archive's only
/// check: an action that builds takes the archive in the cache as it is.
/// The go.mod beside it is checked by every go command of the
/// project that reads it, against the project's own go.sum. So the
/// module is fetched alone, from its lock alone: nothing is asked of a
/// checksum database, and the cache is left writable, as a directory
/// that is handed on has to be. It prints each address it gets from, so
/// that the build's record shows where what it is made of came from.
///
/// A module the go.sum locks the go.mod of alone is not downloaded: the
/// go command is asked about it, which fetches its go.mod and checks it,
/// as it needs to choose versions.
///
/// The fetch is shared: it reads nothing of the project, and is the same
/// whichever module of the repository locks the module alike.
pub(super) fn fetch(entry: &Entry) -> Vec<Action> {
    // Its go.mod, which every module that reads the lock reads, apart
    // from its archive, which only one that builds a package of it does.
    Fetch::of(entry)
        .map(|fetch| {
            let (arguments, archive) = match fetch {
                Fetch::GoMod => (["go", "list", "-x", "-m", "-json"].as_slice(), false),
                Fetch::Archive => (["go", "mod", "download", "-x"].as_slice(), true),
            };
            let command = Command::new(arguments.iter().copied().chain([entry.module.as_str()]))
                .env("GOFLAGS", "-modcacherw")
                .env("GOSUMDB", "off")
                .env("GOWORK", "off");
            let (name, kept) = fetch.named(entry);
            told(entry, archive).into_iter().fold(
                Action {
                    command: Some(command),
                    // mise sets GOROOT. The go command reads its proxy defaults
                    // from go.env even for a single locked module.
                    ..Action::shared_fetch(name, kept).fetch_tool_files("go", ["bin/go", "go.env"])
                },
                Action::file,
            )
        })
        .collect()
}

/// What a repository or an entity sets for a module, read as the go
/// command would read it, and refused by the option's name where it
/// would not: where the module is analyzed, and again where it is
/// planned.
pub(super) struct Options<'a> {
    pub(super) tags: &'a [String],
    timeout: &'a str,
    pub(super) shards: usize,
    version: Option<String>,
}

impl<'a> Options<'a> {
    pub(super) fn read(repo: &'a Repository, root: &str) -> Result<Self, Error> {
        let tags = repo.option_list(plugin::TAGS)?;
        let timeout = repo.option_str(plugin::TEST_TIMEOUT)?;
        // The go command's own reading, before a worker is asked: what it
        // would not read fails every test of the module, far from where it
        // was set. Less than nothing is no limit to the go command, which
        // is written 0: it is refused too. The value is not repeated.
        if crate::duration::nanoseconds(timeout).is_none_or(|nanoseconds| nanoseconds < 0) {
            return Err(Error::invalid(
                "invalid-test-timeout",
                &join(root, "go.mod"),
                "test-timeout for this module is no length of time as the go command writes one, or is less than nothing",
                "Set test-timeout to a number and a unit, as 90s, 10m or 1h30m, or to 0 for no limit, in frontseat.yaml or the entity's catalog file.",
            ));
        }
        let shards = repo.option_int(plugin::TEST_SHARDS)?;
        if shards < 1 {
            // A plugin is told what an option is set to and not where: the
            // mistake is said of the module it was set for.
            return Err(Error::invalid(
                "invalid-test-shards",
                &join(root, "go.mod"),
                format!(
                    "test-shards is {shards} for this module: a package's tests are cut into one action or more"
                ),
                "Set test-shards to 1 or more, in frontseat.yaml or the entity's catalog file.",
            ));
        }
        Ok(Self {
            tags,
            timeout,
            // More than a worker's word holds is more than any package
            // has tests: as many as there are.
            shards: usize::try_from(shards).unwrap_or(usize::MAX),
            version: linked_version(repo.option_list(plugin::VERSION)?, &join(root, "go.mod"))?,
        })
    }
}

pub(super) fn actions(
    repo: &Repository,
    root: &str,
    module: &str,
    found: &Found,
) -> Result<Vec<Action>, Error> {
    let Found {
        packages,
        nested,
        tested,
        shipped,
        embeds,
        test_embeds,
        handed,
        fetched,
        fetched_whole,
        work,
        vendored,
        dependencies,
        apart,
        linked,
    } = *found;
    // What every action that builds reads beside its own module.
    let beside: [&[Input]; 3] = [fetched, work, handed];
    // Whether the module has a go.sum, which what compiles the
    // workspace's packages reads where it has one.
    let locked_whole = repo.read(&join(root, "go.sum"))?.is_some();
    let Options {
        tags,
        timeout,
        shards,
        version,
    } = Options::read(repo, root)?;
    // Each is named as every plugin names its like, reads the modules
    // this one requires of the workspace, and waits for the ones it
    // requires from outside. It reaches nothing, and is told so, so that
    // a module that was not fetched is said to be missing.
    //
    // What it reads of its own module is a set of its inputs, by name
    // (`crate::inputs`): a compile reads no test file, which it builds
    // nothing of, so a change to one is no change to it.
    let action = |name: &str, arguments: Vec<String>, set: &str, given: &[&[String]]| {
        let command = offline(arguments);
        // Its sources, what the go command says they embed, and all
        // each fetch left: what it reads is what it waits for.
        Action::new(name, command)
            .tool("go")
            .inputs([Input::set(set)])
            .inputs(given.iter().flat_map(|files| named(files)))
            .inputs(beside.iter().flat_map(|inputs| inputs.iter().cloned()))
    };
    // What the module is built with, listed by the go command where the
    // module is built, as its lint and its tests' compile are given it,
    // and compiled once for every action of it that compiles: as the
    // compile's flags have it, where those are not the go command's
    // own, and as every other action's have it. A module of no package
    // is built with nothing.
    let mut layers = Vec::new();
    let (mut plain, mut debugged) = (None, None);
    // What each platform's packages are given, in the order of `shipped`
    // of those with a program.
    let mut for_platform: Vec<Input> = Vec::new();
    // What the module is built with, compiled for the platform its
    // packages are vetted apart for, where they are.
    let mut apart_cache: Option<Input> = None;
    fn workspace_layer(name: &str) -> String {
        name.replacen(COMPILE_DEPENDENCIES, COMPILE_WORKSPACE, 1)
    }
    // Each layer made for a platform, by its name.
    let mut made = std::collections::BTreeSet::new();
    let listed = (!packages.is_empty() || !tested.is_empty()) && !vendored;
    if listed {
        let mut list = if let Some(content) = dependencies {
            // The worker graph already asked go list with these tags.
            // Only the manifest and workspace sums remain to be read.
            let script = format!("{START_LISTING}sort -u _go/listed > \"$at/listed\"\n{LISTING}");
            let mut action = Action::new(
                LIST_DEPENDENCIES,
                offline(vec![
                    "sh".into(),
                    "-c".into(),
                    script,
                    LIST_DEPENDENCIES.into(),
                ]),
            )
            .tool("go")
            .file(crate::link::told("_go/listed", content.to_owned()))
            .inputs([Input::source("go.mod")])
            .inputs(work.iter().cloned());
            if locked_whole {
                action = action.inputs([Input::source("go.sum")]);
            }
            action
        } else {
            let script =
                format!("{START_LISTING}\"$@\" > \"$at/listed\" || [ $? -eq 1 ]\nsort -u -o \"$at/listed\" \"$at/listed\"\n{LISTING}");
            let asked = format!("-f={}", dependency_template(module));
            let listing = crate::listed::of_every_package(
                &[
                    "sh",
                    "-c",
                    &script,
                    LIST_DEPENDENCIES,
                    "go",
                    "list",
                    "-e",
                    "-deps",
                    "-test",
                    &asked,
                ],
                tags,
            );
            let mut action = action(LIST_DEPENDENCIES, listing, IMPORTED, &[embeds, test_embeds]);
            for input in &mut action.inputs {
                if let Some(frontseat_plugin::wire::input::Kind::Dependency(dependency)) =
                    &mut input.kind
                {
                    dependency.excerpted = crate::inputs::excerpted();
                }
            }
            action
        }
        .output(Output::required(MODULE))
        .output(Output::required(SUMS))
        .output(Output::required(ALL_PACKAGES))
        .output(Output::required(EXTERNAL))
        .output(Output::required(BUILT_IN_WORKSPACE));
        // One order of what is listed, whatever the worker's is.
        if let Some(command) = list.command.as_mut() {
            command.environment.insert("LC_ALL".into(), "C".into());
        }
        layers.push(list);
        // Each compiled from outside, and, where the module is handed
        // modules of the workspace, those compiled over it: what the
        // module's actions are given is the last.
        let mut layer =
            |name: &str, flags: &[&str], vetted: bool, platform: Option<(&str, &str)>| {
                let made = |action: Action| match platform {
                    Some((os, arch)) => made_for(action, os, arch),
                    None => action,
                };
                let std = std_input(repo, platform, flags.contains(&UNOPTIMIZED), tags);
                layers.push(made(compile_dependencies(
                    name, flags, tags, fetched, vetted, std,
                )));
                if handed.is_empty() {
                    return Input::output(name);
                }
                let over = workspace_layer(name);
                layers.push(made(compile_workspace(
                    &over,
                    name,
                    flags,
                    tags,
                    &beside,
                    locked_whole,
                )));
                Input::output(over)
            };
        // Lint and the tests' compile, which vet, are given the one
        // compiled as the go command's own flags have it, and it alone
        // keeps what vet learns.
        let given = layer(COMPILE_DEPENDENCIES, &[], true, None);
        made.insert(COMPILE_DEPENDENCIES.to_string());
        plain = Some(given.clone());
        // Native vet and packaging read the optimized worker cache, even
        // when development binaries also need an unoptimized cache.
        if cross_target(repo, crate::graph::vet_platform(repo)).is_none() {
            apart_cache = plain.clone();
        }
        debugged = Some(
            if repo.profile()? == Profile::Production
                || linked.is_some_and(crate::link::Linked::builds_worker)
            {
                given.clone()
            } else {
                layer(
                    COMPILE_DEPENDENCIES_UNOPTIMIZED,
                    &[UNOPTIMIZED],
                    false,
                    None,
                )
            },
        );
        // And once for each platform the module is packaged for, as a
        // package's flags have it, which are the go command's own: the
        // go command keeps a compiled package by the system it is for
        // too. Each is compiled from the one list, the worker's: the
        // go command, building for another system a package listed
        // there, compiles what that package imports for that system,
        // listed or not; and a package of the list that is none for
        // that system, or imports one, it cannot load there, and is
        // passed by. What the module itself imports for that system
        // alone is not found compiled, and its package compiles it.
        for Shipped { os, arch, programs } in shipped {
            if !programs.is_empty() {
                if cross_target(repo, (os, arch)).is_none() {
                    for_platform.push(given.clone());
                    continue;
                }
                let name = format!("{COMPILE_DEPENDENCIES}-{os}-{arch}");
                let given = layer(&name, &[], false, Some((os.as_str(), arch.as_str())));
                if (os.as_str(), arch.as_str()) == crate::graph::vet_platform(repo) {
                    apart_cache = Some(given.clone());
                }
                made.insert(name);
                for_platform.push(given);
            }
        }
        if apart.is_some() && apart_cache.is_none() {
            let (os, arch) = crate::graph::vet_platform(repo);
            let name = format!("{COMPILE_DEPENDENCIES}-{os}-{arch}");
            let given = layer(&name, &[], false, Some((os, arch)));
            made.insert(name);
            apart_cache = Some(given);
        }
        // And for each platform and flags a module's programs are built
        // apart for (`crate::link`).
        for build in linked.iter().flat_map(|linked| linked.builds.iter()) {
            let (piece, platform, unoptimized) = build.layer();
            let name = format!("{COMPILE_DEPENDENCIES}{piece}");
            if made.insert(name.clone()) {
                let flags: &[&str] = if unoptimized { &[UNOPTIMIZED] } else { &[] };
                layer(&name, flags, false, platform);
            }
        }
    }
    let testing = Testing {
        root,
        module,
        packages,
        nested,
        tested,
        compiled: plain.as_ref(),
        fetched_whole,
        given: &[embeds, test_embeds],
        shards,
        timeout,
        tags,
        linked,
    };
    let tests = tests(&testing, &action)?;
    let mut compiling = crate::listed::of_every_package(compile(repo.profile()?), tags);
    // A flag of the go command's, before the packages it is given.
    if let Some(flag) = &version {
        compiling.insert(compiling.len() - 1, flag.clone());
    }
    let mut compile = compile_resources(action(
        COMPILE,
        with_build_cache(compiling),
        BUILT,
        &[embeds],
    ))
    .inputs(debugged)
    .output(Output::optional(PROGRAMS));
    // Only the action that links the programs is given the version: the
    // tests and the checks of a module are the same from one release to
    // the next.
    if version.is_some() {
        compile = compile.versioned();
    }
    // JSON separates findings from tool failures. Include the worker’s actual
    // module directory so cached absolute positions can be made relative.
    let lint = compile_resources(action(
        LINT,
        // -trimpath as every build of the module says, so that what
        // vet compiles to read is what the cache it is given holds: the
        // go command keeps a package built without it under another
        // name. What vet prints is the same either way.
        crate::listed::of_every_package(
            &[
                "sh",
                "-ec",
                concat!(
                    use_build_cache!(),
                    "pwd -P; exec ",
                    module_vet!(),
                    " \"$@\""
                ),
                "vet",
            ],
            tags,
        ),
        TESTED,
        &[embeds, test_embeds],
    ))
    .inputs(plain.clone())
    .check();
    // gofmt -l names what it would change and writes nothing: a check.
    // Its fix, gofmt -w, runs where the checkout is and nowhere else. It
    // reads the module's Go files and resolves nothing they import: it
    // is given no module, fetched or handed, and waits for none.
    // The worker stages tools beside the sources, including the Go SDK's
    // intentionally invalid test fixtures. Never scan them or Git metadata.
    let format_go = {
        Command::new([
            "find",
            ".",
            "-path",
            "./.frontseat",
            "-prune",
            "-o",
            "-path",
            "./.git",
            "-prune",
            "-o",
            "-type",
            "f",
            "-name",
            "*.go",
            "!",
            "-name",
            ".*",
            "-exec",
            "gofmt",
            "-l",
            "{}",
            "+",
        ])
    };
    let format = Action::new(FORMAT, format_go)
        .tool("go")
        .inputs([Input::set(FORMATTED)])
        .check()
        // The fix receives only copied source inputs. Its tool is outside that tree.
        .fix(Command::new(["gofmt", "-w", "."]), ["**/*.go"]);
    // What the module ships: each of its programs, made for each
    // platform its entity ships for, as the go command makes one for
    // another system, and named for both. Both profiles build these packages.
    let mut packages = Vec::new();
    for (shipping, Shipped { os, arch, programs }) in shipped
        .iter()
        .filter(|shipped| !shipped.programs.is_empty())
        .enumerate()
    {
        for (target, directory) in programs {
            // Named for the program and the platform, as the go command
            // names it for a worker; a program for Windows is named so
            // too, and not for what its target ends in there.
            let name = target.strip_suffix(".exe").unwrap_or(target);
            let file = format!("{PACKAGES}{name}-{os}-{arch}");
            let mut arguments: Vec<String> =
                ["go", "build", "-trimpath"].map(str::to_string).to_vec();
            if !tags.is_empty() {
                arguments.extend(["-tags".to_string(), tags.join(",")]);
            }
            arguments.extend(version.clone());
            arguments.extend(["-o".to_string(), file.clone()]);
            arguments.push(if directory.is_empty() {
                ".".to_string()
            } else {
                format!("./{directory}")
            });
            let mut package = compile_resources(action(
                &format!("package/{name}-{os}-{arch}"),
                with_build_cache(arguments),
                BUILT,
                &[embeds],
            ))
            // What the module is built with, compiled for this
            // platform, where anything was listed: a module whose
            // packages are all for another system than a worker's has
            // nothing listed. The version a package is told is the
            // linker's to set, and no part of what a package is
            // compiled by.
            .inputs(for_platform.get(shipping).cloned())
            .output(Output::required(file))
            .package();
            package = made_for(package, os, arch);
            if version.is_some() {
                package = package.versioned();
            }
            packages.push(package);
        }
    }
    let mut actions = layers;
    // What vets and links apart reads of the module: its go.mod and
    // go.sum, what each fetch left and the modules of the workspace it is
    // handed, under the workspace arranged for it.
    let manifests: &[String] = &["go.mod".into(), "go.sum".into()];
    let given = |action: Action| {
        action
            .inputs(named(&manifests[..if locked_whole { 2 } else { 1 }]))
            .inputs(beside.iter().flat_map(|inputs| inputs.iter().cloned()))
    };
    match (apart, apart_cache) {
        (Some(planned), Some(cache)) => {
            actions.extend(crate::vet::actions(planned, cache, tags, given));
            actions.push(format);
        }
        _ => actions.extend([lint, format]),
    }
    if !linked.is_some_and(crate::link::Linked::builds_worker) {
        actions.push(compile);
    }
    match linked {
        Some(linked) => {
            // The variables the version option sets, as the linker is
            // told each: `-X <variable>=<what>`.
            let versioned: Vec<String> = version
                .as_deref()
                .and_then(|flag| flag.strip_prefix("-ldflags="))
                .map(|sets| {
                    sets.split(' ')
                        .filter(|set| *set != "-X")
                        .map(str::to_string)
                        .collect()
                })
                .unwrap_or_default();
            let layer = |build: &crate::link::Build| {
                let name = format!("{COMPILE_DEPENDENCIES}{}", build.layer().0);
                // A target-only program has no worker listing. In that
                // case go list -export builds its imports from scratch.
                made.contains(&name).then(|| {
                    Input::output(if handed.is_empty() {
                        name
                    } else {
                        workspace_layer(&name)
                    })
                })
            };
            actions.extend(crate::link::actions(
                repo, linked, layer, tags, &versioned, given,
            ));
        }
        None => {
            actions.extend(packages);
        }
    }
    actions.extend(tests);
    Ok(actions)
}

/// What a module's tests are made of: the module, as it was read, and
/// how its tests are run.
#[derive(Clone, Copy)]
struct Testing<'a> {
    root: &'a str,
    module: &'a str,
    packages: &'a [String],
    // The modules nested in it, each a module of its own.
    nested: &'a [String],
    tested: &'a [Tested],
    // What the module is built with, compiled, where it was.
    compiled: Option<&'a Input>,
    // What each test is given of the fetches (`Found::fetched_whole`).
    fetched_whole: &'a [Input],
    // What the go command says its packages and their tests embed.
    given: &'a [&'a [String]],
    shards: usize,
    timeout: &'a str,
    tags: &'a [String],
    /// How the module's tests are built one package at a time, where
    /// they are (`crate::link`): `compile-tests` is then no more.
    linked: Option<&'a crate::link::Linked>,
}

/// A module's tests: one action for each package that has tests, which
/// is what the go command tests by itself, named "test", a slash and
/// the package's directory in the module, "." for the module's own.
///
/// The go command tests a package by building a program of it and its
/// tests and running that in the package's directory. Here the two are
/// apart. The programs are built together, by `go test -c`, so what the
/// packages share is compiled once; and each test runs its own program,
/// in its package's directory, reading that program and the fixtures
/// under its package, and nothing of another package. A program is the same bytes for as long as its package and
/// what that imports are (-trimpath leaves no path of the worker in
/// it), so a test is run again where a change reached its program or
/// its fixtures, and answered from what the grid kept everywhere else.
///
/// Which packages have tests is the go command's to say, on the worker:
/// by each test file's build constraint and the worker's platform.
/// Nothing here foretells it. A directory that holds a file named as a
/// test file has a test; the go command builds a program for those
/// whose tests it builds there, and passes by the rest. A program the
/// go command builds on every worker is an output the build leaves; one
/// it builds on some alone is one the build may not leave, and a test
/// whose program was not left has nothing to do and is not run
/// (`idle_without_inputs`): one whose tests are for another platform.
///
/// The go command is handed each such directory: as a pattern
/// (`./dir/...`) where no package this reading sees is beneath it, since
/// a pattern that matches no package it can build is passed by, where a
/// package named outright (`./dir`) with no file to build is a mistake
/// to it; and outright where packages are beneath it, so that it never
/// reaches a package this reading does not see, as generated source,
/// which analysis never reads. The go command names a test program
/// after its package's directory and refuses to write two of one name
/// into one directory, whether or not both packages have tests, and two
/// packages of one name are ordinary: what would write two programs of
/// one name is handed apart, into an action and a directory each. A
/// package added may move another's program to another action, and its
/// test is then run again.
fn tests(
    testing: &Testing,
    action: &impl Fn(&str, Vec<String>, &str, &[&[String]]) -> Action,
) -> Result<Vec<Action>, Error> {
    let Testing {
        root,
        module,
        packages,
        nested,
        tested,
        compiled,
        fetched_whole,
        given,
        shards,
        timeout,
        tags,
        linked,
    } = *testing;
    // Each test program linked apart, by its directory, where every one
    // is.
    let apart: Option<Vec<(String, String)>> = linked.and_then(|linked| {
        tested
            .iter()
            .map(|each| linked.testing(&each.directory))
            .collect()
    });
    let beneath = |directory: &str, package: &str| {
        directory.is_empty()
            || package == directory
            || package
                .strip_prefix(directory)
                .is_some_and(|rest| rest.starts_with('/'))
    };
    // What the go command is handed, for each directory with tests: the
    // directory and all beneath it (`./dir/...`), a pattern it passes by
    // where it has nothing to build there, where no package this reading
    // sees is beneath it; else the directory alone (`./dir`). A pattern
    // over packages beneath would reach what this reading cannot see,
    // generated source above all (analysis reads none), and two of those
    // named alike are refused by the go command whether or not they have
    // tests.
    struct Given<'a> {
        argument: String,
        name: String,
        tested: &'a Tested,
    }
    let mut handed: Vec<Given> = Vec::new();
    for each in tested {
        let directory = &each.directory;
        // "@" parts a shard's name from its package's, and a path that
        // begins "~" is one of an action's home: the go command takes
        // neither for a package's directory, and no name is made of one.
        let plain = !directory.contains('@') && !directory.starts_with('~');
        let Some(name) = plain
            .then(|| crate::programs::test_named(module, directory))
            .flatten()
        else {
            return Err(mistake(
                root,
                directory,
                "unnamed-test-program",
                "has tests, and its test program cannot be named here: its directory's name holds more than letters, digits and . _ - ~ +".into(),
                "Rename the directory.",
            ));
        };
        let leaf = !packages
            .iter()
            .any(|package| package != directory && beneath(directory, package));
        let argument = match (directory.as_str(), leaf) {
            ("", true) => "./...".into(),
            ("", false) => ".".into(),
            (at, true) => format!("./{at}/..."),
            (at, false) => format!("./{at}"),
        };
        handed.push(Given {
            argument,
            name,
            tested: each,
        });
    }
    // Each group holds what the go command may be handed together: no
    // two programs it may write there are named alike.
    let mut groups: Vec<Vec<Given>> = Vec::new();
    for each in handed {
        match groups
            .iter_mut()
            .find(|group| group.iter().all(|other| other.name != each.name))
        {
            Some(group) => group.push(each),
            None => groups.push(vec![each]),
        }
    }
    let mut actions = Vec::new();
    for (number, group) in groups.iter().enumerate() {
        let built = if number == 0 {
            COMPILE_TESTS.to_string()
        } else {
            format!("{COMPILE_TESTS}/{number}")
        };
        let mut arguments: Vec<String> = ["go", "test", "-c", "-trimpath"]
            .map(str::to_string)
            .to_vec();
        if !tags.is_empty() {
            arguments.push("-tags".into());
            arguments.push(tags.join(","));
        }
        arguments.push("-o".into());
        arguments.push(format!("{TESTS}/{number}/"));
        for each in group {
            arguments.push(each.argument.clone());
        }
        let mut build =
            compile_resources(action(&built, with_build_cache(arguments), TESTED, given))
                .inputs(compiled.cloned());
        let mut pieces = Vec::new();
        for (each, name) in group.iter().map(|each| (each.tested, &each.name)) {
            let directory = &each.directory;
            let mut program = format!("{TESTS}/{number}/{name}.test");
            // A program linked apart is left where its link says, always.
            let mut everywhere = each.everywhere;
            if let Some(apart) = &apart {
                if let Some((_, at)) = tested
                    .iter()
                    .position(|other| other.directory == *directory)
                    .map(|at| &apart[at])
                {
                    program = at.clone();
                    everywhere = true;
                }
            }
            // Left wherever the go command says it builds the package's
            // tests; where it says so of one worker alone, where it is
            // built on that one.
            build.outputs.push(if everywhere {
                Output::required(program.clone())
            } else {
                Output::optional(program.clone())
            });
            // From the package's directory back to the module's, where
            // the program was left.
            let up = match up_from(directory)? {
                up if up.is_empty() => "./".to_string(),
                up => up,
            };
            let piece = format!(
                "test/{}",
                if directory.is_empty() { "." } else { directory }
            );
            // No more shards than it has tests to share out: a package
            // of one test, as one that hands its tests to a framework
            // of its own is, is one action whatever is asked.
            let names: Vec<&str> = each.names.iter().map(String::as_str).collect();
            let count = shards.min(names.len()).max(1);
            for shard in 0..count {
                let mut arguments = vec![
                    format!("{up}{program}"),
                    // As the go command runs it: a test that ends the
                    // program with 0 has not passed.
                    "-test.paniconexit0".into(),
                    format!("-test.timeout={timeout}"),
                ];
                let mut named = piece.clone();
                if count > 1 {
                    // "@" is in no directory the go command takes for a
                    // package, so a shard is named as no package's test is.
                    named = format!("{piece}@{}of{count}", shard + 1);
                    let selection = selecting(&names, shard, count);
                    // A worker takes no argument longer than this
                    // (Linux's MAX_ARG_STRLEN is 131072 bytes), and a
                    // shard that could not be started is no shard.
                    if selection.len() > SELECTION_AT_MOST {
                        return Err(mistake(
                            root,
                            directory,
                            "too-many-tests-to-shard",
                            format!(
                                "has {} tests, more than one argument can name a shard's share of",
                                names.len()
                            ),
                            "Set test-shards to 1 for the entity that owns the package, or part the package.",
                        ));
                    }
                    arguments.push(selection);
                }
                let mut test = action(&named, arguments, TESTED, &[]).test();
                if let Some(command) = test.command.as_mut() {
                    command.directory = directory.to_string();
                }
                // Its program, and its package's own directory as the go
                // command runs a test there: everything beneath it, its
                // fixtures and what else it keeps, but a package beneath
                // it, which is that package's. What its files embed is in
                // the program. A directory's name is a name, and is
                // written as one. And every go.mod and archive the module
                // may be built with, where it fetches them: a test that
                // runs the go command over its module or its workspace
                // finds them as that go command would, which reads more
                // than what the module's packages import, and its program
                // changes with them all the same: through the one action
                // that gathers them, so that what a test waits for does
                // not grow with what the lock holds.
                // What a package keeps of other ecosystems' and of its
                // dependencies' (vendor, node_modules) is none of it, nor
                // a package or a module beneath it; its fixtures are all
                // its own, whatever they hold.
                let beneath_it = packages
                    .iter()
                    .chain(nested)
                    .filter(|other| *other != directory && beneath(directory, other))
                    .map(|other| Input::source(format!("!{}", join(&literal(other), "**"))));
                test.inputs = [
                    Input::output(&program),
                    Input::source(join(&literal(directory), "**")),
                    Input::source(format!("!{}", join(&literal(directory), "**/vendor/**"))),
                    Input::source(format!(
                        "!{}",
                        join(&literal(directory), "**/node_modules/**")
                    )),
                ]
                .into_iter()
                .chain(beneath_it)
                .chain([Input::source(join(&literal(directory), "testdata/**"))])
                .chain(fetched_whole.iter().cloned())
                .collect();
                // A program the build is sure to leave is always there.
                pieces.push(if everywhere {
                    test
                } else {
                    test.idle_without_inputs()
                });
            }
        }
        if apart.is_none() {
            actions.push(build);
        }
        actions.extend(pieces);
    }
    Ok(actions)
}

/// A mistake about a package of a module, said where it is: the
/// package's directory in the repository or, for the module's own, its
/// go.mod.
fn mistake(root: &str, directory: &str, reason: &str, what: String, help: &str) -> Error {
    let (at, said) = if directory.is_empty() {
        ("go.mod", "the module's directory")
    } else {
        (directory, directory)
    };
    Error::invalid(
        reason,
        &join(root, at),
        format!("the package in {said} {what}"),
        help,
    )
}

/// What one shard of a package's tests is told to run, of the tests
/// read from the package's files, in their order: every `count`th from
/// its own place. Each shard but the last runs its tests by name; the
/// last runs everything the others were not told to. So every test of
/// the program is run by one shard and no more, whatever was read: a
/// test that was not read, an example and a fuzz target's seeds are the
/// last shard's, and a name read that the program has none of is
/// nobody's.
///
/// The shares are even by count and blind to what a test costs, and a
/// test added moves the ones after it: every shard reads the one
/// program, so all of them are run again for any change to it anyway.
fn selecting(names: &[&str], shard: usize, count: usize) -> String {
    let last = shard + 1 == count;
    let chosen: Vec<&str> = names
        .iter()
        .enumerate()
        .filter(|(place, _)| (place % count == shard) != last)
        .map(|(_, name)| *name)
        .collect();
    format!(
        "-test.{}=^({})$",
        if last { "skip" } else { "run" },
        chosen.join("|")
    )
}

/// A completed vet emits a stream of package reports. On a nonzero exit,
/// retain the tool's failure, including any diagnostics it printed.
pub(super) fn report(
    root_whole: &str,
    root: &str,
    action: &str,
    printed: &Printed,
) -> Result<Vec<Diagnostic>, Error> {
    let mut found = match action {
        _ if action == LINT || crate::vet::checks(action) => {
            if printed.exit_code != 0 {
                String::from_utf8_lossy(&printed.stderr)
                    .lines()
                    .filter_map(|line| vet(root, crate::vet::relative(root_whole, root, line)))
                    .collect()
            } else {
                vet_reports(root_whole, root, action, printed).ok_or_else(|| {
                    Error::invalid(
                        "invalid-vet-report",
                        &join(root, "go.mod"),
                        "go vet did not provide a complete diagnostic report",
                        "Inspect the lint action log for malformed output or a failed analyzer.",
                    )
                })?
            }
        }
        FORMAT => unformatted(root, printed),
        _ => Vec::new(),
    };
    found.extend(unlocked(root, printed));
    Ok(found)
}

fn vet_reports(
    root_whole: &str,
    root: &str,
    action: &str,
    printed: &Printed,
) -> Option<Vec<Diagnostic>> {
    let text = std::str::from_utf8(&printed.stdout).ok()?;
    let (module, reports) = if action == LINT {
        let (dir, reports) = text.split_once('\n')?;
        if !dir.starts_with('/') {
            return None;
        }
        (dir.to_owned(), reports)
    } else {
        (join(root_whole, root), text)
    };
    // Go 1.24 sends the package reports through the go command's build
    // log, prefixed by package headers. Newer Go writes JSON to stdout.
    let headerless;
    let reports = if action == LINT && reports.trim().is_empty() {
        let log = std::str::from_utf8(&printed.stderr).ok()?;
        headerless = log
            .lines()
            .filter(|line| !line.starts_with("# "))
            .collect::<Vec<_>>()
            .join("\n");
        &headerless
    } else {
        reports
    };
    // Even a clean package emits an empty JSON object.
    if reports.trim().is_empty() {
        return None;
    }
    let prefix = format!("{}/", module.trim_end_matches('/'));
    let mut found = Vec::new();
    for item in serde_json::Deserializer::from_str(reports).into_iter::<serde_json::Value>() {
        let item = item.ok()?;
        for package in item.as_object()?.values() {
            for analyzer in package.as_object()?.values() {
                // A failed analyzer returns an error object instead of a list.
                for finding in analyzer.as_array()? {
                    let pos = finding.get("posn")?.as_str()?.strip_prefix(&prefix)?;
                    let message = finding.get("message")?.as_str()?;
                    found.push(vet(root, &format!("{pos}: {message}"))?);
                }
            }
        }
    }
    Some(found)
}

/// What the go command could not fetch because nothing locks it: it says
/// it is downloading a module, and that it may not look it up. A module
/// of a workspace's graph that no go.sum and no go.work.sum locks, which
/// a checkout's go command would fetch and record.
fn unlocked(root: &str, printed: &Printed) -> Vec<Diagnostic> {
    const UNLOCKED: Finding = Finding {
        rule_id: "go/unlocked",
        help: "Record its sum where the module is built: `go mod download` of it, which writes it into the go.sum or the go.work.sum.",
    };
    let text = String::from_utf8_lossy(&printed.stderr);
    if !text.contains("module lookup disabled by GOPROXY=off") {
        return Vec::new();
    }
    let mut found = Vec::new();
    // `go: downloading M V`, and `…: M@V: module lookup disabled by
    // GOPROXY=off`, which the go command says where it says no download.
    for line in text.lines() {
        let line = line.trim();
        let asked = match line.strip_prefix("go: downloading ") {
            Some(asked) => asked.split_once(' '),
            None => line
                .strip_suffix(": module lookup disabled by GOPROXY=off")
                .and_then(|before| before.rsplit(": ").next())
                .and_then(|named| named.split_once('@')),
        };
        let Some((module, version)) = asked else {
            continue;
        };
        let message = format!(
            "the go command needs {module} {version}, which no go.sum and no go.work.sum lock: run `go mod download {module}@{version}`"
        );
        found.extend(UNLOCKED.at(root, "go.mod", 1, message));
    }
    found.sort_by(|a, b| a.message.cmp(&b.message));
    found.dedup_by(|a, b| a.message == b.message);
    found
}

/// The files gofmt -l names: each is not as gofmt would have it.
fn unformatted(root: &str, printed: &Printed) -> Vec<Diagnostic> {
    let text = String::from_utf8_lossy(&printed.stdout);
    let files = text
        .lines()
        .map(str::trim)
        .map(|line| line.strip_prefix("./").unwrap_or(line))
        .filter(|line| line.ends_with(".go"));
    let help = Unformatted::fixed_by("gofmt -w");
    Unformatted {
        rule_id: "go/format",
        message: "it is not formatted as gofmt formats it",
        help: &help,
    }
    .files(root, files)
}

/// One finding of vet's, from a line it printed: `path:line:col:
/// message` or `path:line: message`, the path relative to the module,
/// with no directory above it. Any other line is no finding.
pub(super) fn vet(root: &str, line: &str) -> Option<Diagnostic> {
    const VET: Finding = Finding {
        rule_id: "go/vet",
        help: "Fix what vet reports; see `go doc cmd/vet`.",
    };
    let at = Located::read(line)?;
    VET.at(root, at.path, at.line, at.message)
}

#[cfg(test)]
mod tests {
    use super::{actions, compile, escaped, fetch, told, Action, Tested};
    use frontseat_plugin::Input;

    /// What fetches a module's archive is told its archive's line alone,
    /// and what fetches its go.mod the go.mod's line alone, so that a lock
    /// that holds the other line too and one that does not tell either
    /// alike. The controls: a hash that differs tells either otherwise.
    #[test]
    fn a_fetch_is_told_the_line_of_what_it_fetches_alone() {
        // What the fetch of the archive (`true`) or of the go.mod
        // (`false`) of a module is told, by these lines of its lock.
        let told_of = |fetch: bool, lines: &str| {
            let entry = crate::manifest::Entry {
                module: "a.com/x@v1.0.0".into(),
                path: "a.com/x".into(),
                version: "v1.0.0".into(),
                archive: fetch,
                go_mod: true,
                lines: lines.into(),
            };
            String::from_utf8(told(&entry, fetch)[1].content.clone()).unwrap()
        };
        let archive = "a.com/x v1.0.0 h1:A=\n";
        let go_mod = "a.com/x v1.0.0/go.mod h1:C=\n";
        let both = format!("{archive}{go_mod}");
        assert_eq!(told_of(true, &both), archive);
        assert_eq!(told_of(true, archive), archive);
        assert_ne!(told_of(true, "a.com/x v1.0.0 h1:B=\n"), archive);
        assert_eq!(told_of(false, go_mod), go_mod);
        assert_eq!(told_of(false, &both), go_mod);
        assert_ne!(told_of(false, "a.com/x v1.0.0/go.mod h1:D=\n"), go_mod);
        // A module whose path ends go.mod is told its archive's line.
        let named = "example.com/go.mod v1.0.0 h1:A=\n";
        assert_eq!(
            told_of(
                true,
                &format!("{named}example.com/go.mod v1.0.0/go.mod h1:C=\n")
            ),
            named
        );
    }

    /// Built alone, a module whose lock holds its archive's line and not
    /// its go.mod's has its archive fetched and nothing of its go.mod: the
    /// go command refuses it before it would read the go.mod, so a lock
    /// that holds the line and one that does not declare its archive's
    /// fetch alike, and nothing else of it. The control: a lock that holds
    /// the go.mod's line fetches it too.
    #[test]
    fn a_go_mod_its_lock_does_not_hold_is_not_fetched_for_a_module_built_alone() {
        let names = |raw: &str| -> Vec<String> {
            let locked = crate::manifest::Locked::parse("go.sum", raw).unwrap();
            fetch(&locked.entries[0])
                .iter()
                .map(|action| action.name.clone())
                .collect()
        };
        let archive = "a.com/x v1.0.0 h1:A=\n";
        assert_eq!(names(archive), ["fetch/a.com/x@v1.0.0"]);
        assert_eq!(
            names(&format!("{archive}a.com/x v1.0.0/go.mod h1:C=\n")),
            ["fetch/a.com/x@v1.0.0/go.mod", "fetch/a.com/x@v1.0.0"]
        );
    }

    #[test]
    fn a_name_is_escaped_as_the_go_command_escapes_it_in_its_cache() {
        assert_eq!(
            escaped("github.com/BurntSushi/toml"),
            "github.com/!burnt!sushi/toml"
        );
        assert_eq!(escaped("v1.0.0-RC1"), "v1.0.0-!r!c1");
        assert_eq!(escaped("gopkg.in/yaml.v3"), "gopkg.in/yaml.v3");
    }
    use frontseat_plugin::{Error, Profile, Repository, Value};
    use frontseat_plugin_test::{TestContext, TestHost};

    /// What the host gives a call of the plugin's own options: each at
    /// its default.
    fn context() -> TestContext {
        crate::test_plugin().context(Profile::Development)
    }

    /// What the plugin answers for a module at "app" whose packages are
    /// the directories with tests and no others.
    fn answered(repo: &Repository, tested: &[Tested]) -> Result<Vec<Action>, Error> {
        let packages: Vec<String> = tested.iter().map(|each| each.directory.clone()).collect();
        among(
            repo,
            &packages.iter().map(String::as_str).collect::<Vec<_>>(),
            tested,
        )
    }

    /// The same, among the packages named.
    fn among(
        repo: &Repository,
        packages: &[&str],
        tested: &[Tested],
    ) -> Result<Vec<Action>, Error> {
        nested_among(repo, packages, &[], tested)
    }

    /// The same, among the packages and the nested modules named.
    fn nested_among(
        repo: &Repository,
        packages: &[&str],
        nested: &[&str],
        tested: &[Tested],
    ) -> Result<Vec<Action>, Error> {
        shipped_among(repo, packages, nested, tested, &[])
    }

    /// The same, shipped as said.
    fn shipped_among(
        repo: &Repository,
        packages: &[&str],
        nested: &[&str],
        tested: &[Tested],
        shipped: &[super::Shipped],
    ) -> Result<Vec<Action>, Error> {
        let owned =
            |names: &[&str]| -> Vec<String> { names.iter().map(|name| name.to_string()).collect() };
        actions(
            repo,
            "app",
            "example.com/m",
            &super::Found {
                packages: &owned(packages),
                nested: &owned(nested),
                tested,
                shipped,
                embeds: &[],
                test_embeds: &[],
                handed: &[],
                fetched: &[],
                fetched_whole: &[],
                work: &[],
                vendored: false,
                dependencies: None,
                apart: None,
                linked: None,
            },
        )
    }

    /// A module of no package is built with nothing: nothing lists what
    /// it is built with, nothing compiles it, and its actions are given
    /// no cache. The control has a package: what it is built with is
    /// listed from the module as its lint reads it, among the modules
    /// it is handed, and compiled from what was listed and nothing of
    /// the module, once as each compile's flags have it.
    #[test]
    fn a_module_of_no_package_has_nothing_listed_or_compiled_apart() {
        let empty = TestHost::empty();
        let repo = context().repository(&empty);
        let apart = |actions: &[Action]| -> Vec<Action> {
            actions
                .iter()
                .filter(|action| {
                    action.name == super::LIST_DEPENDENCIES
                        || action.name.starts_with(super::COMPILE_DEPENDENCIES)
                })
                .cloned()
                .collect()
        };
        let reads_a_cache = |actions: &[Action]| {
            actions.iter().any(|action| {
                action.inputs.iter().any(|input| {
                    [
                        super::COMPILE_DEPENDENCIES,
                        super::COMPILE_DEPENDENCIES_UNOPTIMIZED,
                    ]
                    .iter()
                    .any(|layer| input == &Input::output(*layer))
                })
            })
        };
        let none = among(&repo, &[], &[]).unwrap();
        assert!(apart(&none).is_empty());
        assert!(!reads_a_cache(&none));

        // A module of tests and no package is built with what its
        // tests import: it is listed and compiled apart as well, for
        // its tests' compile.
        let tests = Tested {
            directory: String::new(),
            names: Default::default(),
            everywhere: true,
        };
        let tests_alone = among(&repo, &[], &[tests]).unwrap();
        assert_eq!(apart(&tests_alone).len(), 3);
        assert!(reads_a_cache(&tests_alone));

        let control = among(&repo, &[""], &[]).unwrap();
        for name in [super::COMPILE, super::LINT] {
            let action = control.iter().find(|a| a.name == name).unwrap();
            assert_eq!(action.resources.as_ref().unwrap().cpu, 4);
        }
        let apart = apart(&control);
        let names: Vec<&str> = apart.iter().map(|action| action.name.as_str()).collect();
        assert_eq!(
            names,
            [
                super::LIST_DEPENDENCIES,
                super::COMPILE_DEPENDENCIES,
                super::COMPILE_DEPENDENCIES_UNOPTIMIZED
            ]
        );
        assert!(apart[0].inputs.contains(&Input::set(super::IMPORTED)));
        assert_eq!(
            apart[0].outputs,
            [
                frontseat_plugin::Output::required(super::MODULE),
                frontseat_plugin::Output::required(super::SUMS),
                frontseat_plugin::Output::required(super::ALL_PACKAGES),
                frontseat_plugin::Output::required(super::EXTERNAL),
                frontseat_plugin::Output::required(super::BUILT_IN_WORKSPACE)
            ]
        );
        // Each layer starts from the standard library compiled with its
        // own flags, which belongs to no module.
        for (layer, std) in apart[1..]
            .iter()
            .zip(["compile/std", "compile/std-unoptimized"])
        {
            assert_eq!(
                layer.inputs,
                [
                    super::MODULE,
                    super::SUMS,
                    if std == "compile/std" {
                        super::ALL_PACKAGES
                    } else {
                        super::EXTERNAL
                    },
                    std
                ]
                .map(Input::output)
            );
            let request = layer.resources.as_ref().unwrap();
            assert_eq!(request.cpu, 4);
            assert_eq!(
                layer.command.as_ref().unwrap().environment["GOMAXPROCS"],
                request.cpu.to_string()
            );
            assert_eq!(
                layer.outputs,
                [frontseat_plugin::Output::required(super::BUILD_CACHE)]
            );
        }
        assert!(reads_a_cache(&control));

        // What is compiled apart for a platform is compiled for one the
        // module has a program on, and a package is given it. A module
        // whose one program is for another system than a worker's has
        // nothing listed: its package is given none, and there is none.
        let ships = |os: &str, programs: &[&str]| super::Shipped {
            os: os.into(),
            arch: "arm64".into(),
            programs: programs
                .iter()
                .map(|name| (name.to_string(), String::new()))
                .collect(),
        };
        let shipped = [ships("darwin", &["m"]), ships("plan9", &[])];
        let layer = Input::output("compile-dependencies-darwin-arm64");
        for (packages, layered) in [(&[""][..], true), (&[][..], false)] {
            let actions = shipped_among(&repo, packages, &[], &[], &shipped).unwrap();
            let for_a_platform: Vec<&str> = actions
                .iter()
                .map(|action| action.name.as_str())
                .filter(|name| name.starts_with("compile-dependencies-") && name.ends_with("64"))
                .collect();
            let package = actions
                .iter()
                .find(|action| action.name == "package/m-darwin-arm64")
                .unwrap();
            assert_eq!(package.inputs.contains(&layer), layered);
            if layered {
                assert_eq!(for_a_platform, ["compile-dependencies-darwin-arm64"]);
            } else {
                assert!(for_a_platform.is_empty(), "{for_a_platform:?}");
            }
        }
    }

    /// A directory that holds tests, with the tests read from it.
    fn tested(directory: &str, names: &[&str]) -> Tested {
        Tested {
            directory: directory.to_string(),
            names: names.iter().map(|name| name.to_string()).collect(),
            everywhere: false,
        }
    }

    /// A repository that sets how many shards a package's tests are cut
    /// into at most.
    fn sharded(shards: i64) -> TestContext {
        context().option("test-shards", Value::Int(shards))
    }

    /// A test is given its package's directory, and nothing of a module
    /// nested beneath it, which is a module of its own, as nothing of a
    /// package beneath it; the control is a directory of fixtures, which
    /// is its package's.
    #[test]
    fn a_test_is_given_its_package_and_no_module_nested_in_it() {
        let empty = TestHost::empty();
        let repo = context().repository(&empty);
        let tested = [tested("", &["TestA"])];
        let actions = nested_among(&repo, &["", "pkg"], &["nested"], &tested).unwrap();
        // A directory with no package beneath it but a nested module is
        // handed as one with nothing beneath it is: all of it.
        let leaf = [super::tests::tested("a", &["TestA"])];
        let above = nested_among(&repo, &["a"], &["a/sub"], &leaf).unwrap();
        let handed = |actions: &[Action]| {
            actions
                .iter()
                .find(|action| action.name == "compile-tests")
                .and_then(|action| action.command.clone())
                .map(|command| command.arguments)
                .unwrap_or_default()
        };
        assert!(
            handed(&above).iter().any(|argument| argument == "./a/..."),
            "{:?}",
            handed(&above)
        );
        let test = actions
            .iter()
            .find(|action| action.as_test().is_some())
            .unwrap();
        assert!(test.inputs.contains(&Input::source("**")));
        assert!(test.inputs.contains(&Input::source("!nested/**")));
        assert!(test.inputs.contains(&Input::source("!pkg/**")));
        assert!(!test
            .inputs
            .iter()
            .any(|input| input == &Input::source("!fixtures/**")));
        // Its fixtures are its own whatever they hold, given last.
        assert_eq!(test.inputs.last(), Some(&Input::source("testdata/**")));
        // A nested module is no package of its module: the directory
        // above it is handed as it would be without it.
        let without = among(&repo, &["", "pkg"], &tested).unwrap();
        assert_eq!(handed(&actions), handed(&without));
    }

    #[test]
    fn a_packages_tests_are_cut_into_shards_that_run_each_test_once() {
        let empty = TestHost::empty();
        let repo = sharded(3).repository(&empty);
        let tested = [
            tested("many", &["TestA", "TestB", "TestC", "TestD", "TestE"]),
            // Fewer tests than shards asked for: a shard for each.
            tested("two", &["TestX", "TestY"]),
            // One test, or none read: one action, named as with no shards.
            tested("one", &["TestSuite"]),
            tested("none", &[]),
        ];
        let all = answered(&repo, &tested).unwrap();
        let said: Vec<(&str, &str)> = all
            .iter()
            .filter(|action| action.as_test().is_some())
            .map(|action| {
                let arguments = &action.command.as_ref().unwrap().arguments;
                (
                    action.name.as_str(),
                    arguments.get(3).map(String::as_str).unwrap_or(""),
                )
            })
            .collect();
        assert_eq!(
            said,
            [
                ("test/many@1of3", "-test.run=^(TestA|TestD)$"),
                ("test/many@2of3", "-test.run=^(TestB|TestE)$"),
                // The last runs what the others were not told to: TestC,
                // and whatever was not read.
                ("test/many@3of3", "-test.skip=^(TestA|TestB|TestD|TestE)$"),
                ("test/two@1of2", "-test.run=^(TestX)$"),
                ("test/two@2of2", "-test.skip=^(TestX)$"),
                ("test/one", ""),
                ("test/none", ""),
            ]
        );
        // Every shard of a package runs the one program, in its
        // directory, with its fixtures.
        for shard in all
            .iter()
            .filter(|action| action.name.starts_with("test/many@"))
        {
            let command = shard.command.as_ref().unwrap();
            assert_eq!(command.arguments[0], "../_tests/0/many.test");
            assert_eq!(command.directory, "many");
            assert_eq!(
                shard.inputs,
                [
                    Input::output("_tests/0/many.test"),
                    Input::source("many/**"),
                    Input::source("!many/**/vendor/**"),
                    Input::source("!many/**/node_modules/**"),
                    Input::source("many/testdata/**")
                ]
            );
        }
        // A count past what a worker's word holds is as many as there
        // are, and is not cut to its low bits.
        for shards in [1 << 32, (1 << 32) + 2, i64::MAX] {
            let repo = sharded(shards).repository(&empty);
            let all = answered(&repo, &tested).unwrap();
            let of_many = all
                .iter()
                .filter(|action| action.name.starts_with("test/many@"))
                .count();
            assert_eq!(of_many, 5, "test-shards {shards}");
        }
        // More tests than one argument can name are refused, by where
        // they are; and up to that many are not, which the longest
        // argument taken shows: one that is nearly the most.
        let (mut longest, mut refusals) = (0, 0);
        for count in (5000..6500).step_by(50) {
            let names: Vec<String> = (0..count)
                .map(|i| format!("TestGeneratedConformanceCase{i:05}"))
                .collect();
            let names: Vec<&str> = names.iter().map(String::as_str).collect();
            let repo = sharded(2).repository(&empty);
            match answered(&repo, &[super::tests::tested("huge", &names)]) {
                Ok(all) => {
                    assert_eq!(refusals, 0, "{count} tests were taken, and fewer refused");
                    for action in &all {
                        for argument in &action.command.as_ref().unwrap().arguments {
                            assert!(argument.len() <= super::SELECTION_AT_MOST, "{count}");
                            longest = longest.max(argument.len());
                        }
                    }
                }
                Err(refused) => {
                    refusals += 1;
                    assert_eq!(
                        (refused.reason.as_str(), refused.path.as_str()),
                        ("too-many-tests-to-shard", "app/huge")
                    );
                }
            }
        }
        assert!(
            longest > super::SELECTION_AT_MOST - 2000 && refusals > 0,
            "the longest argument taken is {longest} bytes, and {refusals} counts were refused"
        );
        // Fewer than one shard is refused, by the option's name.
        for shards in [0, -3] {
            let repo = sharded(shards).repository(&empty);
            let refused = answered(&repo, &tested).unwrap_err();
            assert!(
                refused.message.contains("test-shards"),
                "{}",
                refused.message
            );
        }
    }

    #[test]
    fn packages_named_alike_have_their_test_programs_built_apart() {
        let empty = TestHost::empty();
        let repo = context().repository(&empty);
        let tested = ["a/util", "b/util", "c"].map(|directory| tested(directory, &[]));
        let all = answered(&repo, &tested).unwrap();
        let names: Vec<_> = all.iter().map(|action| action.name.as_str()).collect();
        assert_eq!(
            names,
            [
                "list-dependencies",
                "compile-dependencies",
                "compile-dependencies-unoptimized",
                "lint",
                "format",
                "compile",
                "compile-tests",
                "test/a/util",
                "test/c",
                "compile-tests/1",
                "test/b/util"
            ]
        );
        let of = |name: &str| all.iter().find(|action| action.name == name).unwrap();
        let arguments = |name: &str| of(name).command.as_ref().unwrap().arguments.join(" ");
        assert_eq!(
            of("compile-tests").command.as_ref().unwrap().arguments[4..].join(" "),
            "go test -c -trimpath -o _tests/0/ ./a/util/... ./c/..."
        );
        assert_eq!(
            of("compile-tests/1").command.as_ref().unwrap().arguments[4..].join(" "),
            "go test -c -trimpath -o _tests/1/ ./b/util/..."
        );
        let left = |name: &str| -> Vec<&str> {
            of(name).outputs.iter().map(|o| o.path.as_str()).collect()
        };
        assert_eq!(
            left("compile-tests"),
            ["_tests/0/util.test", "_tests/0/c.test"]
        );
        assert_eq!(left("compile-tests/1"), ["_tests/1/util.test"]);
        // Each test reads the program of its own package, and no other's.
        assert_eq!(
            of("test/a/util").inputs[0],
            Input::output("_tests/0/util.test")
        );
        assert_eq!(
            of("test/b/util").inputs[0],
            Input::output("_tests/1/util.test")
        );
        assert_eq!(
            arguments("test/b/util"),
            "../../_tests/1/util.test -test.paniconexit0 -test.timeout=10m"
        );
    }

    #[test]
    fn a_directory_no_test_program_can_be_named_for_is_refused_by_where_it_is() {
        let empty = TestHost::empty();
        let repo = context().repository(&empty);
        let answered = |directory: &str| answered(&repo, &[tested(directory, &[])]);
        // A name the go command would not take either; "@", which parts
        // a shard's name from its package's; and a path of a home.
        for directory in ["pkg[1]", "x@1of2", "a@b/pkg", "~pkg"] {
            let refused = answered(directory).unwrap_err();
            assert_eq!(
                (refused.reason.as_str(), refused.path),
                ("unnamed-test-program", format!("app/{directory}")),
            );
        }
        // The control: names the go command takes.
        for directory in ["c++", "a~b", "yaml.v3", "Upper", ""] {
            let all = answered(directory).unwrap();
            assert!(
                all.iter().any(|action| action.as_test().is_some()),
                "{directory}"
            );
        }
    }

    #[test]
    fn a_test_has_nothing_to_do_where_its_program_was_not_built() {
        let empty = TestHost::empty();
        let repo = context().repository(&empty);
        let tested = [tested("elsewhere", &[]), tested("ledger", &[])];
        let all = answered(&repo, &tested).unwrap();
        let build = all
            .iter()
            .find(|action| action.name == "compile-tests")
            .unwrap();
        // The go command is handed each directory with tests as a
        // pattern, which it passes by where it has nothing to build, and
        // each program is one it may not leave.
        assert_eq!(
            build.command.as_ref().unwrap().arguments[4..],
            [
                "go",
                "test",
                "-c",
                "-trimpath",
                "-o",
                "_tests/0/",
                "./elsewhere/...",
                "./ledger/..."
            ]
        );
        let left: Vec<_> = build
            .outputs
            .iter()
            .map(|output| (output.path.as_str(), output.optional))
            .collect();
        assert_eq!(
            left,
            [
                ("_tests/0/elsewhere.test", true),
                ("_tests/0/ledger.test", true)
            ]
        );
        assert!(!build.as_test().is_some_and(|test| test.idle_without_inputs));
        let tests: Vec<_> = all
            .iter()
            .filter(|action| action.as_test().is_some())
            .collect();
        assert_eq!(tests.len(), 2);
        for test in tests {
            assert!(
                test.as_test().is_some_and(|test| test.idle_without_inputs),
                "{}",
                test.name
            );
        }
    }

    #[test]
    fn what_would_write_two_programs_of_one_name_is_handed_apart() {
        let empty = TestHost::empty();
        let repo = context().repository(&empty);
        // What each action that builds tests is handed, and what it may
        // leave.
        let built = |packages: &[&str], with_tests: &[&str]| -> Vec<(String, Vec<String>)> {
            let tested: Vec<Tested> = with_tests
                .iter()
                .map(|directory| tested(directory, &[]))
                .collect();
            among(&repo, packages, &tested)
                .unwrap()
                .iter()
                .filter(|action| action.name.starts_with("compile-tests"))
                .map(|action| {
                    (
                        {
                            let args = &action.command.as_ref().unwrap().arguments;
                            let output = args.iter().position(|arg| arg == "-o").unwrap();
                            args[output + 2..].join(" ")
                        },
                        action
                            .outputs
                            .iter()
                            .map(|output| output.path.clone())
                            .collect(),
                    )
                })
                .collect()
        };
        let one = |handed: &str, left: &[&str]| {
            (
                handed.to_string(),
                left.iter().map(|path| path.to_string()).collect::<Vec<_>>(),
            )
        };
        // A directory with packages beneath it is named outright, so the
        // go command reaches nothing this reading did not see beneath it,
        // as generated packages (five named v1alpha1 refused the Go SDK's
        // tests); a directory with none beneath it is a pattern.
        assert_eq!(
            built(&["a", "a/b", "a/c"], &["a", "a/b"]),
            [one(
                "./a ./a/b/...",
                &["_tests/0/a.test", "_tests/0/b.test"]
            )]
        );
        assert_eq!(built(&["", "api"], &[""]), [one(".", &["_tests/0/m.test"])]);
        // A package with no tests, named as one with tests is, stands in
        // nobody's way where no pattern holds it.
        assert_eq!(
            built(&["near/util", "far/util"], &["near/util"]),
            [one("./near/util/...", &["_tests/0/util.test"])]
        );
        // And where a pattern would hold both, the directory is named
        // outright, and what is beneath it handed by itself.
        assert_eq!(
            built(&["", "far/util", "near/util", "z"], &["", "near/util", "z"]),
            [one(
                ". ./near/util/... ./z/...",
                &["_tests/0/m.test", "_tests/0/util.test", "_tests/0/z.test"]
            )]
        );
        // Two with tests that would be named alike are built apart.
        assert_eq!(
            built(&["", "x/util", "y/util"], &["", "x/util", "y/util"]),
            [
                one(". ./x/util/...", &["_tests/0/m.test", "_tests/0/util.test"]),
                one("./y/util/...", &["_tests/1/util.test"])
            ]
        );
        // Two directories that each hold a package the other names alike
        // are named outright, and so built together: the go command
        // reaches neither package beneath them.
        assert_eq!(
            built(
                &["build", "build/testkit", "sandbox", "sandbox/testkit"],
                &["build", "sandbox"]
            ),
            [one(
                "./build ./sandbox",
                &["_tests/0/build.test", "_tests/0/sandbox.test"]
            )]
        );
        // The whole of a module is never one pattern where it has
        // packages beneath it.
        assert_eq!(
            built(&["", "a", "b"], &["", "b"]),
            [one(". ./b/...", &["_tests/0/m.test", "_tests/0/b.test"])]
        );
    }

    #[test]
    fn a_compile_may_leave_programs_and_nothing_else_does() {
        let empty = TestHost::empty();
        let repo = context().repository(&empty);
        for action in answered(&repo, &[]).unwrap() {
            let outputs: Vec<(&str, bool)> = action
                .outputs
                .iter()
                .map(|output| (output.path.as_str(), output.optional))
                .collect();
            if action.name == "compile" {
                assert_eq!(outputs, [("~/go/bin/", true)]);
            } else {
                assert_eq!(outputs, [], "{}", action.name);
            }
            // mise is told to leave where programs are installed alone,
            // wherever the go command runs: gofmt installs nothing.
            assert_eq!(
                action
                    .command
                    .as_ref()
                    .and_then(|command| command.environment.get("MISE_GO_SET_GOBIN"))
                    .map(String::as_str),
                (action.name != "format").then_some("false"),
                "{}",
                action.name
            );
        }
    }

    #[test]
    fn either_profile_installs_every_package_and_leaves_no_path_of_the_worker_in_a_program() {
        let empty = TestHost::empty();
        for profile in [Profile::Development, Profile::Production] {
            assert_eq!(
                &compile(profile)[..3],
                ["go", "install", "-trimpath"],
                "{profile:?}"
            );
        }
        assert_eq!(
            compile(Profile::Development),
            ["go", "install", "-trimpath", "-gcflags=all=-N -l"]
        );
        let repo = context().repository(&empty);
        let all = answered(&repo, &[]).unwrap();
        let arguments = &all
            .iter()
            .find(|action| action.name == "compile")
            .unwrap()
            .command
            .as_ref()
            .unwrap()
            .arguments;
        assert_eq!(arguments.last().map(String::as_str), Some("./..."));
    }

    /// A test-timeout the go command would not read, or would read as
    /// less than nothing, is refused where the module is read, by the
    /// option's name and without the value; the control is one it reads,
    /// which every test of the module is started with.
    #[test]
    fn a_test_timeout_that_is_no_duration_is_refused_by_name() {
        let plugin = crate::test_plugin();
        let written = crate::programs::written(
            "timeout",
            &[
                ("app/go.mod", "module example.com/hello\n\ngo 1.27\n"),
                ("app/hello.go", "package hello\n"),
                ("app/hello_test.go", "package hello\nfunc TestA() {}\n"),
            ],
        );
        let host = crate::prepared(written.host());
        let context = |timeout: &str| {
            plugin
                .context(Profile::Development)
                .option("test-timeout", Value::String(timeout.into()))
        };
        let timed = |timeout: &str| plugin.analyze(&host, &context(timeout), &["app"]);
        let (_, planned) = written.planned(&plugin, &context("1h30m"), "app");
        let test = planned
            .iter()
            .find(|action| action.name == "test/.")
            .expect("the module's own package has a test");
        assert!(test
            .command
            .as_ref()
            .unwrap()
            .arguments
            .contains(&"-test.timeout=1h30m".to_string()));
        // No limit is written 0, and is read.
        timed("0").answered();
        for written in ["ten-minutes-of-secret", "10", "", "-5m"] {
            let refused = timed(written).refused("invalid-test-timeout");
            assert_eq!(refused.path, "app/go.mod");
            assert!(refused.message.contains("test-timeout"));
            assert!(!refused.message.contains("secret") && !refused.help.contains("secret"));
        }
    }
}

#[cfg(test)]
mod report_tests {
    use super::{report, vet};
    use frontseat_plugin::Printed;

    #[test]
    fn vet_findings_are_read_with_their_file_and_line() {
        let printed = Printed::new(1, Vec::new(), b"# example.com/app\n./main.go:6:14: fmt.Printf format %d has arg \"x\" of wrong type string\nsub/other.go:3: unreachable code\n".to_vec());
        let found = report("", "app", "lint", &printed).unwrap();
        assert_eq!(found.len(), 2);
        assert_eq!(found[0].rule_id, "go/vet");
        assert_eq!(
            found[0].source_location.as_ref().unwrap().path,
            "app/main.go"
        );
        assert_eq!(found[0].source_location.as_ref().unwrap().line, 6);
        assert_eq!(
            found[0].message,
            "fmt.Printf format %d has arg \"x\" of wrong type string"
        );
        assert_eq!(
            found[1].source_location.as_ref().unwrap().path,
            "app/sub/other.go"
        );
        assert_eq!(found[1].source_location.as_ref().unwrap().line, 3);
        // The root module's files are named from the repository's root.
        assert_eq!(
            report("", "", "lint", &printed).unwrap()[0]
                .source_location
                .as_ref()
                .unwrap()
                .path,
            "main.go"
        );
    }

    #[test]
    fn vet_reports_bind_positions_and_refuse_invalid_evidence() {
        let report_of = |data: &str| {
            report(
                "",
                "app",
                "lint",
                &Printed::new(0, format!("/worker/app\n{data}").into_bytes(), Vec::new()),
            )
        };
        let item =
            r#"{"pkg":{"printf":[{"posn":"/worker/app/main.go:7:3","message":"wrong type"}]}}"#;
        let with_headers = Printed::new(
            0,
            b"/worker/app\n".to_vec(),
            format!("# pkg\n{{}}\n# pkg/sub\n{item}\n").into_bytes(),
        );
        assert_eq!(report("", "app", "lint", &with_headers).unwrap().len(), 1);
        let found = report_of(&format!("{{}}\n{item}\n{item}")).unwrap();
        assert_eq!(found.len(), 2);
        let at = found[0].source_location.as_ref().unwrap();
        assert_eq!(at.path, "app/main.go");
        assert_eq!(at.line, 7);
        assert!(report_of("{}").unwrap().is_empty());
        assert!(report_of("").is_err());
        assert!(report("", "app", "lint/.", &Printed::default()).is_err());
        assert!(report_of(&format!("{item} {{")).is_err());
        assert!(report_of(r#"{"pkg":{"printf":{"error":"analysis failed"}}}"#).is_err());
        assert!(report_of(&item.replace("/worker/app/", "/worker/elsewhere/")).is_err());
    }

    #[test]
    fn what_is_not_a_finding_is_not_one() {
        for line in [
            "# example.com/app",
            "vet: cannot find package",
            "",
            "../up.go:1:1: x",
            "/abs.go:1:1: x",
            "main.go:zero: x",
            "main.go:0:1: x",
            "main.go:3:4:   ",
        ] {
            assert!(vet("app", line).is_none(), "{line:?}");
        }
        let formatted = report(
            "",
            "app",
            "format",
            &Printed::new(
                0,
                b"main.go\n./sub/x.go\n../up.go\nnot a file\n".to_vec(),
                Vec::new(),
            ),
        );
        let formatted = formatted.unwrap();
        assert_eq!(formatted.len(), 2);
        assert_eq!(formatted[0].rule_id, "go/format");
        assert_eq!(
            formatted[0].source_location.as_ref().unwrap().path,
            "app/main.go"
        );
        assert_eq!(
            formatted[1].source_location.as_ref().unwrap().path,
            "app/sub/x.go"
        );
        assert!(report("", "app", "format", &Printed::default())
            .unwrap()
            .is_empty());
    }
}
