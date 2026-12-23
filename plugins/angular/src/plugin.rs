use frontseat_plugin::javascript::{self, Package, Runner};
use frontseat_plugin::kinds;
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{beneath, join, up_from};
use serde::Deserialize;
use std::collections::BTreeMap;

/// The plugin: an Angular workspace, built and tested by the Angular CLI.
const ANGULAR: Runner = Runner {
    name: "angular",
    tool: "The Angular CLI",
    kind: "angular-workspace",
    uses: &["@angular/cli"],
    actions,
    plan: None,
    test_report: Some(frontseat_plugin::reports::junit),
    options: Vec::new,
};

pub(crate) struct Angular;

struct Member {
    installation: Package,
    up: String,
}

// Only a locked importer receives links from pnpm. Read just the keys in
// pnpm's two-space layout, as the pnpm plugin does for large locks.
fn member(repo: &Repository, root: &str) -> Result<Option<Member>, Error> {
    if root.is_empty() || repo.read(&join(root, "angular.json"))?.is_none() {
        return Ok(None);
    }
    let Some(install) = javascript::install_of(repo, root)? else {
        return Ok(None);
    };
    let Some(relative) = beneath(&install.root, root) else {
        return Ok(None);
    };
    if install.manager != javascript::Manager::Pnpm {
        return Ok(None);
    }
    let Some(lock) = repo.text(&join(&install.root, javascript::PNPM_LOCK))? else {
        return Ok(None);
    };
    let mut importers = false;
    let listed = lock.lines().any(|line| {
        if line.trim().is_empty() || line.trim_start().starts_with('#') {
            return false;
        }
        if !line.starts_with(' ') {
            importers = line.starts_with("importers:");
        }
        importers
            && line
                .strip_prefix("  ")
                .filter(|key| !key.starts_with(' '))
                .and_then(|key| key.rsplit_once(':'))
                .is_some_and(|(key, _)| key.trim().trim_matches(['\'', '"']) == relative)
    });
    if !listed {
        return Ok(None);
    }
    let Some(package) = repo.json::<Package>(&join(&install.root, "package.json"))? else {
        return Ok(None);
    };
    Ok(Some(Member {
        installation: package.value.at(&install.root),
        up: up_from(relative)?,
    }))
}

impl Plugin for Angular {
    fn describe(&self) -> Description {
        ANGULAR.describe()
    }

    fn analyze(&self, repo: &Repository, root: &str) -> Result<Analysis, Error> {
        let Some(member) = member(repo, root)? else {
            return ANGULAR.analyze(repo, root);
        };
        let Some(package) = repo.json::<Package>(&join(root, "package.json"))? else {
            return Ok(Analysis::default());
        };
        let package = package.value.at(root);
        let local = package.depends_on("@angular/cli");
        if !local && !member.installation.depends_on("@angular/cli") {
            return Ok(Analysis::default());
        }
        let cli = Cli {
            member: &package,
            installation: &member.installation,
            prefix: &member.up,
            prefer_local: local,
            builder: if package.depends_on("@angular/build") {
                &package
            } else {
                &member.installation
            },
        };
        let actions = workspace_actions(repo, root, &cli)?;
        if actions.is_empty() {
            return Ok(Analysis::default());
        }
        let mut analysis =
            javascript::runs_installed(root, member.installation, ANGULAR.kind, actions);
        analysis.projects[0].name = package.name.unwrap_or_default();
        Ok(analysis)
    }

    fn arrange(
        &self,
        repo: &Repository,
        root: &str,
        actions: &[String],
        handed: &[Handoff],
    ) -> Result<Vec<File>, Error> {
        let Some(member) = member(repo, root)? else {
            return ANGULAR.arrange(repo, root, actions, handed);
        };
        let manifest = join(root, "package.json");
        let expected = member.installation.requires_installation(&manifest);
        if matches!(handed, [one] if one.coordinate == expected.coordinate && one.into == member.up.trim_end_matches('/'))
        {
            return Ok(Vec::new());
        }
        Err(Error::invalid(
            "missing-installation",
            &manifest,
            "The Angular CLI requires the pnpm installation at the workspace root",
            "List pnpm beside angular and install the workspace from its lock.",
        ))
    }

