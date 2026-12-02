use frontseat_plugin::javascript::script::{self, Run};
use frontseat_plugin::javascript::{self, Package, Runner};
use frontseat_plugin::prelude::*;
use frontseat_plugin::{kinds, repository};

/// The plugin: a package's TypeScript, compiled by `tsc --build`.
pub(crate) const TYPESCRIPT: Runner = Runner {
    name: "typescript",
    tool: "TypeScript",
    kind: "typescript-project",
    uses: &["typescript"],
    actions,
    plan: None,
};

/// Whether the words of a `tsc` command name, by one of `names`
/// whatever its case, as tsc reads an option: `--outdir` is `--outDir`.
fn named(word: &str, names: &[&str]) -> bool {
    names.iter().any(|name| word.eq_ignore_ascii_case(name))
}

/// The value after an option of `tsc`'s among `words`, by any of its
/// names whatever their case: `-p tsconfig.build.json`.
fn value<'a>(words: &'a [String], names: &[&str]) -> Option<&'a str> {
    words
        .iter()
        .position(|word| named(word, names))
        .and_then(|at| words.get(at + 1))
        .map(String::as_str)
}

/// Whether a tsc command watches, which never ends.
fn watches(run: &Run) -> bool {
    run.arguments
        .iter()
        .any(|word| named(word, &["-w", "--watch"]))
}

const HELP: &str = "Run tsc in a script as commands joined by &&, not watching, with no shell operator or expansion.";

/// The `tsc` commands the compiles follow: the build script's where it
/// runs tsc, else those of the first script, by name, that runs it not
/// watching. Another script that only watches is passed over, and so is
/// one that names tsc watching in what is not read here
/// (`concurrently 'tsc -w' 'vite'`): neither builds. A script followed
/// that runs tsc watching is refused by name, since it never ends; so is
/// a build script that names tsc and cannot be read as commands, or runs
/// it only by what is not read here (`sh -c 'tsc'`), since it is what
/// builds the package, and another that does, where no script is
/// followed. None where no script runs tsc but watching.
fn invocations(manifest: &str, package: &Package) -> Result<Option<Vec<Run>>, Error> {
    let refused = |message: String| Err(javascript::not_served("script", manifest, message, HELP));
    let scripts = package
        .scripts
        .get_key_value("build")
        .into_iter()
        .chain(package.scripts.iter().filter(|(name, _)| *name != "build"));
    let mut unread: Option<String> = None;
    for (name, script) in scripts {
        if !script::mentions(script, "tsc") {
            continue;
        }
        let why = match script::commands(script) {
            Err(why) => format!("the {name} script holds {why}"),
            Ok(commands) => {
                let runs: Vec<Run> = commands
                    .into_iter()
                    .filter(|run| run.program == "tsc")
                    .collect();
                if runs.iter().any(|run| !watches(run)) || (name == "build" && !runs.is_empty()) {
                    if runs.iter().any(watches) {
                        return Err(javascript::not_served(
                            "watch",
                            manifest,
                            format!("the {name} script runs tsc watching, which never ends"),
                            HELP,
                        ));
                    }
                    return Ok(Some(runs));
                }
                if !runs.is_empty() {
                    continue;
                }
                format!("the {name} script names tsc as no command it runs")
            }
        };
        let watching = script
            .split_whitespace()
            .any(|word| named(word.trim_matches(['\'', '"']), &["-w", "--watch"]));
        if name == "build" {
            return refused(why);
        }
        if !watching {
            unread.get_or_insert(why);
        }
    }
    unread.map_or(Ok(None), refused)
}

/// What one `tsc` command of a script compiles and keeps: its
/// configuration, the action that runs it, and where it is to be named.
struct Compile {
    piece: String,
    configured: bool,
    action: Action,
}

