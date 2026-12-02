use frontseat_plugin::javascript::script;
use frontseat_plugin::javascript::{self, Package, Runner};
use frontseat_plugin::kinds;
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::join;

/// The plugin: a package built by `vite build` and tested by Vitest.
pub(crate) const VITE: Runner = Runner {
    name: "vite",
    tool: "Vite",
    kind: "vite-project",
    uses: &["vite", "vitest"],
    actions,
    plan: Some(plan),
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
/// (`optionalOutDirs`). An environment builds where it names a library,
/// a server entry or the input of its bundle, or, the client, where the
/// package's root holds an `index.html`, as Vite finds what it builds;
/// where none does, `vite build` fails, and nothing is built: a package
/// whose configuration only tests (`test`) is no build's, unless a script
/// of the package runs `vite build` (its second argument, `declared`),
/// whose build fails as that script's does.
const RESOLVE: &str = "const {resolveConfig} = await import(\"vite\"); \
const {resolve} = await import(\"node:path\"); \
const {existsSync} = await import(\"node:fs\"); \
const declared = process.argv[2] === \"declared\"; \
const config = await resolveConfig({}, \"build\", \"production\"); \
const builds = (name) => { const build = config.environments[name].build; \
const input = build.rolldownOptions?.input ?? build.rollupOptions?.input; \
return Boolean(build.lib) || typeof build.ssr === \"string\" || input != null \
|| (name === \"client\" && existsSync(resolve(config.root, \"index.html\"))); }; \
const names = config.builder ? Object.keys(config.environments) : [config.build.ssr ? \"ssr\" : \"client\"]; \
const chosen = Boolean(config.builder) && (config.getSortedPlugins(\"buildApp\").length > 0 || String(config.builder.buildApp) !== \"async () => {}\"); \
const outDirs = names.filter((name) => declared || builds(name)).map((name) => resolve(config.root, config.environments[name].build.outDir)); \
await (await import(\"node:fs/promises\")).writeFile(process.argv[1], \
JSON.stringify(chosen ? {outDirs: [], optionalOutDirs: outDirs} : {outDirs}));";

/// A package whose configuration Vite evaluated is compiled by `vite
/// build` where the evaluation says Vite writes, required, and not at all
/// where it says Vite builds nothing.
fn plan(
    repo: &Repository,
    root: &str,
    package: &Package,
    evaluations: &[frontseat_plugin::Evaluation],
) -> Result<frontseat_plugin::Plan, Error> {
    let build = javascript::exec("vite", ["build"]);
    javascript::planned(repo, root, (package, "Vite"), evaluations, build)
}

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

/// Where `vite build` writes where its configuration says nothing else.
const DIST: &str = "dist/";

/// What the shell that npm runs a script with reads otherwise than as
/// words of one command: a test script that holds one runs more than
/// Vitest.
const SHELL: [char; 7] = ['|', '&', ';', '<', '>', '`', '\n'];

const HELP: &str = "Write scripts.test as one vitest command, and keep what runs around it in Vitest's setup files.";

/// Whether a script of the package runs `vite build`, through what
/// commonly runs it (`npx vite build`), among the commands it runs one
/// after another (`tsc -b && vite build`); or, a script that is not read
/// as such commands, names it.
fn builds(package: &Package) -> bool {
    package
        .scripts
        .values()
        .any(|text| match script::commands(text) {
            Ok(commands) => commands.iter().any(|run| {
                run.program == "vite" && run.arguments.first().map(String::as_str) == Some("build")
            }),
            Err(_) => text.contains("vite build"),
        })
}

/// A package that depends on Vite itself and holds a Vite configuration
/// file is evaluated, Vite loading its configuration to say where it
/// writes, and built by `vite build` as its Plan says (`plan`); one with
/// an `index.html` and no configuration is built by `vite build` into
/// `dist/`, where Vite writes it; one that depends on
/// Vitest itself and whose test script is a vitest command is tested by
/// that script, as npm runs it, once and in CI. Each runs what the package's installation holds. A Vite
/// configuration is a program, which may read and load anything, and Vite
/// and Vitest read what it leads them to: each action is given the whole
/// repository and the installation, and kept by what it was seen to read.
fn actions(repo: &Repository, root: &str, package: &Package) -> Result<Vec<Action>, Error> {
    let mut actions = Vec::new();
    let mut entries = CONFIGS.to_vec();
    entries.push("index.html");
    let found = if package.depends_on("vite") {
        repo.glob(root, &entries)?
    } else {
        Vec::new()
    };
    if found.iter().any(|file| !file.ends_with("index.html")) {
        let declared: Vec<String> = builds(package)
            .then(|| "declared".into())
            .into_iter()
            .collect();
        actions.push(javascript::evaluation(
            EVALUATED,
            (RESOLVE, &declared),
            package,
        ));
    } else if !found.is_empty() {
        let build = javascript::exec("vite", ["build"]);
        actions.push(javascript::compile(
            build,
            package,
            &[Output::required(DIST)],
        ));
    }
    let script = package
        .scripts
        .get("test")
        .map(String::as_str)
        .unwrap_or_default();
    if package.depends_on("vitest") && script.split_whitespace().next() == Some("vitest") {
        let manifest = join(root, "package.json");
        if script.contains(SHELL) {
            return Err(Error::not_served(
                "test-script",
                "the test script runs more than one vitest command",
            )
            .at(&manifest)
            .help(HELP));
        }
        package.unhooked(&manifest, "test", HELP)?;
        // Vitest writes a snapshot that is not there, and passes, unless
        // it is told it runs in CI, where it fails as Jest's --ci does.
        let test = Command::new(package.script(&manifest, "test", &["--run"])?).env("CI", "true");
        actions.push(javascript::observed(kinds::TEST, test, package).test());
    }
    Ok(actions)
}

#[cfg(test)]
mod tests {
    use frontseat_plugin::prelude::*;
    use frontseat_plugin_test::{Files, TestHost, TestPlugin};

    fn package(json: &str) -> Files {
        Files::new().with("app/package.json", json)
    }

    fn actions(files: Files) -> Vec<Action> {
        let plugin = TestPlugin::new(crate::served());
        let host = TestHost::new(files);
        let analysis = plugin.analyze(&host, &plugin.context(Profile::Development), &["app"]);
        analysis
            .projects()
            .into_iter()
            .flat_map(|project| project.actions)
            .collect()
    }

    const BOTH: &str = r#"{"name":"web","scripts":{"test":"vitest"},"devDependencies":{"vite":"8.4.0","vitest":"5.1.2"}}"#;

    /// A package of Vite and its configuration is evaluated by Vite,
    /// whose resolved configuration says where `vite build` writes; one of
    /// an index.html and no configuration is built into dist/, where Vite
    /// writes it, required; and one of Vitest whose test script is a
    /// vitest command is tested by that script once, in CI; each observed,
    /// given the whole repository and its installation. The controls: a
    /// configuration without Vite of the package's own, Vite without a
    /// configuration, and a test script that is not Vitest give neither.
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
        assert_eq!(evaluate.outputs[0].path, ".frontseat-vite.json");
        assert!(evaluate.inputs.iter().any(|input| matches!(
            input.kind,
            Some(frontseat_plugin::wire::input::Kind::Dependency(_))
        )));
        assert_eq!(
            found[1].command.as_ref().unwrap().arguments,
            ["npm", "run", "test", "--", "--run"]
        );
        let page = package(r#"{"name":"web","devDependencies":{"vite":"8.4.0"}}"#).with(
            "app/index.html",
            "<script type=module src=main.js></script>",
        );
        let paged = actions(page);
        assert_eq!(paged.len(), 1, "an index.html and no configuration");
        assert_eq!(
            paged[0].command.as_ref().unwrap().arguments,
            ["npm", "exec", "--offline", "--", "vite", "build"]
        );
        assert_eq!(
            (
                paged[0].outputs[0].path.as_str(),
                paged[0].outputs[0].optional
            ),
            ("dist/", false)
        );
        let covered = BOTH.replace(r#""test":"vitest""#, r#""test":"vitest --coverage""#);
        assert_eq!(
            actions(package(&covered)).len(),
            1,
            "a vitest command with options"
        );
        assert!(found.iter().all(|action| action.observed));
        assert_eq!(
            evaluate.command.as_ref().unwrap().arguments.len(),
            5,
            "no script runs vite build"
        );
        for build in ["tsc -b && vite build", "npx vite build --mode production"] {
            let built = BOTH.replace(
                r#""test":"vitest""#,
                &format!(r#""test":"vitest","build":"{build}""#),
            );
            let found = actions(package(&built).with("app/vite.config.ts", "export default {}"));
            assert_eq!(
                found[0].command.as_ref().unwrap().arguments[5..],
                ["declared"],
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
            &BOTH.replace(r#""test":"vitest""#, r#""test":"jest""#)
        ))
        .is_empty());
    }

    /// A hook npm runs around the test script, and a test script that
    /// runs more than Vitest, are refused by name; the control is the
    /// script alone.
    #[test]
    fn a_hook_around_vitest_is_refused_by_name() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        let hooked = BOTH.replace(
            r#""test":"vitest""#,
            r#""test":"vitest","pretest":"node x.js""#,
        );
        plugin
            .analyze(&TestHost::new(package(&hooked)), &context, &["app"])
            .refused("test-hooks-not-served");
        let more = BOTH.replace(r#""test":"vitest""#, r#""test":"vitest && node report.js""#);
        plugin
            .analyze(&TestHost::new(package(&more)), &context, &["app"])
            .refused("test-script-not-served");
        plugin
            .analyze(&TestHost::new(package(BOTH)), &context, &["app"])
            .answered();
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
        let evaluated = |content: &str| frontseat_plugin::Evaluation {
            root: "app".into(),
            action: "evaluate".into(),
            sha256: String::new(),
            size: content.len() as u64,
            content: content.as_bytes().to_vec(),
        };
        let plan = |content: &str| plugin.plan(&host, &context, "app", &[evaluated(content)]);
        let planned = plan(r#"{"outDirs":["/r/app/build","/r/app/dist/server"]}"#).answered();
        let compile = &planned.actions[0];
        assert_eq!(compile.name, "compile");
        let outputs: Vec<(&str, bool)> = compile
            .outputs
            .iter()
            .map(|output| (output.path.as_str(), output.optional))
            .collect();
        assert_eq!(outputs, [("build/", false), ("dist/server/", false)]);
        assert_eq!(planned.requires.len(), 1);
        assert!(planned.provides.is_empty());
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
        assert_eq!(nothing.requires.len(), 1);
        plan(r#"{"outDirs":["/r/app/build","/r/elsewhere"]}"#).refused("output-outside-not-served");
        plan("not json").refused("invalid-evaluation");
    }
}
