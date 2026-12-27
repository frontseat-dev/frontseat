use frontseat_plugin::prelude::*;
use frontseat_plugin_test::{outputs, said, sources, Files, TestHost, TestPlugin};

const MANIFEST: &str = r#"{"name":"catalog","devDependencies":{"storybook":"11.1.0","@storybook/test-runner":"*","@storybook/addon-vitest":"*"},"scripts":{"build-storybook":"exit 73","storybook":"exit 74","test":"exit 75"}}"#;

fn site() -> Files {
    Files::new().with("web/package.json", MANIFEST)
}

fn projects(files: Files, profile: Profile) -> Vec<Project> {
    let plugin = TestPlugin::new(crate::served());
    plugin
        .analyze(&TestHost::new(files), &plugin.context(profile), &["web"])
        .projects()
}

#[test]
fn the_static_site_reads_the_hidden_configuration_and_uses_the_installed_cli() {
    for extension in ["js", "ts", "cjs", "mjs", "mts", "cts", "jsx", "tsx"] {
        let file = format!("web/.storybook/main.{extension}");
        let found = projects(
            site().with(&file, "export default {};"),
            Profile::Development,
        );
        assert_eq!(found.len(), 1, "{file}");
        let project = &found[0];
        assert_eq!(said(project), ("web", "catalog", "storybook-site"));
        assert_eq!(project.actions.len(), 1);
        let build = &project.actions[0];
        assert_eq!(build.name, "compile");
        assert!(matches!(build.kind, Some(ActionKind::Build(_))));
        assert_eq!(
            build.command.as_ref().unwrap().arguments,
            [
                "node_modules/.bin/storybook",
                "build",
                "--output-dir",
                "storybook-static",
                "--disable-telemetry"
            ]
        );
        assert_eq!(
            sources(build),
            [".storybook/**", "!.storybook/**/node_modules/**"]
        );
        assert_eq!(build.outputs, [Output::required("storybook-static/")]);
    }
}

#[test]
fn no_site_without_both_the_configuration_and_the_cli() {
    assert!(projects(
        site().with("web/.storybook/preview.ts", ""),
        Profile::Development
    )
    .is_empty());
    let script = Files::new().with("web/package.json", r#"{"name":"web","scripts":{"storybook":"storybook dev"},"dependencies":{"@storybook/react":"11"}}"#)
        .with("web/.storybook/main.js", "");
    assert!(projects(script, Profile::Development).is_empty());
}

#[test]
fn production_ships_only_the_static_site() {
    let found = projects(
        site().with("web/.storybook/main.ts", ""),
        Profile::Production,
    );
    let actions = &found[0].actions;
    assert_eq!(actions.len(), 2);
    let package = &actions[1];
    assert_eq!(package.name, "package");
    assert_eq!(outputs(package), ["storybook-static.tar"]);
    assert_eq!(package.inputs, [Input::output("compile")]);
}

#[test]
fn a_locked_site_uses_the_nearest_installation() {
    let member = || {
        site()
            .with("web/.storybook/main.ts", "")
            .with("package.json", r#"{"name":"parent"}"#)
            .with("pnpm-lock.yaml", "importers:\n  .: {}\n  web: {}\n")
    };
    let sites = projects(member(), Profile::Production);
    assert_eq!(sites.len(), 1);
    let project = &sites[0];
    assert_eq!(project.name, "catalog");
    assert_eq!(
        project.requires[0].coordinate.as_ref().unwrap().name,
        "parent"
    );
    assert_eq!(project.actions.len(), 2);
    let command = project.actions[0].command.as_ref().unwrap();
    assert!(command
        .arguments
        .iter()
        .any(|arg| arg == "../node_modules/.bin/storybook"));
    let unlisted = member().with("pnpm-lock.yaml", "importers:\n  .: {}\n");
    assert!(projects(unlisted, Profile::Development).is_empty());
    let nested = member().with("web/pnpm-lock.yaml", "importers:\n  .: {}\n");
    assert_eq!(
        projects(nested, Profile::Development)[0].requires[0]
            .coordinate
            .as_ref()
            .unwrap()
            .name,
        "catalog"
    );
}

#[test]
fn angular_architect_workspaces_are_left_to_their_own_builder() {
    let workspace = || {
        site()
            .with("web/.storybook/main.ts", "")
            .with("web/angular.json", "{}")
    };
    let angular = workspace().with(
        "web/package.json",
        r#"{"name":"web","devDependencies":{"storybook":"11","@storybook/angular":"11"}}"#,
    );
    assert!(projects(angular, Profile::Development).is_empty());
    assert_eq!(projects(workspace(), Profile::Development).len(), 1);
}
