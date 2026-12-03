use frontseat_plugin::javascript::{self, Build, Package, Runner};
use frontseat_plugin::kinds;
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::join;
use serde::Deserialize;
use std::collections::BTreeMap;

/// The plugin: an Angular workspace, built and tested by the Angular CLI.
pub(crate) const ANGULAR: Runner = Runner {
    name: "angular",
    tool: "The Angular CLI",
    kind: "angular-workspace",
    uses: &["@angular/cli"],
    actions,
    plan: None,
};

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

/// The options of `ng build` that say where it writes, which a build
/// script may give it.
const OUTPUT_PATH: [&str; 2] = ["--output-path", "--outputPath"];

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
/// by `ng build`, as angular.json says, whatever its build script runs, a
/// build script that gives ng an output path refused by name, and each project tested by Vitest through `ng test`,
/// with the CLI of the package's installation. What the CLI and its
/// builders read (each project's sources, styles, assets, tsconfig files
/// and what they extend, PostCSS and browserslist configuration, what is
/// installed) only they know: each action is given the whole repository
/// and the installation, and kept by what it was seen to read.
fn actions(repo: &Repository, root: &str, package: &Package) -> Result<Vec<Action>, Error> {
    if !package.depends_on("@angular/cli") {
        return Ok(Vec::new());
    }
    let path = join(root, "angular.json");
    let Some(workspace) = javascript::jsonc::<Workspace>(repo, &path)? else {
        return Ok(Vec::new());
    };
    // Each application is built as angular.json says, and not as the
    // build script runs ng: one that moves where it writes would pass
    // keeping nothing of what it wrote.
    let moved = Build::of(repo, root, package)?
        .filter(|build| build.runs("ng"))
        .and_then(|build| build.gives("ng", &OUTPUT_PATH).map(str::to_string));
    if let Some(option) = moved {
        return Err(javascript::unread_option(
            &join(root, "package.json"),
            ("ng", &option),
            "Say where each application is written in angular.json (outputPath), which ng build follows.",
        ));
    }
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
            actions.push(compile(root, (name, piece), build, configuration, package)?);
        }
        if let Some(test) = project.architect.get("test") {
            actions.push(self::test(&path, (name, piece), test, package)?);
        }
    }
    Ok(actions)
}

/// The CLI, `ng`, as the package's installation holds it.
fn ng(name: String, arguments: Vec<String>, package: &Package) -> Action {
    javascript::observed(name, javascript::exec("ng", arguments), package)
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
    package: &Package,
) -> Result<Action, Error> {
    let mut arguments = vec!["build".to_string(), name.to_string()];
    let chosen: Vec<&str> = if build.configurations.contains_key(configuration) {
        arguments.push(format!("--configuration={configuration}"));
        vec![configuration]
    } else {
        build
            .default_configuration
            .as_deref()
            .map(|chosen| chosen.split(',').map(str::trim).collect())
            .unwrap_or_default()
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
    path: &str,
    (name, piece): (&str, &str),
    test: &Target,
    package: &Package,
) -> Result<Action, Error> {
    let named = format!("{}/{piece}", kinds::TEST);
    let karma = KARMA.contains(&test.builder.as_str())
        || (test.builder == UNIT_TEST && test.options.runner.as_deref() == Some("karma"));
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
    let arguments = vec!["test".into(), name.into(), "--watch=false".into()];
    let mut action = ng(named, arguments, package).test();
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
                "npm",
                "exec",
                "--offline",
                "--",
                "ng",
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
                "npm",
                "exec",
                "--offline",
                "--",
                "ng",
                "test",
                "web",
                "--watch=false"
            ]
        );
        assert!(actions[1].as_test().is_some());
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
        assert_eq!(arguments(chosen)[5..], ["build", "web"]);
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

    /// A build script that runs ng build and says where it writes
    /// (`--output-path`) is refused by name, since each application is
    /// built as angular.json says; the controls: one that runs ng build in
    /// another configuration, and one that writes nowhere else.
    #[test]
    fn a_build_script_that_moves_where_ng_writes_is_refused_by_name() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        let scripted = |build: &str| {
            workspace(ANGULAR).with(
                "app/package.json",
                format!(r#"{{"name":"web","scripts":{{"build":"{build}"}},"devDependencies":{{"@angular/cli":"22.3.0"}}}}"#),
            )
        };
        let analyze =
            |build: &str| plugin.analyze(&TestHost::new(scripted(build)), &context, &["app"]);
        analyze("ng build").answered();
        analyze("ng build --configuration production").answered();
        // What another command gives another tool is no option of ng's.
        analyze("ng build && cpy dist --output-path out").answered();
        for build in ["ng build --output-path out", "ng build --outputPath=out"] {
            analyze(build).refused("build-arguments-not-served");
        }
    }
}
