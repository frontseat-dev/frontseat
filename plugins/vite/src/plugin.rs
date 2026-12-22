use frontseat_plugin::javascript::{self, Package, Runner};
use frontseat_plugin::kinds;
use frontseat_plugin::prelude::*;

/// The plugin: a package built by `vite build` and tested by Vitest.
pub(crate) const VITE: Runner = Runner {
    name: "vite",
    tool: "Vite",
    kind: "vite-project",
    uses: &["vite", "vitest"],
    actions,
    // A package whose configuration Vite evaluated is compiled by `vite
    // build`, leaving where the evaluation says Vite writes, required; and
    // not at all where it says Vite writes nothing.
    plan: Some(|repo, root, package, evaluations| {
        javascript::planned(
            repo,
            root,
            (package, "Vite"),
            evaluations,
            javascript::entry("vite", ["build"]),
        )
    }),
    options: Vec::new,
    test_report: Some(frontseat_plugin::reports::junit),
};

/// What the evaluation leaves: where Vite's resolved configuration says
/// `vite build` writes.
const EVALUATED: &str = ".frontseat-vite.json";

/// The evaluation's program: Vite's own `resolveConfig`, as `vite build`
/// resolves its configuration, in production, and where it writes: what
/// each environment `vite build` builds writes into, of those that build
/// anything. Without a `builder` in its configuration, `vite build`
/// builds the client, or the server where `build.ssr` says so; with one,
/// every environment, unless the builder's `buildApp`, or a plugin's,
/// builds those it chooses, when each may or may not be written
/// (`optionalOutDirs`): a `buildApp` of the configuration's, or one a
/// plugin's `config` sets, is seen as a plugin of the evaluation's own
/// reads the configuration last, before Vite gives the builder its
/// default. An environment builds where it names a library, a server
/// entry or the input of its bundle, or, the client, where the package's
/// root holds an `index.html`, as Vite finds what it builds; where none
/// does, `vite build` fails, and nothing is built: a package whose
/// configuration only tests (`test`) is no build's. A build with writing
/// disabled still runs, and keeps any files that its hooks write in outDir.
const RESOLVE: &str = "const {resolveConfig} = await import(\"vite\"); \
const {resolve} = await import(\"node:path\"); \
const {existsSync} = await import(\"node:fs\"); \
let custom = false; \
const seen = {name: \"frontseat-builder\", enforce: \"post\", config(user) { custom = typeof user.builder?.buildApp === \"function\"; }}; \
const config = await resolveConfig({plugins: [seen]}, \"build\", \"production\", \"production\"); \
const builds = (name) => { const build = config.environments[name].build; \
const input = build.rolldownOptions?.input ?? build.rollupOptions?.input; \
return Boolean(build.lib) || typeof build.ssr === \"string\" || input != null \
|| (name === \"client\" && existsSync(resolve(config.root, \"index.html\"))); }; \
const names = config.builder ? Object.keys(config.environments) : [config.build.ssr ? \"ssr\" : \"client\"]; \
const chosen = Boolean(config.builder) && (custom || config.getSortedPlugins(\"buildApp\").length > 0); \
const outputs = {outDirs: [], optionalOutDirs: []}; \
for (const name of names.filter(builds)) { const {outDir, write} = config.environments[name].build; \
const dirs = chosen || write === false ? outputs.optionalOutDirs : outputs.outDirs; dirs.push(resolve(config.root, outDir)); }; \
await (await import(\"node:fs/promises\")).writeFile(process.argv[1], JSON.stringify(outputs));";

/// The configuration files Vite looks for in a package, by every
/// extension it loads one of.
const CONFIGS: [&str; 6] = [
    "vite.config.js",
    "vite.config.mjs",
    "vite.config.ts",
    "vite.config.cjs",
    "vite.config.mts",
    "vite.config.cts",
];

