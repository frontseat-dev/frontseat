use frontseat_plugin::kinds;
use frontseat_plugin::prelude::*;

use crate::lock::{Crate, Fetching};
use crate::metadata::{self, Dependencies, Target};

/// The tool every action runs with: the Rust the repository pins, which
/// brings cargo, clippy and rustfmt with it.
pub(super) const RUST: &str = "rust";
/// The option that has a library and the examples that are a C-style
/// dynamic library (`cdylib`) built to wasm32-wasip1 modules, beside
/// what is built for the worker.
pub(super) const WASM: &str = "wasm";
/// The standard library a wasm module is linked against, which the
/// repository pins beside Rust where it builds one.
const WASM_STD: &str = "rust-std-wasm32-wasip1";
const WASM_TARGET: &str = "wasm32-wasip1";
/// The checks of a package, by the names their findings are asked by.
const LINT: &str = kinds::LINT;
const FORMAT: &str = kinds::FORMAT;

/// Where cargo reads crates from when the whole lock is fetched at once:
/// crates.io, replaced by the registry the worker names `frontseat`,
/// which is the proxy. Every action of such a package says so, since the
/// index cargo keeps is the replacement's. The worker names the registry;
/// the repository names nothing.
const REPLACE: &str = "source.crates-io.replace-with=\"frontseat\"";

/// Where cargo reads crates from when each is fetched on its own: the
/// directory of cargo's home the fetches unpacked them into, in place of
/// crates.io. Written as cargo's own configuration, in its home, by every
/// such fetch alike; a path there is relative to the home.
const VENDORED: &[u8] =
    b"[source.crates-io]\nreplace-with = \"vendored\"\n\n[source.vendored]\ndirectory = \".cargo/vendor\"\n";

/// Where crates.io serves a crate's archive: what rules_rust and reindeer
/// download each crate from. The grid's proxy stands in for it.
fn archive(c: &Crate) -> String {
    format!(
        "https://static.crates.io/crates/{}/{}/download",
        c.name, c.version
    )
}

/// The fetch of one crate: shared by every package of the repository
/// that locks it, it downloads the crate's archive by its checksum and
/// unpacks it into cargo's home, beside the checksum file cargo's
/// directory source reads to hold the crate to the lock. It runs no
/// tool: the host fetches through the asset service and unpacks.
fn fetch(c: &Crate) -> Action {
    let unpacked = format!("~/.cargo/vendor/{}-{}/", c.name, c.version);
    Action::shared_fetch(
        format!("fetch/{}@{}", c.name, c.version),
        [unpacked.clone(), "~/.cargo/config.toml".into()],
    )
    .download(Download {
        url: archive(c),
        sha256: c.checksum.clone(),
        into: "~/.cargo/vendor/".into(),
        ..Default::default()
    })
    .file(File {
        path: format!("{unpacked}.cargo-checksum.json"),
        content: format!("{{\"files\":{{}},\"package\":\"{}\"}}", c.checksum).into_bytes(),
        executable: false,
    })
    .file(File {
        path: "~/.cargo/config.toml".into(),
        content: VENDORED.to_vec(),
        executable: false,
    })
}

/// Where cargo keeps what it builds, beneath the package: a directory
/// whose name begins with a dot, which no listing of the repository takes
/// (an action given the whole repository is given what is listed), so
/// that nothing cargo built before, held in the source, is ever given to
/// an action, where cargo would trust it as what it built. Cargo's own
/// `target`, in the package or the workspace, is never where it builds.
pub(super) const TARGET: &str = ".frontseat-cargo";

/// A cargo command, as every action runs one: over the package in its
/// own directory, from its lock, reaching no registry but through the
/// replacement, and writing nothing of the workspace but into
/// [`TARGET`].
fn cargo(arguments: &[&str]) -> Command {
    Command::new(["cargo"].iter().chain(arguments).copied())
        .env("CARGO_TARGET_DIR", TARGET)
        // A separate build.build-dir can otherwise supply old fingerprints
        // and compiled dependencies even when the target directory is empty.
        .env("CARGO_BUILD_BUILD_DIR", TARGET)
        // A worker builds once; what incremental compilation keeps is
        // never read again.
        .env("CARGO_INCREMENTAL", "0")
}

