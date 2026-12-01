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

/// Whether one of the package's scripts runs `tsc`: what says the
/// package is checked by TypeScript's own compiler, and not by a tool of
/// its framework's that wraps it (`vue-tsc`, `svelte-check`), for which
/// `tsc` alone fails what the package's own check passes.
fn runs_tsc(package: &Package) -> bool {
    package.scripts.values().any(|script| {
        script
            .split(|c: char| c.is_whitespace() || "&|;()".contains(c))
            .any(|word| word == "tsc")
    })
}

/// A package that depends on TypeScript itself, holds a `tsconfig.json`
/// and runs `tsc` in a script is a project, which `tsc --build --force`
/// compiles with the TypeScript of the package's own installation,
/// checking it and writing what it emits. `--force` builds every project
/// whatever build information the repository holds: the worker dates
/// every file alike, and `tsc --build` takes a project whose
/// `.tsbuildinfo` is no older than its sources for built, checking
/// nothing. TypeScript reads what its configuration leads it to
/// (`extends`, `references`, `include`, the types of what is installed),
/// wherever that is, so the compile is given the whole repository and the
/// installation, and kept by what it was seen to read. What it leaves is
/// each directory beneath the package the repository's configuration
/// files name it to write into.
fn actions(repo: &Repository, root: &str, package: &Package) -> Result<Vec<Action>, Error> {
    if !runs_tsc(package) {
        return Ok(Vec::new());
    }
    let Some(emitted) = crate::config::emitted(repo, root)? else {
        return Ok(Vec::new());
    };
    // tsc --build writes its build information beside tsconfig.json where
    // nothing names a directory for it: over a file of the repository,
    // which an action may not write, where one is there from a build
    // elsewhere.
    let written = repository::join(root, "tsconfig.tsbuildinfo");
    if repo.read(&written)?.is_some() {
        return Err(Error::not_served(
            "build-information",
            "the package holds build information tsc --build would write over",
        )
        .at(&written)
        .help("Remove tsconfig.tsbuildinfo, or name it in .frontseatignore: it is a build's, never the source's."));
    }
    let build = javascript::exec("tsc", ["--build", "--force"]);
    let compile = emitted.into_iter().fold(
        javascript::observed(kinds::COMPILE, build, package),
        |action, place| action.output(Output::optional(place)),
    );
    Ok(vec![compile])
}

#[cfg(test)]
mod tests {
    use frontseat_plugin::prelude::*;
    use frontseat_plugin_test::{Files, TestHost, TestPlugin};

    const PACKAGE: &str =
        r#"{"name":"web","scripts":{"build":"tsc"},"devDependencies":{"typescript":"7.0.2"}}"#;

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
    /// out of the package, in its installation, or beneath another is not
    /// kept twice; a base from a package is TypeScript's alone.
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
        assert!(outputs(based(r#"{"compilerOptions":{"outDir":"dist"}}"#)).is_empty());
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
        for elsewhere in ["../dist", "node_modules/.tmp", "."] {
            let config = format!(r#"{{"compilerOptions":{{"outDir":"{elsewhere}"}}}}"#);
            assert!(outputs(package(&config)).is_empty(), "{elsewhere}");
        }
        let cycle = package(r#"{"references":[{"path":"./b.json"}]}"#).with(
            "app/b.json",
            r#"{"references":[{"path":"./tsconfig.json"}],"compilerOptions":{"outDir":"b"}}"#,
        );
        assert_eq!(outputs(cycle), ["b/"]);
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