/// Where Vitest's `junit` reporter writes its report of the run,
/// relative to the package: cleared before each run, so only that run's
/// is read.
const REPORT: &str = ".frontseat-vitest.xml";

/// Run Vitest from the package's own installation. Resolve the report
/// against the action's working directory and set the JUnit reporter's
/// own output option, which takes precedence over Vitest's global one.
const RUN_TESTS: &str = r#"import { resolve } from "node:path";
import { startVitest } from "vitest/node";

await startVitest("test", [], {
    watch: false,
    passWithNoTests: true,
    reporters: ["default", ["junit", { outputFile: resolve(process.argv[1]) }]],
});
"#;

/// The actions of a package. One that depends on Vite itself and holds a
/// Vite config or index.html is built by Vite. A package with Vitest
/// installed runs its tests with Vitest and reports them through JUnit.
fn actions(repo: &Repository, root: &str, package: &Package) -> Result<Vec<Action>, Error> {
    let mut actions = Vec::new();
    let mut entries = CONFIGS.to_vec();
    entries.push("index.html");
    if package.depends_on("vite") && !repo.glob(root, &entries)?.is_empty() {
        actions.push(javascript::evaluation(EVALUATED, (RESOLVE, &[]), package));
    }
    if !package.depends_on("vitest") {
        return Ok(actions);
    }
    // CI makes a missing snapshot fail instead of writing it. Vitest
    // exits successfully for an empty suite and reports that it ran none.
    let test =
        Command::new(["node", "--input-type=module", "-e", RUN_TESTS, REPORT]).env("CI", "true");
    actions.push(
        javascript::observed(kinds::TEST, test, package).test_report(ResultSource::file(REPORT)),
    );
    Ok(actions)
}

#[cfg(test)]
mod tests {
    use frontseat_plugin::prelude::*;
    use frontseat_plugin_test::{left, Files, TestHost, TestPlugin};

    fn package(json: &str) -> Files {
        Files::new().with("app/package.json", json)
    }

    fn actions(files: Files) -> Vec<Action> {
        let plugin = TestPlugin::new(crate::served());
        let host = TestHost::new(files);
        let context = plugin.context(Profile::Development).root(ROOT);
        let analysis = plugin.analyze(&host, &context, &["app"]);
        analysis
            .projects()
            .into_iter()
            .flat_map(|project| project.actions)
            .collect()
    }

    /// The root every action runs at, as the host says it.
    const ROOT: &str = "/frontseat/root";

    /// Vitest writes its report from the process's working directory,
    /// which is the package in both ordinary and service-backed actions.
    fn vitest() -> Command {
        Command::new([
            "node",
            "--input-type=module",
            "-e",
            super::RUN_TESTS,
            ".frontseat-vitest.xml",
        ])
        .env("CI", "true")
    }

    const BOTH: &str = r#"{"name":"web","scripts":{"test":"vitest"},"devDependencies":{"vite":"8.4.0","vitest":"5.1.2"}}"#;

