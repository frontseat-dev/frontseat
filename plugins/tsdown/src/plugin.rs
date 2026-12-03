use frontseat_plugin::javascript::{self, Build, Package, Runner};
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::join;

/// The plugin: a package bundled as tsdown bundles it.
pub(crate) const TSDOWN: Runner = Runner {
    name: "tsdown",
    tool: "tsdown",
    kind: "tsdown-package",
    uses: &["tsdown"],
    actions,
    plan: Some(plan),
};

/// What the evaluation leaves: where tsdown's resolved configurations say
/// it writes.
const EVALUATED: &str = ".frontseat-tsdown.json";

/// The evaluation's program: tsdown's own build, stopped once each
/// configuration is resolved and before anything is cleaned, bundled or
/// run: a plugin of its own says where each resolved configuration
/// writes, and which package.json it writes the package's exports over
/// (`exports`), and stands its hooks in for the configuration's, which
/// only a build runs. It is given an entry of its own, which names a
/// file without reading it, so that a configuration that names none,
/// whose entries the build script gives, is resolved all the same: the
/// entries say nothing of where tsdown writes.
const RESOLVE: &str = "const {build} = await import(\"tsdown\"); \
const stop = new Error(\"frontseat: resolved\"); \
const outDirs = []; \
const rewrites = []; \
const plugin = {name: \"frontseat-resolved\", tsdownConfigResolved(config) { outDirs.push(config.outDir); if (config.exports) rewrites.push(config.pkg.packageJsonPath); config.hooks = {\"build:prepare\": () => { throw stop; }}; }}; \
try { await build({entry: {frontseat: \"package.json\"}, logLevel: \"silent\", plugins: [plugin]}); } \
catch (error) { if (error !== stop) throw error; } \
await (await import(\"node:fs/promises\")).writeFile(process.argv[1], JSON.stringify({outDirs, rewrites}));";

const HELP: &str = "Say in tsdown's configuration what tsdown builds and where, and leave it to the build script to run tsdown: an option that moves what it writes, other than --out-dir, is not read.";

/// The options of tsdown's command line that say where it writes, which
/// are read from the build (`-d, --out-dir <dir>`).
const OUT_DIR: [&str; 3] = ["-d", "--out-dir", "--outDir"];

/// The options of tsdown's command line that change what it writes as no
/// path says (`src/cli.ts` at v0.23.7, aa416ad5, the version the specs
/// pin): another configuration or none, another directory to work in
/// (`--cwd`, which the command line declares not but takes, as it takes
/// every option it does not know, into the configuration), Vite's
/// configuration, a workspace's packages, an executable, and the exports
/// it writes over the package.json. A build that gives one is refused by
/// name.
const UNREAD: [&str; 13] = [
    "-c",
    "--config",
    "--no-config",
    "--cwd",
    "--from-vite",
    "--fromVite",
    "-W",
    "--workspace",
    "-F",
    "--filter",
    "--exe",
    "--exports",
    "--unbundle",
];

/// A package whose configuration tsdown evaluated is compiled by its
/// build, as npm runs it, where the build runs tsdown, or by `tsdown`
/// where it does not, leaving where the evaluation says tsdown writes and
/// where the build's `--out-dir` says.
fn plan(
    repo: &Repository,
    root: &str,
    package: &Package,
    evaluations: &[frontseat_plugin::Evaluation],
) -> Result<frontseat_plugin::Plan, Error> {
    let build = Build::of(repo, root, package)?.filter(|build| build.runs("tsdown"));
    javascript::planned_by(
        repo,
        root,
        (package, ("tsdown", "tsdown"), build.as_ref(), &OUT_DIR),
        evaluations,
        javascript::exec("tsdown", Vec::<String>::new()),
    )
}

/// The configuration files tsdown looks for in a package, by every
/// extension it loads one of.
const CONFIGS: [&str; 7] = [
    "tsdown.config.ts",
    "tsdown.config.mts",
    "tsdown.config.cts",
    "tsdown.config.js",
    "tsdown.config.mjs",
    "tsdown.config.cjs",
    "tsdown.config.json",
];

