use frontseat_plugin::javascript::Package;
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::join;

pub(crate) struct JestPlugin;

fn invalid(path: &str, message: impl Into<String>) -> Error {
    Error::invalid("invalid-manifest", path, message, HELP)
}

/// The one action of a suite: its tests, which are what is arranged.
const TEST: &str = frontseat_plugin::kinds::TEST;

/// Where Jest writes its JSON report of the run, relative to the
/// package: cleared before each run, so only that run's is read.
const REPORT: &str = ".frontseat-jest.json";

const HELP: &str = "Declare Jest as a direct dependency and keep its options in native Jest configuration: Jest itself is run, and no package script. One configured suite is one piece.";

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
        package.managed_by_npm(&manifest)?;
        let name = package.install_name(root);
        let installation = frontseat_plugin::javascript::installation(&name);
        // A package that depends on Jest is a suite, tested by Jest itself,
        // from the package's own installation: no script of the package is
        // run or read, nor a hook around one. Jest says which tests ran in
        // its own JSON report, which is what says whether it ran any; a
        // run of none it passes, as it is told, and the report says it
        // ran none: idle.
        let test = Action::new(
            TEST,
            frontseat_plugin::javascript::entry(
                "jest",
                [
                    "--ci",
                    "--json",
                    &format!("--outputFile={REPORT}"),
                    "--passWithNoTests",
                ],
            ),
        )
        .tool("node")
        .inputs([
            Input::set(frontseat_plugin::javascript::SOURCE),
            Input::dependency(installation.clone(), "{root}"),
        ])
        .test_report(ResultSource::file(REPORT));
        // The package's own files, with what is generated into it.
        let mut suite = frontseat_plugin::suite::over(
            root,
            name,
            "jest-suite",
            manifest,
            installation,
            test,
        );
        for project in &mut suite.projects {
            project
                .input_sets
                .push(frontseat_plugin::javascript::source());
        }
        Ok(suite)
    }

    /// What Jest's JSON report says of the run: how many tests ran to an
    /// outcome, and whether it finished.
    fn test_result(&self, report: &ToolReport, _exit_code: i32) -> Result<TestResult, Error> {
        frontseat_plugin::reports::jest(report.content)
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
    /// yet is refused as not served, each by its own reason; a name that
    /// is blank is refused as invalid; the control is a package that
    /// depends on Jest, which is a suite. It takes no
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

    /// A package that depends on Jest directly is a suite, tested by Jest
    /// itself from its installation, whatever its scripts say: none, a
    /// test script that runs something else, a script of other scripts,
    /// or hooks around it (`pretest`, `posttest`), none of which is run
    /// or read. The control is a package whose test script is `jest` and
    /// that does not depend on Jest, which is no suite: what makes one is
    /// the dependency, never the script.
    #[test]
    fn a_suite_is_tested_by_jest_itself_whatever_its_scripts_say() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        let projects = |package: String| {
            let host = TestHost::new(Files::new().with("app/package.json", package));
            plugin.analyze(&host, &context, &["app"]).projects()
        };
        let jest = frontseat_plugin::javascript::entry(
            "jest",
            [
                "--ci",
                "--json",
                "--outputFile=.frontseat-jest.json",
                "--passWithNoTests",
            ],
        );
        for scripts in [
            r#""test":"jest""#,
            r#""lint":"eslint .""#,
            r#""test":"vitest""#,
            r#""test":"jest --ci && eslint .""#,
            r#""test":"npm run test:unit","test:unit":"jest""#,
            r#""pretest":"node setup.js","test":"jest","posttest":"node finish.js""#,
        ] {
            let found = projects(PACKAGE.replace(r#""test":"jest""#, scripts));
            assert_eq!(found.len(), 1, "{scripts}: {found:?}");
            let actions = &found[0].actions;
            assert_eq!(actions.len(), 1, "{scripts}");
            let test = &actions[0];
            assert!(test.refusal.is_none(), "{scripts}: {:?}", test.refusal);
            assert_eq!(test.command.as_ref(), Some(&jest), "{scripts}");
        }
        let script_alone =
            r#"{"name":"web","scripts":{"test":"jest"},"dependencies":{"react":"19.0.0"}}"#;
        assert!(projects(script_alone.into()).is_empty());
    }

    /// Whether Jest ran tests is what its own JSON report says, which the
    /// test asks of it (`--json`) in a file cleared before it runs, and
    /// a run of none, which Jest passes where it is told to, is one the
    /// report says ran none: idle, not passed. The control is a report
    /// of a test that ran.
    #[test]
    fn whether_tests_ran_is_what_jests_report_says() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        let host = TestHost::new(Files::new().with("app/package.json", PACKAGE));
        let test = plugin.analyze(&host, &context, &["app"]).projects()[0].actions[0].clone();
        assert_eq!(
            test.as_test().and_then(|test| test.report.as_ref()),
            Some(&frontseat_plugin::TestReport {
                source: Some(ResultSource::file(".frontseat-jest.json")),
                no_tests_exit_code: 0,
            })
        );
        assert!(test.command.is_some());
        let ran = |report: &str| {
            plugin
                .test_result(&context, "app", "test", 0, report.as_bytes())
                .answered()
                .test
                .unwrap()
        };
        let none = r#"{"numFailedTests":0,"numPassedTests":0,"numRuntimeErrorTestSuites":0,"testResults":[],"wasInterrupted":false}"#;
        assert_eq!(
            ran(none),
            TestResult {
                executed: 0,
                complete: true
            }
        );
        assert_eq!(
            ran(&none.replace(r#"Tests":0,"numR"#, r#"Tests":1,"numR"#)).executed,
            1
        );
    }
}
