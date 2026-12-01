//! The plugin as the host asks it, through the testkit: each refusal
//! beside the same thing served.
use frontseat_plugin::prelude::*;
use frontseat_plugin::Evaluation;
use frontseat_plugin_test::{Files, TestContext, TestHost, TestPlugin};

const ROOT: &str = "/slot/build/action/root";

const LIB: &str = "<Project Sdk=\"Microsoft.NET.Sdk\">\n  <PropertyGroup><TargetFramework>net10.0</TargetFramework></PropertyGroup>\n</Project>\n";
const TESTS: &str = "<Project Sdk=\"MSTest.Sdk/4.5.3\">\n  <ItemGroup><ProjectReference Include=\"../../src/Lib/Lib.csproj\" /></ItemGroup>\n</Project>\n";
const TESTS_LOCK: &str = "{\n  \"version\": 1,\n  \"dependencies\": {\n    \"net10.0\": {\n      \"MSTest.TestFramework\": {\n        \"type\": \"Direct\",\n        \"requested\": \"[4.5.3, )\",\n        \"resolved\": \"4.5.3\",\n        \"contentHash\": \"x\"\n      },\n      \"lib\": {\n        \"type\": \"Project\"\n      }\n    }\n  }\n}";
const LIB_LOCK: &str = "{\"version\":1,\"dependencies\":{\"net10.0\":{}}}";
const PLATFORM: &str = "{\"test\":{\"runner\":\"Microsoft.Testing.Platform\"}}";

fn context(plugin: &TestPlugin<impl Plugin>) -> TestContext {
    plugin
        .context(Profile::Development)
        .tool("dotnet", "10.0.403")
        .root(ROOT)
}

fn repository() -> Files {
    Files::new()
        .with("global.json", PLATFORM)
        .with("nuget.config", "<configuration />")
        .with("src/Lib/Lib.csproj", LIB)
        .with("src/Lib/packages.lock.json", LIB_LOCK)
        .with("tests/Lib.Tests/Lib.Tests.csproj", TESTS)
        .with("tests/Lib.Tests/packages.lock.json", TESTS_LOCK)
}

fn arguments(action: &Action) -> Vec<&str> {
    action
        .command
        .as_ref()
        .unwrap()
        .arguments
        .iter()
        .map(String::as_str)
        .collect()
}

fn named<'a>(actions: &'a [Action], name: &str) -> &'a Action {
    actions
        .iter()
        .find(|action| action.name == name)
        .unwrap_or_else(|| {
            panic!(
                "no action {name} among {:?}",
                actions.iter().map(|a| &a.name).collect::<Vec<_>>()
            )
        })
}

/// A directory that holds a project file is a project, named as its file
/// is, whose restore graph is evaluated, given the whole repository and
/// the MSBuild SDKs its file names, which a fetch brings first. What the
/// .NET SDK and NuGet read above it are staged for each of its actions.
/// The control: a project that names no SDK of NuGet's has no fetch, and
/// its evaluation is given none.
#[test]
fn a_project_files_directory_is_a_project_whose_restore_graph_is_evaluated() {
    let plugin = TestPlugin::new(crate::served());
    let context = context(&plugin);
    let host = TestHost::new(repository());
    let analysis = plugin
        .analyze(&host, &context, &["tests/Lib.Tests", "src/Lib"])
        .answered();
    let tests = &analysis.analyses[0].projects[0];
    assert_eq!(
        (
            tests.name.as_str(),
            tests.kind.as_str(),
            tests.manifest.as_str()
        ),
        (
            "Lib.Tests",
            "dotnet-project",
            "tests/Lib.Tests/Lib.Tests.csproj"
        )
    );
    assert_eq!(tests.workspace_files, ["nuget.config", "global.json"]);
    assert!(tests.requires.is_empty() && tests.provides.is_empty());
    let fetch = named(&tests.actions, "fetch/sdk");
    assert!(fetch.is_fetch() && !fetch.observed);
    assert_eq!(
        arguments(fetch),
        [
            "dotnet",
            "package",
            "download",
            "MSTest.Sdk@4.5.3",
            "-o",
            ".frontseat-dotnet/sdks"
        ]
    );
    assert_eq!(fetch.outputs, [Output::required(".frontseat-dotnet/sdks/")]);
    let evaluate = named(&tests.actions, "evaluate/restore");
    assert!(evaluate.as_evaluation().is_some() && evaluate.observed);
    assert_eq!(
        arguments(evaluate),
        [
            "dotnet",
            "msbuild",
            "Lib.Tests.csproj",
            "-nologo",
            "-fl",
            "-flp:LogFile=/dev/stderr;ErrorsOnly",
            "-t:GenerateRestoreGraphFile",
            "-p:RestoreGraphOutputPath=/slot/build/action/root/tests/Lib.Tests/.frontseat-dotnet/restore.json",
            "-p:Configuration=Debug",
        ]
    );
    assert_eq!(
        evaluate.inputs,
        [Input::whole_repository(), Input::output("fetch/sdk")]
    );
    assert_eq!(
        evaluate.outputs,
        [Output::required(".frontseat-dotnet/restore.json")]
    );
    assert_eq!(evaluate.tools, ["dotnet"]);

    let lib = &analysis.analyses[1].projects[0];
    assert_eq!(lib.actions.len(), 1, "{:?}", lib.actions);
    assert_eq!(lib.actions[0].inputs, [Input::whole_repository()]);
}