/// A package that depends on tsdown itself and holds a tsdown
/// configuration file, or whose build runs tsdown, is a project, which
/// tsdown evaluates, loading its configuration to say where it writes,
/// and whose compile, as its Plan says (`plan`), runs that build, or
/// tsdown, as the package's installation holds it. A build that watches
/// is refused by name, since it never ends, and so is one that gives
/// tsdown an option that changes what it writes as no path says
/// (`UNREAD`). The configuration is a program, which may read and load
/// anything: each is given the whole repository and the installation,
/// and kept by what it was seen to read.
fn actions(repo: &Repository, root: &str, package: &Package) -> Result<Vec<Action>, Error> {
    let manifest = join(root, "package.json");
    match Build::of(repo, root, package)?.filter(|build| build.runs("tsdown")) {
        Some(build) => {
            if build.watches("tsdown") {
                return Err(javascript::not_served(
                    "watch",
                    &manifest,
                    "a build that watches never ends",
                    HELP,
                ));
            }
            if let Some(option) = build.gives("tsdown", &UNREAD) {
                return Err(javascript::unread_option(
                    &manifest,
                    ("tsdown", option),
                    HELP,
                ));
            }
        }
        None if repo.glob(root, &CONFIGS)?.is_empty() => return Ok(Vec::new()),
        None => {}
    }
    Ok(vec![javascript::evaluation(
        EVALUATED,
        (RESOLVE, &[]),
        package,
    )])
}

#[cfg(test)]
mod tests {
    use frontseat_plugin::prelude::*;
    use frontseat_plugin_test::{Answer, Files, TestHost, TestPlugin};

    const PACKAGE: &str = r#"{"name":"web","devDependencies":{"tsdown":"0.23.7"}}"#;

