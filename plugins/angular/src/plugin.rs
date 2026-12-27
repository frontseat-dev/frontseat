use frontseat_plugin::javascript::{self, Package, WorkspaceRunner};
use frontseat_plugin::kinds;
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::join;
use serde::Deserialize;
use std::collections::BTreeMap;

/// The plugin: an Angular workspace, built and tested by the Angular CLI.
pub(crate) const ANGULAR: WorkspaceRunner = WorkspaceRunner {
    name: "angular",
    tool: "The Angular CLI",
    kind: "angular-workspace",
    dependency: "@angular/cli",
    test_report: Some(frontseat_plugin::reports::junit),
    allow_unlisted: true,
    configured: |repo, root| Ok(repo.read(&join(root, "angular.json"))?.is_some()),
    actions: |repo, _, _, installation, _| {
        const FILE: &str = ".frontseat-angular.json";
        let program = javascript::angular_program(include_str!("evaluate.mjs"));
        let mut evaluation = javascript::evaluation(
            FILE,
            (&program, &[configuration(repo)?.to_owned()]),
            installation,
        );
        evaluation.inputs = vec![
            Input::source("angular.json"),
            Input::source("package.json"),
            installation.installed(),
        ];
        Ok(vec![evaluation])
    },
};

pub(crate) fn plan(
    repo: &Repository,
    root: &str,
    member: &Package,
    installation: &Package,
    prefix: &str,
    evaluation: &frontseat_plugin::Evaluation,
) -> Result<Vec<Action>, Error> {
    let workspace: Workspace = javascript::left(evaluation, &join(root, "angular.json"))?;
    workspace_actions(
        repo,
        root,
        &Cli {
            member,
            installation,
            prefix,
            prefer_local: member.depends_on("@angular/cli"),
            builder_major: workspace.builder_major,
        },
        workspace,
    )
}

struct Cli<'a> {
    member: &'a Package,
    installation: &'a Package,
    prefix: &'a str,
    prefer_local: bool,
    builder_major: Option<u64>,
}

/// The builders of an application the plugin builds: Angular's own, by
/// either of its packages.
const APPLICATION: [&str; 2] = [
    "@angular/build:application",
    "@angular-devkit/build-angular:application",
];

/// The builder of unit tests the plugin runs.
const UNIT_TEST: &str = "@angular/build:unit-test";

/// The builders that run tests in Karma, which needs a browser.
const KARMA: [&str; 2] = [
    "@angular/build:karma",
    "@angular-devkit/build-angular:karma",
];

/// Where the builder's Vitest writes its JUnit report of a project's
/// test, relative to the workspace, whose directory is Vitest's root:
/// cleared before each run, so only that run's is read.
const REPORT: &str = ".frontseat-vitest.xml";

/// The first major of `@angular/build` whose unit-test builder writes its
/// report to a file (`outputFile`, added in 21.0.0).
const REPORTS_FROM: u64 = 21;

const HELP: &str = "Test projects with @angular/build:unit-test on Vitest, and name each project in letters, digits and ._~+-/ alone.";

/// The installed DevKit's workspace model.
#[derive(Deserialize)]
struct Workspace {
    #[serde(rename = "builderMajor")]
    builder_major: Option<u64>,
    projects: BTreeMap<String, AngularProject>,
}

#[derive(Deserialize)]
struct AngularProject {
    targets: BTreeMap<String, Target>,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct Target {
    #[serde(default)]
    builder: String,
    #[serde(default)]
    options: TargetOptions,
    #[serde(default)]
    selected: bool,
}

fn configuration(repo: &Repository) -> Result<&'static str, Error> {
    Ok(match repo.profile()? {
        Profile::Production => "production",
        _ => "development",
    })
}

#[derive(Deserialize, Default)]
#[serde(rename_all = "camelCase")]
struct TargetOptions {
    output_path: Option<OutputPath>,
    runner: Option<String>,
}

/// Where an application is written: a directory, or one beneath which
/// the browser's and the server's files are (`{"base": "dist/web"}`).
#[derive(Deserialize)]
#[serde(untagged)]
enum OutputPath {
    Plain(String),
    Parts { base: String },
}

fn not_served(what: &str, path: &str, message: String) -> Error {
    Error::not_served(what, message).at(path).help(HELP)
}

