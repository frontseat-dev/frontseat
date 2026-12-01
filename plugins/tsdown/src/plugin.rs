use frontseat_plugin::javascript::{self, Package, Runner};
use frontseat_plugin::prelude::*;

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

/// The evaluation's program: tsdown's own build, writing nothing, which
/// resolves each configuration as `tsdown` does and says where each
/// writes before it bundles (`build:prepare`).
const RESOLVE: &str = "const {build} = await import(\"tsdown\"); \
const outDirs = []; \
await build({write: false, logLevel: \"silent\", hooks: {\"build:prepare\": (context) => { outDirs.push(context.options.outDir); }}}); \
await (await import(\"node:fs/promises\")).writeFile(process.argv[1], JSON.stringify({outDirs}));";

/// A package whose configuration tsdown evaluated is compiled by
/// `tsdown` where the evaluation says it writes, required.
fn plan(
    repo: &Repository,
    root: &str,
    package: &Package,
    evaluations: &[frontseat_plugin::Evaluation],
) -> Result<frontseat_plugin::Plan, Error> {
    let tsdown = javascript::exec("tsdown", Vec::<String>::new());
    javascript::planned(repo, root, package, evaluations, tsdown)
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
/// configuration file, or runs tsdown by a script, is a project, which
/// tsdown evaluates, loading its configuration to say where it writes,
/// and whose compile, as its Plan says (`plan`), runs tsdown as the
/// package's installation holds it. The configuration is a program, which
/// may read and load anything: each is given the whole repository and the
/// installation, and kept by what it was seen to read.
fn actions(repo: &Repository, root: &str, package: &Package) -> Result<Vec<Action>, Error> {
    let scripted = package
        .scripts
        .values()
        .any(|script| script.split_whitespace().next() == Some("tsdown"));
    if !scripted && repo.glob(root, &CONFIGS)?.is_empty() {
        return Ok(Vec::new());
    }
    Ok(vec![javascript::evaluation(EVALUATED, RESOLVE, package)])
}

#[cfg(test)]
mod tests {
    use frontseat_plugin::prelude::*;
    use frontseat_plugin_test::{Files, TestHost, TestPlugin};

    const PACKAGE: &str = r#"{"name":"web","devDependencies":{"tsdown":"0.23.7"}}"#;

    /// A package that depends on tsdown and holds its configuration, of
    /// any extension tsdown loads, is evaluated by tsdown, observed, given
    /// the whole repository and its own installation, and its Plan
    /// compiles it with tsdown where the evaluation said tsdown writes,
    /// required; and so is one whose script runs tsdown; the
    /// controls: one with no configuration file and no such script,
    /// one with a file of another name, and one with no tsdown of its own,
    /// are no project.
    #[test]
    fn a_package_with_a_tsdown_configuration_is_compiled_by_tsdown_observed() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        let projects = |files: Files| {
            plugin
                .analyze(&TestHost::new(files), &context, &["app"])
                .projects()
        };
        for config in [
            "tsdown.config.ts",
            "tsdown.config.mjs",
            "tsdown.config.json",
        ] {
            let found = projects(
                Files::new()
                    .with("app/package.json", PACKAGE)
                    .with(&format!("app/{config}"), "export default {}"),
            );
            let evaluate = &found[0].actions[0];
            assert_eq!(found[0].kind, "tsdown-package", "{config}");
            assert!(evaluate.as_evaluation().is_some());
            assert!(evaluate.command.as_ref().unwrap().arguments[3].contains("build:prepare"));
            assert_eq!(evaluate.outputs[0].path, ".frontseat-tsdown.json");
        }
        let host = TestHost::new(
            Files::new()
                .with("app/package.json", PACKAGE)
                .with("app/tsdown.config.ts", "export default {}"),
        );
        let said = br#"{"outDirs":["/r/app/lib"]}"#;
        let planned = plugin
            .plan(
                &host,
                &context.clone().root("/r"),
                "app",
                &[frontseat_plugin::Evaluation {
                    root: "app".into(),
                    action: "evaluate".into(),
                    sha256: String::new(),
                    size: said.len() as u64,
                    content: said.to_vec(),
                }],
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
        let scripted = Files::new().with(
            "app/package.json",
            r#"{"name":"web","scripts":{"build":"tsdown --minify"},"devDependencies":{"tsdown":"0.23.7"}}"#,
        );
        assert_eq!(projects(scripted).len(), 1, "a build script of tsdown");
        for files in [
            Files::new().with("app/package.json", PACKAGE),
            Files::new()
                .with("app/package.json", PACKAGE)
                .with("app/tsdown.ts", "export default {}"),
            Files::new()
                .with("app/package.json", r#"{"name":"web"}"#)
                .with("app/tsdown.config.ts", "export default {}"),
        ] {
            assert!(projects(files).is_empty());
        }
    }
}