/// The SDKs evaluating a project resolves are those its file names with a
/// version, or global.json's msbuild-sdks does, and those of each project
/// it references by a literal path, and theirs; one the .NET SDK holds,
/// named with no version, is none. A reference MSBuild expands is not
/// followed: only MSBuild says where it leads.
#[test]
fn the_sdks_a_project_and_those_it_references_name_are_fetched() {
    let plugin = TestPlugin::new(crate::served());
    let context = context(&plugin);
    let host = TestHost::new(
        Files::new()
            .with("global.json", "{\"msbuild-sdks\":{\"Microsoft.Build.NoTargets\":\"3.7.0\"}}")
            .with(
                "app/app.csproj",
                "<Project Sdk=\"Microsoft.NET.Sdk\">\n  <Sdk Name=\"Microsoft.Build.NoTargets\" />\n  <ItemGroup>\n    <ProjectReference Include=\"..\\lib\\lib.csproj\" />\n    <ProjectReference Include=\"$(Root)/other/other.csproj\" />\n  </ItemGroup>\n</Project>\n",
            )
            .with(
                "lib/lib.csproj",
                "<Project>\n  <Import Project=\"Sdk.props\" Sdk=\"MSBuild.Sdk.Extras\" Version=\"3.0.44\" />\n</Project>\n",
            )
            .with("other/other.csproj", "<Project Sdk=\"Never.Fetched/1.0.0\" />\n"),
    );
    let analysis = plugin.analyze(&host, &context, &["app"]).answered();
    let fetch = named(&analysis.analyses[0].projects[0].actions, "fetch/sdk");
    assert_eq!(
        arguments(fetch)[3..5],
        [
            "MSBuild.Sdk.Extras@3.0.44",
            "Microsoft.Build.NoTargets@3.7.0"
        ]
    );
}

/// A project's actions run the .NET SDK the repository pins: one that
/// pins none is refused, beside the same project pinned.
#[test]
fn a_repository_that_pins_no_dotnet_is_refused() {
    let plugin = TestPlugin::new(crate::served());
    let host = TestHost::new(repository());
    plugin
        .analyze(&host, &context(&plugin), &["src/Lib"])
        .answered();
    plugin
        .analyze(
            &host,
            &plugin.context(Profile::Development).root(ROOT),
            &["src/Lib"],
        )
        .refused("unpinned-tool");
}