    fn scripted(scripts: &str) -> Files {
        Files::new().with(
            "app/package.json",
            format!(r#"{{"name":"web","scripts":{{{scripts}}},"devDependencies":{{"tsdown":"0.23.7"}}}}"#),
        )
    }

    fn built(build: &str) -> Files {
        scripted(&format!(r#""build":"{build}""#))
    }

    fn analyzed(files: &Files) -> Answer<frontseat_plugin::wire::AnalyzeResponse> {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        plugin.analyze(&TestHost::new(files.clone()), &context, &["app"])
    }

    /// What the plugin plans of the package of `files`, its evaluation
    /// having said tsdown writes into each of `out_dirs`, at the root /r.
    fn planned(files: Files, out_dirs: &str) -> Answer<frontseat_plugin::wire::PlanResponse> {
        evaluated(files, &format!(r#"{{"outDirs":{out_dirs}}}"#))
    }

    /// What the plugin plans of the package of `files`, its evaluation
    /// having left `said`, at the root /r.
    fn evaluated(files: Files, said: &str) -> Answer<frontseat_plugin::wire::PlanResponse> {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development).root("/r");
        let said = said.as_bytes().to_vec();
        plugin.plan(
            &TestHost::new(files),
            &context,
            "app",
            &[frontseat_plugin::Evaluation {
                root: "app".into(),
                action: "evaluate".into(),
                sha256: String::new(),
                size: said.len() as u64,
                content: said,
            }],
        )
    }

    /// Each output of the plan's one compile: its path, and whether it is
    /// optional.
    fn outputs(plan: &frontseat_plugin::wire::PlanResponse) -> Vec<(String, bool)> {
        plan.actions[0]
            .outputs
            .iter()
            .map(|output| (output.path.clone(), output.optional))
            .collect()
    }

    /// A package that depends on tsdown and holds its configuration, of
    /// any extension tsdown loads, is evaluated by tsdown, observed, given
    /// the whole repository and its own installation, and with no build
    /// script its Plan compiles it with tsdown where the evaluation said
    /// tsdown writes, required; the controls: one with no configuration
    /// file and no build that runs tsdown, one with a file of another
    /// name, and one with no tsdown of its own, are no project.
    #[test]
    fn a_package_with_a_tsdown_configuration_is_compiled_by_tsdown_observed() {
        for config in [
            "tsdown.config.ts",
            "tsdown.config.mjs",
            "tsdown.config.json",
        ] {
            let found = analyzed(
                &Files::new()
                    .with("app/package.json", PACKAGE)
                    .with(&format!("app/{config}"), "export default {}"),
            )
            .projects();
            let evaluate = &found[0].actions[0];
            assert_eq!(found[0].kind, "tsdown-package", "{config}");
            assert!(evaluate.as_evaluation().is_some());
            let arguments = &evaluate.command.as_ref().unwrap().arguments;
            assert!(arguments[3].contains("tsdownConfigResolved"));
            assert_eq!(arguments[4..], [".frontseat-tsdown.json"]);
            assert_eq!(
                evaluate.as_evaluation().unwrap().result,
                Some(ResultSource::file(".frontseat-tsdown.json"))
            );
        }
        let planned = planned(
            Files::new()
                .with("app/package.json", PACKAGE)
                .with("app/tsdown.config.ts", "export default {}"),
            r#"["/r/app/lib"]"#,
        )
        .answered();
        let compile = &planned.actions[0];
        assert_eq!(
            compile.command.as_ref().unwrap().arguments,
            ["npm", "exec", "--offline", "--", "tsdown"]
        );
        assert!(compile.inputs.contains(&Input::whole_repository()));
        assert_eq!(outputs(&planned), [("lib/".to_string(), false)]);
        for files in [
            Files::new().with("app/package.json", PACKAGE),
            Files::new()
                .with("app/package.json", PACKAGE)
                .with("app/tsdown.ts", "export default {}"),
            Files::new()
                .with("app/package.json", r#"{"name":"web"}"#)
                .with("app/tsdown.config.ts", "export default {}"),
        ] {
            assert!(analyzed(&files).projects().is_empty());
        }
    }

    /// A package whose build runs tsdown, however the build script runs
    /// it beside other commands (a clean before it, a check of tsc's, a
    /// script it runs by name), is compiled by that build as npm runs it,
    /// once, and evaluated as its configuration says, given an entry of
    /// its own so that the entries the script names are not missed; what
    /// the build's `--out-dir` says tsdown writes is required, and what
    /// the configuration says optional beside it; the controls: a package
    /// whose only script of tsdown's is not the build's (`dev`) is no
    /// project, and one whose build gives no `--out-dir` keeps what the
    /// configuration says, required.
    #[test]
    fn a_build_that_runs_tsdown_is_compiled_as_npm_runs_it() {
        for build in [
            "tsdown",
            "rimraf dist && tsdown",
            "tsc --noEmit && tsdown src/cli.ts",
            "npm run build:lib",
        ] {
            let files = scripted(&format!(
                r#""build":"{build}","build:lib":"cross-env NODE_ENV=production npx tsdown""#
            ));
            let found = analyzed(&files).projects();
            let arguments = &found[0].actions[0].command.as_ref().unwrap().arguments;
            assert!(
                arguments[3].contains(r#"entry: {frontseat: "package.json"}"#),
                "{build}"
            );
            assert_eq!(arguments[4..], [".frontseat-tsdown.json"], "{build}");
            let planned = planned(files, r#"["/r/app/dist"]"#).answered();
            assert_eq!(
                planned.actions[0].command.as_ref().unwrap().arguments,
                ["npm", "run", "build", "--"],
                "{build}"
            );
            assert_eq!(outputs(&planned), [("dist/".to_string(), false)], "{build}");
        }
        for build in [
            "tsdown -d lib --format cjs",
            "tsdown --out-dir=lib && tsdown --outDir lib",
        ] {
            let planned = planned(built(build), r#"["/r/app/dist"]"#).answered();
            assert_eq!(
                outputs(&planned),
                [("dist/".to_string(), true), ("lib/".to_string(), false)],
                "{build}"
            );
        }
        let watching = scripted(r#""dev":"tsdown --watch""#);
        assert!(analyzed(&watching).projects().is_empty());
    }

    /// A build that watches, or gives tsdown an option that changes what
    /// it writes as no path says (another configuration or none, another
    /// directory, Vite's configuration, a workspace's packages, an
    /// executable, its exports), is refused by name; an `--out-dir` out
    /// of the package is refused at the plan; the control is the same
    /// build without it.
    #[test]
    fn what_a_build_gives_tsdown_that_cannot_be_followed_is_refused_by_name() {
        analyzed(&built("tsdown --minify src/a.ts")).answered();
        for (build, reason) in [
            ("tsdown --watch", "watch-not-served"),
            ("tsdown -w", "watch-not-served"),
            ("tsdown -c tsdown.lib.ts", "build-arguments-not-served"),
            ("tsdown --no-config src/a.ts", "build-arguments-not-served"),
            ("tsdown --cwd sub", "build-arguments-not-served"),
            ("tsdown --from-vite", "build-arguments-not-served"),
            ("tsdown -W", "build-arguments-not-served"),
            ("tsdown --exe", "build-arguments-not-served"),
            ("tsdown --exports", "build-arguments-not-served"),
        ] {
            analyzed(&built(build)).refused(reason);
        }
        planned(built("tsdown -d ../lib"), r#"["/r/app/dist"]"#)
            .refused("output-outside-not-served");
    }

    /// What another command of the build gives another tool is no option
    /// of tsdown's: `tsc -d && tsdown` writes where the configuration
    /// says, and a watch of another tool's is no watch of tsdown's.
    #[test]
    fn what_another_command_gives_another_tool_is_not_tsdowns() {
        for build in ["tsc -d && tsdown", "nodemon -w src && tsdown"] {
            let planned = planned(built(build), r#"["/r/app/dist"]"#).answered();
            assert_eq!(outputs(&planned), [("dist/".to_string(), false)], "{build}");
        }
    }

    /// Where tsdown writes out of the package, out of the root every
    /// action runs at (a root that only begins as it does among them), at
    /// the package's own directory or into its installation is refused by
    /// name, since nothing it leaves there is kept; the control is a
    /// directory beneath the package.
    #[test]
    fn where_tsdown_writes_out_of_the_package_is_refused_by_name() {
        let files = || {
            Files::new()
                .with("app/package.json", PACKAGE)
                .with("app/tsdown.config.ts", "export default {}")
        };
        planned(files(), r#"["/r/app/lib/"]"#).answered();
        for out_dirs in [
            r#"["/r/lib"]"#,
            r#"["/rapp/lib"]"#,
            r#"["/elsewhere/app/lib"]"#,
            r#"["/r/app"]"#,
            r#"["/r/app/node_modules/.out"]"#,
            r#"["/r/app/lib","/r/other"]"#,
        ] {
            planned(files(), out_dirs).refused("output-outside-not-served");
        }
    }

    /// A package whose tsdown writes its exports, as its configuration
    /// says (`exports`), is refused by name, since tsdown writes them over
    /// its package.json, a source that an action of the package's may not
    /// write: the evaluation says what tsdown writes over, and the plan
    /// refuses it; the control: a configuration that writes none is
    /// compiled.
    #[test]
    fn a_package_whose_tsdown_writes_its_exports_is_refused_by_name() {
        let files = || {
            Files::new()
                .with("app/package.json", PACKAGE)
                .with("app/tsdown.config.ts", "export default {exports: true}")
        };
        let found = analyzed(&files()).projects();
        let program = &found[0].actions[0].command.as_ref().unwrap().arguments[3];
        assert!(program.contains("rewrites.push(config.pkg.packageJsonPath)"));
        evaluated(
            files(),
            r#"{"outDirs":["/r/app/dist"],"rewrites":["/r/app/package.json"]}"#,
        )
        .refused("rewrite-not-served");
        evaluated(files(), r#"{"outDirs":["/r/app/dist"],"rewrites":[]}"#).answered();
    }
}
