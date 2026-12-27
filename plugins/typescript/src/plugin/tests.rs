use frontseat_plugin::prelude::*;
use frontseat_plugin_test::{left, Answer, Files, TestContext, TestHost, TestPlugin};

const PACKAGE: &str = r#"{"name":"web","devDependencies":{"typescript":"7.0.2"}}"#;

/// A package of TypeScript at `app` that holds `tsconfig.json`.
fn package() -> Files {
    Files::new()
        .with("app/package.json", PACKAGE)
        .with("app/tsconfig.json", "{}")
}

fn context() -> TestContext {
    TestPlugin::new(crate::served())
        .context(Profile::Development)
        .root("/r")
}

fn analyzed(
    files: Files,
    projects: Option<&[&str]>,
) -> Answer<frontseat_plugin::wire::AnalyzeResponse> {
    let plugin = TestPlugin::new(crate::served());
    let mut context = context();
    if let Some(projects) = projects {
        context = context.option(
            "projects",
            Value::StringList(projects.iter().map(|project| (*project).into()).collect()),
        );
    }
    plugin.analyze(&TestHost::new(files), &context, &["app"])
}

/// What the plugin plans of the package of `files`, its evaluation having
/// said `configs`: each configuration as TypeScript resolved it, beneath
/// the root /r.
fn planned(files: Files, configs: &str) -> Answer<frontseat_plugin::wire::PlanResponse> {
    planned_at(files, "app", configs)
}

