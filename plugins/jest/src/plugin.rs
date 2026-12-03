use frontseat_plugin::javascript::Package;
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::join;

pub(crate) struct JestPlugin;

fn invalid(path: &str, message: impl Into<String>) -> Error {
    Error::invalid("invalid-manifest", path, message, HELP)
}

/// The one action of a suite: its tests, which are what is arranged.
const TEST: &str = frontseat_plugin::kinds::TEST;

const HELP: &str = "Declare Jest as a direct dependency and scripts.test as jest; keep options in native Jest configuration. One configured suite is one piece.";

/// What a package says that Jest runs and this plugin does not run yet.
fn not_served(what: &str, path: &str, message: impl Into<String>) -> Error {
    Error::not_served(what, message).at(path).help(HELP)
}

impl Plugin for JestPlugin {
    fn describe(&self) -> Description {
        frontseat_plugin::javascript::description("jest")
    }

    fn analyze(&self, repo: &Repository, root: &str) -> Result<Analysis, Error> {
        let manifest = join(root, "package.json");
        let Some(package) = repo
            .json::<Package>(&manifest)
            .map(|read| read.map(|document| document.value))?
        else {
            return Ok(Analysis::default());
        };
        if !package.depends_on("jest") {
            return Ok(Analysis::default());
        }
        if package.workspaces.is_some() {
            return Err(not_served(
                "workspaces",
                &manifest,
                "Jest workspace installations are not run yet",
            ));
        }
        // A package with no test script has no test for Jest to run.
        // Nor has one whose test script names no jest as a word, as a
        // script that runs a tool names it (`Build::runs`): another runner's.
        let Some(script) = package
            .scripts
            .get("test")
            .filter(|script| script.split_whitespace().any(|word| word == "jest"))
        else {
            return Ok(Analysis::default());
        };
        let name = package.install_name(root);
        let installation = frontseat_plugin::javascript::installation(&name);
        // A test script that is more than jest is valid, and its test
        // alone is refused: a build that asks for no test of the package
        // runs.
        let test = if script == "jest" {
            package.unhooked(&manifest, "test", HELP)?;
            let script = package.script(&manifest, "test", &["--ci"])?;
            Action::new(TEST, Command::new(script))
                .tool("node")
                .inputs([
                    Input::source("**"),
                    Input::source("!node_modules/**"),
                    Input::dependency(installation.clone(), "{root}"),
                ])
                .test()
        } else {
            Action::refused(
                TEST,
                ActionKind::Test(Default::default()),
                &Plugin::describe(self).name,
                not_served(
                    "test-script",
                    &manifest,
                    "scripts.test is not jest alone; a script that is more is not run yet",
                ),
            )
        };
        Ok(frontseat_plugin::suite::over(
            root,
            name,
            "jest-suite",
            manifest,
            installation,
            test,
        ))
    }

    fn arrange(
        &self,
        repo: &Repository,
        root: &str,
        actions: &[String],
        handed: &[Handoff],
    ) -> Result<Vec<File>, Error> {
        let manifest = join(root, "package.json");
        let package = repo
            .json::<Package>(&manifest)?
            .map(|document| document.value)
            .ok_or_else(|| invalid(&manifest, "the Jest package is missing"))?;
        // {root} is resolved by the host: another repository is refused there,
        // another directory is non-dot here. A name alone cannot substitute an
        // installation made from a different manifest, lock or tool pin.
        let installation = frontseat_plugin::javascript::installation(&package.install_name(root));
        if !frontseat_plugin::suite::handed_its_own(actions, handed, &installation) {
            return Err(Error::invalid("missing-installation", &manifest,
                "Jest requires the installed dependencies of this package at its own root",
                "Enable the npm plugin beside jest; the current adapter serves standalone npm installations."));
        }
        Ok(Vec::new())
    }
}

#[cfg(test)]
mod tests {
    use frontseat_plugin::prelude::*;
    use frontseat_plugin_test::{Files, TestHost, TestPlugin};

