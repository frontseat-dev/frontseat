use frontseat_plugin::javascript::{self, Package, Runner};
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

/// The evaluation's program: tsdown's own build, given what the build
/// script's arguments set of where it writes (its second argument, as
/// the CLI gives its flags, where it is given any), stopped once each configuration is resolved
/// and before anything is cleaned, bundled or run: a plugin of its own
/// says where each resolved configuration writes, and stands its hooks
/// in for the configuration's, which only a build runs.
const RESOLVE: &str = "const {build} = await import(\"tsdown\"); \
const stop = new Error(\"frontseat: resolved\"); \
const outDirs = []; \
const plugin = {name: \"frontseat-resolved\", tsdownConfigResolved(config) { outDirs.push(config.outDir); config.hooks = {\"build:prepare\": () => { throw stop; }}; }}; \
try { await build({...JSON.parse(process.argv[2] ?? \"{}\"), logLevel: \"silent\", plugins: [plugin]}); } \
catch (error) { if (error !== stop) throw error; } \
await (await import(\"node:fs/promises\")).writeFile(process.argv[1], JSON.stringify({outDirs}));";

/// What the shell that npm runs a script with reads otherwise than as
/// words of one command: a build script that holds one runs more than
/// tsdown.
const SHELL: [char; 15] = [
    '|', '&', ';', '<', '>', '(', ')', '$', '`', '\\', '"', '\'', '\n', '#', '~',
];

const HELP: &str = "Write the build script as one tsdown command, its output directory and configuration as -d, --out-dir, -c or --config, and the rest in tsdown's configuration.";

fn not_served(what: &str, manifest: &str, message: &str) -> Error {
    Error::not_served(what, message).at(manifest).help(HELP)
}

