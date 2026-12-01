use frontseat_plugin::javascript::{self, Package, Runner};
use frontseat_plugin::kinds;
use frontseat_plugin::prelude::*;

/// The plugin: a package bundled as tsdown bundles it.
pub(crate) const TSDOWN: Runner = Runner {
    name: "tsdown",
    tool: "tsdown",
    kind: "tsdown-package",
    uses: &["tsdown"],
    actions,
};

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

/// Where tsdown writes where its configuration says nothing else.
const DIST: &str = "dist/";

/// A package that depends on tsdown itself and holds a tsdown
/// configuration file, or runs tsdown by a script, is a project, whose compile runs tsdown as the
/// package's installation holds it. The configuration is a program, which
/// may read and load anything: the compile is given the whole repository
/// and the installation, and kept by what it was seen to read. What it
/// leaves is tsdown's own directory, `dist/`.
fn actions(repo: &Repository, root: &str, package: &Package) -> Result<Vec<Action>, Error> {
    let scripted = package
        .scripts
        .values()
        .any(|script| script.split_whitespace().next() == Some("tsdown"));
    if !scripted && repo.glob(root, &CONFIGS)?.is_empty() {
        return Ok(Vec::new());
    }
    let tsdown = javascript::exec("tsdown", Vec::<String>::new());
    Ok(vec![
        javascript::observed(kinds::COMPILE, tsdown, package).output(Output::optional(DIST))
    ])
}

#[cfg(test)]
mod tests {
    use frontseat_plugin::prelude::*;
    use frontseat_plugin_test::{Files, TestHost, TestPlugin};

    const PACKAGE: &str = r#"{"name":"web","devDependencies":{"tsdown":"0.23.7"}}"#;

    /// A package that depends on tsdown and holds its configuration, of
    /// any extension tsdown loads, is compiled by tsdown, observed, given
    /// the whole repository and its own installation, leaving dist/ where
    /// tsdown writes it, and so is one whose script runs tsdown; the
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
            let compile = &found[0].actions[0];
            assert_eq!(found[0].kind, "tsdown-package", "{config}");
            assert_eq!(
                compile.command.as_ref().unwrap().arguments,
                ["npm", "exec", "--offline", "--", "tsdown"]
            );
            assert!(compile.observed);
            assert_eq!(compile.outputs.len(), 1);
            assert!(compile.outputs[0].optional);
            assert_eq!(compile.outputs[0].path, "dist/");
        }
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