/// A directory of two project files is refused by name, as MSBuild finds
/// no one project there; one of one is the control. So is a project file
/// that is not MSBuild's XML.
#[test]
fn a_directory_of_two_project_files_and_a_file_that_is_no_xml_are_refused() {
    let plugin = TestPlugin::new(crate::served());
    let context = context(&plugin);
    let two = TestHost::new(repository().with("src/Lib/Lib.fsproj", LIB));
    let refused = plugin
        .analyze(&two, &context, &["src/Lib"])
        .refused("several-projects-not-served");
    assert_eq!(refused.code, Code::Unimplemented);
    let broken = TestHost::new(repository().with(
        "src/Lib/Lib.csproj",
        "<Project>\n  <PropertyGroup>\n</Project>\n",
    ));
    let refused = plugin
        .analyze(&broken, &context, &["src/Lib"])
        .refused("invalid-manifest");
    assert_eq!(refused.path, "src/Lib/Lib.csproj");
    let not_a_project = TestHost::new(repository().with("src/Lib/Lib.csproj", "<Html />\n"));
    plugin
        .analyze(&not_a_project, &context, &["src/Lib"])
        .refused("invalid-manifest");
    let sdk = TestHost::new(
        repository().with("src/Lib/Lib.csproj", "<Project Sdk=\"Bad Name/1.0\" />\n"),
    );
    plugin
        .analyze(&sdk, &context, &["src/Lib"])
        .refused("invalid-manifest");
}

/// A project of a restore graph: its directory, its file, its name, the
/// projects it references, its packages and what it downloads whole.
type Member<'a> = (
    &'a str,
    &'a str,
    &'a str,
    &'a [&'a str],
    &'a [&'a str],
    &'a [(&'a str, &'a str)],
);

/// A restore graph as `GenerateRestoreGraphFile` writes one, of the
/// projects named, the last of them the project restored: NuGet names it
/// alone among what is restored, and each project beside it among the
/// projects.
fn graph(projects: &[Member]) -> Vec<u8> {
    let at = |directory: &str, file: &str| format!("{ROOT}/{directory}/{file}");
    let mut restore = serde_json::Map::new();
    let mut all = serde_json::Map::new();
    for (directory, file, name, references, packages, downloads) in projects {
        restore.clear();
        restore.insert(at(directory, file), serde_json::json!({}));
        let references: serde_json::Map<String, serde_json::Value> = references
            .iter()
            .map(|r| {
                (
                    format!("{ROOT}/{r}"),
                    serde_json::json!({"projectPath": format!("{ROOT}/{r}")}),
                )
            })
            .collect();
        let dependencies: serde_json::Map<String, serde_json::Value> = packages
            .iter()
            .map(|p| {
                (
                    p.to_string(),
                    serde_json::json!({"target": "Package", "version": "[1.0.0, )"}),
                )
            })
            .collect();
        let downloads: Vec<serde_json::Value> = downloads
            .iter()
            .map(|(n, v)| serde_json::json!({"name": n, "version": v}))
            .collect();
        all.insert(
            at(directory, file),
            serde_json::json!({
                "version": "1.0.0",
                "restore": {
                    "projectName": name,
                    "projectPath": at(directory, file),
                    "configFilePaths": [format!("{ROOT}/nuget.config"), format!("{ROOT}/.frontseat/home/.nuget/NuGet/NuGet.Config")],
                    "restoreLockProperties": {"restorePackagesWithLockFile": "true"},
                    "frameworks": {"net10.0": {"projectReferences": references}},
                },
                "frameworks": {"net10.0": {"dependencies": dependencies, "downloadDependencies": downloads}},
            }),
        );
    }
    serde_json::to_vec(&serde_json::json!({"format": 1, "restore": restore, "projects": all}))
        .unwrap()
}

fn left(root: &str, action: &str, content: Vec<u8>) -> Evaluation {
    Evaluation {
        root: root.into(),
        action: action.into(),
        sha256: "0".repeat(64),
        size: content.len() as u64,
        content,
    }
}

fn tests_graph() -> Vec<u8> {
    let lib: Member = ("src/Lib", "Lib.csproj", "Lib", &[], &[], &[]);
    graph(&[
        lib,
        (
            "tests/Lib.Tests",
            "Lib.Tests.csproj",
            "Lib.Tests",
            &["src/Lib/Lib.csproj"],
            &["MSTest.TestFramework"],
            &[
                ("Microsoft.NETCore.App.Ref", "[8.0.11, 8.0.11]"),
                ("Microsoft.AspNetCore.App.Ref", "[8.0.11]"),
            ],
        ),
    ])
}

