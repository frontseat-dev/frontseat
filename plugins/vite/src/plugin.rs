use frontseat_plugin::javascript::{self, Build, Package, Runner};
use frontseat_plugin::kinds;
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::join;

use crate::cli;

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
/// (`optionalOutDirs`): a `buildApp` of the configuration's, or one a
/// plugin's `config` sets, is seen as a plugin of the evaluation's own
/// reads the configuration last, before Vite gives the builder its
/// default. An environment builds where it names a library, a server
/// entry or the input of its bundle, or, the client, where the package's
/// root holds an `index.html`, as Vite finds what it builds; where none
/// does, `vite build` fails, and nothing is built: a package whose
/// configuration only tests (`test`) is no build's, unless the package's
/// build runs Vite (its second argument, `declared`), whose build fails
/// as that build does. The mode the build gives `vite build`, its third
/// argument, is the mode the configuration is resolved in, as `vite
/// build --mode` resolves it, read as cac's mri reads it: a number where
/// `+word` is one (`0123` is 123); `production` where none is given.
const RESOLVE: &str = "const {resolveConfig} = await import(\"vite\"); \
const {resolve} = await import(\"node:path\"); \
const {existsSync} = await import(\"node:fs\"); \
const declared = process.argv[2] === \"declared\"; \
const given = process.argv[3]; const mode = given !== undefined && Number.isFinite(+given) ? +given : given; \
let custom = false; \
const seen = {name: \"frontseat-builder\", enforce: \"post\", config(user) { custom = typeof user.builder?.buildApp === \"function\"; }}; \
const config = await resolveConfig({plugins: [seen], mode}, \"build\", \"production\", \"production\"); \
const builds = (name) => { const build = config.environments[name].build; \
const input = build.rolldownOptions?.input ?? build.rollupOptions?.input; \
return Boolean(build.lib) || typeof build.ssr === \"string\" || input != null \
|| (name === \"client\" && existsSync(resolve(config.root, \"index.html\"))); }; \
const names = config.builder ? Object.keys(config.environments) : [config.build.ssr ? \"ssr\" : \"client\"]; \
const chosen = Boolean(config.builder) && (custom || config.getSortedPlugins(\"buildApp\").length > 0); \
const outDirs = names.filter((name) => declared || builds(name)).map((name) => resolve(config.root, config.environments[name].build.outDir)); \
await (await import(\"node:fs/promises\")).writeFile(process.argv[1], \
JSON.stringify(chosen ? {outDirs: [], optionalOutDirs: outDirs} : {outDirs}));";

const BUILD_HELP: &str = "Say in Vite's configuration what Vite builds and where, and leave it to the build script to run vite build: an option that changes what it writes, other than --outDir, is not read.";

/// The option of `vite build` that says where it writes, which is read
/// from the build.
const OUT_DIR: [&str; 1] = ["--outDir"];