/// The fetches of a package, which its Analyze declares: its crates
/// each on its own where the lock allows (lock::Fetching), unpacked into
/// cargo's home; where it does not, one fetch of the whole lock by
/// cargo, through the proxy's registry, which every action then names.
pub(super) fn fetches(fetching: &Fetching) -> Vec<Action> {
    match fetching {
        Fetching::Crates(crates) => crates.iter().map(fetch).collect(),
        Fetching::Whole => {
            // Fetches what the lock names into cargo's home, which is
            // handed on: the one action that reaches the registry,
            // through the proxy. A package of path dependencies alone
            // fetches nothing.
            vec![
                Action::new("fetch", cargo(&["fetch", "--locked", "--config", REPLACE]))
                    .tool(RUST)
                    .inputs([Input::set("package"), Input::dependencies("{root}")])
                    .output(Output::optional("~/.cargo/"))
                    .fetch(),
            ]
        }
    }
}

/// Ask Cargo to build the dependencies of this exact library invocation.
/// Only the final rustc receives --version and exits before reading source.
/// Building the providers directly would give them CARGO_PRIMARY_PACKAGE.
/// Only the producer writes the snapshot. The consumer needs a writable
/// build directory at the same absolute path as the producer.
fn library_dependencies(
    build: &mut Action,
    target: &str,
    dependencies: Dependencies,
    triggers: &mut Vec<String>,
) -> Action {
    let name = format!("compile-dependencies/{target}");
    let snapshot = format!(".frontseat-cargo-dependencies-{target}");
    let command = build.command.as_mut().expect("a Cargo build command");
    let mut prepare = command.clone();
    prepare.arguments[1] = "rustc".into();
    if !prepare.arguments.iter().any(|a| a == "--lib") {
        prepare.arguments.push("--lib".into());
    }
    prepare.arguments.splice(
        0..0,
        [
            "sh".into(),
            "-ec".into(),
            r#""$@" -- --version >/dev/null
mkdir -p "$0"
mv "$CARGO_TARGET_DIR" "$0/tree""#
                .into(),
            snapshot.clone(),
        ],
    );
    // Make the producer directly targetable. Until Cargo confirms it is
    // safe, no consumer is allowed to read its output.
    if dependencies == Dependencies::Resolve {
        triggers.extend([build.name.clone(), name.clone()]);
    } else {
        command.arguments.splice(
            0..0,
            [
                "sh".into(),
                "-ec".into(),
                r#"mkdir -p "$CARGO_TARGET_DIR"
cp -R "$0/tree/." "$CARGO_TARGET_DIR/"
chmod -R u+w "$CARGO_TARGET_DIR"
exec "$@""#
                    .into(),
                snapshot.clone(),
            ],
        );
    }
    let mut producer = Action::new(&name, prepare)
        .inputs(build.inputs.clone())
        .output(Output::required(format!("{snapshot}/")));
    producer.resources.clone_from(&build.resources);
    producer.tools.clone_from(&build.tools);
    if dependencies == Dependencies::Separate {
        build.inputs.push(Input::output(name));
    }
    producer
}