/// What MSBuild says of the test project once restored.
fn evaluated(properties: &[(&str, &str)], compile: &[&str]) -> Vec<u8> {
    let mut all: serde_json::Map<String, serde_json::Value> = [
        ("TargetFramework", "net10.0"),
        ("TargetFrameworks", ""),
        (
            "TargetPath",
            "/slot/build/action/root/tests/Lib.Tests/bin/Debug/net10.0/Lib.Tests.dll",
        ),
        (
            "TargetDir",
            "/slot/build/action/root/tests/Lib.Tests/bin/Debug/net10.0/",
        ),
        ("BaseIntermediateOutputPath", "obj\\"),
        ("OutputType", "Exe"),
        ("IsTestProject", ""),
        ("IsTestingPlatformApplication", "true"),
    ]
    .iter()
    .map(|(k, v)| (k.to_string(), serde_json::json!(v)))
    .collect();
    for (k, v) in properties {
        all.insert(k.to_string(), serde_json::json!(v));
    }
    let compile: Vec<serde_json::Value> = compile
        .iter()
        .map(|path| serde_json::json!({"Identity": path, "FullPath": path}))
        .collect();
    serde_json::to_vec(&serde_json::json!({"Properties": all, "Items": {"Compile": compile}}))
        .unwrap()
}

/// Once its restore graph is said, a project fetches each package the
/// lock of every project of the graph pins, each MSBuild downloads whole
/// and each SDK they name, reading those locks and the NuGet
/// configuration the graph names of the repository; and its build is
/// evaluated, offline from what was fetched. Nothing is built before.
#[test]
fn the_restore_graph_says_what_the_fetch_brings_and_the_build_is_evaluated() {
    let plugin = TestPlugin::new(crate::served());
    let context = context(&plugin);
    let host = TestHost::new(repository());
    let planned = plugin
        .plan(
            &host,
            &context,
            "tests/Lib.Tests",
            &[left("tests/Lib.Tests", "evaluate/restore", tests_graph())],
        )
        .answered();
    assert_eq!(
        planned
            .actions
            .iter()
            .map(|a| a.name.as_str())
            .collect::<Vec<_>>(),
        ["fetch/packages", "evaluate/build"]
    );
    let fetch = named(&planned.actions, "fetch/packages");
    assert!(fetch.is_fetch());
    assert_eq!(
        arguments(fetch),
        [
            "dotnet",
            "package",
            "download",
            "MSTest.Sdk@4.5.3",
            "MSTest.TestFramework@4.5.3",
            "Microsoft.AspNetCore.App.Ref@8.0.11",
            "Microsoft.NETCore.App.Ref@8.0.11",
            "-o",
            ".frontseat-dotnet/packages",
        ]
    );
    assert_eq!(
        fetch.inputs,
        [
            Input::source("../../nuget.config"),
            Input::source("../../src/Lib/packages.lock.json"),
            Input::source("packages.lock.json"),
        ]
    );
    let evaluate = named(&planned.actions, "evaluate/build");
    assert!(evaluate.as_evaluation().is_some());
    assert_eq!(
        evaluate.inputs,
        [Input::whole_repository(), Input::output("fetch/packages")]
    );
    let command = evaluate.command.as_ref().unwrap();
    assert!(command.arguments.contains(&"-restore".to_string()));
    // Global properties, which nothing the repository writes overrides.
    for property in [
        "-p:RestoreSources=/slot/build/action/root/tests/Lib.Tests/.frontseat-dotnet/packages",
        "-p:RestorePackagesPath=/slot/build/action/root/tests/Lib.Tests/.frontseat-dotnet/packages",
        "-p:RestoreLockedMode=true",
    ] {
        assert!(
            command.arguments.contains(&property.to_string()),
            "{property}"
        );
    }
    assert!(!command.environment.contains_key("RestoreLockedMode"));
    assert!(planned.requires.is_empty() && planned.provides.is_empty());
}