    /// A package of Vite and its configuration is evaluated by Vite,
    /// whose resolved configuration says where `vite build` writes; one of
    /// an index.html and no configuration is built into dist/, where Vite
    /// writes it, required; and one of Vitest is tested by Vitest itself
    /// once, in CI; each observed,
    /// given the whole repository and its installation. The controls: a
    /// configuration without Vite of the package's own, Vite without a
    /// configuration, and a vitest script without Vitest give neither.
    #[test]
    fn vite_builds_and_vitest_tests_a_package_observed() {
        let found = actions(package(BOTH).with("app/vite.config.ts", "export default {}"));
        let names: Vec<&str> = found.iter().map(|action| action.name.as_str()).collect();
        assert_eq!(names, ["evaluate", "test"]);
        let evaluate = &found[0];
        assert!(evaluate.as_evaluation().is_some());
        assert_eq!(
            evaluate.command.as_ref().unwrap().arguments[..3],
            ["node", "--input-type=module", "-e"]
        );
        assert!(evaluate.command.as_ref().unwrap().arguments[3].contains("resolveConfig"));
        assert_eq!(
            evaluate.as_evaluation().unwrap().result,
            Some(ResultSource::file(".frontseat-vite.json"))
        );
        assert!(evaluate.inputs.iter().any(|input| matches!(
            input.kind,
            Some(frontseat_plugin::wire::input::Kind::Dependency(_))
        )));
        assert_eq!(found[1].command.as_ref(), Some(&vitest()));
        let page = package(r#"{"name":"web","devDependencies":{"vite":"8.4.0"}}"#).with(
            "app/index.html",
            "<script type=module src=main.js></script>",
        );
        let paged = actions(page);
        assert_eq!(paged.len(), 1, "an index.html and no configuration");
        assert_eq!(
            paged[0].command.as_ref().unwrap().arguments[4..],
            [".frontseat-vite.json"],
            "Vite's own defaults say where it writes"
        );
        let covered = BOTH.replace(r#""test":"vitest""#, r#""test":"vitest --coverage""#);
        assert_eq!(
            actions(package(&covered)).len(),
            1,
            "a vitest command with options"
        );
        assert!(found
            .iter()
            .all(|action| action.inputs.contains(&Input::whole_repository())));
        assert_eq!(
            evaluate.command.as_ref().unwrap().arguments.len(),
            5,
            "no script runs vite build"
        );
        // A build script, whatever it gives Vite, changes nothing.
        for build in [
            "tsc -b && vite build",
            "vite build --mode lib --outDir out --watch",
        ] {
            let built = BOTH.replace(
                r#""test":"vitest""#,
                &format!(r#""test":"vitest","build":"{build}""#),
            );
            let found = actions(package(&built).with("app/vite.config.ts", "export default {}"));
            assert_eq!(
                found[0].command.as_ref().unwrap().arguments,
                evaluate.command.as_ref().unwrap().arguments,
                "{build}"
            );
        }
        assert_eq!(actions(package(BOTH)).len(), 1, "Vitest alone");
        assert_eq!(
            actions(
                package(&BOTH.replace(r#""test":"vitest""#, r#""test":"vitest run""#))
                    .with("app/vite.config.mjs", "")
            )
            .len(),
            2
        );
        assert!(actions(
            package(r#"{"name":"web"}"#).with("app/vite.config.ts", "export default {}")
        )
        .is_empty());
        assert!(actions(package(
            r#"{"name":"web","scripts":{"test":"vitest"},"devDependencies":{"vite":"8.4.0"}}"#
        ))
        .is_empty());
    }

    /// The installation identity comes from the package-manager plugin.
    /// An explicit Yarn marker changes neither native command when the
    /// installer provides a node_modules layout.
    #[test]
    fn a_yarn_package_uses_its_installation_for_the_build_and_test() {
        let yarn = BOTH.replace(
            r#""name":"web""#,
            r#""name":"web","packageManager":"yarn@4.19.0""#,
        );
        let fixture = |manifest| {
            package(manifest)
                .with("app/.yarnrc.yml", "nodeLinker: node-modules")
                .with("app/vite.config.ts", "export default {}")
        };
        let npm = actions(fixture(BOTH));
        let from_yarn = fixture(&yarn);
        assert_eq!(actions(from_yarn.clone()), npm);
        let plan = planned(&TestHost::new(from_yarn), r#"{"outDirs":["/r/app/dist"]}"#);
        assert_eq!(plan.actions[0].name, "compile");
        assert_eq!(
            plan.actions[0].command.as_ref().unwrap().arguments,
            ["node_modules/.bin/vite", "build"]
        );
    }

    /// A package that depends on Vitest directly is a suite, tested by
    /// Vitest itself from its installation, whatever its scripts say:
    /// none, a test script that runs something else, a script of other
    /// scripts, one that names reporters or a report file, or hooks around
    /// it (`pretest`, `posttest`), none of which is run or read. The
    /// control is a package whose test script is `vitest` and that does
    /// not depend on Vitest, which is no suite: what makes one is the
    /// dependency, never the script.
    #[test]
    fn a_suite_is_tested_by_vitest_itself_whatever_its_scripts_say() {
        for scripts in [
            r#""test":"vitest""#,
            r#""lint":"eslint .""#,
            r#""test":"jest""#,
            r#""test":"CI=1 vitest run && eslint .""#,
            r#""test":"npm run test:unit","test:unit":"vitest""#,
            r#""test":"vitest --reporter=junit --outputFile=junit.xml""#,
            r#""pretest":"node setup.js","test":"vitest","posttest":"node finish.js""#,
        ] {
            let found = actions(package(&BOTH.replace(r#""test":"vitest""#, scripts)));
            assert_eq!(found.len(), 1, "{scripts}: {found:?}");
            assert!(
                found[0].refusal.is_none(),
                "{scripts}: {:?}",
                found[0].refusal
            );
            assert_eq!(found[0].command.as_ref(), Some(&vitest()), "{scripts}");
        }
        assert!(actions(package(
            r#"{"name":"web","scripts":{"test":"vitest"},"devDependencies":{"vite":"8.4.0"}}"#
        ))
        .is_empty());
    }

    /// Where the evaluation says Vite writes, beneath the package, is
    /// what the compile its Plan declares leaves, required; a directory
    /// out of the package is refused by name, since what Vite left there
    /// would not be kept; where it says Vite builds nothing (a
    /// configuration of Vitest's alone, no index.html), no compile is
    /// declared; what is no list of directories is refused by name. The
    /// Plan requires the package's installation and provides nothing.
    #[test]
    fn the_compile_leaves_where_vites_configuration_writes() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development).root("/r");
        let host = TestHost::new(package(BOTH).with("app/vite.config.ts", "export default {}"));
        let plan = |content: &str| plugin.plan(&host, &context, "app", &[left("app", content)]);
        let planned = plan(r#"{"outDirs":["/r/app/build","/r/app/dist/server"]}"#).answered();
        let compile = &planned.actions[0];
        assert_eq!(compile.name, "compile");
        let outputs: Vec<(&str, bool)> = compile
            .outputs
            .iter()
            .map(|output| (output.path.as_str(), output.optional))
            .collect();
        assert_eq!(outputs, [("build/", false), ("dist/server/", false)]);
        assert!(
            planned.replaced().is_none(),
            "it keeps what its analysis said"
        );
        let own =
            plan(r#"{"outDirs":[],"optionalOutDirs":["/r/app/dist/client","/r/app/dist/server"]}"#)
                .answered();
        let outputs: Vec<(&str, bool)> = own.actions[0]
            .outputs
            .iter()
            .map(|output| (output.path.as_str(), output.optional))
            .collect();
        assert_eq!(outputs, [("dist/client/", true), ("dist/server/", true)]);
        let nothing = plan(r#"{"outDirs":[]}"#).answered();
        assert!(nothing.actions.is_empty(), "{nothing:?}");
        assert!(nothing.replaced().is_none(), "{nothing:?}");
        plan(r#"{"outDirs":["/r/app/build","/r/elsewhere"]}"#).refused("output-outside-not-served");
        plan("not json").refused("invalid-evaluation");
    }

    /// A package that says no name, as the root of a workspace may, is
    /// planned requiring the installation its analysis required, named
    /// for its directory as what installs it names it, and its compile
    /// is handed that one; never an installation of no name, which
    /// nothing provides.
    #[test]
    fn a_package_of_no_name_is_planned_requiring_the_installation_its_analysis_did() {
        use frontseat_plugin::wire::dependency_input::Selection;
        use frontseat_plugin::wire::input::Kind;
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development).root("/r");
        let nameless = BOTH.replace(r#""name":"web","#, "");
        let host =
            TestHost::new(package(&nameless).with("app/vite.config.ts", "export default {}"));
        let analyzed = plugin.analyze(&host, &context, &["app"]).projects();
        let required = analyzed[0].requires[0].coordinate.clone().unwrap();
        assert_eq!(required.name, "./app");
        let planned = planned(&host, r#"{"outDirs":["/r/app/dist"]}"#);
        assert!(
            planned.replaced().is_none(),
            "it keeps what its analysis said"
        );
        let handed: Vec<_> = planned.actions[0]
            .inputs
            .iter()
            .filter_map(|input| match &input.kind {
                Some(Kind::Dependency(dependency)) => match &dependency.selection {
                    Some(Selection::Coordinate(coordinate)) => Some(coordinate.clone()),
                    _ => None,
                },
                _ => None,
            })
            .collect();
        assert_eq!(handed, [required]);
    }

    /// The plan of the package at `app` of `host`, its evaluation having
    /// left `said`, at the root /r.
    fn planned(host: &TestHost, said: &str) -> frontseat_plugin::PlanResponse {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development).root("/r");
        plugin
            .plan(host, &context, "app", &[left("app", said)])
            .answered()
    }

    /// Whether a configuration's builder chooses what it builds is read
    /// by what the configuration says, through a plugin of the
    /// evaluation's own that reads it last, and the plugins' hooks: never
    /// by how a function prints.
    #[test]
    fn a_builder_of_its_own_is_seen_as_the_configuration_says_it() {
        let program = super::RESOLVE;
        assert!(program.contains(r#"typeof user.builder?.buildApp === "function""#));
        assert!(program.contains(r#"enforce: "post""#));
        assert!(!program.contains("String("));
    }

    /// Whether Vitest ran tests is what its own JUnit report says, which
    /// the test asks of it (its `junit` reporter, beside the one that
    /// prints) into a file cleared before the run and resolved from the
    /// action's working directory. The report marks an empty suite idle.
    /// The JUnit report holds no coverage, which the JSON one would. The
    /// control is a report of tests that ran; a report of another format
    /// is not read as one.
    #[test]
    fn whether_tests_ran_is_what_vitests_report_says() {
        let test = actions(package(BOTH)).remove(0);
        assert_eq!(
            test.as_test().and_then(|test| test.report.as_ref()),
            Some(&frontseat_plugin::TestReport {
                source: Some(ResultSource::file(".frontseat-vitest.xml")),
                no_tests_exit_code: 0,
            })
        );
        assert_eq!(test.command, Some(vitest()));
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        let ran = |report: &str| plugin.test_result(&context, "app", "test", 0, report.as_bytes());
        let none = r#"<testsuites name="vitest tests" tests="0" failures="0" errors="0" time="0"></testsuites>"#;
        assert_eq!(
            ran(none).answered().test,
            Some(TestResult {
                executed: 0,
                complete: true
            })
        );
        let three = r#"<testsuites><testsuite name="src/a.test.ts" tests="3"><testcase name="a"/><testcase name="b"/><testcase name="c"/></testsuite></testsuites>"#;
        assert_eq!(ran(three).answered().test.unwrap().executed, 3);
        ran(r#"{"numFailedTests":0,"numPassedTests":3,"testResults":[]}"#)
            .refused("report-not-read");
    }
    #[test]
    fn production_ships_the_bundle_and_not_the_installation() {
        let plugin = TestPlugin::new(crate::served());
        let host = TestHost::new(Files::new().with("app/package.json", BOTH));
        let context = plugin.context(Profile::Production).root("/r");
        let plan = plugin
            .plan(
                &host,
                &context,
                "app",
                &[left("app", r#"{"outDirs":["/r/app/dist"]}"#)],
            )
            .answered();
        let archive = plan.actions.iter().find(|a| a.is_package()).unwrap();
        assert_eq!(archive.inputs, [Input::output("compile")]);
        assert_eq!(archive.outputs, [Output::required("app-vite.tar")]);
    }
}