/// A package whose configuration tsdown evaluated is compiled as its
/// build script runs tsdown, as npm runs it, or by `tsdown` where it has
/// none, where the evaluation says tsdown writes, required.
fn plan(
    repo: &Repository,
    root: &str,
    package: &Package,
    evaluations: &[frontseat_plugin::Evaluation],
) -> Result<frontseat_plugin::Plan, Error> {
    let manifest = join(root, "package.json");
    let compile = if script(package).is_some() {
        Command::new(package.script(&manifest, "build", &[])?)
    } else {
        javascript::exec("tsdown", Vec::<String>::new())
    };
    javascript::planned(repo, root, (package, "tsdown"), evaluations, compile)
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

/// The package's build script, where it runs tsdown.
fn script(package: &Package) -> Option<&str> {
    package
        .scripts
        .get("build")
        .map(String::as_str)
        .filter(|script| script.split_whitespace().next() == Some("tsdown"))
}

/// What the build script's arguments set of where tsdown writes and of
/// the configuration it reads, as the CLI gives them to its build: the
/// output directory (`-d`, `--out-dir`) and the configuration file (`-c`,
/// `--config`, `--no-config`), each as `--name value` or `--name=value`,
/// written as a JSON object. One that watches, and one that chooses other
/// configurations or writes elsewhere (a workspace, a filter, Vite's
/// configuration, an executable), are refused by name.
fn inline(manifest: &str, script: &str) -> Result<String, Error> {
    let mut set: Vec<(&str, String)> = Vec::new();
    let mut words = script.split_whitespace().skip(1);
    while let Some(word) = words.next() {
        let (name, given) = match word.split_once('=') {
            Some((name, value)) => (name, Some(value)),
            None => (word, None),
        };
        let key = match name {
            "-d" | "--out-dir" | "--outDir" => "outDir",
            "-c" | "--config" => "config",
            "--no-config" => {
                set.retain(|(key, _)| *key != "config");
                set.push(("config", "false".into()));
                continue;
            }
            "-w" | "--watch" => {
                return Err(not_served(
                    "watch",
                    manifest,
                    "a build that watches never ends",
                ))
            }
            "-W" | "--workspace" | "-F" | "--filter" | "--from-vite" | "--fromVite" | "--exe" => {
                return Err(not_served(
                    "build-arguments",
                    manifest,
                    "the build script chooses what tsdown builds otherwise than its configuration",
                ))
            }
            _ => continue,
        };
        let Some(value) = given.or_else(|| words.next()) else {
            return Err(not_served(
                "build-arguments",
                manifest,
                "the build script names no value after an option that takes one",
            ));
        };
        set.retain(|(written, _)| *written != key);
        set.push((key, string(value)));
    }
    let fields: Vec<String> = set
        .iter()
        .map(|(key, value)| format!("\"{key}\":{value}"))
        .collect();
    Ok(format!("{{{}}}", fields.join(",")))
}

/// A word of the build script as a JSON string. It holds no quote and no
/// backslash, which the shell reads otherwise than as a word's
/// (`SHELL`); anything else below a space is escaped.
fn string(word: &str) -> String {
    let escaped: String = word
        .chars()
        .map(|c| match c {
            c if u32::from(c) < 0x20 => format!("\\u{:04x}", u32::from(c)),
            c => c.to_string(),
        })
        .collect();
    format!("\"{escaped}\"")
}

/// A package that depends on tsdown itself and holds a tsdown
/// configuration file, or whose build script runs tsdown, is a project,
/// which tsdown evaluates, loading its configuration with what the build
/// script's arguments set to say where it writes, and whose compile, as
/// its Plan says (`plan`), runs that script, or tsdown, as the package's
/// installation holds it. The configuration is a program, which may read
/// and load anything: each is given the whole repository and the
/// installation, and kept by what it was seen to read.
fn actions(repo: &Repository, root: &str, package: &Package) -> Result<Vec<Action>, Error> {
    let manifest = join(root, "package.json");
    let arguments = match script(package) {
        Some(script) => {
            if script.contains(SHELL) {
                return Err(not_served(
                    "build-script",
                    &manifest,
                    "the build script is more than one tsdown command",
                ));
            }
            package.unhooked(&manifest, "build", HELP)?;
            Some(inline(&manifest, script)?).filter(|set| set != "{}")
        }
        None if repo.glob(root, &CONFIGS)?.is_empty() => return Ok(Vec::new()),
        None => None,
    };
    let arguments: Vec<String> = arguments.into_iter().collect();
    Ok(vec![javascript::evaluation(
        EVALUATED,
        (RESOLVE, &arguments),
        package,
    )])
}

#[cfg(test)]
mod tests {
    use frontseat_plugin::prelude::*;
    use frontseat_plugin_test::{Answer, Files, TestHost, TestPlugin};

    const PACKAGE: &str = r#"{"name":"web","devDependencies":{"tsdown":"0.23.7"}}"#;

    fn scripted(build: &str) -> Files {
        Files::new().with(
            "app/package.json",
            format!(r#"{{"name":"web","scripts":{{"build":"{build}"}},"devDependencies":{{"tsdown":"0.23.7"}}}}"#),
        )
    }

    fn analyzed(files: &Files) -> Answer<frontseat_plugin::wire::AnalyzeResponse> {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        plugin.analyze(&TestHost::new(files.clone()), &context, &["app"])
    }

    /// What the plugin plans of the package of `files`, its evaluation
    /// having said tsdown writes into each of `out_dirs`, at the root /r.
    fn planned(files: Files, out_dirs: &str) -> Answer<frontseat_plugin::wire::PlanResponse> {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development).root("/r");
        let said = format!(r#"{{"outDirs":{out_dirs}}}"#).into_bytes();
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

    /// A package that depends on tsdown and holds its configuration, of
    /// any extension tsdown loads, is evaluated by tsdown, observed, given
    /// the whole repository and its own installation, and its Plan
    /// compiles it with tsdown where the evaluation said tsdown writes,
    /// required; the controls: one with no configuration file and no build
    /// script of tsdown's, one with a file of another name, and one with no
    /// tsdown of its own, are no project.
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
            assert_eq!(evaluate.outputs[0].path, ".frontseat-tsdown.json");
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
        assert!(compile.observed);
        assert_eq!(
            (
                compile.outputs[0].path.as_str(),
                compile.outputs[0].optional
            ),
            ("lib/", false)
        );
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

    /// A package whose build script runs tsdown is compiled by that
    /// script, as npm runs it, whatever its arguments, and its evaluation
    /// is given what they set of where tsdown writes and which
    /// configuration it reads, by either spelling; the controls: a
    /// package whose only script of tsdown's watches (`dev`) is no project,
    /// and one whose arguments say nothing of either is evaluated as it is.
    #[test]
    fn a_build_script_of_tsdown_is_compiled_as_it_runs_and_evaluated_with_its_arguments() {
        for (script, inline) in [
            (
                "tsdown src/cli.ts -d lib --format cjs",
                r#"{"outDir":"lib"}"#,
            ),
            ("tsdown --out-dir=out --minify", r#"{"outDir":"out"}"#),
            ("tsdown -c tsdown.lib.ts", r#"{"config":"tsdown.lib.ts"}"#),
            ("tsdown --no-config src/a.ts", r#"{"config":false}"#),
            ("tsdown --minify", ""),
        ] {
            let found = analyzed(&scripted(script)).projects();
            let arguments = &found[0].actions[0].command.as_ref().unwrap().arguments;
            assert_eq!(arguments[5..].join(""), inline, "{script}");
            let planned = planned(scripted(script), r#"["/r/app/dist"]"#).answered();
            assert_eq!(
                planned.actions[0].command.as_ref().unwrap().arguments,
                ["npm", "run", "build", "--"],
                "{script}"
            );
        }
        let watching = Files::new().with(
            "app/package.json",
            r#"{"name":"web","scripts":{"dev":"tsdown --watch"},"devDependencies":{"tsdown":"0.23.7"}}"#,
        );
        assert!(analyzed(&watching).projects().is_empty());
    }

    /// A build script that is more than one tsdown command, one beside a
    /// hook npm runs around it, one that watches, one that builds what its
    /// configuration does not say, and one that names no value where an
    /// option takes one, are refused by name; the control is the same
    /// command alone.
    #[test]
    fn what_a_build_script_does_beside_tsdown_is_refused_by_name() {
        analyzed(&scripted("tsdown -d lib")).answered();
        for (script, reason) in [
            ("tsdown -d lib && cp x y", "build-script-not-served"),
            ("tsdown -d $OUT", "build-script-not-served"),
            ("tsdown --watch", "watch-not-served"),
            ("tsdown -w", "watch-not-served"),
            ("tsdown --workspace", "build-arguments-not-served"),
            ("tsdown --from-vite", "build-arguments-not-served"),
            ("tsdown -d", "build-arguments-not-served"),
        ] {
            analyzed(&scripted(script)).refused(reason);
        }
        let hooked = scripted("tsdown").with(
            "app/package.json",
            r#"{"name":"web","scripts":{"build":"tsdown","prebuild":"rm -rf dist"},"devDependencies":{"tsdown":"0.23.7"}}"#,
        );
        analyzed(&hooked).refused("build-hooks-not-served");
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
}