/// The build of a package whose build runs Vite, as Analyze and Plan read
/// it, with the mode it gives `vite build`, if any, each command that
/// runs Vite read as Vite's command line reads it (`cli`): refused by name
/// where one watches or serves (the dev server, `vite` alone or `vite
/// dev`, and `vite preview`, which never end), gives Vite `--`, after
/// which its command line reads nothing, a root, help, an option that
/// changes what it writes as no path says (`UNREAD`) or one Vite reads by
/// a name the build's other readers do not (`--out-dir`), several modes,
/// a mode the shell expands, or a server entry (`--ssr`) and no
/// `--outDir`, since where that writes is not what the configuration
/// says. A mode it gives is handed to the evaluation, which resolves the
/// configuration in it, as `vite build` does.
fn vite_build(
    repo: &Repository,
    root: &str,
    package: &Package,
) -> Result<Option<(Build, Option<String>)>, Error> {
    let manifest = &join(root, "package.json");
    let Some(build) = Build::of(repo, root, package)?.filter(|build| build.runs("vite")) else {
        return Ok(None);
    };
    let unread = |option: &str| javascript::unread_option(manifest, ("Vite", option), BUILD_HELP);
    // An option the build's readers know by another name (`--outDir`),
    // as Vite reads it by this one.
    if let Some((written, _)) = build
        .given("vite")
        .into_iter()
        .flatten()
        .filter_map(|word| word.strip_prefix("--"))
        .map(|word| word.split_once('=').map_or(word, |(name, _)| name))
        .map(|name| (name, cli::camelcase(name)))
        .find(|(name, camel)| {
            *name != camel && KNOWN.contains(&camel.split('.').next().unwrap_or_default())
        })
    {
        return Err(unread(&format!("--{written}")));
    }
    let mut modes = Vec::new();
    let mut ssr = false;
    for words in build.given("vite") {
        let options = match cli::read(words) {
            None => return Err(unread("--")),
            Some(cli::Vite::Serves) => return Err(never_ends(manifest)),
            Some(cli::Vite::Other) => continue,
            Some(cli::Vite::Prints(option)) => return Err(unread(option)),
            Some(cli::Vite::Build { args, options }) => {
                // A root of the package's own directory is the root Vite
                // builds where none is named.
                if let Some(root) = args.iter().find(|root| !matches!(**root, "." | "./")) {
                    return Err(unread(root));
                }
                options
            }
        };
        let mut mode = None;
        for (name, given) in &options {
            match (name.as_str(), given) {
                ("w" | "watch", cli::Given::Flag(true)) => return Err(never_ends(manifest)),
                ("c" | "config", _) => return Err(unread("--config")),
                ("app", cli::Given::Flag(true)) => return Err(unread("--app")),
                ("m" | "mode", cli::Given::Word(word))
                    if mode.is_none() && !word.contains('$') && !word.starts_with('~') =>
                {
                    mode = Some(*word);
                }
                ("m" | "mode", _) => return Err(unread("--mode")),
                ("ssr", cli::Given::Flag(true) | cli::Given::Word(_)) => ssr = true,
                _ => {}
            }
        }
        modes.push(mode);
    }
    // A vite build that names no mode builds in production.
    let mut built: Vec<&str> = modes
        .iter()
        .map(|mode| mode.unwrap_or("production"))
        .collect();
    built.sort_unstable();
    built.dedup();
    if built.len() > 1 {
        return Err(unread("--mode"));
    }
    if ssr && build.values("vite", &OUT_DIR, false).is_empty() {
        return Err(unread("--ssr"));
    }
    // The mode a build named, where one did: production is Vite's own.
    let mode = modes.into_iter().flatten().next().map(str::to_string);
    Ok(Some((build, mode)))
}

/// The options of `vite build` the build's other readers read by their
/// names as written: where it writes, and what this reads itself.
const KNOWN: [&str; 6] = ["outDir", "mode", "config", "app", "ssr", "watch"];

/// The refusal of a build that watches or serves, which never ends.
fn never_ends(manifest: &str) -> Error {
    javascript::not_served(
        "watch",
        manifest,
        "a build that watches, or serves, never ends",
        BUILD_HELP,
    )
}

/// The compile of a package whose build runs Vite: that build, as npm
/// runs it; else `vite build`.
fn compiled(manifest: &str, package: &Package, build: Option<&Build>) -> Result<Command, Error> {
    Ok(match build {
        Some(_) => Command::new(package.script(manifest, "build", &[])?),
        None => javascript::exec("vite", ["build"]),
    })
}

