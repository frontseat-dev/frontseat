use frontseat_plugin::javascript::{self, Package, Runner};
use frontseat_plugin::prelude::*;

/// The plugin: a package bundled as tsdown bundles it.
pub(crate) const TSDOWN: Runner = Runner {
    name: "tsdown",
    tool: "tsdown",
    kind: "tsdown-package",
    uses: &["tsdown"],
    actions,
    test_report: None,
    // A package whose configuration tsdown evaluated is compiled by
    // `tsdown`, as the package's installation holds it, leaving where the
    // evaluation says tsdown writes.
    plan: Some(|repo, root, package, evaluations| {
        javascript::planned(
            repo,
            root,
            (package, "tsdown"),
            evaluations,
            javascript::entry("tsdown", Vec::<String>::new()),
        )
    }),
    options: Vec::new,
};

/// What the evaluation leaves: where tsdown's resolved configurations say
/// it writes.
const EVALUATED: &str = ".frontseat-tsdown.json";

/// The evaluation's program: tsdown's own build, stopped once each
/// configuration is resolved and before anything is cleaned, bundled or
/// run: a plugin of its own says where each resolved configuration
/// writes (its `outDir`; where it copies to, `copy`'s `to`, which it
/// writes only where something matched; and where `exe` writes its
/// executables, `build` where it names none), and which package.json it
/// writes the package's exports over
/// (`exports`), and stands its hooks in for the configuration's, which
/// only a build runs. It is given an entry of its own, which names a
/// file without reading it, so that resolving says where tsdown writes
/// whether or not the entries the configuration names are there: where
/// they are not, the compile fails as tsdown does. It is then resolved
/// as the compile resolves it, with the entries it says, only to learn
/// whether tsdown has any: where it says it has no input files (no
/// entry is configured and the default `src/index.ts` is not there),
/// tsdown builds nothing, and nothing is said it writes; whatever else
/// that resolving says is the compile's to say.
const RESOLVE: &str = "const {build} = await import(\"tsdown\"); \
const stop = new Error(\"frontseat: resolved\"); \
const outDirs = []; \
const rewrites = []; \
const optionalOutDirs = []; \
const {resolve} = await import(\"node:path\"); \
const plugin = {name: \"frontseat-resolved\", async tsdownConfigResolved(config) { outDirs.push(config.outDir); \
const copies = typeof config.copy === \"function\" ? await config.copy(config) : config.copy; \
for (const entry of [copies ?? []].flat()) if (entry && typeof entry === \"object\" && entry.to) optionalOutDirs.push(resolve(config.cwd, entry.to)); \
if (config.exe) outDirs.push(resolve(config.cwd, config.exe.outDir || \"build\")); \
if (config.exports) rewrites.push(config.pkg.packageJsonPath); config.hooks = {\"build:prepare\": () => { throw stop; }}; }}; \
try { await build({entry: {frontseat: \"package.json\"}, logLevel: \"silent\", plugins: [plugin]}); } \
catch (error) { if (error !== stop) throw error; } \
const entries = {name: \"frontseat-entries\", tsdownConfigResolved(config) { config.hooks = {\"build:prepare\": () => { throw stop; }}; }}; \
try { await build({logLevel: \"silent\", plugins: [entries]}); } \
catch (error) { if (error !== stop && String(error?.message).includes(\"No input files\")) { outDirs.length = 0; optionalOutDirs.length = 0; rewrites.length = 0; } } \
await (await import(\"node:fs/promises\")).writeFile(process.argv[1], JSON.stringify({outDirs, optionalOutDirs, rewrites}));";

/// A package that depends on tsdown itself is a project, which tsdown
/// evaluates, loading its configuration, a file of the package's or
/// tsdown's own defaults where it holds none, as `tsdown` loads it, to
/// say where it writes; and whose compile, as its Plan says (`plan`),
/// runs `tsdown`, as the package's installation holds it. No script of
/// the package is read: a build that gives tsdown what its configuration
/// does not say is an action written on the Component. The configuration
/// is a program, which may read and load anything: each action is given
/// the whole repository and the installation, and kept by what it was
/// seen to read.
fn actions(_repo: &Repository, _root: &str, package: &Package) -> Result<Vec<Action>, Error> {
    // tsdown resolves its entries, which may be generated into the
    // package: one that finds none writes nothing.
    Ok(vec![javascript::evaluation(
        EVALUATED,
        (RESOLVE, &[]),
        package,
    )
    .inputs([Input::set(javascript::SOURCE)])])
}