/// A project of the graph with packages and no lock is refused by name,
/// with how a lock is made; one with no packages and no lock is planned,
/// and has nothing to fetch.
#[test]
fn a_project_with_packages_and_no_lock_is_refused_by_name() {
    let plugin = TestPlugin::new(crate::served());
    let context = context(&plugin);
    let unlocked = TestHost::new(repository().without("tests/Lib.Tests/packages.lock.json"));
    let refused = plugin
        .plan(
            &unlocked,
            &context,
            "tests/Lib.Tests",
            &[left("tests/Lib.Tests", "evaluate/restore", tests_graph())],
        )
        .refused("no-lock");
    assert!(
        refused.help.contains("RestorePackagesWithLockFile"),
        "{}",
        refused.help
    );
    assert_eq!(refused.path, "tests/Lib.Tests/Lib.Tests.csproj");

    let lib = graph(&[("src/Lib", "Lib.csproj", "Lib", &[], &[], &[])]);
    let bare = TestHost::new(repository().without("src/Lib/packages.lock.json"));
    let planned = plugin
        .plan(
            &bare,
            &context,
            "src/Lib",
            &[left("src/Lib", "evaluate/restore", lib)],
        )
        .answered();
    assert_eq!(
        planned
            .actions
            .iter()
            .map(|a| a.name.as_str())
            .collect::<Vec<_>>(),
        ["evaluate/build"]
    );
    assert_eq!(planned.actions[0].inputs, [Input::whole_repository()]);

    // A project with no lock of its own that references one with packages
    // restores them too, held by nothing: refused, beside the same project
    // locked (the first control above).
    let referencing = graph(&[
        ("src/Lib", "Lib.csproj", "Lib", &[], &["Some.Package"], &[]),
        (
            "app",
            "app.csproj",
            "app",
            &["src/Lib/Lib.csproj"],
            &[],
            &[],
        ),
    ]);
    let refused = plugin
        .plan(
            &TestHost::new(repository().with("app/app.csproj", LIB)),
            &context,
            "app",
            &[left("app", "evaluate/restore", referencing)],
        )
        .refused("no-lock");
    assert_eq!(refused.path, "app/app.csproj");
}

/// A package MSBuild downloads whole at a range of versions is refused by
/// name; at one version, it is fetched (the control above).
#[test]
fn a_download_at_a_range_of_versions_is_refused_by_name() {
    let plugin = TestPlugin::new(crate::served());
    let ranged = graph(&[(
        "src/Lib",
        "Lib.csproj",
        "Lib",
        &[],
        &[],
        &[("Some.Pack", "[1.0.0, 2.0.0)")],
    )]);
    plugin
        .plan(
            &TestHost::new(repository()),
            &context(&plugin),
            "src/Lib",
            &[left("src/Lib", "evaluate/restore", ranged)],
        )
        .refused("ranged-download-not-served");
}

fn planned_whole(host: &TestHost, context: &TestContext, evaluation: Vec<u8>) -> Answer {
    TestPlugin::new(crate::served()).plan(
        host,
        context,
        "tests/Lib.Tests",
        &[
            left("tests/Lib.Tests", "evaluate/build", evaluation),
            left("tests/Lib.Tests", "evaluate/restore", tests_graph()),
        ],
    )
}

type Answer = frontseat_plugin_test::Answer<frontseat_plugin::PlanResponse>;

