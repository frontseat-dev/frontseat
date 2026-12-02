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

/// What separates the commands of a script: a word of one command never
/// holds one.
const SEPARATORS: &str = "&|;()";

/// The words of each `tsc` command of a script, after `tsc`: what says
/// the package is checked by TypeScript's own compiler, and not by a
/// tool of its framework's that wraps it (`vue-tsc`, `svelte-check`), for
/// which `tsc` alone fails what the package's own check passes.
fn tsc_commands(script: &str) -> Vec<Vec<&str>> {
    script
        .split(|c: char| SEPARATORS.contains(c))
        .filter_map(|command| {
            let mut words = command.split_whitespace();
            (words.next() == Some("tsc")).then(|| words.collect())
        })
        .collect()
}

/// The `tsc` command the compile follows: the build script's where it
/// runs one, else that of the first script, by name, that does; none
/// where no script runs `tsc`.
fn invocation(package: &Package) -> Option<(&str, Vec<&str>)> {
    let build = package
        .scripts
        .get_key_value("build")
        .filter(|(_, script)| !tsc_commands(script).is_empty());
    let (name, script) = build.or_else(|| {
        package
            .scripts
            .iter()
            .find(|(_, script)| !tsc_commands(script).is_empty())
    })?;
    Some((name, tsc_commands(script).swap_remove(0)))
}

/// The value after an option of `tsc`'s among `words`, by either of its
/// names: `-p tsconfig.build.json`.
fn value<'a>(words: &[&'a str], names: &[&str]) -> Option<&'a str> {
    words
        .iter()
        .position(|word| names.contains(word))
        .and_then(|at| words.get(at + 1).copied())
}

const HELP: &str = "Run tsc once in the script, once for each configuration, and not watching.";

/// A package that depends on TypeScript itself, holds the configuration
/// its scripts compile and runs `tsc` in a script is a project, which
/// `tsc` compiles with the TypeScript of the package's own installation
/// as the script runs it (`invocation`): its configuration (`-p`,
/// `--project`, the projects `--build` names, else `tsconfig.json`),
/// its options, and `--noEmit`, under which it only checks. A build
/// (`--build`) is forced: the worker dates every file alike, and `tsc
/// --build` takes a project whose `.tsbuildinfo` is no older than its
/// sources for built, checking nothing. TypeScript reads what its
/// configuration leads it to (`extends`, `references`, `include`, the
/// types of what is installed), wherever that is, so the compile is given
/// the whole repository and the installation, and kept by what it was
/// seen to read. What it leaves is each directory beneath the package
/// that configuration, the projects it references and the command line
/// name it to write into, unless it emits nothing.
fn actions(repo: &Repository, root: &str, package: &Package) -> Result<Vec<Action>, Error> {
    let Some((name, words)) = invocation(package) else {
        return Ok(Vec::new());
    };
    let manifest = repository::join(root, "package.json");
    let refused =
        |what: &str, message: &str| Err(Error::not_served(what, message).at(&manifest).help(HELP));
    if tsc_commands(&package.scripts[name]).len() > 1 {
        return refused("scripts", "the script runs tsc more than once");
    }
    if words.iter().any(|word| ["-w", "--watch"].contains(word)) {
        return refused("watch", "a compile that watches never ends");
    }
    let build = words.iter().any(|word| ["-b", "--build"].contains(word));
    let project = if build {
        let at = words
            .iter()
            .position(|word| ["-b", "--build"].contains(word));
        let named: Vec<&str> = words[at.unwrap_or_default() + 1..]
            .iter()
            .take_while(|word| !word.starts_with('-'))
            .copied()
            .collect();
        if named.len() > 1 {
            return refused("projects", "the build names more than one project");
        }
        named.first().copied()
    } else {
        value(&words, &["-p", "--project"])
    };
    let Some(first) = repository::resolve(root, project.unwrap_or("tsconfig.json")) else {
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
    let given: Vec<(&str, &str)> = ["outDir", "declarationDir"]
        .into_iter()
        .filter_map(|setting| Some((setting, value(&words, &[&format!("--{setting}")])?)))
        .collect();
    let Some(emitted) = crate::config::emitted(repo, root, &first, &given)? else {
        return Ok(Vec::new());
    };
    // tsc writes its build information beside the configuration where
    // nothing names a directory for it: over a file of the repository,
    // which an action may not write, where one is there from a build
    // elsewhere.
    let information = format!("{}.tsbuildinfo", first.trim_end_matches(".json"));
    if repo.read(&information)?.is_some() {
        return Err(Error::not_served(
            "build-information",
            "the package holds build information tsc would write over",
        )
        .at(&information)
        .help("Remove the .tsbuildinfo file, or name it in .frontseatignore: it is a build's, never the source's."));
    }
    let mut arguments: Vec<String> = words.iter().map(|word| word.to_string()).collect();
    if build {
        arguments.push("--force".into());
    }
    let checks = words.contains(&"--noEmit");
    let compile = javascript::observed(kinds::COMPILE, javascript::exec("tsc", arguments), package);
    let compile = if checks {
        compile
    } else {
        emitted.into_iter().fold(compile, |action, place| {
            action.output(Output::optional(place))
        })
    };
    Ok(vec![compile])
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
        analyze(scripted(r#""build":"tsc -p a.json && tsc -p b.json""#))
            .refused("scripts-not-served");
        analyze(scripted(r#""build":"tsc --watch""#)).refused("watch-not-served");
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