#[cfg(test)]
mod tests {
    use frontseat_plugin::prelude::*;
    use frontseat_plugin_test::{left, Answer, Files, TestHost, TestPlugin};

    const PACKAGE: &str = r#"{"name":"web","devDependencies":{"tsdown":"0.23.7"}}"#;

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
        plugin.plan(&TestHost::new(files), &context, "app", &[left("app", said)])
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

    /// A package that depends on tsdown is evaluated by tsdown, observed,
    /// given the whole repository and its own installation, whether it
    /// holds a configuration of any extension tsdown loads or none, which
    /// tsdown's defaults stand for, and whatever its scripts say; its Plan
    /// compiles it with `tsdown` where the evaluation said tsdown writes,
    /// required, and plans nothing where it said tsdown writes nowhere,
    /// having no input files. The control: a package with no tsdown of its own, which
    /// holds a configuration, is no project.
    #[test]
    fn a_package_of_tsdown_is_compiled_by_tsdown_as_its_configuration_says() {
        for config in [
            Some("tsdown.config.ts"),
            Some("tsdown.config.mjs"),
            Some("tsdown.config.json"),
            None,
        ] {
            let mut files = Files::new().with(
                "app/package.json",
                r#"{"name":"web","scripts":{"build":"tsdown -d lib --watch"},"devDependencies":{"tsdown":"0.23.7"}}"#,
            );
            if let Some(config) = config {
                files = files.with(&format!("app/{config}"), "export default {}");
            }
            let found = analyzed(&files).projects();
            let evaluate = &found[0].actions[0];
            assert_eq!(found[0].kind, "tsdown-package", "{config:?}");
            assert_eq!(found[0].actions.len(), 1);
            assert!(evaluate.as_evaluation().is_some());
            let arguments = &evaluate.command.as_ref().unwrap().arguments;
            assert!(arguments[3].contains("tsdownConfigResolved"));
            assert_eq!(arguments[4..], [".frontseat-tsdown.json"]);
            assert_eq!(
                evaluate.as_evaluation().unwrap().result,
                Some(ResultSource::file(".frontseat-tsdown.json"))
            );
        }
        let nothing = planned(Files::new().with("app/package.json", PACKAGE), "[]").answered();
        assert!(nothing.actions.is_empty());
        // Where it copies to and where its executables go are kept too.
        let copied = evaluated(
            Files::new().with("app/package.json", PACKAGE),
            r#"{"outDirs":["/r/app/dist","/r/app/build"],"optionalOutDirs":["/r/app/public"]}"#,
        )
        .answered();
        assert_eq!(
            outputs(&copied),
            [
                ("dist/".to_string(), false),
                ("build/".to_string(), false),
                ("public/".to_string(), true)
            ]
        );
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
            ["node_modules/.bin/tsdown"]
        );
        assert!(compile.inputs.contains(&Input::whole_repository()));
        assert_eq!(outputs(&planned), [("lib/".to_string(), false)]);
        let other = Files::new()
            .with("app/package.json", r#"{"name":"web"}"#)
            .with("app/tsdown.config.ts", "export default {}");
        assert!(analyzed(&other).projects().is_empty());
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
    #[test]
    fn production_preserves_separate_bundle_paths_and_omits_optional_directories() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Production).root("/r");
        let outputs = left(
            "app",
            r#"{"outDirs":["/r/app/dist","/r/app/build"],"optionalOutDirs":["/r/app/public"]}"#,
        );
        let files = Files::new().with("app/package.json", PACKAGE);
        let plan = plugin
            .plan(&TestHost::new(files), &context, "app", &[outputs])
            .answered();
        let archive = plan.actions.iter().find(|a| a.is_package()).unwrap();
        let tar = archive.command.as_ref().unwrap();
        assert_eq!(
            &tar.arguments[..4],
            ["tar", "-cf", "./app-tsdown.tar", "--"]
        );
        let mut paths = tar.arguments[4..].to_vec();
        paths.sort();
        assert_eq!(paths, ["build/", "dist/"]);
        assert_eq!(archive.inputs, [Input::output("compile")]);
        assert_eq!(archive.outputs, [Output::required("app-tsdown.tar")]);
    }
}
