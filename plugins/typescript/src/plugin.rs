use frontseat_plugin::javascript::{self, Build, Package, Runner};
use frontseat_plugin::prelude::*;
use frontseat_plugin::{kinds, repository};

/// The plugin: a package's TypeScript, compiled as its build runs tsc.
pub(crate) const TYPESCRIPT: Runner = Runner {
    name: "typescript",
    tool: "TypeScript",
    kind: "typescript-project",
    uses: &["typescript"],
    actions,
    plan: None,
};

/// Whether a word of a `tsc` command names, by one of `names`
/// whatever its case and by one dash or two, as tsc reads an option:
/// `--outdir` and `-outDir` are `--outDir`.
fn named(word: &str, names: &[&str]) -> bool {
    let Some(written) = word.strip_prefix('-') else {
        return false;
    };
    let written = written.strip_prefix('-').unwrap_or(written);
    names.iter().any(|name| {
        let name = name.trim_start_matches('-');
        written.eq_ignore_ascii_case(name)
    })
}

/// The value after an option of `tsc`'s among `words`, by any of its
/// names, as tsc reads one given twice: the last.
fn value<'a>(words: &'a [String], names: &[&str]) -> Option<&'a str> {
    words
        .iter()
        .rposition(|word| named(word, names))
        .and_then(|at| words.get(at + 1))
        .map(String::as_str)
}

/// The extensions of what tsc compiles: a word of a tsc command that
/// ends in one, other than the value of `-p`, is a file it is given.
const SOURCES: [&str; 4] = [".ts", ".tsx", ".mts", ".cts"];

const HELP: &str = "Run tsc in the build script over a configuration (-p, --build) or with --outDir, not watching, and say where it writes in tsconfig.json or by --outDir, --declarationDir or --outFile.";