/// What the plugin plans of the package at `root` of `files`, its
/// evaluation having said `configs`.
fn planned_at(
    files: Files,
    root: &str,
    configs: &str,
) -> Answer<frontseat_plugin::wire::PlanResponse> {
    let plugin = TestPlugin::new(crate::served());
    let context = context();
    plugin.plan(
        &TestHost::new(files),
        &context,
        root,
        &[left(root, &format!(r#"{{"configs":{{{configs}}}}}"#))],
    )
}

/// A configuration at `path` beneath /r, of `options`, compiling `files`.
fn config(path: &str, options: &str, files: &[&str]) -> String {
    let files: Vec<String> = files.iter().map(|file| format!(r#""/r/{file}""#)).collect();
    format!(
        r#""/r/{path}":{{"compilerOptions":{{{options}}},"files":[{}]}}"#,
        files.join(",")
    )
}

/// Each output of the plan's one compile: its path, and whether it is
/// required.
fn outputs(plan: &frontseat_plugin::wire::PlanResponse) -> Vec<(&str, bool)> {
    plan.actions[0]
        .outputs
        .iter()
        .map(|output| (output.path.as_str(), !output.optional))
        .collect()
}

/// A package that depends on TypeScript and holds tsconfig.json is
/// evaluated by TypeScript, which is asked how it reads the projects
/// `tsc --build` builds, observed, given the whole repository and its own
/// installation, whatever its scripts say: a build script that runs tsc
/// over another configuration, or none, changes nothing. The controls:
/// a package with no tsconfig.json, and one that does not depend on
/// TypeScript, are no project.
#[test]
fn a_package_that_holds_a_tsconfig_is_evaluated_by_typescript_whatever_its_scripts_say() {
    for manifest in [
        PACKAGE,
        r#"{"name":"web","scripts":{"build":"tsc -p tsconfig.build.json --outDir lib"},"devDependencies":{"typescript":"7.0.2"}}"#,
        r#"{"name":"web","scripts":{"build":"vite build"},"devDependencies":{"typescript":"7.0.2"}}"#,
    ] {
        let files = package().with("app/package.json", manifest);
        let projects = analyzed(files, None).projects();
        assert_eq!(projects.len(), 1, "{manifest}");
        assert_eq!(projects[0].kind, "typescript-project");
        let evaluate = &projects[0].actions[0];
        assert_eq!(projects[0].actions.len(), 1);
        assert!(evaluate.as_evaluation().is_some());
        assert!(evaluate.inputs.contains(&Input::whole_repository()));
        let arguments = &evaluate.command.as_ref().unwrap().arguments;
        assert_eq!(arguments[..3], ["node", "--input-type=module", "-e"]);
        assert!(arguments[3].contains(r#"'--showConfig'"#));
        assert_eq!(
            arguments[4..],
            [".frontseat-typescript.json", "../", "/r", "tsconfig.json"]
        );
    }
    for files in [
        Files::new().with("app/package.json", PACKAGE),
        package().with(
            "app/package.json",
            r#"{"name":"web","scripts":{"build":"tsc"}}"#,
        ),
    ] {
        assert!(analyzed(files, None).projects().is_empty());
    }
}

/// The projects `tsc --build` builds are what the plugin's option names,
/// a directory being its tsconfig.json; where it names none the package
/// is no project, and where the package holds some and not others it is
/// refused by name. The control: the default, tsconfig.json.
#[test]
fn the_projects_tsc_builds_are_what_the_option_names() {
    let files = || {
        package()
            .with("app/tsconfig.build.json", "{}")
            .with("app/lib/tsconfig.json", "{}")
    };
    let projects = analyzed(files(), Some(&["tsconfig.build.json", "lib"])).projects();
    let arguments = &projects[0].actions[0].command.as_ref().unwrap().arguments;
    assert_eq!(
        arguments[4..],
        [
            ".frontseat-typescript.json",
            "../",
            "/r",
            "tsconfig.build.json",
            "lib"
        ]
    );
    assert!(analyzed(files(), Some(&[])).projects().is_empty());
    analyzed(files(), Some(&["tsconfig.build.json", "tsconfig.esm.json"]))
        .refused("missing-project");
    let plugin = TestPlugin::new(crate::served());
    let context = context().option(
        "projects",
        Value::StringList(vec!["tsconfig.build.json".into()]),
    );
    let planned = plugin
        .plan(
            &TestHost::new(files()),
            &context,
            "app",
            &[left(
                "app",
                &format!(
                    r#"{{"configs":{{{}}}}}"#,
                    config(
                        "app/tsconfig.build.json",
                        r#""outDir":"/r/app/lib""#,
                        &["app/src/index.ts"]
                    )
                ),
            )],
        )
        .answered();
    assert_eq!(
        planned.actions[0].command.as_ref().unwrap().arguments,
        ["node_modules/.bin/tsc", "--build", "tsconfig.build.json"]
    );
}

/// The compile is `tsc --build`, observed, keeping, required, where
/// TypeScript said each configuration of the package's own writes its
/// JavaScript (`outDir`) and its declarations (`declarationDir`, else
/// `outDir`), through the projects it references, a place beneath
/// another kept once; and its build information, optional, where
/// TypeScript places it. A configuration of another package that it
/// references is that package's: nothing of it is kept here.
#[test]
fn the_compile_keeps_where_typescript_said_each_configuration_writes() {
    let configs = [
        config(
            "app/tsconfig.json",
            r#""outDir":"/r/app/dist","declarationDir":"/r/app/types","declaration":true,"rootDir":"/r/app/src""#,
            &["app/src/a.ts"],
        ),
        config(
            "app/lib/tsconfig.json",
            r#""outDir":"/r/app/dist/lib","composite":true,"declaration":true,"incremental":true"#,
            &["app/lib/b.ts"],
        ),
        config(
            "shared/tsconfig.json",
            r#""outDir":"/r/shared/out""#,
            &["shared/c.ts"],
        ),
    ]
    .join(",");
    let planned = planned(package(), &configs).answered();
    let compile = &planned.actions[0];
    assert_eq!(planned.actions.len(), 1);
    assert_eq!(
        compile.command.as_ref().unwrap().arguments,
        [
            "node_modules/.bin/tsc",
            "--build",
            "lib/tsconfig.json",
            "tsconfig.json",
            "../shared/tsconfig.json"
        ]
    );
    assert!(compile.inputs.contains(&Input::whole_repository()));
    assert_eq!(
        outputs(&planned),
        [
            ("dist/", true),
            ("types/", true),
            ("tsconfig.tsbuildinfo", false)
        ]
    );
}

/// A check has no outputs. An emitting project keeps what it declares,
/// including an explicit outFile or a declaration-only directory.
#[test]
fn what_tsc_writes_is_what_each_configuration_emits() {
    for (options, files, want) in [
        (
            r#""noEmit":true,"outDir":"/r/app/dist""#,
            &["app/src/a.ts"][..],
            &[][..],
        ),
        (
            r#""outDir":"/r/app/dist""#,
            &["app/src/a.d.ts", "app/src/b.d.css.ts"],
            &[("dist/tsconfig.tsbuildinfo", false)],
        ),
        (r#""outDir":"/r/app/dist""#, &[], &[]),
        (
            r#""outFile":"/r/app/out/app.bundle","declaration":true"#,
            &["app/src/a.ts"],
            &[
                ("out/app.bundle", true),
                ("out/app.bundle.d.ts", true),
                ("out/app.bundle.tsbuildinfo", false),
            ],
        ),
        (
            r#""outDir":"/r/app/o","declaration":true,"declarationDir":"/r/app/types""#,
            &["app/src/d.json"],
            &[],
        ),
        (r#""declaration":true"#, &["app/src/d.json"], &[]),
        (
            r#""emitDeclarationOnly":true,"declaration":true,"declarationDir":"/r/app/types""#,
            &["app/src/a.ts"],
            &[("types/", true), ("tsconfig.tsbuildinfo", false)],
        ),
        (
            r#""outFile":"/r/app/out/bundle.js","declaration":true,"sourceMap":true,"declarationMap":true"#,
            &["app/src/a.ts"],
            &[
                ("out/bundle.js.map", true),
                ("out/bundle.js", true),
                ("out/bundle.d.ts.map", true),
                ("out/bundle.d.ts", true),
                ("out/bundle.tsbuildinfo", false),
            ],
        ),
    ] {
        let planned = planned(package(), &config("app/tsconfig.json", options, files)).answered();
        let kept = planned.actions.first().map_or_else(Vec::new, |action| {
            action
                .outputs
                .iter()
                .map(|output| (output.path.as_str(), !output.optional))
                .collect()
        });
        assert_eq!(kept, want, "{options} {files:?}");
    }
}

/// A check with incremental compilation keeps no build information.
#[test]
fn a_check_with_incremental_compilation_keeps_no_build_information() {
    let planned = planned(
        package().with("app/cache/x.tsbuildinfo", "{}"),
        &config(
            "app/tsconfig.json",
            r#""noEmit":true,"outDir":"/r/app/dist","incremental":true,"tsBuildInfoFile":"/r/app/cache/x.tsbuildinfo""#,
            &["app/src/a.ts"],
        ),
    ).answered();
    assert_eq!(planned.actions[0].name, "check");
    assert!(outputs(&planned).is_empty());
    assert_eq!(
        &planned.actions[0].command.as_ref().unwrap().arguments[4..],
        ["--", "--noEmit", "1tsconfig.json"]
    );
}

/// A configuration of the package's own that writes out of the package,
/// out of the root every action runs at, at its own directory or into its
/// installation, where nothing written is kept, is refused by name; so is
/// one that names nowhere for what it emits, under which tsc writes
/// beside each source, and build information a build elsewhere left
/// where tsc would write it. The controls: the same written beneath the
/// package, and with no build information there.
#[test]
fn what_tsc_writes_where_it_is_not_kept_is_refused_by_name() {
    planned(
        package(),
        &config(
            "app/tsconfig.json",
            r#""outDir":"/r/app/dist""#,
            &["app/a.ts"],
        ),
    )
    .answered();
    for out_dir in [
        "/r/dist",
        "/rapp/dist",
        "/elsewhere/dist",
        "/r/app",
        "/r/app/node_modules/out",
    ] {
        let options = format!(r#""outDir":"{out_dir}""#);
        planned(
            package(),
            &config("app/tsconfig.json", &options, &["app/a.ts"]),
        )
        .refused("output-outside-not-served");
    }
    let declarations = r#""outDir":"/r/app/dist","declaration":true,"declarationDir":"/r/types""#;
    planned(
        package(),
        &config("app/tsconfig.json", declarations, &["app/a.ts"]),
    )
    .refused("output-outside-not-served");
    planned(
        package().with("app/dist/tsconfig.tsbuildinfo", "{}"),
        &config(
            "app/tsconfig.json",
            r#""outDir":"/r/app/dist""#,
            &["app/a.ts"],
        ),
    )
    .refused("build-information-not-served");
}

/// What an evaluation left that is not what TypeScript says is refused
/// by name; the control is what it says.
#[test]
fn what_the_evaluation_left_that_typescript_does_not_say_is_refused_by_name() {
    let plugin = TestPlugin::new(crate::served());
    let context = context();
    let host = TestHost::new(package());
    for content in ["", "{}", r#"{"configs":[]}"#] {
        plugin
            .plan(&host, &context, "app", &[left("app", content)])
            .refused("invalid-evaluation");
    }
    plugin
        .plan(&host, &context, "app", &[left("app", r#"{"configs":{}}"#)])
        .answered();
}

/// The compile is arranged only with the package's own installation
/// at its own root; the control is that installation.
#[test]
fn the_compile_requires_its_own_installation() {
    let plugin = TestPlugin::new(crate::served());
    let context = plugin.context(Profile::Development);
    let host = TestHost::new(package());
    let own = Coordinate {
        ecosystem: "javascript-install".into(),
        name: "web".into(),
    };
    let handed = |into: &str| {
        vec![Handoff {
            coordinate: Some(own.clone()),
            into: into.into(),
        }]
    };
    let actions = ["compile"];
    plugin
        .arrange(&host, &context, "app", &actions, &handed("."))
        .answered();
    for wrong in [handed("../other"), Vec::new()] {
        plugin
            .arrange(&host, &context, "app", &actions, &wrong)
            .refused("missing-installation");
    }
}

/// A configuration in a package nested in the package's directory is
/// that package's: what tsc writes of it is not kept here, as a
/// repository's root that builds each of its packages by reference
/// leaves each package's to its own compile. The control: the same
/// directory holding no package is the package's own.
#[test]
fn a_configuration_of_a_nested_package_is_that_packages() {
    let configs = [
        config("tsconfig.json", "", &[]),
        config(
            "packages/a/tsconfig.json",
            r#""outDir":"/r/packages/a/dist""#,
            &["packages/a/src/a.ts"],
        ),
    ]
    .join(",");
    let root = Files::new()
        .with("package.json", PACKAGE)
        .with("tsconfig.json", "{}");
    let nested = root
        .clone()
        .with("packages/a/package.json", r#"{"name":"a"}"#);
    let planned = planned_at(nested, "", &configs).answered();
    assert!(outputs(&planned).is_empty());
    let planned = planned_at(root, "", &configs).answered();
    assert_eq!(outputs(&planned), [("packages/a/dist/", true),]);
}

#[test]
fn only_unclaimed_configurations_with_inputs_are_planned() {
    let app = config(
        "app/tsconfig.app.json",
        r#""outDir":"/r/app/dist""#,
        &["app/src/app.ts"],
    );
    let spec = config("app/tsconfig.spec.json", "", &["app/src/app.spec.ts"]);
    let empty = config("app/tsconfig.json", "", &[]);
    let files = package();

    let plugin = TestPlugin::new(crate::served());
    let context = context();
    let host = TestHost::new(files);
    let response = |configs: &str, claimed: &str| {
        plugin
            .plan(
                &host,
                &context,
                "app",
                &[left(
                    "app",
                    &format!(r#"{{"configs":{{{configs}}},"claimed":{claimed}}}"#),
                )],
            )
            .answered()
    };

    let configs = format!("{empty},{app},{spec}");
    let claimed = r#"["/r/app/tsconfig.app.json","/r/app/tsconfig.spec.json"]"#;
    assert!(response(&configs, claimed).actions.is_empty());
    assert!(response(&empty, "[]").actions.is_empty());
    let planned = response(&configs, "[]");
    assert_eq!(planned.actions.len(), 2);
    let check = planned
        .actions
        .iter()
        .find(|action| action.name == "check")
        .unwrap();
    assert!(check.outputs.is_empty());
    let arguments = &check.command.as_ref().unwrap().arguments;
    assert!(arguments.iter().any(|arg| arg == "--noEmit"));
    assert!(arguments.iter().any(|arg| arg == "0tsconfig.spec.json"));
}

#[test]
fn an_emitting_project_does_not_build_claimed_references() {
    let app = r#""/r/app/tsconfig.json":{
        "compilerOptions":{"outDir":"/r/app/dist"},
        "files":["/r/app/src/index.ts"],
        "references":["/r/app/tsconfig.vite.json", "/r/app/lib/tsconfig.json"]
    }"#;
    let lib = config(
        "app/lib/tsconfig.json",
        r#""outDir":"/r/app/lib/dist""#,
        &["app/lib/index.ts"],
    );
    let plugin = TestPlugin::new(crate::served());
    let planned = plugin
        .plan(
            &TestHost::new(package()),
            &context(),
            "app",
            &[left(
                "app",
                &format!(
                    r#"{{"configs":{{{app},{lib}}},"claimed":["/r/app/tsconfig.vite.json"]}}"#
                ),
            )],
        )
        .answered();
    assert_eq!(planned.actions.len(), 1);
    assert_eq!(
        &planned.actions[0].command.as_ref().unwrap().arguments[4..],
        ["--", "--project", "lib/tsconfig.json", "tsconfig.json"]
    );
}