/// Once restored, a project compiles and tests on the runner global.json
/// chooses, each observed, given the whole repository
/// and what was fetched; it provides its package id, and requires each
/// project of its graph, at the line that references it, and each
/// package its lock pins, from outside, at its lock's line.
#[test]
fn a_project_restored_is_compiled_and_tested() {
    let plugin = TestPlugin::new(crate::served());
    let context = context(&plugin);
    let host = TestHost::new(repository());
    let planned = planned_whole(&host, &context, evaluated(&[], &[])).answered();
    assert_eq!(
        planned
            .actions
            .iter()
            .map(|a| a.name.as_str())
            .collect::<Vec<_>>(),
        ["fetch/packages", "evaluate/build", "compile", "test"]
    );
    let compile = named(&planned.actions, "compile");
    assert_eq!(
        arguments(compile),
        [
            "dotnet",
            "build",
            "Lib.Tests.csproj",
            "-c",
            "Debug",
            "-nologo",
            "-p:RestorePackagesPath=/slot/build/action/root/tests/Lib.Tests/.frontseat-dotnet/packages",
            "-p:RestoreSources=/slot/build/action/root/tests/Lib.Tests/.frontseat-dotnet/packages",
            "-p:RestoreLockedMode=true",
            "-p:UseSharedCompilation=false",
            "-p:UseAppHost=false"
        ]
    );
    assert!(compile.observed);
    assert_eq!(
        compile.inputs,
        [Input::whole_repository(), Input::output("fetch/packages")]
    );
    assert_eq!(
        compile.outputs,
        [
            Output::required("bin/Debug/net10.0/"),
            Output::required("obj/")
        ]
    );
    let test = named(&planned.actions, "test");
    assert!(test.as_test().is_some() && test.observed);
    assert_eq!(
        arguments(test),
        [
            "dotnet",
            "exec",
            "bin/Debug/net10.0/Lib.Tests.dll",
            "--no-banner"
        ]
    );
    assert_eq!(test.command.as_ref().unwrap().directory, "");
    assert!(test.inputs.contains(&Input::output("compile")));
    assert_eq!(
        planned.provides,
        [Provision {
            coordinate: Some(Coordinate {
                ecosystem: "msbuild".into(),
                name: "tests/Lib.Tests/Lib.Tests.csproj".into()
            }),
            ..Default::default()
        }]
    );
    assert_eq!(
        planned.requires,
        [
            Requirement {
                coordinate: Some(Coordinate {
                    ecosystem: "msbuild".into(),
                    name: "src/Lib/Lib.csproj".into()
                }),
                origin: Some(Origin {
                    path: "tests/Lib.Tests/Lib.Tests.csproj".into(),
                    line: 2
                }),
                ..Default::default()
            },
            Requirement {
                coordinate: Some(Coordinate {
                    ecosystem: "nuget".into(),
                    name: "MSTest.TestFramework".into()
                }),
                origin: Some(Origin {
                    path: "tests/Lib.Tests/packages.lock.json".into(),
                    line: 5
                }),
                version: "4.5.3".into(),
                outside: true,
            },
        ]
    );

    // On VSTest, where global.json chooses no runner: the project named
    // as VSTest's dotnet test names it.
    let vstest = TestHost::new(repository().with("global.json", "{}"));
    let planned = planned_whole(
        &vstest,
        &context,
        evaluated(
            &[
                ("IsTestProject", "true"),
                ("IsTestingPlatformApplication", ""),
            ],
            &[],
        ),
    )
    .answered();
    assert_eq!(
        arguments(named(&planned.actions, "test")),
        [
            "dotnet",
            "test",
            "Lib.Tests.csproj",
            "-nologo",
            "-c",
            "Debug",
            "--no-build"
        ]
    );
    // A project that is no test's has no test.
    let library = planned_whole(
        &host,
        &context,
        evaluated(
            &[
                ("IsTestingPlatformApplication", ""),
                ("OutputType", "Library"),
            ],
            &[],
        ),
    )
    .answered();
    assert!(library.actions.iter().all(|a| a.name != "test"));
}

/// A project MSBuild builds for several frameworks, one whose output is
/// not beneath it and one that compiles a file outside the repository are
/// refused by name; the control is the same project as the .NET SDK
/// builds it by default, compiling a file of the repository above it.
#[test]
fn what_the_plugin_does_not_build_yet_is_refused_by_name() {
    let plugin = TestPlugin::new(crate::served());
    let context = context(&plugin);
    let host = TestHost::new(repository());
    planned_whole(
        &host,
        &context,
        evaluated(&[], &["/slot/build/action/root/shared/Shared.cs"]),
    )
    .answered();
    planned_whole(
        &host,
        &context,
        evaluated(
            &[
                ("TargetFramework", ""),
                ("TargetFrameworks", "net8.0;net10.0"),
            ],
            &[],
        ),
    )
    .refused("multi-targeting-not-served");
    planned_whole(
        &host,
        &context,
        evaluated(
            &[(
                "TargetDir",
                "/slot/build/action/root/artifacts/bin/Lib.Tests/debug/",
            )],
            &[],
        ),
    )
    .refused("output-outside-the-project-not-served");
    planned_whole(&host, &context, evaluated(&[], &["/elsewhere/Shared.cs"]))
        .refused("outside-the-repository-not-served");
}