    fn test_result(&self, report: &ToolReport, exit_code: i32) -> Result<TestResult, Error> {
        ANGULAR.test_result(report, exit_code)
    }
}

struct Cli<'a> {
    member: &'a Package,
    installation: &'a Package,
    prefix: &'a str,
    prefer_local: bool,
    builder: &'a Package,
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

/// The lowest major of `@angular/build` the package's range for it can
/// install, where the range holds its major: one release (`20.3.0`,
/// `=20.3.0`) or a caret or tilde range of one (`^20.3.0`, `~20.3.0`),
/// none of which installs another major. None where the package names
/// none, or its range says no one major (`>=20`, `latest`).
fn lowest_major(package: &Package) -> Option<u64> {
    let range = package
        .dev_dependencies
        .get("@angular/build")
        .or_else(|| package.dependencies.get("@angular/build"))?;
    let release = range.strip_prefix(['^', '~', '=']).unwrap_or(range);
    frontseat_plugin::tool_version::major(release)
}

const HELP: &str = "Test projects with @angular/build:unit-test on Vitest, and name each project in letters, digits and ._~+-/ alone.";

/// `angular.json`, as far as what is built and tested goes.
#[derive(Deserialize)]
struct Workspace {
    #[serde(default)]
    projects: BTreeMap<String, AngularProject>,
}