/// The piece of an action a project's name names: the name, a scope's
/// `@` left off (`@acme/ui` is `acme/ui`), or none where it holds what no
/// action's name may, or begins as an option of `ng` does.
fn piece(name: &str) -> Option<&str> {
    let piece = name.strip_prefix('@').unwrap_or(name);
    let named = !piece.is_empty()
        && !name.starts_with('-')
        && piece
            .chars()
            .all(|c| c.is_ascii_alphanumeric() || "._~+-/".contains(c));
    named.then_some(piece)
}

/// A package that depends on the Angular CLI itself and holds an
/// `angular.json` is an Angular workspace: each application of it is built
/// by `ng build`, as angular.json says, no script of the package read,
/// and each project tested by Vitest through `ng test`,
/// with the CLI of the package's installation. What the CLI and its
/// builders read (each project's sources, styles, assets, tsconfig files
/// and what they extend, PostCSS and browserslist configuration, what is
/// installed) only they know: each action is given the whole repository
/// and the installation, and kept by what it was seen to read.
fn workspace_actions(
    repo: &Repository,
    root: &str,
    package: &Cli,
    workspace: Workspace,
) -> Result<Vec<Action>, Error> {
    let path = join(root, "angular.json");
    let configuration = configuration(repo)?;
    let mut actions = Vec::new();
    let mut pieces: BTreeMap<&str, &str> = BTreeMap::new();
    for (name, project) in &workspace.projects {
        let Some(piece) = piece(name) else {
            return Err(not_served(
                "project-name",
                &path,
                "a project's name holds what no action's name may, or begins with -, as an option of ng does".into(),
            ));
        };
        if let Some(other) = pieces.insert(piece, name) {
            return Err(not_served(
                "project-name",
                &path,
                format!("the projects {other} and {name} would be one action's name"),
            ));
        }
        if let Some(build) = project.targets.get("build") {
            let compiled = compile(root, (name, piece), build, configuration, package)?;
            actions.push(compiled);
            let compiled = actions.last().unwrap();
            let output = &compiled.outputs[0];
            if repo.profile()? == Profile::Production && !output.optional {
                actions.push(compiled.archive(
                    &format!("{}/{piece}", kinds::PACKAGE),
                    &format!("{}-angular.tar", piece.replace('/', "-")),
                    &[&output.path],
                ));
            }
        }
        if let Some(test) = project.targets.get("test") {
            actions.push(self::test((root, &path), (name, piece), test, package)?);
        }
    }
    if !actions.is_empty() {
        actions.extend(crate::assets::check(repo, root, package.member));
    }
    Ok(actions)
}

/// The CLI, `ng`, as the package's installation holds it.
fn ng(name: String, arguments: Vec<String>, package: &Cli) -> Action {
    let command =
        javascript::workspace_entry("ng", arguments, package.prefix, package.prefer_local);
    javascript::observed(name, command, package.installation)
}

/// The compile of a project: `ng build <project>`, in the configuration
/// of the profile where the target declares one, else its default, as
/// `ng build` chooses it, each of several the default names in turn
/// (`production,staging`), a later over an earlier; leaving where the
/// last of those configurations that sets `outputPath` says, else the
/// target's, else `dist/<project>`. What an application leaves there is
/// required; what another builder leaves, which the CLI's builders say no
/// one way, is optional. A place out of the package, at its own
/// directory or in its installation, where nothing it left is kept, is
/// refused by name.
fn compile(
    root: &str,
    (name, piece): (&str, &str),
    build: &Target,
    configuration: &str,
    package: &Cli,
) -> Result<Action, Error> {
    let mut arguments = vec!["build".to_string(), name.to_string()];
    if build.selected {
        arguments.push(format!("--configuration={configuration}"));
    }
    let written = build.options.output_path.as_ref().map_or_else(
        || format!("dist/{name}"),
        |(OutputPath::Plain(base) | OutputPath::Parts { base })| base.clone(),
    );
    let manifest = join(root, "angular.json");
    let within = javascript::within(root, &written)
        .ok_or_else(|| javascript::written_outside("The Angular CLI", &manifest))?;
    let action = ng(format!("{}/{piece}", kinds::COMPILE), arguments, package);
    Ok(
        action.output(if APPLICATION.contains(&build.builder.as_str()) {
            Output::required(format!("{within}/"))
        } else {
            Output::optional(format!("{within}/"))
        }),
    )
}

