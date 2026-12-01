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
};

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

/// A package that depends on Vite itself and holds a Vite configuration
/// file or an `index.html` is built by `vite build`; one that depends on
/// Vitest itself and whose test script is a vitest command is tested by
/// that script, as npm runs it, once and in CI. Each runs what the package's installation holds. A Vite
/// configuration is a program, which may read and load anything, and Vite
/// and Vitest read what it leads them to: each action is given the whole
/// repository and the installation, and kept by what it was seen to read.
fn actions(repo: &Repository, root: &str, package: &Package) -> Result<Vec<Action>, Error> {
    let mut actions = Vec::new();
    let mut entries = CONFIGS.to_vec();
    entries.push("index.html");
    if package.depends_on("vite") && !repo.glob(root, &entries)?.is_empty() {
        let build = javascript::exec("vite", ["build"]);
        actions.push(
            javascript::observed(kinds::COMPILE, build, package).output(Output::optional(DIST)),
        );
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

    /// A package of Vite and its configuration, or an index.html, is built
    /// by `vite build`, leaving dist/ where Vite writes it, and one of
    /// Vitest whose test script is a vitest command is tested by that
    /// script once, in CI; each observed,
    /// given the whole repository and its installation. The controls: a
    /// configuration without Vite of the package's own, Vite without a
    /// configuration, and a test script that is not Vitest give neither.
    #[test]
    fn vite_builds_and_vitest_tests_a_package_observed() {
        let found = actions(package(BOTH).with("app/vite.config.ts", "export default {}"));
        let names: Vec<&str> = found.iter().map(|action| action.name.as_str()).collect();
        assert_eq!(names, ["compile", "test"]);
        assert_eq!(
            found[0].command.as_ref().unwrap().arguments,
            ["npm", "exec", "--offline", "--", "vite", "build"]
        );
        assert_eq!(
            (
                found[0].outputs[0].path.as_str(),
                found[0].outputs[0].optional
            ),
            ("dist/", true)
        );
        assert_eq!(
            found[1].command.as_ref().unwrap().arguments,
            ["npm", "run", "test", "--", "--run"]
        );
        assert!(found[1].as_test().is_some());
        assert_eq!(
            found[1]
                .command
                .as_ref()
                .unwrap()
                .environment
                .get("CI")
                .map(String::as_str),
            Some("true")
        );
        let page = package(r#"{"name":"web","devDependencies":{"vite":"8.4.0"}}"#).with(
            "app/index.html",
            "<script type=module src=main.js></script>",
        );
        assert_eq!(actions(page).len(), 1, "an index.html and no configuration");
        let covered = BOTH.replace(r#""test":"vitest""#, r#""test":"vitest --coverage""#);
        assert_eq!(
            actions(package(&covered)).len(),
            1,
            "a vitest command with options"
        );
        assert!(found.iter().all(|action| action.observed));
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
}