/// What one `tsc` command of the build writes beneath the package, given
/// the words after `tsc` (`words`): with files given (`tsc src/a.ts
/// --outDir lib`), which tsc compiles without reading a configuration,
/// where its `--outDir`, `--declarationDir` and `--outFile` say, refused
/// by name where none does, since tsc then writes each file beside its
/// source; else where the configuration it compiles (`-p`, `--project`,
/// each project `--build` names, else `tsconfig.json`) and the projects
/// it references say, with the command's own `--outDir` and
/// `--declarationDir` over theirs, and its `--outFile`; nothing under
/// `--noEmit`, under which it only checks. `None` where it compiles no
/// configuration that is there. A configuration whose build information
/// tsc would write over a file of the repository is refused by name.
fn written(
    repo: &Repository,
    root: &str,
    manifest: &str,
    words: &[String],
) -> Result<Option<Vec<String>>, Error> {
    let refused =
        |what: &str, message: &str| Err(javascript::not_served(what, manifest, message, HELP));
    let checks = words.iter().enumerate().any(|(at, word)| {
        named(word, &["--noEmit"])
            && !words
                .get(at + 1)
                .is_some_and(|next| next.eq_ignore_ascii_case("false"))
    });
    let given: Vec<(&str, &str)> = ["outDir", "declarationDir"]
        .into_iter()
        .filter_map(|setting| Some((setting, value(words, &[&format!("--{setting}")])?)))
        .collect();
    let file = value(words, &["--outFile"]);
    if given
        .iter()
        .map(|(_, place)| *place)
        .chain(file)
        .any(|place| place.contains('$') || place.starts_with('~'))
    {
        return refused(
            "build-arguments",
            "the build script names where tsc writes by what the shell expands, which only running it says",
        );
    }
    let place = |relative: &str| {
        javascript::within(root, relative)
            .ok_or_else(|| javascript::written_outside("TypeScript", manifest))
    };
    let files = words.iter().enumerate().any(|(at, word)| {
        SOURCES.iter().any(|extension| word.ends_with(extension))
            && !(at > 0 && named(&words[at - 1], &["-p", "--project"]))
    });
    if files {
        if checks {
            return Ok(Some(Vec::new()));
        }
        let mut places = Vec::new();
        for (_, directory) in &given {
            places.push(format!("{}/", place(directory)?));
        }
        if let Some(file) = file {
            places.push(place(file)?);
        }
        if places.is_empty() {
            return refused(
                "output-at-package",
                "tsc given files writes each beside its source, where what it writes cannot be told from the source",
            );
        }
        return Ok(Some(places));
    }
    let built = words
        .iter()
        .position(|word| named(word, &["-b", "--build"]));
    let projects: Vec<&str> = match built {
        Some(at) => words[at + 1..]
            .iter()
            .take_while(|word| !word.starts_with('-'))
            .map(String::as_str)
            .collect(),
        None => value(words, &["-p", "--project"]).into_iter().collect(),
    };
    let projects = if projects.is_empty() {
        vec!["tsconfig.json"]
    } else {
        projects
    };
    let mut places: Option<Vec<String>> = None;
    for written in projects {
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
        let Some(emitted) = crate::config::emitted(repo, root, &first, &given)? else {
            continue;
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
        let kept = places.get_or_insert_with(Vec::new);
        if !checks {
            kept.extend(emitted);
        }
    }
    if let (Some(kept), Some(file), false) = (places.as_mut(), file, checks) {
        kept.push(place(file)?);
    }
    Ok(places)
}

/// A package that depends on TypeScript itself and whose build runs
/// `tsc` is a project where a configuration a tsc command of the build
/// compiles is there, or a command is given files: its compile is that
/// build, as npm runs it, once, whatever else it runs, keeping what each
/// tsc command writes (`written`), each place optional, since tsc writes
/// nothing where its configuration emits nothing. A build that watches is
/// refused by name, since it never ends. TypeScript reads what its
/// configuration leads it to (`extends`, `references`, `include`, the
/// types of what is installed), wherever that is, so the compile is given
/// the whole repository and the installation, and kept by what it was
/// seen to read. No script but the build is read.
fn actions(repo: &Repository, root: &str, package: &Package) -> Result<Vec<Action>, Error> {
    let manifest = repository::join(root, "package.json");
    let Some(build) = Build::of(repo, root, package)?.filter(|build| build.runs("tsc")) else {
        return Ok(Vec::new());
    };
    // As tsc reads it: whatever its case, by one dash or two (`-watch`).
    let watches = build
        .given("tsc")
        .into_iter()
        .flatten()
        .any(|word| named(word, &["--watch", "-w"]));
    if watches {
        return Err(javascript::not_served(
            "watch",
            &manifest,
            "the build runs tsc watching, which never ends",
            HELP,
        ));
    }
    let mut kept: Option<Vec<Output>> = None;
    for words in build.given("tsc") {
        if let Some(places) = written(repo, root, &manifest, words)? {
            kept.get_or_insert_with(Vec::new)
                .extend(places.into_iter().map(Output::optional));
        }
    }
    let Some(kept) = kept else {
        return Ok(Vec::new());
    };
    let kept = javascript::moved(root, (&manifest, "TypeScript"), &[], kept)?;
    let command = Command::new(package.script(&manifest, "build", &[])?);
    Ok(vec![kept.into_iter().fold(
        javascript::observed(kinds::COMPILE, command, package),
        Action::output,
    )])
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

    /// The actions of the one project of `files`.
    fn analyzed(files: Files) -> Vec<Action> {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        let mut projects = plugin
            .analyze(&TestHost::new(files), &context, &["app"])
            .projects();
        assert_eq!(projects.len(), 1, "{projects:?}");
        projects.remove(0).actions
    }

    fn compile(files: Files) -> Action {
        analyzed(files).remove(0)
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

    /// A package whose build is `scripts`, with a configuration of
    /// each kind a build names: its own, one for a build, one for each
    /// module system and one of a project beside it.
    fn configured(scripts: &str) -> Files {
        scripted(scripts)
            .with(
                "app/tsconfig.json",
                r#"{"compilerOptions":{"outDir":"dist"}}"#,
            )
            .with(
                "app/tsconfig.build.json",
                r#"{"compilerOptions":{"outDir":"build"}}"#,
            )
            .with(
                "app/tsconfig.esm.json",
                r#"{"compilerOptions":{"outDir":"lib/esm"}}"#,
            )
            .with(
                "app/tsconfig.cjs.json",
                r#"{"compilerOptions":{"outDir":"lib/cjs"}}"#,
            )
            .with(
                "app/shared/tsconfig.json",
                r#"{"compilerOptions":{"outDir":"out"}}"#,
            )
    }

    fn package(tsconfig: &str) -> Files {
        Files::new()
            .with("app/package.json", PACKAGE)
            .with("app/tsconfig.json", tsconfig)
    }

    /// A monorepo's root whose build runs its members' builds (`pnpm -r
    /// build`, `npm run build --workspaces`, `yarn workspaces foreach -A
    /// run build`) builds nothing of its own: the repository is analyzed,
    /// the root is no project, and each member is compiled by its own
    /// build. The control: a root whose build runs tsc itself is compiled.
    #[test]
    fn a_monorepos_root_that_builds_its_members_is_no_project_and_each_member_is_one() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        for (build, root) in [
            ("pnpm -r build", false),
            ("pnpm --filter ./packages/** build", false),
            ("npm run build --workspaces --if-present", false),
            ("npm run build -ws", false),
            ("yarn workspaces foreach -A run build", false),
            ("tsc --build", true),
        ] {
            let files = Files::new()
                .with(
                    "app/package.json",
                    format!(r#"{{"name":"root","private":true,"workspaces":["packages/*"],"scripts":{{"build":"{build}"}},"devDependencies":{{"typescript":"7.0.2"}}}}"#),
                )
                .with("app/tsconfig.json", "{}")
                .with("app/packages/a/package.json", PACKAGE)
                .with("app/packages/a/tsconfig.json", "{}");
            let projects = plugin
                .analyze(&TestHost::new(files), &context, &["app", "app/packages/a"])
                .projects();
            let roots: Vec<&str> = projects
                .iter()
                .map(|project| project.root.as_str())
                .collect();
            let want: &[&str] = if root {
                &["app", "app/packages/a"]
            } else {
                &["app/packages/a"]
            };
            assert_eq!(roots, want, "{build}");
        }
    }

    /// A package that depends on TypeScript, holds a tsconfig.json and
    /// whose build runs tsc is compiled by that build, as npm runs it,
    /// observed, given the whole repository and its own installation; the
    /// controls: a package that does not depend on TypeScript, one whose
    /// build runs a framework's wrapper of tsc (vue-tsc), one with no
    /// tsconfig.json, and one that runs tsc in a script that is not the
    /// build's, are no project.
    #[test]
    fn a_package_whose_build_runs_tsc_is_compiled_by_its_build_observed() {
        let compile = compile(package("{}"));
        frontseat_plugin_test::assert_compiled_by_its_build(&compile);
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
                r#"{"name":"web","scripts":{"build":"vue-tsc --build"},"devDependencies":{"typescript":"7.0.2"}}"#,
            ),
            package("{}").without("app/tsconfig.json"),
            package("{}").with(
                "app/package.json",
                r#"{"name":"web","scripts":{"typecheck":"tsc --noEmit || true","clean":"tsc -b --clean"},"devDependencies":{"typescript":"7.0.2"}}"#,
            ),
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

    /// The compile keeps what each tsc command of the build writes, once,
    /// whatever else the build runs: the configuration each compiles
    /// (`-p`, `--project`, each project `--build` names, else
    /// `tsconfig.json`), with the command's own `--outDir` and
    /// `--declarationDir` over its configuration's and its `--outFile`,
    /// whatever their case and however the command is run; nothing of a
    /// command that only checks (`--noEmit`); what a command given files
    /// writes where its options say, its configuration not read; and
    /// through the scripts the build runs by name. The controls: a
    /// configuration no command compiles is not kept, and a script that
    /// is not the build's is not read.
    #[test]
    fn the_compile_keeps_what_each_tsc_of_the_build_writes() {
        for (scripts, left) in [
            (
                r#""build":"tsc -p tsconfig.build.json","typecheck":"tsc --noEmit || true""#,
                vec!["build/"],
            ),
            (r#""build":"rimraf dist && npx tsc""#, vec!["dist/"]),
            (r#""build":"tsc --noEmit && vite build""#, vec![]),
            (
                r#""build":"cross-env NODE_ENV=production tsc --outdir lib""#,
                vec!["lib/"],
            ),
            (
                r#""build":"tsc -p shared && tsc -p tsconfig.build.json""#,
                vec!["shared/out/", "build/"],
            ),
            (
                r#""build":"npm run build:esm && npm run build:cjs","build:esm":"tsc -p tsconfig.esm.json","build:cjs":"tsc -p tsconfig.cjs.json""#,
                vec!["lib/esm/", "lib/cjs/"],
            ),
            (
                r#""build":"tsc -b shared tsconfig.build.json""#,
                vec!["shared/out/", "build/"],
            ),
            (
                r#""build":"tsc --declarationDir types --emitDeclarationOnly""#,
                vec!["dist/", "types/"],
            ),
            (r#""build":"tsc src/a.ts --outDir lib""#, vec!["lib/"]),
            (
                r#""build":"tsc src/a.ts --outFile out/a.js""#,
                vec!["out/a.js"],
            ),
            (
                r#""build":"tsc src/a.ts --noEmit && esbuild src/b.ts --outfile=x.js""#,
                vec![],
            ),
            (r#""build":"tsc -b --clean && tsc -b""#, vec!["dist/"]),
        ] {
            assert_eq!(outputs(configured(scripts)), left, "{scripts}");
        }
    }

    /// An option is read as tsc reads it: by one dash or two
    /// (`-outDir`), and, given twice, the last. The controls: the same
    /// option given once, by two dashes.
    #[test]
    fn an_option_of_tscs_is_read_as_tsc_reads_it() {
        for (scripts, left) in [
            (r#""build":"tsc --outDir lib""#, vec!["lib/"]),
            (r#""build":"tsc -outDir lib""#, vec!["lib/"]),
            (r#""build":"tsc -outdir lib""#, vec!["lib/"]),
            (r#""build":"tsc --outDir out --outDir lib""#, vec!["lib/"]),
            (
                r#""build":"tsc --project tsconfig.build.json""#,
                vec!["build/"],
            ),
            (
                r#""build":"tsc -project tsconfig.build.json""#,
                vec!["build/"],
            ),
            (
                r#""build":"tsc -p tsconfig.json -p tsconfig.build.json""#,
                vec!["build/"],
            ),
        ] {
            assert_eq!(outputs(configured(scripts)), left, "{scripts}");
        }
    }

    /// A configuration of the package's own that writes out of the
    /// package, into its installation or at its own directory, which no
    /// output of the package's keeps, and a command line that does, are
    /// refused by name; so are a build that watches, one that names where
    /// tsc writes by what the shell expands, and a tsc given files with
    /// nothing that says where it writes, which writes beside each
    /// source. The controls: the same written beneath the package, and a
    /// script that watches that is not the build's.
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
        analyze(scripted(r#""build":"tsc -p a.json && tsc -w""#)).refused("watch-not-served");
        // As tsc reads an option: whatever its case, by one dash or two.
        for watching in ["tsc -watch", "tsc --Watch", "tsc -W", "tsc --w"] {
            analyze(scripted(&format!(r#""build":"{watching}""#))).refused("watch-not-served");
        }
        analyze(scripted(r#""build":"tsc --watchFile x""#)).answered();
        analyze(scripted(r#""build":"tsc --outDir $OUT""#)).refused("build-arguments-not-served");
        analyze(scripted(r#""build":"tsc src/a.ts""#)).refused("output-at-package-not-served");
        let watching = scripted(r#""build":"tsc","dev":"concurrently 'tsc -w' 'vite'""#);
        analyze(watching).answered();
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