/// The actions of a package that build it, which its Plan declares from
/// what cargo said its targets are: each waits for every fetch Analyze
/// declared (`fetches`) and reads what it left from cargo's home.
///
/// `in_place` says the package is built in its workspace as it is (see
/// `crate::plugin`): every action that runs cargo is then given the
/// whole repository and kept by what cargo and what it runs were seen
/// to read of it (`Action::observed`), cargo choosing the package by
/// the directory it runs in.
pub(super) fn actions(
    repo: &Repository,
    manifest: &str,
    targets: &[Target],
    fetching: &Fetching,
    in_place: bool,
    dependencies: Dependencies,
) -> Result<Vec<Action>, Error> {
    let separate_dependencies = dependencies != Dependencies::Together;
    let mut triggers = Vec::new();
    let fetches = fetches(fetching);
    let replace: Vec<&str> = match fetching {
        Fetching::Crates(_) => Vec::new(),
        Fetching::Whole => vec!["--config", REPLACE],
    };
    // The package, and all each fetch left: what an action reads is
    // what it waits for.
    let inputs: Vec<Input> = [Input::set("package")]
        .into_iter()
        .chain(fetches.iter().map(|f| Input::output(&f.name)))
        .chain([Input::dependencies("{root}")])
        .collect();
    let placed = |action: Action| {
        if in_place {
            action.inputs([Input::whole_repository()])
        } else {
            action
        }
    };
    let action = |name: &str, arguments: &[&str]| {
        const CPU: u32 = 4;
        placed(
            Action::new(
                name,
                cargo(&[arguments, &replace].concat()).env("CARGO_BUILD_JOBS", CPU.to_string()),
            )
            .resources(CPU, 8 << 30)
            .tool(RUST)
            .inputs(inputs.clone()),
        )
    };
    let mut compile_arguments = vec!["build", "--locked", "--offline"];
    let production = repo.profile()? == Profile::Production;
    if production {
        compile_arguments.push("--release");
    }
    // What cargo says the package's targets are built as: its library,
    // whose kinds are its crate types, and its examples.
    let cdylib = |target: &&Target| target.crate_types.iter().any(|kind| kind == "cdylib");
    let wasm_enabled = repo.option_bool(WASM)?;
    let modules: Vec<&Target> = targets
        .iter()
        .filter(|target| wasm_enabled && target.kind.iter().any(|kind| kind == "example"))
        .filter(cdylib)
        .collect();
    // A compile beside WASI examples is selected as compile/native.
    // Bind consumers only after deciding its final name.
    let native = if modules.is_empty() {
        kinds::COMPILE
    } else {
        "compile/native"
    };
    let mut compile = action(native, &compile_arguments);
    // Cargo builds the ordinary binaries with the package. Only these
    // files cross the packaging boundary, never target/release as a tree.
    let mut binaries = Vec::new();
    let profile = if production { "release" } else { "debug" };
    for target in targets.iter().filter(|t| {
        t.kind.iter().any(|k| k == "bin") && t.required_features.as_ref().is_none_or(Vec::is_empty)
    }) {
        let name = &target.name;
        if name.contains('/') || name == "." || !frontseat_plugin::repository::plain(name) {
            return Err(Error::invalid(
                "invalid-binary",
                manifest,
                "Cargo's binary name is not a file name",
                "Give each binary a plain name.",
            ));
        }
        let path = format!("{TARGET}/{profile}/{name}");
        // Cargo replaces the extension with .d. Only unambiguous
        // executable names have a private report of their own.
        if !name.contains('.') {
            compile = compile.depfile(format!("{path}.d"), &path);
        }
        if production {
            compile = compile.output(Output::required(&path));
            binaries.push(path);
        }
    }
    for target in targets.iter().filter(|t| {
        t.crate_types
            .iter()
            .any(|kind| kind == "lib" || kind == "rlib")
    }) {
        let stem = format!("{TARGET}/{profile}/lib{}", target.name);
        let file = format!("{stem}.d");
        if !compile.depfiles.iter().any(|d| d.file == file) {
            compile = compile.depfile(file, format!("{stem}.rlib"));
        }
    }
    if !compile.depfiles.is_empty() {
        let dir = manifest.rsplit_once('/').map_or("", |(dir, _)| dir);
        let up = frontseat_plugin::repository::up_from(dir)?;
        if let Some(command) = &mut compile.command {
            command.environment.insert(
                "CARGO_BUILD_DEP_INFO_BASEDIR".into(),
                if up.is_empty() { ".".into() } else { up },
            );
        }
    }
    let test = action("test", &["test", "--locked", "--offline"]).test();
    // clippy's findings are read from what it prints, a line each, and
    // a warning fails the check as an error does.
    let lint = action(
        LINT,
        &[
            "clippy",
            "--locked",
            "--offline",
            "--all-targets",
            "--message-format",
            "short",
            "--",
            "-D",
            "warnings",
        ],
    )
    .check();
    // rustfmt names what it would change and writes nothing: a check.
    // Its fix, cargo fmt, runs where the checkout is and nowhere else.
    // Formatting reads no dependency, so it reads nothing of a fetch.
    let format = placed(
        Action::new(FORMAT, cargo(&["fmt", "--", "--check"]))
            .tool(RUST)
            .inputs([Input::set("package"), Input::dependencies("{root}")]),
    )
    .check()
    // Run where the checkout is, it builds nothing: it is told nothing of
    // where cargo builds.
    .fix(Command::new(["cargo", "fmt"]), ["**/*.rs"]);
    let library_only = targets.iter().any(|t| {
        t.kind
            .iter()
            .any(|kind| matches!(kind.as_str(), "lib" | "rlib" | "cdylib"))
    }) && !targets
        .iter()
        .any(|t| t.kind.iter().any(|kind| kind == "bin"));
    let producer = (separate_dependencies && library_only)
        .then(|| library_dependencies(&mut compile, "native", dependencies, &mut triggers));
    let mut actions = vec![compile, test, lint, format];
    actions.extend(producer);
    if !binaries.is_empty() {
        let mut copy = Command::new([
            "sh",
            "-ec",
            r#"mkdir -p "$0" && cp "$@" "$0/""#,
            ".frontseat-cargo/ship",
        ]);
        copy.arguments.extend(binaries.iter().cloned());
        let mut package = Action::new("package/native", copy)
            .inputs([Input::output(native)])
            .package();
        for binary in binaries {
            package = package.output(Output::required(binary.replacen("/release/", "/ship/", 1)));
        }
        actions.push(package);
    }
    // A library built as a C-style dynamic library is a wasm module, and
    // so are its examples so built, where the option says so: built in
    // release, as a module is shipped, the examples together.
    let wasm = |name: &str, more: &[&str]| {
        let arguments = [
            &[
                "build",
                "--locked",
                "--offline",
                "--release",
                "--target",
                WASM_TARGET,
            ],
            more,
        ]
        .concat();
        action(name, &arguments).tool(WASM_STD)
    };
    let lib = targets
        .iter()
        .filter(|target| wasm_enabled && target.kind.iter().any(|kind| kind == "cdylib"))
        .find(cdylib);
    if lib.is_some() || !modules.is_empty() {
        repo.pinned(WASM_STD, manifest)?;
    }
    if let Some(lib) = lib {
        let name = &lib.name;
        // The module is what a crate that is a wasm module ships.
        let mut package = wasm(&format!("{}/{WASM_TARGET}", kinds::PACKAGE), &["--lib"])
            .output(Output::required(format!(
                "{TARGET}/{WASM_TARGET}/release/{name}.wasm"
            )))
            .package();
        if separate_dependencies {
            actions.push(library_dependencies(
                &mut package,
                WASM_TARGET,
                dependencies,
                &mut triggers,
            ));
        }
        actions.push(package);
    }
    if !modules.is_empty() {
        let mut examples = wasm(
            &format!("{}/{WASM_TARGET}-examples", kinds::COMPILE),
            &["--examples"],
        );
        examples.outputs = modules
            .iter()
            .map(|example| {
                let path = format!(
                    "{TARGET}/{WASM_TARGET}/release/examples/{}.wasm",
                    example.name
                );
                // Cargo's `--examples` skips targets whose required
                // features are inactive in the resolved build.
                if example
                    .required_features
                    .as_ref()
                    .is_some_and(|features| !features.is_empty())
                {
                    Output::optional(path)
                } else {
                    Output::required(path)
                }
            })
            .collect();
        actions.push(examples);
    }
    if !triggers.is_empty() {
        actions.push(
            metadata::resolve()
                .inputs(fetches.iter().map(|f| Input::output(&f.name)))
                .when_selected(triggers),
        );
    }
    Ok(actions)
}