#[derive(Deserialize)]
struct AngularProject {
    /// Its targets, which `angular.json` calls `architect` or `targets`.
    #[serde(default, alias = "targets")]
    architect: BTreeMap<String, Target>,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct Target {
    #[serde(default)]
    builder: String,
    #[serde(default)]
    options: TargetOptions,
    #[serde(default)]
    configurations: BTreeMap<String, TargetOptions>,
    default_configuration: Option<String>,
}

impl Target {
    fn default_configurations(&self) -> impl DoubleEndedIterator<Item = &str> {
        self.default_configuration
            .iter()
            .flat_map(|configurations| configurations.split(',').map(str::trim))
    }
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
fn actions(repo: &Repository, root: &str, package: &Package) -> Result<Vec<Action>, Error> {
    if !package.depends_on("@angular/cli") {
        return Ok(Vec::new());
    }
    workspace_actions(
        repo,
        root,
        &Cli {
            member: package,
            installation: package,
            prefix: "",
            prefer_local: false,
            builder: package,
        },
    )
}

fn workspace_actions(repo: &Repository, root: &str, package: &Cli) -> Result<Vec<Action>, Error> {
    let path = join(root, "angular.json");
    let Some(workspace) = javascript::jsonc::<Workspace>(repo, &path)? else {
        return Ok(Vec::new());
    };
    let configuration = match repo.profile()? {
        Profile::Production => "production",
        _ => "development",
    };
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
        if let Some(build) = project.architect.get("build") {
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
        if let Some(test) = project.architect.get("test") {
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
    let mut command = javascript::entry("ng", arguments);
    command.arguments[0].insert_str(0, package.prefix);
    // A hoisted install can place even a directly declared CLI at
    // the root. Pass both paths and every CLI argument as data.
    if package.prefer_local {
        const SELECT: &str = r#"if [ -x node_modules/.bin/ng ]; then exec node_modules/.bin/ng "$@"; fi; exec "$0" "$@""#;
        command
            .arguments
            .splice(0..0, ["sh", "-c", SELECT].map(String::from));
    }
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
    let chosen: Vec<&str> = if build.configurations.contains_key(configuration) {
        arguments.push(format!("--configuration={configuration}"));
        vec![configuration]
    } else {
        build.default_configurations().collect()
    };
    let written = chosen
        .iter()
        .rev()
        .filter_map(|chosen| build.configurations.get(*chosen))
        .find_map(|options| options.output_path.as_ref())
        .or(build.options.output_path.as_ref())
        .map_or_else(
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
    let runner = test
        .default_configurations()
        .rev()
        .filter_map(|configuration| test.configurations.get(configuration))
        .find_map(|options| options.runner.as_deref())
        .or(test.options.runner.as_deref());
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
    // The builder writes its report to a file from 21 on: a range of an
    // older major can install no release that does.
    if let Some(major) = lowest_major(package.builder).filter(|major| *major < REPORTS_FROM) {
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
      // As ng new writes it.
      "version": 1,
      "projects": {
        "web": {
          "root": "",
          "architect": {
            "build": {
              "builder": "@angular/build:application",
              "options": {"browser": "src/main.ts"},
              "configurations": {"production": {}, "development": {}},
              "defaultConfiguration": "production",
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
        plugin
            .analyze(&TestHost::new(files), &context, &["app"])
            .projects()
            .into_iter()
            .flat_map(|project| project.actions)
            .collect()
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
    fn pnpm_members_use_the_install_at_the_locked_root() {
        let files = |member: &str| {
            Files::new()
                .with("source/package.json", PACKAGE)
                .with(
                    "source/pnpm-lock.yaml",
                    "lockfileVersion: '9.0'\nimporters:\n  .:\n  'apps/ui': {}\n",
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
            assert_eq!(project.actions.len(), 2);
            for action in &project.actions {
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
        let configured = ANGULAR.replace(
            r#""development": {}"#,
            r#""development": {"outputPath": "out/dev"}"#,
        );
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
        // Of several default configurations, the last that sets
        // outputPath says where the build writes, as ng applies them in
        // turn.
        let defaults = ANGULAR
            .replace(
                r#""production": {}"#,
                r#""production": {"outputPath": "out/prod"}"#,
            )
            .replace(
                r#""development": {}"#,
                r#""staging": {"outputPath": "out/staging"}, "qa": {}"#,
            )
            .replace(
                r#""defaultConfiguration": "production""#,
                r#""defaultConfiguration": "production,staging,qa""#,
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

    /// Angular applies each default configuration in order. The last one
    /// to name the runner decides whether the plugin may run the test.
    #[test]
    fn the_effective_angular_test_runner_decides_whether_the_test_is_served() {
        for (chosen, refused) in [("browser, common", true), ("browser, node", false)] {
            let target = format!(
                r#"{{"builder": "@angular/build:unit-test", "defaultConfiguration": "{chosen}", "configurations": {{"browser": {{"runner": "karma"}}, "node": {{"runner": "vitest"}}, "common": {{"watch": false}}}}}}"#,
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
            plugin.analyze(&TestHost::new(workspace(&angular)), &context, &["app"])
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
            r#""projects": {"acme/ui": {"architect": {}},"#,
        );
        let refused = analyze(collide).refused("project-name-not-served");
        assert!(
            refused.message.contains("@acme/ui and acme/ui"),
            "{}",
            refused.message
        );
        analyze(ANGULAR.replace(r#""web": {"#, r#""we-b": {"#)).answered();
        analyze("{\"projects\": {".into()).refused("invalid-json");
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
    /// (`--output-file`) from `@angular/build` 21 on: a package whose
    /// range for it holds an older major has its tests refused by name,
    /// alone, saying the release that serves them. The controls: 21 and
    /// later, and a range whose lowest release is not known, run.
    #[test]
    fn a_unit_test_builder_before_21_has_its_tests_refused_by_name() {
        let tested = |range: &str| {
            let package = format!(
                r#"{{"name":"web","devDependencies":{{"@angular/cli":"22.3.0","@angular/build":"{range}"}}}}"#
            );
            let files = Files::new()
                .with("app/package.json", package)
                .with("app/angular.json", ANGULAR);
            let actions = analyze(files, Profile::Development);
            actions.into_iter().find(|a| a.name == "test/web").unwrap()
        };
        for range in ["^21.0.0", "22.3.0", "~21.2.1", ">=20.0.0", "latest"] {
            let control = tested(range);
            assert!(
                control.refusal.is_none() && control.command.is_some(),
                "{range}"
            );
        }
        for range in ["^20.3.0", "~20.1.0", "20.0.0", "=19.2.0", "^17"] {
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