/// The test of a project: `ng test <project>` once, on Vitest, in CI. A
/// test in Karma, or of a builder the plugin does not run, is refused by
/// name, and alone: the rest of the workspace is built.
fn test(
    (root, path): (&str, &str),
    (name, piece): (&str, &str),
    test: &Target,
    package: &Cli,
) -> Result<Action, Error> {
    let named = format!("{}/{piece}", kinds::TEST);
    let runner = test.options.runner.as_deref();
    let karma = KARMA.contains(&test.builder.as_str())
        || (test.builder == UNIT_TEST && runner == Some("karma"));
    let refused = |what: &str, message: String| {
        Ok(Action::refused(
            named.clone(),
            ActionKind::Test(Default::default()),
            ANGULAR.name,
            not_served(what, path, message),
        ))
    };
    if karma {
        return refused(
            "karma",
            format!("the tests of {name} run in Karma, which needs a browser no worker has"),
        );
    }
    if test.builder != UNIT_TEST {
        return refused(
            "builder",
            format!("the tests of {name} are not run by @angular/build:unit-test"),
        );
    }
    let Some(major) = package.builder_major else {
        return refused(
            "unit-test-builder",
            format!("The installed workspace has no @angular/build for the tests of {name}"),
        );
    };
    if major < REPORTS_FROM {
        return Ok(Action::refused(
            named,
            ActionKind::Test(Default::default()),
            ANGULAR.name,
            Error::not_served(
                "unit-test-builder",
                format!("@angular/build {major} writes no report of the tests of {name} to a file (--output-file), which @angular/build {REPORTS_FROM} and later do"),
            )
            .at(join(root, "package.json"))
            .help("Depend on @angular/build 21 or later, whose unit tests say which ran."),
        ));
    }
    // Vitest says which tests ran in its own JUnit report, beside what
    // it prints, which is what says whether it ran any, and which holds
    // no coverage. A project of no
    // test file the builder fails before Vitest runs, as `ng test` does.
    let arguments = vec![
        "test".into(),
        name.into(),
        "--watch=false".into(),
        "--reporters=default".into(),
        "--reporters=junit".into(),
        format!("--output-file={REPORT}"),
    ];
    let mut action = ng(named, arguments, package).test_report(ResultSource::file(REPORT));
    // Vitest writes a snapshot that is not there, and passes, unless it is
    // told it runs in CI, where it fails it.
    if let Some(command) = action.command.as_mut() {
        command.environment.insert("CI".into(), "true".into());
    }
    Ok(action)
}

#[cfg(test)]
mod tests {
    use frontseat_plugin::prelude::*;
    use frontseat_plugin_test::{Files, TestHost, TestPlugin};

    const PACKAGE: &str = r#"{"name":"web","devDependencies":{"@angular/cli":"22.3.0"}}"#;