    const PACKAGE: &str =
        r#"{"name":"web","scripts":{"test":"jest"},"devDependencies":{"jest":"30.5.2"}}"#;

    /// What a package says that Jest runs and this plugin does not run
    /// yet is refused as not served, each by its own reason; a test
    /// script that is not jest, and a name that is blank, are refused as
    /// invalid; the control is a
    /// package whose test script is jest, which is a suite. It takes no
    /// option: one configured suite is one piece, never cut into shards.
    #[test]
    fn what_jest_runs_and_is_not_run_yet_is_refused_as_not_served() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        let analyze = |package: String| {
            let host = TestHost::new(Files::new().with("app/package.json", package));
            plugin.analyze(&host, &context, &["app"])
        };
        analyze(PACKAGE.into()).answered();
        for (from, to, reason) in [
            (
                r#""name":"web""#,
                r#""name":"web","workspaces":["packages/*"]"#,
                "workspaces-not-served",
            ),
            (
                r#""name":"web""#,
                r#""name":"web","packageManager":"pnpm@11""#,
                "package-manager-not-served",
            ),
            (
                r#""test":"jest""#,
                r#""test":"jest","pretest":"node setup.js""#,
                "test-hooks-not-served",
            ),
            (
                r#""test":"jest""#,
                r#""test":"jest","posttest":"node finish.js""#,
                "test-hooks-not-served",
            ),
        ] {
            let refused = analyze(PACKAGE.replace(from, to)).refused(reason);
            assert_eq!(
                (refused.code, refused.path.as_str()),
                (Code::Unimplemented, "app/package.json")
            );
        }
        analyze(PACKAGE.replace(r#""name":"web""#, r#""name":" ""#)).refused("invalid-json");
        assert!(plugin.describe().options.is_empty());
        let host = TestHost::new(Files::new().with("app/package.json", PACKAGE));
        plugin
            .analyze(
                &host,
                &context.option("test-shards", Value::Int(1)),
                &["app"],
            )
            .refused("invalid-option");
    }

    /// A test script that is not jest alone (`jest --ci`, which is valid)
    /// refuses the test of the package by name, and nothing else: the
    /// analysis is answered, its one action refused, so a build that
    /// asks for no test of it runs. The control is the script `jest`,
    /// whose test is a command.
    #[test]
    fn a_test_script_the_plugin_does_not_run_refuses_the_test_alone() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        let test = |package: String| {
            let host = TestHost::new(Files::new().with("app/package.json", package));
            let projects = plugin.analyze(&host, &context, &["app"]).projects();
            assert_eq!(projects.len(), 1);
            let mut actions = projects.into_iter().next().unwrap().actions;
            assert_eq!(actions.len(), 1);
            actions.remove(0)
        };
        let no_suite = |from: &str, to: &str| {
            let host =
                TestHost::new(Files::new().with("app/package.json", PACKAGE.replace(from, to)));
            assert!(plugin
                .analyze(&host, &context, &["app"])
                .projects()
                .is_empty());
        };
        // A package with no test script has nothing for Jest to run.
        no_suite(r#""test":"jest""#, r#""test:unit":"jest""#);
        let control = test(PACKAGE.into());
        assert!(control.refusal.is_none() && control.command.is_some());
        let refused = test(PACKAGE.replace(r#""test":"jest""#, r#""test":"jest --ci""#));
        let refusal = refused.refusal.as_ref().expect("the test is refused");
        let said = String::from_utf8_lossy(&refusal.details[0].value).into_owned();
        assert!(
            said.contains("TEST_SCRIPT_NOT_SERVED") && said.contains("jest.plugins.frontseat.dev"),
            "{said}"
        );
        assert!(
            refused.command.is_none()
                && refused.inputs.is_empty()
                && refused.outputs.is_empty()
                && refused.tools.is_empty()
        );
        assert!(matches!(refused.kind, Some(ActionKind::Test(_))));
        // A package that depends on Jest and tests with another runner has
        // nothing for Jest to run either.
        no_suite(r#""test":"jest""#, r#""test":"vitest""#);
    }
}