/// A package whose configuration Vite evaluated is compiled by its
/// build, where the build runs Vite, else by `vite build`, leaving where
/// the evaluation says Vite writes, and where the build's `--outDir` says,
/// required; and not at all where neither says Vite writes anything.
fn plan(
    repo: &Repository,
    root: &str,
    package: &Package,
    evaluations: &[frontseat_plugin::Evaluation],
) -> Result<frontseat_plugin::Plan, Error> {
    let build = vite_build(repo, root, package)?.map(|(build, _)| build);
    javascript::planned_by(
        repo,
        root,
        (package, ("vite", "Vite"), build.as_ref(), &OUT_DIR),
        evaluations,
        javascript::exec("vite", ["build"]),
    )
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

/// The actions of a package. One that depends on Vite itself and holds a
/// Vite configuration file is evaluated, Vite loading its configuration
/// to say where it writes, and compiled by its build, where the build runs
/// Vite, else by `vite build`, as its Plan says (`plan`). One with an
/// `index.html` and no configuration is compiled so into `dist/`, where
/// Vite writes it, or where its build's `--outDir` says. One whose build
/// runs Vite and that holds neither has its compile refused by name, as
/// has one whose build gives Vite what is not read. One that depends on
/// Vitest itself is a suite: tested by its test script, as npm runs it,
/// once and in CI, where that script is one vitest command, and its test
/// alone refused by name where it is any other, or none. Each runs what the package's
/// installation holds. A Vite configuration is a program, which may read
/// and load anything, and Vite and Vitest read what it leads them to:
/// each action is given the whole repository and the installation, and
/// kept by what it was seen to read.
fn actions(repo: &Repository, root: &str, package: &Package) -> Result<Vec<Action>, Error> {
    let mut actions = Vec::new();
    let mut entries = CONFIGS.to_vec();
    entries.push("index.html");
    let found = if package.depends_on("vite") {
        repo.glob(root, &entries)?
    } else {
        Vec::new()
    };
    let manifest = join(root, "package.json");
    // A build that runs Vite is read whatever files are there. What of it
    // is not served refuses the compile alone, and the package's tests are
    // run; anything else that fails (a manifest that cannot be read)
    // fails the analysis.
    let refuse = |why: Error| {
        Action::refused(
            kinds::COMPILE,
            ActionKind::Build(Default::default()),
            VITE.name,
            why,
        )
    };
    let mut refused = None;
    let build = if package.depends_on("vite") {
        match vite_build(repo, root, package) {
            Ok(build) => build,
            Err(why) if why.code == Code::Unimplemented => {
                refused = Some(why);
                None
            }
            Err(failed) => return Err(failed),
        }
    } else {
        None
    };
    // Where the package holds neither a configuration nor an index.html,
    // Vite builds nothing in its directory: the build runs it elsewhere
    // (`cd site && vite build`), which is not read.
    if refused.is_none() && found.is_empty() && build.is_some() {
        refused = Some(javascript::not_served(
            "build-arguments",
            &manifest,
            "the build script runs Vite, and the package holds neither a Vite configuration nor an index.html: what Vite builds, and where, is what only running the build says",
            BUILD_HELP,
        ));
    }
    if let Some(why) = refused {
        actions.push(refuse(why));
    } else if found.iter().any(|file| !file.ends_with("index.html")) {
        // Whether the build runs Vite, and the mode it gives it.
        let declared: Vec<String> = match &build {
            Some((_, mode)) => ["declared".to_string()]
                .into_iter()
                .chain(mode.clone())
                .collect(),
            None => Vec::new(),
        };
        actions.push(javascript::evaluation(
            EVALUATED,
            (RESOLVE, &declared),
            package,
        ));
    } else if !found.is_empty() {
        // An index.html and no configuration: compiled into dist/, where
        // Vite writes it.
        let build = build.map(|(build, _)| build);
        let given = build
            .as_ref()
            .map(|build| build.paths(("vite", &OUT_DIR, false), (&manifest, "Vite")))
            .transpose()?
            .unwrap_or_default();
        let written = javascript::moved(
            root,
            (&manifest, "Vite"),
            &given,
            vec![Output::required(DIST)],
        )?;
        let command = compiled(&manifest, package, build.as_ref())?;
        actions.push(javascript::compile(command, package, &written));
    }
    if !package.depends_on("vitest") {
        return Ok(actions);
    }
    // A package that depends on Vitest is a suite. Its test is run where
    // its test script is a vitest command, one alone; any other, or none,
    // refuses the test alone: a build that asks for no test of the
    // package runs.
    let runs = package.scripts.get("test").is_some_and(|script| {
        script.split_whitespace().next() == Some("vitest") && !script.contains(SHELL)
    });
    if runs {
        package.unhooked(&manifest, "test", HELP)?;
        // Vitest writes a snapshot that is not there, and passes, unless
        // it is told it runs in CI, where it fails as Jest's --ci does.
        let test = Command::new(package.script(&manifest, "test", &["--run"])?).env("CI", "true");
        actions.push(javascript::observed(kinds::TEST, test, package).test());
    } else {
        actions.push(Action::refused(
            kinds::TEST,
            ActionKind::Test(Default::default()),
            VITE.name,
            Error::not_served(
                "test-script",
                "scripts.test is not one vitest command: a test script that is anything else, or none, is not run yet",
            )
            .at(&manifest)
            .help(HELP),
        ));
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
        assert!(found
            .iter()
            .all(|action| action.inputs.contains(&Input::whole_repository())));
        assert_eq!(
            evaluate.command.as_ref().unwrap().arguments.len(),
            5,
            "no script runs vite build"
        );
        for (build, given) in [
            ("tsc -b && vite build", &["declared"][..]),
            (
                "npx vite build --mode production",
                &["declared", "production"][..],
            ),
        ] {
            let built = BOTH.replace(
                r#""test":"vitest""#,
                &format!(r#""test":"vitest","build":"{build}""#),
            );
            let found = actions(package(&built).with("app/vite.config.ts", "export default {}"));
            assert_eq!(
                found[0].command.as_ref().unwrap().arguments[5..],
                *given,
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

    /// A hook npm runs around the test script is refused by name; the
    /// control is the script alone.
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
        plugin
            .analyze(&TestHost::new(package(BOTH)), &context, &["app"])
            .answered();
    }

    /// A package that depends on Vitest directly is a suite, and its test
    /// is run where its test script is a vitest command the plugin runs.
    /// Any other test script (`CI=1 vitest`, a script of other scripts,
    /// Vitest and more) or none refuses the test alone, by name, and
    /// nothing else: the analysis is answered, so a build that asks for
    /// no test of it runs. The control is the script `vitest run`, whose
    /// test is a command.
    #[test]
    fn a_suite_whose_test_script_is_not_vitest_has_its_test_refused_alone() {
        let test = |json: String| {
            let found = actions(package(&json));
            assert_eq!(found.len(), 1, "{json}: {found:?}");
            found.into_iter().next().unwrap()
        };
        let control = test(BOTH.replace(r#""test":"vitest""#, r#""test":"vitest run""#));
        assert!(control.refusal.is_none() && control.command.is_some());
        for script in [
            r#""test":"CI=1 vitest""#,
            r#""test":"npm run test:unit","test:unit":"vitest""#,
            r#""test":"vitest run && eslint .""#,
            r#""test:unit":"vitest""#,
            r#""test":"jest""#,
        ] {
            let refused = test(BOTH.replace(r#""test":"vitest""#, script));
            let refusal = Error::from_status(refused.refusal.clone().expect("the test is refused"));
            assert_eq!(
                (refusal.reason.as_str(), refusal.path.as_str()),
                ("test-script-not-served", "app/package.json"),
                "{script}"
            );
            assert_eq!(refused.name, "test");
            assert!(
                refused.command.is_none()
                    && refused.inputs.is_empty()
                    && refused.outputs.is_empty()
                    && refused.tools.is_empty()
            );
            assert!(matches!(refused.kind, Some(ActionKind::Test(_))));
        }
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
        let replaced = planned.replaced().unwrap();
        assert_eq!(replaced.requires.len(), 1);
        assert!(replaced.provides.is_empty());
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
        assert_eq!(nothing.replaced().unwrap().requires.len(), 1);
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
        assert_eq!(
            planned.replaced().unwrap().requires[0].coordinate.as_ref(),
            Some(&required)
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
        let evaluation = frontseat_plugin::Evaluation {
            root: "app".into(),
            action: "evaluate".into(),
            sha256: String::new(),
            size: said.len() as u64,
            content: said.as_bytes().to_vec(),
        };
        plugin.plan(host, &context, "app", &[evaluation]).answered()
    }

    /// What the plan of the package of `files` compiles: its command's
    /// arguments, and each output with whether it is optional, its
    /// evaluation having left `said`, at the root /r.
    fn compiled(files: Files, said: &str) -> (Vec<String>, Vec<(String, bool)>) {
        let planned = planned(&TestHost::new(files), said);
        let compile = &planned.actions[0];
        (
            compile.command.as_ref().unwrap().arguments.clone(),
            compile
                .outputs
                .iter()
                .map(|output| (output.path.clone(), output.optional))
                .collect(),
        )
    }

    fn built(scripts: &str) -> Files {
        package(&format!(
            r#"{{"name":"web","scripts":{{{scripts}}},"devDependencies":{{"vite":"8.4.0"}}}}"#
        ))
        .with("app/vite.config.ts", "export default {}")
    }

    /// The refusal of the compile of a package whose build script is
    /// `build`, which is refused alone, for `reason`.
    fn compile_refused(build: &str, reason: &str) -> Error {
        let actions: Vec<Action> = analyze(build)
            .projects()
            .into_iter()
            .flat_map(|project| project.actions)
            .collect();
        assert_eq!(actions.len(), 1, "{build}: {actions:?}");
        assert_eq!(actions[0].name, "compile");
        assert!(matches!(actions[0].kind, Some(ActionKind::Build(_))));
        let refused =
            Error::from_status(actions[0].refusal.clone().expect("the compile is refused"));
        assert_eq!(refused.reason, reason, "{build}: {refused:?}");
        refused
    }

    /// The analysis of a package whose build script is `build`.
    fn analyze(build: &str) -> frontseat_plugin_test::Answer<frontseat_plugin::AnalyzeResponse> {
        let plugin = TestPlugin::new(crate::served());
        plugin.analyze(
            &TestHost::new(built(&format!(r#""build":"{build}""#))),
            &plugin.context(Profile::Development),
            &["app"],
        )
    }

    /// A package whose build runs Vite, however its build script runs it
    /// beside other commands (tsc's check before it, a script it runs by
    /// name), is compiled by that build as npm runs it, once, leaving
    /// where the evaluation says Vite writes, required; where the build
    /// gives `--outDir`, each it names is required and what the
    /// configuration says optional beside it, a directory beneath another
    /// kept by that one; the control: a package whose build does not run
    /// Vite is compiled by `vite build`.
    #[test]
    fn a_build_that_runs_vite_is_compiled_as_npm_runs_it() {
        let said = r#"{"outDirs":["/r/app/dist"]}"#;
        let npm = ["npm", "run", "build", "--"].map(String::from).to_vec();
        for build in [
            r#""build":"tsc -b && vite build""#,
            r#""build":"npm run build:app","build:app":"vite build""#,
        ] {
            assert_eq!(
                compiled(built(build), said),
                (npm.clone(), vec![("dist/".to_string(), false)]),
                "{build}"
            );
        }
        assert_eq!(
            compiled(built(r#""build":"vite build --outDir out""#), said).1,
            [("dist/".to_string(), true), ("out/".to_string(), false)]
        );
        let ssr = r#""build":"npm run build:client && npm run build:server","build:client":"vite build --outDir dist/client","build:server":"vite build --ssr src/entry-server.js --outDir dist/server""#;
        assert_eq!(
            compiled(built(ssr), said),
            (npm.clone(), vec![("dist/".to_string(), false)])
        );
        assert_eq!(
            compiled(built(r#""build":"tsc -b""#), said).0,
            ["npm", "exec", "--offline", "--", "vite", "build"]
        );
        let page = package(
            r#"{"name":"web","scripts":{"build":"vite build --outDir www"},"devDependencies":{"vite":"8.4.0"}}"#,
        )
        .with("app/index.html", "<script type=module src=main.js></script>");
        let paged = actions(page);
        assert_eq!(paged[0].command.as_ref().unwrap().arguments, npm);
        let outputs: Vec<(&str, bool)> = paged[0]
            .outputs
            .iter()
            .map(|output| (output.path.as_str(), output.optional))
            .collect();
        assert_eq!(outputs, [("dist/", true), ("www/", false)]);
    }

    /// A build that watches, or gives Vite an option that changes what it
    /// writes as no path says (another mode, configuration or every
    /// environment), or builds a server entry where no `--outDir` says
    /// where, is refused by name; the control is the same build without
    /// it, and a server entry beside an `--outDir`.
    #[test]
    fn what_a_build_gives_vite_that_cannot_be_followed_is_refused_by_name() {
        analyze("vite build --minify false --sourcemap --mode production").answered();
        analyze("vite build --ssr src/a.js --outDir dist/server").answered();
        for (build, reason) in [
            ("vite build --watch", "watch-not-served"),
            ("vite build -w", "watch-not-served"),
            ("vite", "watch-not-served"),
            ("vite --port 3000", "watch-not-served"),
            ("vite dev", "watch-not-served"),
            ("vite preview", "watch-not-served"),
            ("vite build && vite preview", "watch-not-served"),
            (
                "vite build --mode staging && vite build -m test",
                "build-arguments-not-served",
            ),
            ("vite build -c vite.lib.ts", "build-arguments-not-served"),
            (
                "vite build --config=vite.lib.ts",
                "build-arguments-not-served",
            ),
            ("vite build --app", "build-arguments-not-served"),
            ("vite build --ssr src/a.js", "build-arguments-not-served"),
        ] {
            compile_refused(build, reason);
        }
    }

    /// A package of Vite whose build runs Vite and that holds neither a
    /// configuration Vite finds of itself nor an `index.html` has its
    /// compile refused by name, and nothing declared of where Vite
    /// writes: Vite builds nothing in the package's own directory, so
    /// the build runs it elsewhere (`cd site && vite build`) or with what
    /// it gives it (`--config`). The package's tests are run. The
    /// controls: the same build beside an `index.html` is compiled into
    /// `dist/`, and a build that does not run Vite, or a package that
    /// does not depend on Vite, is given nothing.
    #[test]
    fn a_build_that_runs_vite_where_vite_finds_nothing_has_its_compile_refused() {
        let plugin = TestPlugin::new(crate::served());
        let bare = |build: &str, dependencies: &str| {
            package(&format!(
                r#"{{"name":"lib","scripts":{{"build":"{build}"}},"devDependencies":{{{dependencies}}}}}"#
            ))
        };
        const VITE: &str = r#""vite":"8.4.0""#;
        let refused = |files: Files| {
            plugin
                .analyze(
                    &TestHost::new(files),
                    &plugin.context(Profile::Development),
                    &["app"],
                )
                .projects()
                .into_iter()
                .flat_map(|project| project.actions)
                .map(|action| {
                    (
                        action.name,
                        action.refusal.map(|r| Error::from_status(r).reason),
                    )
                })
                .collect::<Vec<_>>()
        };
        assert_eq!(
            refused(bare("vite build --config config/library.ts", VITE)),
            [(
                "compile".to_string(),
                Some("build-arguments-not-served".to_string())
            )]
        );
        // Beside a Vitest test, the compile alone is refused, and the
        // test is run.
        let tested = package(
            r#"{"name":"lib","scripts":{"build":"vite build --config config/library.ts","test":"vitest"},"devDependencies":{"vite":"8.4.0","vitest":"5.1.2"}}"#,
        );
        assert_eq!(
            refused(tested),
            [
                (
                    "compile".to_string(),
                    Some("build-arguments-not-served".to_string())
                ),
                ("test".to_string(), None)
            ]
        );
        for build in ["vite build", "cd site && vite build"] {
            assert_eq!(
                refused(bare(build, VITE)),
                [(
                    "compile".to_string(),
                    Some("build-arguments-not-served".to_string())
                )],
                "{build}"
            );
        }
        let compiled = actions(bare("vite build", VITE).with("app/index.html", "<html></html>"));
        assert_eq!(compiled.len(), 1, "{compiled:?}");
        assert_eq!(
            compiled[0].command.as_ref().unwrap().arguments,
            ["npm", "run", "build", "--"]
        );
        assert_eq!(
            (
                compiled[0].outputs[0].path.as_str(),
                compiled[0].outputs[0].optional
            ),
            ("dist/", false)
        );
        assert!(actions(bare("tsc -b", VITE)).is_empty());
        assert!(actions(bare(
            "vite build --config config/library.ts",
            r#""rollup":"4.0.0""#
        ))
        .is_empty());
        // What fails that is no refusal fails the analysis: a manifest
        // above the package, read for which Yarn runs a script, that
        // cannot be read; the control is one that can.
        let yarn = |above: &str| {
            package(r#"{"name":"lib","scripts":{"build":"yarn run lib","lib":"vite build"},"devDependencies":{"vite":"8.4.0"}}"#)
                .with("package.json", above)
        };
        plugin
            .analyze(
                &TestHost::new(yarn("{")),
                &plugin.context(Profile::Development),
                &["app"],
            )
            .refused("invalid-json");
        let compiled = actions(yarn("{}").with("app/index.html", "<html></html>"));
        assert!(
            compiled.len() == 1 && compiled[0].refusal.is_none(),
            "{compiled:?}"
        );
    }

    /// The mode the build gives `vite build` is the mode the evaluation
    /// resolves the configuration in, as `vite build --mode` does; the
    /// control: a build that gives none hands none, and production is
    /// Vite's own.
    #[test]
    fn the_mode_the_build_gives_vite_is_the_evaluations() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        for (build, handed) in [
            ("vite build --mode staging", vec!["declared", "staging"]),
            ("vite build -m=staging", vec!["declared", "staging"]),
            ("vite build", vec!["declared"]),
            ("vite --mode staging build", vec!["declared", "staging"]),
            ("npx vite build", vec!["declared"]),
            (
                "vite --clearScreen false build -dm=lib --no-watch",
                vec!["declared", "lib"],
            ),
            (
                "vite build && vite build --mode production",
                vec!["declared", "production"],
            ),
        ] {
            let found = plugin
                .analyze(
                    &TestHost::new(
                        built(&format!(r#""build":"{build}""#))
                            .with("app/vite.config.ts", "export default {}"),
                    ),
                    &context,
                    &["app"],
                )
                .projects();
            let evaluate = found[0]
                .actions
                .iter()
                .find(|action| action.name == "evaluate")
                .expect("an evaluation");
            assert_eq!(
                evaluate.command.as_ref().unwrap().arguments[5..],
                handed,
                "{build}"
            );
        }
    }

    /// What another command of the build gives another tool is no option
    /// of Vite's: tsc's module (`-m`), gzip's `-c` and a watch of
    /// another tool's.
    #[test]
    fn what_another_command_gives_another_tool_is_not_vites() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        for build in [
            "tsc -m commonjs && vite build",
            "vite build && gzip -c dist/a.js",
            "tsc -w & vite build",
        ] {
            plugin
                .analyze(
                    &TestHost::new(built(&format!(r#""build":"{build}""#))),
                    &context,
                    &["app"],
                )
                .answered();
        }
    }

    /// A command of Vite's is the first word that is no option nor an
    /// option's value, as Vite's command line reads it: a global option
    /// before it (`vite --mode lib build`, `vite -l info build`) builds,
    /// and a `vite build` that gives no mode builds in production, so two
    /// builds of two modes are refused by name. The controls: a global
    /// option before no command serves, and one that names another
    /// configuration is refused as that.
    #[test]
    fn a_command_of_vites_is_read_past_the_options_before_it() {
        for build in [
            "vite --mode lib build",
            "vite -l info build",
            "vite --debug=vite build",
            "vite --clearScreen false build",
            "vite --clearScreen build",
            "vite --emptyOutDir build",
            "vite --bypassLock build",
            "vite build --no-watch",
            "npx vite build --outDir out",
        ] {
            analyze(build).answered();
        }
        for (build, reason) in [
            (
                "vite build && vite build --mode lib",
                "build-arguments-not-served",
            ),
            (
                "vite build --mode lib && vite build",
                "build-arguments-not-served",
            ),
            ("vite -c vite.lib.ts build", "build-arguments-not-served"),
            ("vite --mode lib", "watch-not-served"),
            ("vite -l info", "watch-not-served"),
            ("vite --debug build", "watch-not-served"),
            // Options cac reads with build's take the next word where
            // build does not declare them: the dev server runs.
            ("vite --force build", "watch-not-served"),
            ("vite --bypass-lock build", "watch-not-served"),
            ("vite --cors build", "watch-not-served"),
            ("vite --strictPort build", "watch-not-served"),
            ("vite --experimentalBundle build", "watch-not-served"),
            ("vite -w build", "watch-not-served"),
            ("vite build -wm lib", "watch-not-served"),
            // cac takes `--` and what follows out: `vite -- build` serves,
            // and npm's `--` cannot be told from it.
            ("vite -- build", "build-arguments-not-served"),
            ("npm exec vite -- build", "build-arguments-not-served"),
            (
                "npm exec vite -- --mode lib build",
                "build-arguments-not-served",
            ),
            (
                "npx vite -- build --outDir out",
                "build-arguments-not-served",
            ),
            // A root, help, a mode the shell expands or given twice, and
            // an option Vite reads by a name the build's readers do not.
            ("vite build sub", "build-arguments-not-served"),
            ("vite build --help", "build-arguments-not-served"),
            ("vite build --mode $MODE", "build-arguments-not-served"),
            ("vite build -m a --mode b", "build-arguments-not-served"),
            ("vite build --mode", "build-arguments-not-served"),
            ("vite build --out-dir lib", "build-arguments-not-served"),
            ("vite build -dc vite.lib.ts", "build-arguments-not-served"),
        ] {
            compile_refused(build, reason);
        }
    }

    /// A root that is the package's own directory (`.`, `./`) is the
    /// root Vite builds where none is named, and is built; a mode is
    /// handed to the evaluation as written, which reads it as cac's mri
    /// does, a number where `+word` is one (`-m 0123` is 123), so that
    /// the configuration is resolved in the mode the build gives Vite;
    /// help, or the version, which cac prints in place of running a
    /// command, is refused by what it is. The control: a root elsewhere,
    /// refused.
    #[test]
    fn a_root_of_the_package_itself_is_built_and_what_cac_reads_otherwise_is_refused() {
        for build in ["vite build .", "vite build ./", "vite -v build"] {
            analyze(build).answered();
        }
        for mode in ["v1", "2024", "0", "0123", "1e3", "0x10", ".5", "1e21"] {
            let projects = analyze(&format!("vite build -m {mode}")).projects();
            let evaluate = &projects[0].actions[0];
            assert_eq!(
                evaluate
                    .command
                    .as_ref()
                    .unwrap()
                    .arguments
                    .last()
                    .map(String::as_str),
                Some(mode),
                "handed as written"
            );
        }
        assert!(super::RESOLVE.contains(
            "const given = process.argv[3]; const mode = given !== undefined && Number.isFinite(+given) ? +given : given;"
        ));
        for (build, option) in [
            ("vite build sub", "sub"),
            ("vite build ..", ".."),
            ("vite build --mode=", "--mode"),
            ("vite --help=x build", "--help"),
            ("vite build -h", "--help"),
            ("vite --version=x build", "--version"),
        ] {
            let refused = compile_refused(build, "build-arguments-not-served");
            assert!(
                refused.message.contains(&format!("gives Vite {option},")),
                "{build}: {}",
                refused.message
            );
        }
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
}