    const ANGULAR: &str = r#"{
      "builderMajor": 22,
      "projects": {
        "web": {
          "root": "",
          "targets": {
            "build": {
              "builder": "@angular/build:application",
              "options": {"browser": "src/main.ts"},
              "selected": true
            },
            "serve": {"builder": "@angular/build:dev-server"},
            "test": {"builder": "@angular/build:unit-test"}
          }
        }
      }
    }"#;

    fn workspace(angular: &str) -> Files {
        Files::new()
            .with("app/package.json", PACKAGE)
            .with("app/angular.json", angular)
    }

    fn analyze(files: Files, profile: Profile) -> Vec<Action> {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(profile);
        let host = TestHost::new(files);
        if plugin
            .analyze(&host, &context, &["app"])
            .projects()
            .is_empty()
        {
            return Vec::new();
        }
        let model = frontseat_plugin::Host::read(&host, "app/angular.json")
            .unwrap()
            .unwrap();
        let evaluation = frontseat_plugin_test::left("app", std::str::from_utf8(&model).unwrap());
        plugin
            .plan(&host, &context, "app", &[evaluation])
            .answered()
            .actions
    }

    fn arguments(action: &Action) -> Vec<String> {
        action.command.as_ref().unwrap().arguments.clone()
    }

    #[test]
    fn a_copy_before_ng_build_is_a_warning_until_declared() {
        let files = || {
            workspace(ANGULAR)
            .with("app/package.json", r#"{"name":"ui","scripts":{"build":"node build.js && node scripts/copy-assets.js && ng build","prebuild":"node ./scripts/copy-assets.js"},"devDependencies":{"@angular/cli":"22"}}"#)
            .with("app/scripts/copy-assets.js", "fs.cpSync(input, 'src/assets/platform');")
        };
        let actions = analyze(files(), Profile::Development);
        let lint = actions
            .iter()
            .find(|a| a.name == "lint/assets")
            .expect("check asset staging");
        assert!(matches!(lint.kind, Some(ActionKind::Check(_))));
        assert_eq!(lint.inputs.len(), 1);
        assert_eq!(actions.len(), 3);
        let unrelated = files().with(
            "app/catalog-info.yaml",
            r#"spec:
  frontseat:
    actions:
      other:
        command: [node, scripts/copy-assets.js]
        inputs: ["src/assets/**"]
      stage:
        command: [node, stage.js]
        generates:
          - output: staged/
            into: src/assets
"#,
        );
        assert_eq!(analyze(unrelated, Profile::Development).len(), 3);
        let inline = files().with(
            "app/catalog-info.yaml",
            r#"kind: Component
spec:
  frontseat:
    actions:
      stage:
        generates: [{output: staged/, into: src/assets/platform}]
        command:
          - node
          - ./scripts/copy-assets.js
"#,
        );
        assert_eq!(analyze(inline, Profile::Development).len(), 2);
        let declared = files().with(
            "app/catalog-info.yaml",
            r#"kind: Component
spec:
  frontseat:
    actions:
      stage:
        command: [sh, -ec, "node scripts/copy-assets.js && mv src/assets staged"]
        inputs: [scripts/copy-assets.js]
        outputs: [staged/]
        generates:
          - output: staged/
            into: src/assets
            files: ["platform/**"]
"#,
        );
        assert_eq!(analyze(declared, Profile::Development).len(), 2);
    }

    #[test]
    fn angular_defers_the_workspace_to_the_installed_devkit() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        let host = TestHost::new(workspace("read by the CLI alone"));
        let projects = plugin.analyze(&host, &context, &["app"]).projects();
        let evaluation = &projects[0].actions[0];
        assert!(evaluation.as_evaluation().is_some());
        assert!(arguments(evaluation)[3].contains("getOptionsForTarget"));
        assert_eq!(arguments(evaluation).last().unwrap(), "development");
    }

    #[test]
    fn pnpm_members_use_the_install_at_the_locked_root() {
        let files = |member: &str| {
            Files::new()
                .with("source/package.json", PACKAGE)
                .with(
                    "source/pnpm-lock.yaml",
                    "lockfileVersion: '9.0'\nimporters:\n  .:\n  'apps/ui': {} # owner: team\n",
                )
                .with("source/apps/ui/package.json", member)
                .with("source/apps/ui/angular.json", ANGULAR)
                .with("source/other/package.json", r#"{"name":"other"}"#)
                .with("source/other/angular.json", ANGULAR)
        };
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        let root = "source/apps/ui";
        for (member, local) in [
            (r#"{"name":"ui"}"#, false),
            (
                r#"{"name":"ui","dependencies":{"@angular/cli":"22"}}"#,
                true,
            ),
        ] {
            let host = TestHost::new(files(member));
            let projects = plugin
                .analyze(&host, &context, &[root, "source/other"])
                .projects();
            assert_eq!(projects.len(), 1);
            let project = &projects[0];
            assert_eq!(project.name, "ui");
            assert_eq!(project.root, root);
            let planned = plugin
                .plan(
                    &host,
                    &context,
                    root,
                    &[frontseat_plugin_test::left(root, ANGULAR)],
                )
                .answered();
            assert_eq!(planned.actions.len(), 2);
            for action in &planned.actions {
                let args = arguments(action);
                if local {
                    assert_eq!(args[..2], ["sh", "-c"]);
                }
                assert_eq!(
                    args[if local { 3 } else { 0 }],
                    "../../node_modules/.bin/ng"
                );
            }
            let coordinate = frontseat_plugin::javascript::installation("web");
            assert_eq!(project.requires[0].coordinate.as_ref(), Some(&coordinate));
            let handed = |into: &str| Handoff {
                coordinate: Some(coordinate.clone()),
                into: into.into(),
            };
            let actions = ["compile/web", "test/web"];
            plugin
                .arrange(&host, &context, root, &actions, &[handed("../..")])
                .answered();
            for wrong in [
                vec![],
                vec![handed(".")],
                vec![Handoff {
                    coordinate: Some(frontseat_plugin::javascript::installation("ui")),
                    ..handed("../..")
                }],
                vec![handed("../../other")],
                vec![handed("../.."), handed("../..")],
            ] {
                plugin
                    .arrange(&host, &context, root, &actions, &wrong)
                    .refused("missing-installation");
            }
        }
    }

    #[test]
    fn only_the_nearest_pnpm_lock_can_supply_the_cli() {
        let files = || {
            workspace(ANGULAR)
                .with("app/package.json", r#"{"name":"ui"}"#)
                .with("package.json", PACKAGE)
                .with("pnpm-lock.yaml", "importers: # members\n  app: {}\n")
        };
        let actions = analyze(files(), Profile::Development);
        assert_eq!(arguments(&actions[0])[0], "../node_modules/.bin/ng");
        assert!(analyze(
            files().with("app/pnpm-lock.yaml", "importers:\n  .: {}\n"),
            Profile::Development
        )
        .is_empty());
        // An unlisted package declaring its own CLI still needs its own install.
        let actions = analyze(
            workspace(ANGULAR).with("package.json", PACKAGE).with(
                "pnpm-lock.yaml",
                "importers:\n  other: {}\npackages:\n  app: {}\n",
            ),
            Profile::Development,
        );
        assert_eq!(arguments(&actions[0])[0], "node_modules/.bin/ng");
    }

    /// Each project of a workspace is built by `ng build`, in the
    /// configuration of the profile, leaving dist/<project> where nothing
    /// says otherwise and what its configuration's or target's outputPath
    /// says where one does, and each project with unit tests tested by `ng
    /// test` once, in CI; each observed, given the whole repository and the
    /// installation. The controls: a target the CLI serves and builds
    /// nothing of is no action, and a package without the CLI of its own,
    /// or without angular.json, is no project.
    #[test]
    fn each_application_is_built_and_tested_as_the_cli_does() {
        let actions = analyze(workspace(ANGULAR), Profile::Development);
        let names: Vec<&str> = actions.iter().map(|action| action.name.as_str()).collect();
        assert_eq!(names, ["compile/web", "test/web"]);
        assert_eq!(
            arguments(&actions[0]),
            [
                "node_modules/.bin/ng",
                "build",
                "web",
                "--configuration=development"
            ]
        );
        assert_eq!(actions[0].outputs[0].path, "dist/web/");
        assert!(!actions[0].outputs[0].optional);
        assert_eq!(
            arguments(&actions[1]),
            [
                "node_modules/.bin/ng",
                "test",
                "web",
                "--watch=false",
                "--reporters=default",
                "--reporters=junit",
                "--output-file=.frontseat-vitest.xml"
            ]
        );
        // Whether tests ran is what Vitest's own JUnit report says, which
        // the builder's Vitest writes where the test says, and which holds
        // no coverage.
        assert_eq!(
            actions[1].as_test().and_then(|test| test.report.as_ref()),
            Some(&frontseat_plugin::TestReport {
                source: Some(ResultSource::file(".frontseat-vitest.xml")),
                no_tests_exit_code: 0,
            })
        );
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        let ran = br#"<testsuites><testsuite name="src/app/app.spec.ts" tests="2"><testcase name="a"/><testcase name="b"/></testsuite></testsuites>"#;
        assert_eq!(
            plugin
                .test_result(&context, "app", "test/web", 0, ran)
                .answered()
                .test,
            Some(TestResult {
                executed: 2,
                complete: true
            })
        );
        assert_eq!(
            actions[1]
                .command
                .as_ref()
                .unwrap()
                .environment
                .get("CI")
                .map(String::as_str),
            Some("true")
        );
        // A library's builder is built as the CLI builds it, what it
        // leaves optional; a scope's @ is no part of an action's name.
        let library = ANGULAR
            .replace("@angular/build:application", "@angular/build:ng-packagr")
            .replace(r#""web": {"#, r#""@acme/ui": {"#);
        let built = &analyze(workspace(&library), Profile::Development)[0];
        assert_eq!(built.name, "compile/acme/ui");
        assert!(arguments(built).contains(&"@acme/ui".to_string()));
        assert!(built.outputs[0].optional);
        // A configuration's outputPath is over the target's.
        let configured =
            ANGULAR.replace(r#""browser": "src/main.ts""#, r#""outputPath": "out/dev""#);
        assert_eq!(
            analyze(workspace(&configured), Profile::Development)[0].outputs[0].path,
            "out/dev/"
        );
        assert!(actions
            .iter()
            .all(|action| action.inputs.contains(&Input::whole_repository())));
        let production = analyze(workspace(ANGULAR), Profile::Production);
        let archive = production.iter().find(|a| a.is_package()).unwrap();
        assert_eq!(archive.inputs, [Input::output("compile/web")]);
        assert_eq!(archive.outputs, [Output::required("web-angular.tar")]);
        assert!(arguments(&production[0]).contains(&"--configuration=production".to_string()));
        let placed = ANGULAR.replace(
            r#""browser": "src/main.ts""#,
            r#""browser": "src/main.ts", "outputPath": {"base": "out/web"}"#,
        );
        assert_eq!(
            analyze(workspace(&placed), Profile::Development)[0].outputs[0].path,
            "out/web/"
        );
        // Architect returned an effective option from the target's defaults.
        let defaults = ANGULAR
            .replace(r#""selected": true"#, r#""selected": false"#)
            .replace(
                r#""browser": "src/main.ts""#,
                r#""outputPath": "out/staging""#,
            );
        let chosen = &analyze(workspace(&defaults), Profile::Development)[0];
        assert_eq!(arguments(chosen), ["node_modules/.bin/ng", "build", "web"]);
        assert_eq!(chosen.outputs[0].path, "out/staging/");
        assert!(analyze(
            workspace(ANGULAR).with("app/package.json", r#"{"name":"web"}"#),
            Profile::Development
        )
        .is_empty());
        assert!(analyze(
            workspace(ANGULAR).without("app/angular.json"),
            Profile::Development
        )
        .is_empty());
    }

    #[test]
    fn the_effective_angular_test_runner_decides_whether_the_test_is_served() {
        for (chosen, refused) in [("karma", true), ("vitest", false)] {
            let target = format!(
                r#"{{"builder": "@angular/build:unit-test", "options": {{"runner":"{chosen}"}}}}"#,
            );
            let config = ANGULAR.replace(r#"{"builder": "@angular/build:unit-test"}"#, &target);
            let actions = analyze(workspace(&config), Profile::Development);
            let test = actions.iter().find(|a| a.name == "test/web").unwrap();
            assert_eq!(test.refusal.is_some(), refused, "{chosen}");
        }
    }

    /// Tests in Karma, and tests of a builder the plugin does not run, are
    /// refused by name, and alone: the test action says why, as a failure
    /// says it, and nothing else, and the project's compile is planned as
    /// it is; the control is the test as ng new writes it, which runs.
    #[test]
    fn a_test_the_plugin_does_not_run_is_refused_alone_by_name() {
        let analyze = |angular: String| analyze(workspace(&angular), Profile::Development);
        let control = analyze(ANGULAR.into());
        let test = control.iter().find(|a| a.name == "test/web").unwrap();
        assert!(test.refusal.is_none() && test.command.is_some());
        for (from, to, reason) in [
            (
                r#"{"builder": "@angular/build:unit-test"}"#,
                r#"{"builder": "@angular/build:unit-test", "options": {"runner": "karma"}}"#,
                "KARMA_NOT_SERVED",
            ),
            (
                "@angular/build:unit-test",
                "@angular-devkit/build-angular:karma",
                "KARMA_NOT_SERVED",
            ),
            (
                "@angular/build:unit-test",
                "@angular-builders/jest:run",
                "BUILDER_NOT_SERVED",
            ),
        ] {
            let actions = analyze(ANGULAR.replace(from, to));
            assert!(
                actions
                    .iter()
                    .any(|a| a.name == "compile/web" && a.refusal.is_none()),
                "{actions:?}"
            );
            let test = actions.iter().find(|a| a.name == "test/web").unwrap();
            let refusal = test.refusal.as_ref().expect("the test is refused");
            // Its ErrorInfo: the reason, in the plugin's domain.
            let said = String::from_utf8_lossy(&refusal.details[0].value).into_owned();
            assert!(
                said.contains(reason) && said.contains("angular.plugins.frontseat.dev"),
                "{said}"
            );
            assert!(
                test.command.is_none()
                    && test.inputs.is_empty()
                    && test.outputs.is_empty()
                    && test.tools.is_empty()
            );
            assert!(matches!(test.kind, Some(ActionKind::Test(_))));
        }
    }

    /// A project's name that no action may hold or that ng would read as
    /// an option, two projects whose names are one action's, and a build
    /// that writes out of the package, where nothing it leaves is kept, are
    /// refused by name; the controls are the workspace as ng new writes it,
    /// and a name with a hyphen within it.
    #[test]
    fn what_the_plugin_does_not_run_is_refused_by_name() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        let analyze = |angular: String| {
            plugin.plan(
                &TestHost::new(workspace(ANGULAR)),
                &context,
                "app",
                &[frontseat_plugin_test::left("app", &angular)],
            )
        };
        analyze(ANGULAR.into()).answered();
        for (from, to, reason) in [
            (r#""web": {"#, r#""a web": {"#, "project-name-not-served"),
            (r#""web": {"#, r#""-web": {"#, "project-name-not-served"),
            (r#""web": {"#, r#""--help": {"#, "project-name-not-served"),
            (
                r#""outputPath": {}"#,
                r#""outputPath": {}"#,
                "output-outside-not-served",
            ),
        ] {
            let angular = ANGULAR.replace(from, to).replace(
                r#""browser": "src/main.ts""#,
                if reason == "output-outside-not-served" {
                    r#""browser": "src/main.ts", "outputPath": "../dist""#
                } else {
                    r#""browser": "src/main.ts""#
                },
            );
            analyze(angular).refused(reason);
        }
        let collide = ANGULAR.replace(r#""web": {"#, r#""@acme/ui": {"#).replace(
            r#""projects": {"#,
            r#""projects": {"acme/ui": {"targets": {}},"#,
        );
        let refused = analyze(collide).refused("project-name-not-served");
        assert!(
            refused.message.contains("@acme/ui and acme/ui"),
            "{}",
            refused.message
        );
        analyze(ANGULAR.replace(r#""web": {"#, r#""we-b": {"#)).answered();
        analyze("{\"projects\": {".into()).refused("invalid-evaluation");
    }

    /// No script of the package is read: a build script that gives ng
    /// build another output path, or none at all, changes nothing of
    /// what each application is built as, which angular.json says.
    #[test]
    fn a_build_script_changes_nothing_of_what_ng_builds() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        let scripted = |scripts: &str| {
            workspace(ANGULAR).with(
                "app/package.json",
                format!(r#"{{"name":"web","scripts":{{{scripts}}},"devDependencies":{{"@angular/cli":"22.3.0"}}}}"#),
            )
        };
        let analyze = |scripts: &str| {
            plugin
                .analyze(&TestHost::new(scripted(scripts)), &context, &["app"])
                .projects()
        };
        let none = analyze("");
        assert!(!none.is_empty());
        for build in [
            r#""build":"ng build --output-path out""#,
            r#""build":"ng build --outputPath=out""#,
        ] {
            assert_eq!(analyze(build), none, "{build}");
        }
    }

    /// The unit-test builder writes its report to a file
    /// from version 21 on, regardless of the requested version range.
    #[test]
    fn a_unit_test_builder_before_21_has_its_tests_refused_by_name() {
        let tested = |major: u32| {
            let model = ANGULAR.replace(
                r#""builderMajor": 22"#,
                &format!(r#""builderMajor": {major}"#),
            );
            let files = workspace(&model).with(
                "app/package.json",
                r#"{"name":"web","devDependencies":{"@angular/cli":"22","@angular/build":">=17"}}"#,
            );
            let actions = analyze(files, Profile::Development);
            actions.into_iter().find(|a| a.name == "test/web").unwrap()
        };
        let missing = analyze(
            workspace(&ANGULAR.replace(r#""builderMajor": 22,"#, "")),
            Profile::Development,
        );
        assert!(missing[0].command.is_some());
        assert!(missing[1].refusal.is_some());
        for range in [21, 22] {
            let control = tested(range);
            assert!(
                control.refusal.is_none() && control.command.is_some(),
                "{range}"
            );
        }
        for range in [17, 19, 20] {
            let refused = tested(range);
            let refusal = Error::from_status(refused.refusal.clone().expect("the test is refused"));
            assert_eq!(
                (refusal.reason.as_str(), refusal.path.as_str()),
                ("unit-test-builder-not-served", "app/package.json"),
                "{range}"
            );
            assert!(refusal.message.contains("21"), "{}", refusal.message);
            assert!(refused.command.is_none() && matches!(refused.kind, Some(ActionKind::Test(_))));
        }
    }
}