/// What a check found, read from what it printed.
pub(super) fn report(
    root: &str,
    workspace: &str,
    action: &str,
    printed: &Printed,
) -> Vec<Diagnostic> {
    match action {
        LINT => clippy(workspace, printed),
        FORMAT => unformatted(root, printed),
        _ => Vec::new(),
    }
}

/// clippy's short messages, one a line: a path relative to the workspace
/// root, a line, a column, a level and the message. What is not a
/// warning or an error is no finding.
fn clippy(workspace: &str, printed: &Printed) -> Vec<Diagnostic> {
    const CLIPPY: Finding = Finding {
        rule_id: "cargo/clippy",
        help: "Fix what clippy reports; its lints are explained at https://rust-lang.github.io/rust-clippy/.",
    };
    String::from_utf8_lossy(&printed.stderr)
        .lines()
        .filter_map(|line| {
            let at = Located::read(line)?;
            let (level, message) = at.message.split_once(": ")?;
            if !matches!(level, "warning" | "error") {
                return None;
            }
            CLIPPY.at(workspace, at.path, at.line, message.trim())
        })
        .collect()
}

/// The files rustfmt --check names, each with a diff it would make:
/// "Diff in <path>:<line>:". The path is the worker's full path; the
/// part from the project's directory on names the file here, where the
/// project is not the repository's root.
fn unformatted(root: &str, printed: &Printed) -> Vec<Diagnostic> {
    let help = Unformatted::fixed_by("cargo fmt");
    let format = Unformatted {
        rule_id: "cargo/format",
        message: "it is not formatted as rustfmt formats it",
        help: &help,
    };
    let mut seen = std::collections::BTreeSet::new();
    String::from_utf8_lossy(&printed.stdout)
        .lines()
        .filter_map(|line| {
            let (full, number) = line
                .strip_prefix("Diff in ")?
                .strip_suffix(':')?
                .rsplit_once(':')?;
            number.parse::<u32>().ok()?;
            if !seen.insert(full.to_string()) {
                return None;
            }
            let within = (!root.is_empty())
                .then(|| {
                    full.rsplit_once(&format!("/{root}/"))
                        .map(|(_, within)| within)
                })
                .flatten();
            // A file outside the project's directory is named whole,
            // with nowhere in the repository to point at.
            Some(
                within
                    .and_then(|within| format.file(root, within))
                    .unwrap_or_else(|| Diagnostic {
                        rule_id: format.rule_id.into(),
                        message: format!("{full} is not formatted as rustfmt formats it"),
                        source_location: None,
                        help: help.clone(),
                    }),
            )
        })
        .collect()
}
