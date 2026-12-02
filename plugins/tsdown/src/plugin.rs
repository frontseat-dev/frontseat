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

const HELP: &str = "Write the build script as one tsdown command, with no shell operator or expansion, and what tsdown builds in its configuration or by tsdown's options.";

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
    let compile = if package.build_command(&manifest, "tsdown", HELP)?.is_some() {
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

/// The options of tsdown's command line that are booleans to cac, which
/// parses it (`tsdown/src/cli.ts`, 0.23.7): as cac gives mri the first of
/// an option's names, the shortest, camel-cased, so that a name of more
/// than one word (`--fail-on-warn`) is none of them.
const BOOLEANS: [&str; 16] = [
    "clean",
    "minify",
    "devtools",
    "failOnWarn",
    "write",
    "treeshake",
    "sourcemap",
    "shims",
    "dts",
    "publint",
    "attw",
    "unused",
    "report",
    "unbundle",
    "exe",
    "exports",
];

/// The short names of tsdown's options, and the long name each is.
const SHORT: [(&str, &str); 7] = [
    ("c", "config"),
    ("l", "logLevel"),
    ("f", "format"),
    ("d", "outDir"),
    ("w", "watch"),
    ("W", "workspace"),
    ("F", "filter"),
];

/// The options of tsdown's command line that take a value
/// (`-d, --out-dir <dir>`), which cac fails the command of where it is
/// given none.
const VALUED: [&str; 16] = [
    "config",
    "configLoader",
    "format",
    "deps",
    "target",
    "logLevel",
    "outDir",
    "ignoreWatch",
    "env",
    "envFile",
    "envPrefix",
    "onSuccess",
    "copy",
    "tsconfig",
    "root",
    "concurrency",
];

/// What an option of tsdown's command line is given, as cac gives it.
#[derive(Debug, Clone)]
enum Value {
    Bool(bool),
    Number(String),
    Text(String),
    List(Vec<Value>),
    Object(Vec<(String, Value)>),
}

impl Value {
    /// The value a word of the command gives an option, as mri reads it:
    /// a number where JavaScript reads it as a finite one.
    fn of(word: &str) -> Self {
        match word.trim().parse::<f64>() {
            Ok(number) if number.is_finite() && !word.trim().is_empty() => {
                Self::Number(format!("{number}"))
            }
            _ => Self::Text(word.to_string()),
        }
    }

    fn truthy(&self) -> bool {
        !matches!(self, Self::Bool(false))
    }

    fn json(&self, out: &mut String) {
        match self {
            Self::Bool(value) => out.push_str(if *value { "true" } else { "false" }),
            Self::Number(number) => out.push_str(number),
            Self::Text(text) => string(text, out),
            Self::List(values) => {
                out.push('[');
                for (i, value) in values.iter().enumerate() {
                    if i > 0 {
                        out.push(',');
                    }
                    value.json(out);
                }
                out.push(']');
            }
            Self::Object(fields) => {
                out.push('{');
                for (i, (key, value)) in fields.iter().enumerate() {
                    if i > 0 {
                        out.push(',');
                    }
                    string(key, out);
                    out.push(':');
                    value.json(out);
                }
                out.push('}');
            }
        }
    }
}

/// A word as a JSON string.
fn string(word: &str, out: &mut String) {
    out.push('"');
    for c in word.chars() {
        match c {
            '"' => out.push_str("\\\""),
            '\\' => out.push_str("\\\\"),
            c if u32::from(c) < 0x20 => out.push_str(&format!("\\u{:04x}", u32::from(c))),
            c => out.push(c),
        }
    }
    out.push('"');
}

/// A name as cac camel-cases it (`out-dir` is `outDir`), and as tsdown
/// camel-cases what follows a dot, but beneath the options whose keys
/// are the user's (`--env.API_URL`).
fn camel(name: &str) -> String {
    // As `/([a-z])-([a-z])/g` replaces: from the left, each match after
    // the one before it.
    let chars: Vec<char> = name.chars().collect();
    let mut out = String::with_capacity(name.len());
    let mut i = 0;
    while i < chars.len() {
        let joined = chars[i].is_ascii_lowercase()
            && chars.get(i + 1) == Some(&'-')
            && chars.get(i + 2).is_some_and(char::is_ascii_lowercase);
        if joined {
            out.push(chars[i]);
            out.push(chars[i + 2].to_ascii_uppercase());
            i += 3;
        } else {
            out.push(chars[i]);
            i += 1;
        }
    }
    out
}

/// Sets `value` at the dotted `path` of `fields`, as cac sets a dotted
/// option, where it names no key JavaScript reads otherwise: a value set
/// again becomes a list, as mri makes one.
fn set(fields: &mut Vec<(String, Value)>, path: &[String], value: Value) {
    let Some((key, rest)) = path.split_first() else {
        return;
    };
    if ["__proto__", "constructor", "prototype"].contains(&key.as_str()) {
        return;
    }
    let at = fields.iter().position(|(written, _)| written == key);
    if rest.is_empty() {
        match at {
            Some(at) => {
                let old = std::mem::replace(&mut fields[at].1, Value::Bool(false));
                fields[at].1 = match old {
                    Value::List(mut values) => {
                        values.push(value);
                        Value::List(values)
                    }
                    old => Value::List(vec![old, value]),
                };
            }
            None => fields.push((key.clone(), value)),
        }
        return;
    }
    let at = match at {
        Some(at) if matches!(fields[at].1, Value::Object(_)) => at,
        Some(at) => {
            fields[at].1 = Value::Object(Vec::new());
            at
        }
        None => {
            fields.push((key.clone(), Value::Object(Vec::new())));
            fields.len() - 1
        }
    };
    if let Value::Object(inner) = &mut fields[at].1 {
        set(inner, rest, value);
    }
}

/// What tsdown's command line gives its build of the words after
/// `tsdown` (`tsdown/src/cli.ts`): the options as cac parses them, with
/// tsdown's own (`BOOLEANS`, `SHORT`), camel-cased and nested as tsdown
/// does, and the words that are no option's as its entries, written as a
/// JSON object. One that watches is refused by name, and so are one that
/// builds what nothing of the package keeps (a workspace's packages, an
/// executable) and an option that takes a value given none, which cac
/// fails the command of.
fn inline(manifest: &str, arguments: &[String]) -> Result<String, Error> {
    let mut fields: Vec<(String, Value)> = Vec::new();
    let mut entries = Vec::new();
    let mut words = arguments.iter().peekable();
    while let Some(word) = words.next() {
        if word == "--" {
            break;
        }
        let dashes = word.chars().take_while(|c| *c == '-').count();
        if dashes == 0 {
            entries.push(Value::Text(word.clone()));
            continue;
        }
        let written = &word[dashes..];
        if let Some(negated) = written.strip_prefix("no-") {
            set(&mut fields, &path(negated), Value::Bool(false));
            continue;
        }
        let (name, given) = match written.split_once('=') {
            Some((name, value)) if !value.is_empty() => (name, Some(value.to_string())),
            Some((name, _)) => (name, None),
            None => (written, None),
        };
        let value = given.or_else(|| words.next_if(|next| !next.starts_with('-')).cloned());
        let names: Vec<String> = if dashes == 2 {
            vec![name.to_string()]
        } else {
            name.chars().map(String::from).collect()
        };
        for (i, flag) in names.iter().enumerate() {
            let given = if i + 1 < names.len() {
                None
            } else {
                value.clone()
            };
            let long = SHORT
                .iter()
                .find_map(|(short, long)| (short == flag).then_some(*long));
            let boolean = BOOLEANS.contains(&flag.as_str())
                || long.is_some_and(|long| BOOLEANS.contains(&long));
            let value = match given {
                None => Value::Bool(true),
                Some(given) if boolean => match given.as_str() {
                    "true" => Value::Bool(true),
                    "false" => Value::Bool(false),
                    _ => {
                        entries.push(Value::Text(given));
                        Value::Bool(true)
                    }
                },
                Some(given) => Value::of(&given),
            };
            let path = path(long.unwrap_or(flag));
            set(&mut fields, &path, value);
        }
    }
    for (key, value) in &fields {
        if key == "watch" && value.truthy() {
            return Err(javascript::not_served(
                "watch",
                manifest,
                "a build that watches never ends",
                HELP,
            ));
        }
        if ["workspace", "exe"].contains(&key.as_str()) && value.truthy() {
            return Err(javascript::not_served(
                "build-arguments",
                manifest,
                "the build script has tsdown build what no output of the package keeps: a workspace's packages, or an executable",
                HELP,
            ));
        }
        if VALUED.contains(&key.as_str()) && matches!(value, Value::Bool(true)) {
            return Err(javascript::not_served(
                "build-arguments",
                manifest,
                "the build script names no value after an option of tsdown's that takes one",
                HELP,
            ));
        }
    }
    if !entries.is_empty() {
        set(&mut fields, &["entry".to_string()], Value::List(entries));
    }
    if fields.is_empty() {
        return Ok(String::new());
    }
    let mut out = String::new();
    Value::Object(fields).json(&mut out);
    Ok(out)
}

/// The keys of a dotted option's name, as cac and tsdown camel-case them:
/// the first, and the rest but beneath an option whose keys are the
/// user's (`env`, `define`, `alias`, `loader`, `entry`).
fn path(name: &str) -> Vec<String> {
    let mut keys = name.split('.');
    let first = camel(keys.next().unwrap_or_default());
    let verbatim = ["alias", "define", "entry", "env", "loader"].contains(&first.as_str());
    std::iter::once(first)
        .chain(keys.map(|key| {
            if verbatim {
                key.to_string()
            } else {
                camel(key)
            }
        }))
        .collect()
}

/// A package that depends on tsdown itself and holds a tsdown
/// configuration file, or whose build script runs tsdown, is a project,
/// which tsdown evaluates, loading its configuration with what the build
/// script gives tsdown's build (`inline`), in the environment it sets,
/// to say where it writes, and whose compile, as its Plan says (`plan`),
/// runs that script, or tsdown, as the package's installation holds it.
/// The configuration is a program, which may read and load anything:
/// each is given the whole repository and the installation, and kept by
/// what it was seen to read.
fn actions(repo: &Repository, root: &str, package: &Package) -> Result<Vec<Action>, Error> {
    let manifest = join(root, "package.json");
    let (arguments, environment) = match package.build_command(&manifest, "tsdown", HELP)? {
        Some(run) => (inline(&manifest, &run.arguments)?, run.environment),
        None if repo.glob(root, &CONFIGS)?.is_empty() => return Ok(Vec::new()),
        None => (String::new(), Vec::new()),
    };
    let arguments: Vec<String> = Some(arguments)
        .filter(|set| !set.is_empty())
        .into_iter()
        .collect();
    let mut evaluation = javascript::evaluation(EVALUATED, (RESOLVE, &arguments), package);
    if let Some(command) = evaluation.command.take() {
        evaluation.command = Some(
            environment
                .into_iter()
                .fold(command, |command, (name, value)| command.env(name, value)),
        );
    }
    Ok(vec![evaluation])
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

    /// A package whose build script runs tsdown, through what commonly
    /// wraps it, is compiled by that script, as npm runs it, whatever its
    /// arguments, and its evaluation is given what tsdown's command line
    /// gives its build of them, as the CLI parses them (cac, with
    /// tsdown's options): each option camel-cased, by its long name, a
    /// dotted one nested, `--no-` one false, a number a number, a boolean
    /// option followed by no value, and the words that are no option's as
    /// its entries, quoted or not; and the environment the script sets;
    /// the controls: a package whose only script of tsdown's watches
    /// (`dev`) is no project, and one whose script names no argument is
    /// evaluated as it is.
    #[test]
    fn a_build_script_of_tsdown_is_compiled_as_it_runs_and_evaluated_with_its_arguments() {
        for (script, inline) in [
            (
                "tsdown src/cli.ts -d lib --format cjs",
                r#"{"outDir":"lib","format":"cjs","entry":["src/cli.ts"]}"#,
            ),
            (
                "tsdown --out-dir=out --minify",
                r#"{"outDir":"out","minify":true}"#,
            ),
            ("tsdown -c tsdown.lib.ts", r#"{"config":"tsdown.lib.ts"}"#),
            (
                "tsdown --no-config src/a.ts",
                r#"{"config":false,"entry":["src/a.ts"]}"#,
            ),
            (
                "tsdown --minify src/a.ts src/b.ts",
                r#"{"minify":true,"entry":["src/a.ts","src/b.ts"]}"#,
            ),
            (
                "tsdown 'src/*.ts' --cwd sub --config-loader unrun",
                r#"{"cwd":"sub","configLoader":"unrun","entry":["src/*.ts"]}"#,
            ),
            (
                "tsdown --env.API_URL x --deps.never-bundle react --concurrency 4 --sourcemap=false",
                r#"{"env":{"API_URL":"x"},"deps":{"neverBundle":"react"},"concurrency":4,"sourcemap":false}"#,
            ),
            (
                r#"npx tsdown --entry \"src/a b.ts\" --from-vite"#,
                r#"{"entry":"src/a b.ts","fromVite":true}"#,
            ),
            ("tsdown", ""),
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
        let assigned = analyzed(&scripted("cross-env NODE_ENV=production tsdown")).projects();
        let command = assigned[0].actions[0].command.as_ref().unwrap();
        assert_eq!(
            command.environment.get("NODE_ENV").map(String::as_str),
            Some("production")
        );
        let watching = Files::new().with(
            "app/package.json",
            r#"{"name":"web","scripts":{"dev":"tsdown --watch"},"devDependencies":{"tsdown":"0.23.7"}}"#,
        );
        assert!(analyzed(&watching).projects().is_empty());
    }

    /// A build script that is more than one tsdown command, one beside a
    /// hook npm runs around it, one that watches, one that builds what no
    /// output of the package keeps (a workspace's packages, an
    /// executable), and one that names no value where an option takes
    /// one, are refused by name; the control is the same command alone.
    #[test]
    fn what_a_build_script_does_beside_tsdown_is_refused_by_name() {
        analyzed(&scripted("tsdown -d lib")).answered();
        for (script, reason) in [
            ("tsdown -d lib && cp x y", "build-script-not-served"),
            ("rimraf dist && tsdown", "build-script-not-served"),
            ("tsdown -d $OUT", "build-script-not-served"),
            ("tsdown --watch", "watch-not-served"),
            ("tsdown -w", "watch-not-served"),
            ("tsdown --watch src", "watch-not-served"),
            ("tsdown --workspace", "build-arguments-not-served"),
            ("tsdown -W packages", "build-arguments-not-served"),
            ("tsdown --exe", "build-arguments-not-served"),
            ("tsdown -d", "build-arguments-not-served"),
            (
                "tsdown --config-loader --minify",
                "build-arguments-not-served",
            ),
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
