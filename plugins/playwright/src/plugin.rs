use frontseat_plugin::javascript::{self, Package, Runner};
use frontseat_plugin::prelude::*;

pub(crate) const PLAYWRIGHT: Runner = Runner {
    name: "playwright",
    tool: "Playwright Test",
    kind: "playwright-suite",
    uses: &["@playwright/test"],
    actions,
    plan: None,
    test_report: Some(frontseat_plugin::reports::junit),
    options: Vec::new,
};

// Playwright looks for these in this order (configLoader.resolveConfigLocation).
// Let it load the configuration and discover projects in the test sandbox.
// Project dependencies, global setup, teardown and retries share one run.
fn actions(repo: &Repository, root: &str, package: &Package) -> Result<Vec<Action>, Error> {
    const REPORT: &str = ".frontseat-playwright.xml";
    for extension in ["ts", "js", "mts", "mjs", "cts", "cjs"] {
        let config =
            frontseat_plugin::repository::join(root, &format!("playwright.config.{extension}"));
        if repo.read(&config)?.is_none() {
            continue;
        }
        // Runner requires the installation at the suite's own root. A
        // member served by its parent cannot satisfy that requirement.
        if javascript::install_of(repo, root)?.is_some_and(|install| install.root != root) {
            return Ok(Vec::new());
        }
        let command = javascript::entry(
            "playwright",
            [
                "test",
                "--workers=1",
                "--forbid-only",
                "--pass-with-no-tests",
                "--reporter=list,junit",
            ],
        )
        .env("CI", "true")
        .env("PLAYWRIGHT_JUNIT_OUTPUT_FILE", REPORT);
        return Ok(vec![Action::new(frontseat_plugin::kinds::TEST, command)
            .tool("node")
            .inputs([Input::set(javascript::SOURCE), package.installed()])
            .test_report(ResultSource::file(REPORT))]);
    }
    Ok(Vec::new())
}

#[cfg(test)]
mod tests {
    use super::*;
    use frontseat_plugin_test::{Files, TestHost, TestPlugin};

    const PACKAGE: &str = r#"{"name":"portal","devDependencies":{"@playwright/test":"1.58.2"},"scripts":{"pretest":"exit 1","test":"exit 1","posttest":"exit 1"}}"#;

    #[test]
    fn only_a_configured_package_runs_its_own_playwright_test() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        let analyze = |files| {
            plugin
                .analyze(&TestHost::new(files), &context, &["app"])
                .projects()
        };
        for ext in ["ts", "js", "mts", "mjs", "cts", "cjs"] {
            let files = Files::new().with("app/package.json", PACKAGE).with(
                &format!("app/playwright.config.{ext}"),
                "throw Error('never evaluated in analysis')",
            );
            let projects = analyze(files);
            assert_eq!(projects.len(), 1);
            let project = &projects[0];
            assert_eq!(project.name, "portal");
            assert_eq!(project.kind, "playwright-suite");
            assert_eq!(project.actions.len(), 1);
            let test = &project.actions[0];
            assert_eq!(test.name, "test");
            assert_eq!(test.tools, ["node"]);
            let command = test.command.as_ref().unwrap();
            assert_eq!(
                command.arguments,
                [
                    "node_modules/.bin/playwright",
                    "test",
                    "--workers=1",
                    "--forbid-only",
                    "--pass-with-no-tests",
                    "--reporter=list,junit"
                ]
            );
            assert_eq!(command.environment["CI"], "true");
            assert_eq!(
                command.environment["PLAYWRIGHT_JUNIT_OUTPUT_FILE"],
                ".frontseat-playwright.xml"
            );
            assert_eq!(
                test.as_test().unwrap().report.as_ref().unwrap().source,
                Some(ResultSource::file(".frontseat-playwright.xml"))
            );
        }
        assert!(analyze(Files::new().with("app/package.json", PACKAGE)).is_empty());
        assert!(analyze(
            Files::new()
                .with(
                    "app/package.json",
                    r#"{"name":"web","scripts":{"test":"playwright test"}}"#
                )
                .with("app/playwright.config.ts", "")
        )
        .is_empty());
    }

    #[test]
    fn a_parent_install_is_skipped_but_a_nested_install_runs() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        for lock in ["pnpm-lock.yaml", "yarn.lock"] {
            let files = Files::new()
                .with("package.json", r#"{"workspaces":["apps/*"]}"#)
                .with(lock, "")
                .with("apps/member/package.json", PACKAGE)
                .with("apps/member/playwright.config.ts", "")
                .with("apps/standalone/package.json", PACKAGE)
                .with("apps/standalone/playwright.config.ts", "")
                .with(&format!("apps/standalone/{lock}"), "");
            let projects = plugin
                .analyze(
                    &TestHost::new(files),
                    &context,
                    &["apps/member", "apps/standalone"],
                )
                .projects();
            assert_eq!(projects.len(), 1, "{lock}");
            assert_eq!(projects[0].root, "apps/standalone");
        }
    }

    #[test]
    fn a_skipped_case_is_idle_and_a_truncated_report_is_incomplete() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        let read = |xml: &str| {
            plugin
                .test_result(&context, "app", "test", 0, xml.as_bytes())
                .answered()
                .test
                .unwrap()
        };
        assert_eq!(
            read("<testsuites><testsuite><testcase><skipped/></testcase></testsuite></testsuites>"),
            TestResult {
                executed: 0,
                complete: true
            }
        );
        let mixed = "<testsuite><testcase/><testcase><failure/></testcase></testsuite>";
        assert_eq!(
            read(mixed),
            TestResult {
                executed: 2,
                complete: true
            }
        );
        assert!(!read("<testsuites><testsuite><testcase>").complete);
    }
}