/// The compile of one `tsc` command (`compile`): of its configuration
/// (`-p`, `--project`, the project `--build` names, else
/// `tsconfig.json`), with its options, in the environment the script sets
/// it, and `--noEmit`, under which it only checks; forced where it
/// builds; keeping each directory beneath the package that configuration,
/// the projects it references and the command line name it to write into,
/// unless it emits nothing.
fn compile(repo: &Repository, root: &str, package: &Package, run: Run) -> Result<Compile, Error> {
    let manifest = repository::join(root, "package.json");
    let refused =
        |what: &str, message: &str| Err(javascript::not_served(what, &manifest, message, HELP));
    let words = &run.arguments;
    let built = words
        .iter()
        .position(|word| named(word, &["-b", "--build"]));
    let project = match built {
        Some(at) => {
            let named: Vec<&str> = words[at + 1..]
                .iter()
                .take_while(|word| !word.starts_with('-'))
                .map(String::as_str)
                .collect();
            if named.len() > 1 {
                return refused("projects", "the build names more than one project");
            }
            named.first().copied()
        }
        None => value(words, &["-p", "--project"]),
    };
    let written = project.unwrap_or("tsconfig.json");
    let Some(first) = repository::resolve(root, written) else {
        return refused(
            "project",
            "the configuration tsc compiles is out of the repository",
        );
    };
    let first = if first.ends_with(".json") {
        first
    } else {
        repository::join(&first, "tsconfig.json")
    };
    let piece = repository::beneath(root, &first)
        .unwrap_or(&first)
        .trim_end_matches(".json")
        .trim_end_matches("/tsconfig")
        .to_string();
    let given: Vec<(&str, &str)> = ["outDir", "declarationDir"]
        .into_iter()
        .filter_map(|setting| Some((setting, value(words, &[&format!("--{setting}")])?)))
        .collect();
    let emitted = crate::config::emitted(repo, root, &first, &given)?;
    // tsc writes its build information beside the configuration where
    // nothing names a directory for it: over a file of the repository,
    // which an action may not write, where one is there from a build
    // elsewhere.
    let information = format!("{}.tsbuildinfo", first.trim_end_matches(".json"));
    if emitted.is_some() && repo.read(&information)?.is_some() {
        return Err(Error::not_served(
            "build-information",
            "the package holds build information tsc would write over",
        )
        .at(&information)
        .help("Remove the .tsbuildinfo file, or name it in .frontseatignore: it is a build's, never the source's."));
    }
    let checks = words.iter().enumerate().any(|(at, word)| {
        named(word, &["--noEmit"])
            && !words
                .get(at + 1)
                .is_some_and(|next| next.eq_ignore_ascii_case("false"))
    });
    let mut arguments = words.clone();
    if built.is_some() {
        arguments.push("--force".into());
    }
    let command = run.environment.into_iter().fold(
        javascript::exec("tsc", arguments),
        |command, (name, value)| command.env(name, value),
    );
    let action = javascript::observed(kinds::COMPILE, command, package);
    let configured = emitted.is_some();
    let action = match emitted {
        Some(emitted) if !checks => emitted.into_iter().fold(action, |action, place| {
            action.output(Output::optional(place))
        }),
        _ => action,
    };
    Ok(Compile {
        piece,
        configured,
        action,
    })
}

/// A package that depends on TypeScript itself and runs `tsc` in a
/// script (`invocations`) is a project where the configuration of a tsc
/// command it runs is there: each command is a compile (`compile`) with
/// the TypeScript of the package's own installation, named `compile`
/// where the script runs one, else for the project each compiles, or for
/// where each is in the script where two compile one. A build
/// (`--build`) is forced: the worker dates every file alike, and `tsc
/// --build` takes a project whose `.tsbuildinfo` is no older than its
/// sources for built, checking nothing. TypeScript reads what its
/// configuration leads it to (`extends`, `references`, `include`, the
/// types of what is installed), wherever that is, so each compile is
/// given the whole repository and the installation, and kept by what it
/// was seen to read.
fn actions(repo: &Repository, root: &str, package: &Package) -> Result<Vec<Action>, Error> {
    let manifest = repository::join(root, "package.json");
    let Some(runs) = invocations(&manifest, package)? else {
        return Ok(Vec::new());
    };
    let compiles = runs
        .into_iter()
        .map(|run| compile(repo, root, package, run))
        .collect::<Result<Vec<_>, Error>>()?;
    if !compiles.iter().any(|compile| compile.configured) {
        return Ok(Vec::new());
    }
    if compiles.len() == 1 {
        return Ok(compiles.into_iter().map(|compile| compile.action).collect());
    }
    let distinct = compiles.iter().enumerate().all(|(i, compile)| {
        compiles[..i]
            .iter()
            .all(|other| other.piece != compile.piece)
            && compile
                .piece
                .chars()
                .all(|c| c.is_ascii_alphanumeric() || "._~+@/-".contains(c))
    });
    Ok(compiles
        .into_iter()
        .enumerate()
        .map(|(i, compile)| {
            let piece = if distinct {
                compile.piece
            } else {
                (i + 1).to_string()
            };
            Action {
                name: format!("{}/{piece}", kinds::COMPILE),
                ..compile.action
            }
        })
        .collect())
}

