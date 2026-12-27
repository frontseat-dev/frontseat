use frontseat_plugin::javascript::{self, Package, WorkspaceRunner};
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{beneath, join, literal, plain, up_from, Evaluation};

pub(crate) const PLAYWRIGHT: WorkspaceRunner = WorkspaceRunner {
    configured,
    actions: discover,
    allow_unlisted: false,
    name: "playwright",
    tool: "Playwright Test",
    kind: "playwright-suite",
    dependency: "@playwright/test",
    test_report: Some(frontseat_plugin::reports::junit),
};

const IMPORTS: &str = ".frontseat-playwright-imports.json";

// A root suite already receives all ordinary repository sources. A nested
// suite can import across its package boundary. Let the installed CLI
// load its own configuration and suites, then retain just the additional
// modules for the test. The installation owner is resolved by the same
// workspace runner in both phases.
pub(crate) fn plan(
    _repo: &Repository,
    root: &str,
    member: &Package,
    installation: &Package,
    prefix: &str,
    evaluation: &Evaluation,
) -> Result<Vec<Action>, Error> {
    let manifest = join(root, "package.json");
    let invalid = || {
        Error::invalid(
            "invalid-evaluation",
            &manifest,
            "Playwright discovery must return repository-relative shared module paths",
            "Use the module list produced by the suite's evaluation.",
        )
    };
    let files: Vec<String> = javascript::left(evaluation, &manifest)?;
    let up = up_from(root)?;
    let mut test = suite(member, installation, prefix);
    for file in files {
        if !plain(&file)
            || file.contains(['\\', '\0'])
            || file
                .split('/')
                .any(|part| matches!(part, "." | "node_modules" | ".frontseat" | ".git"))
            || beneath(root, &file).is_some()
            || file == root
        {
            return Err(invalid());
        }
        test.inputs
            .push(Input::source(format!("{up}{}", literal(&file))));
    }
    Ok(vec![test])
}

fn discover(
    _repo: &Repository,
    root: &str,
    package: &Package,
    installation: &Package,
    up: &str,
) -> Result<Vec<Action>, Error> {
    if root.is_empty() {
        return Ok(vec![suite(package, installation, up)]);
    }
    let mut args = vec![up_from(root)?];
    args.extend(
        javascript::workspace_entry(
            "playwright",
            ["test", "--list", "--pass-with-no-tests", "--reporter=list"],
            up,
            package.depends_on("@playwright/test"),
        )
        .arguments,
    );
    Ok(vec![javascript::evaluation(
        IMPORTS,
        (include_str!("discover.mjs"), &args),
        installation,
    )
    .inputs([Input::set(javascript::SOURCE)])])
}

// Playwright looks for these in this order (configLoader.resolveConfigLocation).
// Let it load the configuration and discover projects in the test sandbox.
// Project dependencies, global setup, teardown and retries share one run.
fn configured(repo: &Repository, root: &str) -> Result<bool, Error> {
    for extension in ["ts", "js", "mts", "mjs", "cts", "cjs"] {
        let config =
            frontseat_plugin::repository::join(root, &format!("playwright.config.{extension}"));
        if repo.read(&config)?.is_some() {
            return Ok(true);
        }
    }
    Ok(false)
}

fn suite(package: &Package, installation: &Package, up: &str) -> Action {
    const REPORT: &str = ".frontseat-playwright.xml";
    let command = javascript::workspace_entry(
        "playwright",
        [
            "test",
            "--workers=1",
            "--forbid-only",
            "--pass-with-no-tests",
            "--reporter=list,junit",
        ],
        up,
        package.depends_on("@playwright/test"),
    )
    .env("CI", "true")
    .env("PLAYWRIGHT_JUNIT_OUTPUT_FILE", REPORT);
    Action::new(frontseat_plugin::kinds::TEST, command)
        .tool("node")
        .inputs([Input::set(javascript::SOURCE), installation.installed()])
        .test_report(ResultSource::file(REPORT))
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
            let host = TestHost::new(files);
            let projects = plugin.analyze(&host, &context, &["app"]).projects();
            assert_eq!(projects.len(), 1);
            let project = &projects[0];
            assert_eq!(project.name, "portal");
            assert_eq!(project.kind, "playwright-suite");
            assert_eq!(project.actions.len(), 1);
            assert!(project.actions[0].as_evaluation().is_some());
            let plan = plugin
                .plan(
                    &host,
                    &context,
                    "app",
                    &[frontseat_plugin_test::left("app", "[]")],
                )
                .answered();
            let test = &plan.actions[0];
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
    fn shared_imports_are_literal_files_outside_the_suite_inside_the_repository() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        let host = TestHost::new(
            Files::new()
                .with("app/package.json", PACKAGE)
                .with("app/playwright.config.ts", ""),
        );
        let plan = |json: &str| {
            plugin.plan(
                &host,
                &context,
                "app",
                &[frontseat_plugin_test::left("app", json)],
            )
        };
        let valid = plan(r#"["shared/[base].ts"]"#).answered();
        assert!(valid.actions[0]
            .inputs
            .contains(&Input::source(r"../shared/\[base\].ts")));
        for file in [
            "../secret",
            "/root.ts",
            "app/test.ts",
            "shared/../other.ts",
            "a/node_modules/b",
            ".git/config",
            ".frontseat/home",
            "./foo",
            "a\\\\b",
            "a\\u0000b",
        ] {
            plan(&format!(r#"["{file}"]"#)).refused("invalid-evaluation");
        }
    }

    #[test]
    fn a_locked_suite_uses_the_workspace_installation_only_at_its_root() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        let root = "source/apps/e2e";
        let host = TestHost::new(
            Files::new()
                .with("source/package.json", r#"{"name":"workspace"}"#)
                .with(
                    "source/pnpm-lock.yaml",
                    "importers:\n  .: {}\n  'apps/e2e': {}\n",
                )
                .with("source/apps/e2e/package.json", PACKAGE)
                .with("source/apps/e2e/playwright.config.ts", ""),
        );
        let projects = plugin.analyze(&host, &context, &[root]).projects();
        assert_eq!(projects.len(), 1);
        let project = &projects[0];
        assert_eq!(project.name, "portal");
        let coordinate = javascript::installation("workspace");
        assert_eq!(project.requires[0].coordinate.as_ref(), Some(&coordinate));
        let command = project.actions[0].command.as_ref().unwrap();
        assert!(command
            .arguments
            .iter()
            .any(|arg| arg == "../../node_modules/.bin/playwright"));
        let handed = |into: &str| Handoff {
            coordinate: Some(coordinate.clone()),
            into: into.into(),
        };
        plugin
            .arrange(&host, &context, root, &["test"], &[handed("../..")])
            .answered();
        plugin
            .arrange(&host, &context, root, &["test"], &[handed(".")])
            .refused("missing-installation");
    }

    #[test]
    fn an_unlisted_parent_install_is_skipped_but_a_nested_install_runs() {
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
        let read = |xml: &str| plugin.test_result(&context, "app", "test", 0, xml.as_bytes());
        read("<testsuites><testsuite><testcase><skipped/></testcase></testsuite></testsuites>")
            .assert_executed(0);
        let mixed = "<testsuite><testcase/><testcase><failure/></testcase></testsuite>";
        read(mixed).assert_executed(2);
        assert!(
            !read("<testsuites><testsuite><testcase>")
                .answered()
                .test
                .unwrap()
                .complete
        );
    }
}