#[cfg(test)]
mod tests {
    use frontseat_plugin::prelude::*;
    use frontseat_plugin_test::{Files, TestHost, TestPlugin};

    const PACKAGE: &str = r#"{"name":"web","scripts":{"build":"tsc --build"},"devDependencies":{"typescript":"7.0.2"}}"#;

    fn scripted(scripts: &str) -> Files {
        package("{}").with(
            "app/package.json",
            format!(r#"{{"name":"web","scripts":{{{scripts}}},"devDependencies":{{"typescript":"7.0.2"}}}}"#),
        )
    }

    fn compile(files: Files) -> Action {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        let mut projects = plugin
            .analyze(&TestHost::new(files), &context, &["app"])
            .projects();
        assert_eq!(projects.len(), 1, "{projects:?}");
        projects.remove(0).actions.remove(0)
    }

    fn outputs(files: Files) -> Vec<String> {
        compile(files)
            .outputs
            .into_iter()
            .map(|output| {
                assert!(output.optional, "{output:?}");
                output.path
            })
            .collect()
    }

    fn package(tsconfig: &str) -> Files {
        Files::new()
            .with("app/package.json", PACKAGE)
            .with("app/tsconfig.json", tsconfig)
    }

    /// A package that depends on TypeScript, holds a tsconfig.json and
    /// runs tsc in a script is compiled by `tsc --build --force` through
    /// npm, observed, given the whole repository and its own installation;
    /// the controls: a package that does not depend on TypeScript, one
    /// whose check is a framework's wrapper of tsc (vue-tsc), and one with
    /// no tsconfig.json, are no project.
    #[test]
    fn a_package_that_runs_tsc_is_compiled_by_tsc_build_observed() {
        let compile = compile(package("{}"));
        assert_eq!(compile.name, "compile");
        assert_eq!(
            compile.command.as_ref().unwrap().arguments,
            [
                "npm",
                "exec",
                "--offline",
                "--",
                "tsc",
                "--build",
                "--force"
            ]
        );
        assert!(compile.observed);
        assert_eq!(compile.tools, ["node"]);
        assert!(compile.outputs.is_empty());
        let kinds: Vec<_> = compile
            .inputs
            .iter()
            .map(|input| input.kind.clone().unwrap())
            .collect();
        assert!(matches!(
            kinds[0],
            frontseat_plugin::wire::input::Kind::Repository(_)
        ));
        assert!(matches!(
            kinds[1],
            frontseat_plugin::wire::input::Kind::Dependency(_)
        ));
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        for files in [
            package("{}").with("app/package.json", r#"{"name":"web"}"#),
            package("{}").with(
                "app/package.json",
                r#"{"name":"web","scripts":{"check":"vue-tsc --build"},"devDependencies":{"typescript":"7.0.2"}}"#,
            ),
            package("{}").without("app/tsconfig.json"),
        ] {
            assert!(plugin
                .analyze(&TestHost::new(files), &context, &["app"])
                .projects()
                .is_empty());
        }
    }

    /// What tsc writes into is kept where the configuration files of the
    /// repository name it, each as TypeScript resolves it: relative to
    /// the file that sets it, the nearest of an extends chain winning, a
    /// later base over an earlier one, `${configDir}` the referencing
    /// file's directory, and through the projects it references; a place
    /// beneath another is not kept twice; a base from a package is
    /// TypeScript's alone, and a project referenced in another package
    /// that package's.
    #[test]
    fn what_tsc_writes_is_kept_where_the_repositorys_configuration_names_it() {
        assert_eq!(
            outputs(package(
                r#"{"compilerOptions":{"outDir":"dist",},/* emitted */}"#
            )),
            ["dist/"]
        );
        let based = |base: &str| {
            package(r#"{"extends":"../tsconfig.base","compilerOptions":{"strict":true}}"#)
                .with("tsconfig.base.json", base)
        };
        assert_eq!(
            outputs(based(r#"{"compilerOptions":{"outDir":"app/lib"}}"#)),
            ["lib/"]
        );
        assert_eq!(
            outputs(based(
                r#"{"compilerOptions":{"outDir":"${configDir}/out"}}"#
            )),
            ["out/"]
        );
        let several = package(r#"{"extends":["./a.json","./b.json"]}"#)
            .with("app/a.json", r#"{"compilerOptions":{"outDir":"a"}}"#)
            .with("app/b.json", r#"{"compilerOptions":{"outDir":"b"}}"#);
        assert_eq!(outputs(several), ["b/"]);
        let nearest = package(r#"{"extends":"./a.json","compilerOptions":{"outDir":"own"}}"#)
            .with("app/a.json", r#"{"compilerOptions":{"outDir":"a"}}"#);
        assert_eq!(outputs(nearest), ["own/"]);
        assert!(outputs(package(r#"{"extends":"@tsconfig/node22/tsconfig.json"}"#)).is_empty());
        let referenced = package(
            r#"{"files":[],"references":[{"path":"./tsconfig.lib.json"},{"path":"tests"}]}"#,
        )
        .with(
            "app/tsconfig.lib.json",
            r#"{"compilerOptions":{"outDir":"dist","declarationDir":"dist/types"}}"#,
        )
        .with(
            "app/tests/tsconfig.json",
            r#"{"compilerOptions":{"outDir":"../out-tsc"}}"#,
        );
        assert_eq!(outputs(referenced), ["dist/", "out-tsc/"]);
        let sibling = package(r#"{"references":[{"path":"../lib"}]}"#).with(
            "lib/tsconfig.json",
            r#"{"compilerOptions":{"outDir":"dist"}}"#,
        );
        assert!(outputs(sibling).is_empty(), "another package's project");
        let cycle = package(r#"{"references":[{"path":"./b.json"}]}"#).with(
            "app/b.json",
            r#"{"references":[{"path":"./tsconfig.json"}],"compilerOptions":{"outDir":"b"}}"#,
        );
        assert_eq!(outputs(cycle), ["b/"]);
    }

    /// The compile follows the script's tsc command: its configuration
    /// (-p, --project, the project --build names), its options, the
    /// command line's outDir over the configuration's, and --noEmit, under
    /// which it only checks and leaves nothing; the build script's over
    /// another script's, else the first script's by name; forced only
    /// where it builds. The controls: a configuration no command names is
    /// not what is kept, and a script that emits keeps what it writes.
    #[test]
    fn the_compile_follows_the_scripts_tsc_command() {
        let built = || {
            scripted(r#""build":"tsc -p tsconfig.build.json","typecheck":"tsc --noEmit""#).with(
                "app/tsconfig.build.json",
                r#"{"compilerOptions":{"outDir":"build"}}"#,
            )
        };
        let followed = compile(built().with(
            "app/tsconfig.json",
            r#"{"compilerOptions":{"outDir":"dist"}}"#,
        ));
        assert_eq!(
            followed.command.as_ref().unwrap().arguments[4..],
            ["tsc", "-p", "tsconfig.build.json"]
        );
        let kept: Vec<&str> = followed
            .outputs
            .iter()
            .map(|output| output.path.as_str())
            .collect();
        assert_eq!(kept, ["build/"]);
        let checked = compile(scripted(r#""typecheck":"tsc --noEmit""#).with(
            "app/tsconfig.json",
            r#"{"compilerOptions":{"outDir":"dist"}}"#,
        ));
        assert_eq!(
            checked.command.as_ref().unwrap().arguments[4..],
            ["tsc", "--noEmit"]
        );
        assert!(checked.outputs.is_empty());
        let given = compile(scripted(r#""build":"tsc --outDir lib""#));
        let kept: Vec<&str> = given
            .outputs
            .iter()
            .map(|output| output.path.as_str())
            .collect();
        assert_eq!(kept, ["lib/"]);
        let project = compile(scripted(r#""build":"tsc -b packages/core""#).with(
            "app/packages/core/tsconfig.json",
            r#"{"compilerOptions":{"outDir":"out"}}"#,
        ));
        assert_eq!(
            project.command.as_ref().unwrap().arguments[4..],
            ["tsc", "-b", "packages/core", "--force"]
        );
        let kept: Vec<&str> = project
            .outputs
            .iter()
            .map(|output| output.path.as_str())
            .collect();
        assert_eq!(kept, ["packages/core/out/"]);
    }

    /// The actions of `files`' package, by name, each with what its
    /// command runs after npm's `exec --offline --`, and what it keeps.
    fn compiles(files: Files) -> Vec<(String, Vec<String>, Vec<String>)> {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        let mut projects = plugin
            .analyze(&TestHost::new(files), &context, &["app"])
            .projects();
        assert_eq!(projects.len(), 1, "{projects:?}");
        projects
            .remove(0)
            .actions
            .into_iter()
            .map(|action| {
                let command = action.command.unwrap().arguments[4..].to_vec();
                let kept = action
                    .outputs
                    .into_iter()
                    .map(|output| output.path)
                    .collect();
                (action.name, command, kept)
            })
            .collect()
    }

    fn compiled(name: &str, command: &[&str], kept: &[&str]) -> (String, Vec<String>, Vec<String>) {
        (
            name.into(),
            command.iter().map(|word| (*word).into()).collect(),
            kept.iter().map(|word| (*word).into()).collect(),
        )
    }

    /// A script that runs tsc more than once is compiled once for each
    /// run, each named for the project it compiles, or for where it runs
    /// in the script where two compile one project, and each keeping what
    /// its project and options write; what the script runs beside tsc is
    /// no compile's. The control: a script that runs tsc once is one
    /// compile.
    #[test]
    fn each_tsc_a_script_runs_is_a_compile_of_its_own() {
        let dual = scripted(
            r#""build":"rimraf dist && tsc -p tsconfig.esm.json && tsc -p tsconfig.cjs.json""#,
        )
        .with(
            "app/tsconfig.esm.json",
            r#"{"compilerOptions":{"outDir":"dist/esm"}}"#,
        )
        .with(
            "app/tsconfig.cjs.json",
            r#"{"compilerOptions":{"outDir":"dist/cjs"}}"#,
        );
        assert_eq!(
            compiles(dual),
            [
                compiled(
                    "compile/tsconfig.esm",
                    &["tsc", "-p", "tsconfig.esm.json"],
                    &["dist/esm/"]
                ),
                compiled(
                    "compile/tsconfig.cjs",
                    &["tsc", "-p", "tsconfig.cjs.json"],
                    &["dist/cjs/"]
                ),
            ]
        );
        let one_project = package("{}").with(
            "app/package.json",
            r#"{"name":"web","scripts":{"build":"tsc --outDir dist/esm && tsc --module commonjs --outDir dist/cjs"},"devDependencies":{"typescript":"7.0.2"}}"#,
        );
        assert_eq!(
            compiles(one_project),
            [
                compiled(
                    "compile/1",
                    &["tsc", "--outDir", "dist/esm"],
                    &["dist/esm/"]
                ),
                compiled(
                    "compile/2",
                    &["tsc", "--module", "commonjs", "--outDir", "dist/cjs"],
                    &["dist/cjs/"]
                ),
            ]
        );
        let once = scripted(r#""build":"rimraf dist && tsc""#).with(
            "app/tsconfig.json",
            r#"{"compilerOptions":{"outDir":"dist"}}"#,
        );
        assert_eq!(compiles(once), [compiled("compile", &["tsc"], &["dist/"])]);
    }

    /// A script is chosen by the tsc it runs that does not watch: a
    /// script that only watches is passed over for the next; tsc is
    /// found through what commonly runs it (`npx`, `pnpm exec`, `yarn`,
    /// `cross-env`, an assignment), the environment set given to the
    /// compile; an option is read whatever its case, and a value quoted
    /// as the shell quotes it. The controls: the build script over
    /// another, and a script of no tsc passed over.
    #[test]
    fn a_tsc_is_found_as_its_script_runs_it() {
        let configured = |scripts: &str| {
            scripted(scripts)
                .with(
                    "app/tsconfig.json",
                    r#"{"compilerOptions":{"outDir":"dist"}}"#,
                )
                .with(
                    "app/tsconfig.build.json",
                    r#"{"compilerOptions":{"outDir":"build"}}"#,
                )
        };
        for (scripts, command, kept) in [
            (
                r#""build:watch":"tsc -w","check":"tsc --noEmit""#,
                vec!["tsc", "--noEmit"],
                vec![],
            ),
            (
                r#""dev":"tsc --watch","lint":"eslint .","typecheck":"tsc -p tsconfig.build.json""#,
                vec!["tsc", "-p", "tsconfig.build.json"],
                vec!["build/"],
            ),
            (r#""build":"npx tsc""#, vec!["tsc"], vec!["dist/"]),
            (r#""build":"pnpm exec tsc""#, vec!["tsc"], vec!["dist/"]),
            (
                r#""build":"yarn tsc --NoEmit""#,
                vec!["tsc", "--NoEmit"],
                vec![],
            ),
            (
                r#""build":"npx tsc -p \"tsconfig.build.json\"""#,
                vec!["tsc", "-p", "tsconfig.build.json"],
                vec!["build/"],
            ),
            (
                r#""build":"tsc --outdir lib""#,
                vec!["tsc", "--outdir", "lib"],
                vec!["lib/"],
            ),
            (
                r#""build":"tsc -p tsconfig.build.json","check":"tsc --noEmit""#,
                vec!["tsc", "-p", "tsconfig.build.json"],
                vec!["build/"],
            ),
        ] {
            let found = compiles(configured(scripts));
            let command: Vec<String> = command.into_iter().map(String::from).collect();
            let kept: Vec<String> = kept.into_iter().map(String::from).collect();
            assert_eq!(found, [("compile".to_string(), command, kept)], "{scripts}");
        }
        let assigned = compile(configured(
            r#""build":"cross-env NODE_OPTIONS=--max-old-space-size=4096 tsc""#,
        ));
        assert_eq!(
            assigned
                .command
                .as_ref()
                .unwrap()
                .environment
                .get("NODE_OPTIONS")
                .map(String::as_str),
            Some("--max-old-space-size=4096")
        );
    }

    /// A configuration of the package's own that writes out of the
    /// package, into its installation or at its own directory, which no
    /// output of the package's keeps, and a command line that does, are
    /// refused by name; so are a script that runs tsc twice, one that
    /// watches and a build of several projects at once. The control: the
    /// same written beneath the package.
    #[test]
    fn what_tsc_writes_where_it_is_not_kept_is_refused_by_name() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        let analyze = |files: Files| plugin.analyze(&TestHost::new(files), &context, &["app"]);
        analyze(package(r#"{"compilerOptions":{"outDir":"dist"}}"#)).answered();
        for elsewhere in ["../dist", "node_modules/.tmp", "."] {
            let config = format!(r#"{{"compilerOptions":{{"outDir":"{elsewhere}"}}}}"#);
            analyze(package(&config)).refused("output-outside-not-served");
        }
        analyze(package(r#"{"extends":"../tsconfig.base"}"#).with(
            "tsconfig.base.json",
            r#"{"compilerOptions":{"outDir":"dist"}}"#,
        ))
        .refused("output-outside-not-served");
        analyze(scripted(r#""build":"tsc --outDir ../out""#)).refused("output-outside-not-served");
        analyze(scripted(r#""build":"tsc --watch""#)).refused("watch-not-served");
        for watching in [
            r#""dev":"tsc --watch""#,
            r#""dev":"concurrently 'tsc -w' 'vite'""#,
        ] {
            assert!(
                analyze(scripted(watching)).projects().is_empty(),
                "{watching}"
            );
        }
        analyze(scripted(r#""build":"tsc -p a.json && tsc -w""#)).refused("watch-not-served");
        analyze(scripted(r#""build":"tsc | tee log""#)).refused("script-not-served");
        analyze(scripted(r#""check":"sh -c 'tsc'""#)).refused("script-not-served");
        analyze(scripted(r#""build":"tsc -b a b""#)).refused("projects-not-served");
    }

    /// A configuration that is no JSON TypeScript reads is refused by
    /// name, and so are a chain that extends itself and build
    /// information beside tsconfig.json, which tsc would write over; the control: comments
    /// and trailing commas, which TypeScript reads, are read.
    #[test]
    fn a_configuration_typescript_cannot_read_is_refused_by_name() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        let analyze = |files: Files| plugin.analyze(&TestHost::new(files), &context, &["app"]);
        analyze(package("{// a comment\n\"compilerOptions\":{},}")).answered();
        analyze(package("{compilerOptions:{}}")).refused("invalid-json");
        analyze(package(r#"{"compilerOptions":{"outDir":3}}"#)).refused("invalid-json");
        analyze(package(r#"{"extends":"./tsconfig.json"}"#)).refused("configurations-not-served");
        analyze(package("{}").with("app/tsconfig.tsbuildinfo", "{}"))
            .refused("build-information-not-served");
    }

    /// The compile is arranged only with the package's own installation
    /// at its own root; the control is that installation.
    #[test]
    fn the_compile_requires_its_own_installation() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        let host = TestHost::new(package("{}"));
        let own = Coordinate {
            ecosystem: "javascript-install".into(),
            name: "web".into(),
        };
        let handed = |into: &str| {
            vec![Handoff {
                coordinate: Some(own.clone()),
                into: into.into(),
            }]
        };
        let actions = ["compile"];
        plugin
            .arrange(&host, &context, "app", &actions, &handed("."))
            .answered();
        for wrong in [handed("../other"), Vec::new()] {
            plugin
                .arrange(&host, &context, "app", &actions, &wrong)
                .refused("missing-installation");
        }
    }
}
