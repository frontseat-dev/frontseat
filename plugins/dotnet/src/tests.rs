//! The plugin as the host asks it, through the testkit: each refusal
//! beside the same thing served.
use frontseat_plugin::prelude::*;
use frontseat_plugin::Evaluation;
use frontseat_plugin_test::{named, Files, TestContext, TestHost, TestPlugin};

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
    assert!(fetch.is_fetch());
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
    assert!(evaluate.as_evaluation().is_some());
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
    assert!(evaluate.outputs.is_empty());
    assert_eq!(
        evaluate.as_evaluation().unwrap().result,
        Some(ResultSource::file(".frontseat-dotnet/restore.json"))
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
                    "sources": {"https://api.nuget.org/v3/index.json": {}},
                    "frameworks": {"net10.0": {"projectReferences": references}},
                },
                "frameworks": {"net10.0": {"dependencies": dependencies, "downloadDependencies": downloads}},
            }),
        );
    }
    serde_json::to_vec(&serde_json::json!({"format": 1, "restore": restore, "projects": all}))
        .unwrap()
}

/// The same restore graph, its project at `project` (its file, relative
/// to the repository) changed as `change` says.
fn tweaked(graph: Vec<u8>, project: &str, change: impl Fn(&mut serde_json::Value)) -> Vec<u8> {
    let mut read: serde_json::Value = serde_json::from_slice(&graph).unwrap();
    change(&mut read["projects"][format!("{ROOT}/{project}")]);
    serde_json::to_vec(&read).unwrap()
}

fn left(root: &str, action: &str, content: Vec<u8>) -> Evaluation {
    Evaluation {
        root: root.into(),
        action: action.into(),
        sha256: "0".repeat(64),
        size: content.len() as u64,
        content,
        path: String::new(),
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
        ("RunCommand", "dotnet"),
        (
            "RunArguments",
            "exec \"/slot/build/action/root/tests/Lib.Tests/bin/Debug/net10.0/Lib.Tests.dll\"",
        ),
        ("RunWorkingDirectory", ""),
        ("AppDesignerFolder", "Properties"),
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
    // The TRX report's hook, as Microsoft.Testing.Extensions.TrxReport's
    // props add it.
    let hooks = serde_json::json!([{"Identity": "2006B3F7-93D2-4D9C-9C69-F41A1F21C9C7"}]);
    serde_json::to_vec(&serde_json::json!({
        "Properties": all,
        "Items": {"Compile": compile, "TestingPlatformBuilderHook": hooks}
    }))
    .unwrap()
}

#[test]
fn a_prerelease_pin_enables_prerelease_downloads_without_changing_versions() {
    let plugin = TestPlugin::new(crate::served());
    let context = context(&plugin);
    for (version, prerelease) in [("4.5.3-dev.8", true), ("4.5.3", false)] {
        let lock = TESTS_LOCK
            .replace("4.5.3", version)
            .replace("MSTest.TestFramework", "test-package");
        let host = TestHost::new(repository().with("tests/Lib.Tests/packages.lock.json", lock));
        let planned = plugin
            .plan(
                &host,
                &context,
                "tests/Lib.Tests",
                &[left("tests/Lib.Tests", "evaluate/restore", tests_graph())],
            )
            .answered();
        let args = arguments(named(&planned.actions, "fetch/packages"));
        assert!(args.contains(&format!("test-package@{version}").as_str()));
        assert_eq!(args.contains(&"--prerelease"), prerelease);
    }
}

/// Once its restore graph is said, a project fetches each package the
/// lock of every project of the graph pins and each MSBuild downloads
/// whole, reading those locks and the NuGet configuration the graph names
/// of the repository; and its build is evaluated, offline: what was
/// fetched, and the SDKs, are NuGet's fallback folders. Nothing is built
/// before.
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
            "MSTest.TestFramework@4.5.3",
            "Microsoft.AspNetCore.App.Ref@8.0.11",
            "Microsoft.NETCore.App.Ref@8.0.11",
            "-o",
            ".frontseat-dotnet/packages/0",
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
        [
            Input::whole_repository(),
            Input::output("fetch/sdk"),
            Input::output("fetch/packages")
        ]
    );
    let command = evaluate.command.as_ref().unwrap();
    assert!(command.arguments.contains(&"-restore".to_string()));
    assert!(command
        .arguments
        .contains(&"-p:TargetFramework=net10.0".to_string()));
    // Global properties, which nothing the repository writes overrides.
    for property in [
        "-p:RestoreSources=/slot/build/action/root/tests/Lib.Tests/.frontseat-dotnet/restored",
        "-p:RestorePackagesPath=/slot/build/action/root/tests/Lib.Tests/.frontseat-dotnet/restored",
        "-p:RestoreFallbackFolders=/slot/build/action/root/tests/Lib.Tests/.frontseat-dotnet/sdks%3B/slot/build/action/root/tests/Lib.Tests/.frontseat-dotnet/packages/0",
        "-p:RestoreLockedMode=true",
        "-p:RestoreForceEvaluate=false",
        "-rp:RestoreForceEvaluate=false",
    ] {
        assert!(
            command.arguments.contains(&property.to_string()),
            "{property}"
        );
    }
    assert!(!command.environment.contains_key("RestoreLockedMode"));
    assert_eq!(
        command.environment.get("NUGET_FALLBACK_PACKAGES").map(String::as_str),
        Some("/slot/build/action/root/tests/Lib.Tests/.frontseat-dotnet/sdks;/slot/build/action/root/tests/Lib.Tests/.frontseat-dotnet/packages/0")
    );
    let replaced = planned.replaced().unwrap();
    assert!(replaced.requires.is_empty() && replaced.provides.is_empty());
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
            "-f",
            "net10.0",
            "-nologo",
            "-maxCpuCount:1",
            "-p:RestorePackagesPath=/slot/build/action/root/tests/Lib.Tests/.frontseat-dotnet/restored",
            "-p:RestoreSources=/slot/build/action/root/tests/Lib.Tests/.frontseat-dotnet/restored",
            "-p:RestoreLockedMode=true",
            "-p:RestoreForceEvaluate=false",
            "-p:UseSharedCompilation=false",
            "-p:RestoreFallbackFolders=/slot/build/action/root/tests/Lib.Tests/.frontseat-dotnet/sdks%3B/slot/build/action/root/tests/Lib.Tests/.frontseat-dotnet/packages/0"
        ]
    );
    assert_eq!(
        compile.inputs,
        [
            Input::whole_repository(),
            Input::output("fetch/sdk"),
            Input::output("fetch/packages")
        ]
    );
    assert_eq!(
        compile.outputs,
        [
            Output::required("bin/Debug/net10.0/"),
            Output::required("obj/")
        ]
    );
    let test = named(&planned.actions, "test");
    assert!(test.as_test().is_some());
    // Run as dotnet test runs it: its RunCommand and RunArguments, where
    // dotnet test runs, writing its TRX report, which it must leave.
    assert_eq!(
        arguments(test),
        [
            "dotnet",
            "exec",
            "/slot/build/action/root/tests/Lib.Tests/bin/Debug/net10.0/Lib.Tests.dll",
            "--no-banner",
            "--results-directory",
            "/slot/build/action/root/tests/Lib.Tests/.frontseat-dotnet/results",
            "--report-trx",
            "--report-trx-filename",
            "test.trx"
        ]
    );
    assert_eq!(test.command.as_ref().unwrap().directory, "");
    assert_eq!(
        test.outputs,
        [Output::required(".frontseat-dotnet/results/test.trx")]
    );
    assert!(test.inputs.contains(&Input::output("compile")));
    assert_eq!(
        planned.replaced().unwrap().provides,
        [Provision {
            coordinate: Some(Coordinate {
                ecosystem: "msbuild".into(),
                name: "tests/Lib.Tests/Lib.Tests.csproj".into()
            }),
            ..Default::default()
        }]
    );
    assert_eq!(
        planned.replaced().unwrap().requires,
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
    // as VSTest's dotnet test names it, a run that finds no test failing,
    // as one of Microsoft.Testing.Platform fails.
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
            "-f",
            "net10.0",
            "--no-build",
            "-maxCpuCount:1",
            "--",
            "RunConfiguration.TreatNoTestsAsError=true"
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

/// A project whose output is not beneath it and one that compiles a file
/// outside the repository are refused by name; the control is the same project as the .NET SDK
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

/// What MSBuild says of the test project built for a framework.
fn evaluated_for(framework: &str) -> Vec<u8> {
    evaluated(
        &[
            ("TargetFramework", framework),
            (
                "TargetPath",
                &format!(
                    "/slot/build/action/root/tests/Lib.Tests/bin/Debug/{framework}/Lib.Tests.dll"
                ),
            ),
            (
                "TargetDir",
                &format!("/slot/build/action/root/tests/Lib.Tests/bin/Debug/{framework}/"),
            ),
        ],
        &[],
    )
}

/// A project NuGet restores for several frameworks is evaluated, compiled
/// and tested for each, each a piece of its actions, the compile of each
/// leaving its own output; one of one framework, whether it names it by
/// TargetFramework or TargetFrameworks, has the actions whole (the
/// control, above).
#[test]
fn a_project_of_several_frameworks_is_built_and_tested_for_each() {
    let plugin = TestPlugin::new(crate::served());
    let context = context(&plugin);
    let host = TestHost::new(repository());
    let graph = tweaked(tests_graph(), "tests/Lib.Tests/Lib.Tests.csproj", |p| {
        p["frameworks"]["net8.0"] = serde_json::json!({});
    });
    let first = plugin
        .plan(
            &host,
            &context,
            "tests/Lib.Tests",
            &[left("tests/Lib.Tests", "evaluate/restore", graph.clone())],
        )
        .answered();
    let names: Vec<&str> = first.actions.iter().map(|a| a.name.as_str()).collect();
    assert_eq!(
        names,
        [
            "fetch/packages",
            "evaluate/build/net10.0",
            "evaluate/build/net8.0"
        ]
    );
    let evaluate = named(&first.actions, "evaluate/build/net8.0");
    assert!(arguments(evaluate).contains(&"-p:TargetFramework=net8.0"));
    // Its restore is of the project whole, every framework its lock
    // holds, as `dotnet build -f` restores: told every global property
    // but the framework.
    assert!(arguments(evaluate).contains(&"-rp:RestoreLockedMode=true"));
    assert!(arguments(evaluate).contains(&"-rp:Configuration=Debug"));
    assert!(!arguments(evaluate)
        .iter()
        .any(|argument| argument.starts_with("-rp:TargetFramework")));
    assert!(evaluate.outputs.is_empty());
    assert_eq!(
        evaluate.as_evaluation().unwrap().result,
        Some(ResultSource::file(
            ".frontseat-dotnet.evaluation.net8.0.json"
        ))
    );
    let planned = plugin
        .plan(
            &host,
            &context,
            "tests/Lib.Tests",
            &[
                left(
                    "tests/Lib.Tests",
                    "evaluate/build/net10.0",
                    evaluated_for("net10.0"),
                ),
                left(
                    "tests/Lib.Tests",
                    "evaluate/build/net8.0",
                    evaluated_for("net8.0"),
                ),
                left("tests/Lib.Tests", "evaluate/restore", graph),
            ],
        )
        .answered();
    let names: Vec<&str> = planned.actions.iter().map(|a| a.name.as_str()).collect();
    assert_eq!(
        names,
        [
            "fetch/packages",
            "evaluate/build/net10.0",
            "evaluate/build/net8.0",
            "compile/net10.0",
            "test/net10.0",
            "compile/net8.0",
            "test/net8.0"
        ]
    );
    let compile = named(&planned.actions, "compile/net8.0");
    assert!(arguments(compile).windows(2).any(|w| w == ["-f", "net8.0"]));
    assert_eq!(compile.outputs[0], Output::required("bin/Debug/net8.0/"));
    let test = named(&planned.actions, "test/net8.0");
    assert!(test.inputs.contains(&Input::output("compile/net8.0")));
    assert_eq!(
        test.outputs,
        [Output::required(
            ".frontseat-dotnet/results/net8.0/test.trx"
        )]
    );
    assert!(!planned.replaced().unwrap().requires.is_empty());
}

/// global.json is read as the .NET SDK reads it, comments among it; a
/// trailing comma is refused, as the SDK refuses it, and so is what is no
/// JSON even so.
#[test]
fn global_json_is_read_with_its_comments() {
    let plugin = TestPlugin::new(crate::served());
    let context = context(&plugin);
    let commented = TestHost::new(repository().with(
        "global.json",
        "{\n  // the runner\n  \"test\": { \"runner\": \"Microsoft.Testing.Platform\" },\n  /* pinned */ \"sdk\": { \"version\": \"10.0.403\" }\n}\n",
    ));
    let planned = planned_whole(&commented, &context, evaluated(&[], &[])).answered();
    assert_eq!(arguments(named(&planned.actions, "test"))[1], "exec");
    for trailing in [
        "{\n  // the runner\n  \"test\": { \"runner\": \"Microsoft.Testing.Platform\", }\n}\n",
        "{ \"test\": { \"runner\": \"Microsoft.Testing.Platform\" }, }",
        "{ \"sdk\": { \"version\": \"10.0.403\" }, \"x\": [1,] }",
    ] {
        let refused = TestHost::new(repository().with("global.json", trailing));
        plugin
            .analyze(&refused, &context, &["tests/Lib.Tests"])
            .refused("invalid-json");
    }
    let broken = TestHost::new(repository().with("global.json", "{ \"test\": ,}"));
    plugin
        .analyze(&broken, &context, &["tests/Lib.Tests"])
        .refused("invalid-json");
}

/// The MSBuild SDKs a Directory.Build.props or .targets above a project
/// imports, and what they import by a path, are fetched before the
/// project is evaluated, as the project's own are; a Directory.Build.props
/// that names none fetches none (the control).
#[test]
fn the_sdks_the_files_msbuild_imports_name_are_fetched() {
    let plugin = TestPlugin::new(crate::served());
    let context = context(&plugin);
    let none = TestHost::new(repository().with("Directory.Build.props", "<Project />\n"));
    let analysis = plugin.analyze(&none, &context, &["src/Lib"]).answered();
    assert!(analysis.analyses[0].projects[0]
        .actions
        .iter()
        .all(|a| a.name != "fetch/sdk"));
    let named_above = TestHost::new(
        repository()
            .with(
                "Directory.Build.props",
                "<Project>\n  <Import Project=\"$(MSBuildThisFileDirectory)eng/Sdks.props\" />\n</Project>\n",
            )
            .with(
                "eng/Sdks.props",
                "<Project>\n  <Import Project=\"Sdk.props\" Sdk=\"Microsoft.Build.Artifacts\" Version=\"6.2.1\" />\n</Project>\n",
            )
            .with(
                "src/Directory.Build.targets",
                "<Project>\n  <Sdk Name=\"Microsoft.Build.NoTargets\" Version=\"3.7.0\" />\n</Project>\n",
            ),
    );
    let analysis = plugin
        .analyze(&named_above, &context, &["src/Lib"])
        .answered();
    let fetch = named(&analysis.analyses[0].projects[0].actions, "fetch/sdk");
    assert_eq!(
        arguments(fetch)[3..5],
        [
            "Microsoft.Build.Artifacts@6.2.1",
            "Microsoft.Build.NoTargets@3.7.0"
        ]
    );
}

/// NuGet restores each project of the graph from its own sources: a
/// project referenced whose sources are not the project's has what its
/// lock pins fetched from its feeds, and what a folder of the repository
/// among them holds read where it is by the restore, as NuGet reads a
/// local source, since a fetch can name no folder (`dotnet package
/// download` takes a source by its address alone); one of the project's
/// sources is fetched with it (the control, above).
#[test]
fn a_referenced_project_is_fetched_from_its_own_sources() {
    let plugin = TestPlugin::new(crate::served());
    let context = context(&plugin);
    let lock = "{\"version\":1,\"dependencies\":{\"net10.0\":{\"Tiny\":{\"type\":\"Direct\",\"resolved\":\"1.0.0\"},\"Other\":{\"type\":\"Direct\",\"resolved\":\"2.0.0\"}}}}";
    let graph = tweaked(tests_graph(), "src/Lib/Lib.csproj", |p| {
        p["restore"]["sources"] = serde_json::json!({
            "https://api.nuget.org/v3/index.json": {},
            "/slot/build/action/root/src/Lib/feed/": {}
        });
        p["frameworks"]["net10.0"]["dependencies"] = serde_json::json!({
            "Tiny": {"target": "Package", "version": "[1.0.0, )"},
            "Other": {"target": "Package", "version": "[2.0.0, )"}
        });
    });
    let plan = |host: &TestHost, graph: Vec<u8>| {
        plugin
            .plan(
                host,
                &context,
                "tests/Lib.Tests",
                &[left("tests/Lib.Tests", "evaluate/restore", graph)],
            )
            .answered()
    };
    // The folder holds Tiny, flat, by a name of another case and a
    // version written short, as NuGet finds it all the same.
    let flat = TestHost::new(
        repository()
            .with("src/Lib/packages.lock.json", lock)
            .with("src/Lib/feed/tiny.1.0.nupkg", "a package"),
    );
    let planned = plan(&flat, graph.clone());
    let own = named(&planned.actions, "fetch/packages");
    assert!(!arguments(own).contains(&"Tiny@1.0.0"));
    assert!(!arguments(own).contains(&"-s"));
    let lib = named(&planned.actions, "fetch/packages/1");
    assert_eq!(
        arguments(lib),
        [
            "dotnet",
            "package",
            "download",
            "Other@2.0.0",
            "-o",
            ".frontseat-dotnet/packages/1",
            "-s",
            "https://api.nuget.org/v3/index.json"
        ]
    );
    let evaluate = named(&planned.actions, "evaluate/build");
    assert!(evaluate.inputs.contains(&Input::output("fetch/packages/1")));
    assert!(arguments(evaluate).contains(&"-p:RestoreSources=/slot/build/action/root/src/Lib/feed"));
    // Held in NuGet's own layout too, both packages: nothing is fetched
    // for the project referenced.
    let layout = TestHost::new(
        repository()
            .with("src/Lib/packages.lock.json", lock)
            .with("src/Lib/feed/tiny/1.0.0/tiny.1.0.0.nupkg", "a package")
            .with("src/Lib/feed/Other.2.0.0.nupkg", "a package"),
    );
    let planned = plan(&layout, graph.clone());
    assert!(!planned.actions.iter().any(|a| a.name == "fetch/packages/1"));
    // The control: a folder that holds neither, nor a package whose name
    // only begins as Tiny's, has both fetched from the feed.
    let empty = TestHost::new(
        repository()
            .with("src/Lib/packages.lock.json", lock)
            .with("src/Lib/feed/Tiny.Extra.1.0.0.nupkg", "another package"),
    );
    let planned = plan(&empty, graph);
    let lib = named(&planned.actions, "fetch/packages/1");
    assert!(arguments(lib).contains(&"Tiny@1.0.0"));
    assert!(arguments(lib).contains(&"Other@2.0.0"));
    // A folder outside the repository is no source of the repository's.
    let outside = tweaked(tests_graph(), "src/Lib/Lib.csproj", |p| {
        p["restore"]["sources"] = serde_json::json!({"/home/someone/feed": {}});
        p["frameworks"]["net10.0"]["dependencies"] =
            serde_json::json!({"Tiny": {"target": "Package", "version": "[1.0.0, )"}});
    });
    plugin
        .plan(
            &empty,
            &context,
            "tests/Lib.Tests",
            &[left("tests/Lib.Tests", "evaluate/restore", outside)],
        )
        .refused("local-source-outside-the-repository-not-served");
}

/// A test of Microsoft.Testing.Platform runs as `dotnet test` runs it: the
/// project's RunCommand and its RunArguments, split as .NET splits a
/// process's arguments, in its RunWorkingDirectory; and what `dotnet
/// test` refuses, or would run otherwise, is refused by name.
#[test]
fn a_test_of_the_testing_platform_runs_as_dotnet_test_runs_it() {
    let plugin = TestPlugin::new(crate::served());
    let context = context(&plugin);
    let host = TestHost::new(repository());
    let planned = planned_whole(
        &host,
        &context,
        evaluated(
            &[
                (
                    "RunArguments",
                    "exec \"/slot/build/action/root/tests/Lib.Tests/bin/a b.dll\" --minimum-expected-tests 2 \"c\\\"d\" e\\\\f \"g\"\"h\"",
                ),
                (
                    "RunWorkingDirectory",
                    "/slot/build/action/root/tests/Lib.Tests/bin/Debug/net10.0/",
                ),
            ],
            &[],
        ),
    )
    .answered();
    let test = named(&planned.actions, "test");
    assert_eq!(
        arguments(test)[..8],
        [
            "dotnet",
            "exec",
            "/slot/build/action/root/tests/Lib.Tests/bin/a b.dll",
            "--minimum-expected-tests",
            "2",
            "c\"d",
            "e\\\\f",
            "g\"h"
        ]
    );
    assert_eq!(
        test.command.as_ref().unwrap().directory,
        "bin/Debug/net10.0"
    );
    // A directory to run in outside the project is no action's.
    planned_whole(
        &host,
        &context,
        evaluated(
            &[("RunWorkingDirectory", "/slot/build/action/root/src")],
            &[],
        ),
    )
    .refused("output-outside-the-project-not-served");
    // A project that names no program, or a .dll, is none dotnet test runs.
    for command in ["", "Lib.Tests.dll"] {
        planned_whole(&host, &context, evaluated(&[("RunCommand", command)], &[]))
            .refused("unrunnable-test-application");
    }
    // Launch settings, which dotnet test applies, are not served, in the
    // folder the project says (AppDesignerFolder) or flat.
    for profile in [
        "tests/Lib.Tests/Properties/launchSettings.json",
        "tests/Lib.Tests/Lib.Tests.run.json",
    ] {
        let launched = TestHost::new(repository().with(profile, "{\"profiles\":{}}"));
        planned_whole(&launched, &context, evaluated(&[], &[]))
            .refused("launch-settings-not-served");
    }
    let elsewhere = TestHost::new(repository().with(
        "tests/Lib.Tests/Here/launchSettings.json",
        "{\"profiles\":{}}",
    ));
    planned_whole(
        &elsewhere,
        &context,
        evaluated(&[("AppDesignerFolder", "Here")], &[]),
    )
    .refused("launch-settings-not-served");
    // The control: a launchSettings.json in another folder than the
    // project's is none of its.
    planned_whole(&elsewhere, &context, evaluated(&[], &[])).answered();
    let mut without: serde_json::Value = serde_json::from_slice(&evaluated(&[], &[])).unwrap();
    without["Items"]["TestingPlatformBuilderHook"] =
        serde_json::json!([{"Identity": "11111111-2222-3333-4444-555555555555"}]);
    planned_whole(&host, &context, serde_json::to_vec(&without).unwrap())
        .refused("testing-platform-without-trx-report-not-served");
    // A project of VSTest under this runner, which dotnet test refuses;
    // the control: under VSTest, it is planned.
    let vstest = evaluated(
        &[
            ("IsTestProject", "true"),
            ("IsTestingPlatformApplication", "false"),
        ],
        &[],
    );
    planned_whole(&host, &context, vstest.clone()).refused("vstest-project-under-testing-platform");
    let chosen = TestHost::new(repository().with("global.json", "{}"));
    let planned = planned_whole(&chosen, &context, vstest).answered();
    assert_eq!(arguments(named(&planned.actions, "test"))[1], "test");
}

#[test]
fn the_testing_platform_apphost_finds_the_evaluated_sdk() {
    let plugin = TestPlugin::new(crate::served());
    let context = context(&plugin);
    let host = TestHost::new(repository());
    let plan = planned_whole(
        &host,
        &context,
        evaluated(
            &[
                (
                    "RunCommand",
                    "/slot/build/action/root/tests/Lib.Tests/bin/Lib.Tests",
                ),
                ("NetCoreRoot", "/slot/build/action/root/sdk/"),
            ],
            &[],
        ),
    )
    .answered();
    let command = named(&plan.actions, "test").command.as_ref().unwrap();
    assert!(command
        .environment
        .iter()
        .any(|(key, value)| key == "DOTNET_ROOT" && value == "/slot/build/action/root/sdk/"));
}

/// A project of the graph whose NuGet audit would fail its restore, which
/// a restore offline does not audit, is refused by name, as NuGet makes a
/// warning an error; one whose audit only warns is planned.
#[test]
fn a_project_whose_audit_would_fail_its_restore_is_refused_by_name() {
    let plugin = TestPlugin::new(crate::served());
    let context = context(&plugin);
    let host = TestHost::new(repository());
    let plan = |warnings: serde_json::Value, audit: serde_json::Value| {
        let graph = tweaked(tests_graph(), "src/Lib/Lib.csproj", |p| {
            p["restore"]["warningProperties"] = warnings.clone();
            p["restore"]["restoreAuditProperties"] = audit.clone();
        });
        plugin.plan(
            &host,
            &context,
            "tests/Lib.Tests",
            &[left("tests/Lib.Tests", "evaluate/restore", graph)],
        )
    };
    let on = serde_json::json!({"enableAudit": "true"});
    plan(serde_json::json!({"allWarningsAsErrors": true}), on.clone()).refused("audit-not-served");
    plan(
        serde_json::json!({"warnAsError": ["NU1904"]}),
        serde_json::json!({}),
    )
    .refused("audit-not-served");
    // Planned: audit off, the audit's warnings left warnings, left out, or
    // below the level, and another warning made an error.
    plan(
        serde_json::json!({"allWarningsAsErrors": true}),
        serde_json::json!({"enableAudit": "false"}),
    )
    .answered();
    plan(
        serde_json::json!({"allWarningsAsErrors": true, "warnNotAsError": ["NU1900", "NU1901", "NU1902", "NU1903", "NU1904", "NU1905"]}),
        on.clone(),
    )
    .answered();
    plan(
        serde_json::json!({"warnAsError": ["NU1901", "NU1903"], "noWarn": ["NU1903"]}),
        serde_json::json!({"enableAudit": "true", "auditLevel": "moderate"}),
    )
    .answered();
    plan(serde_json::json!({"warnAsError": ["NU1603"]}), on).answered();
}

/// A lock of several frameworks that pins one package at a version for
/// each is fetched at both, as the offline restore of each framework
/// asks for its own; the control, one version for both, is fetched once.
#[test]
fn a_package_locked_at_a_version_for_each_framework_is_fetched_at_each() {
    let plugin = TestPlugin::new(crate::served());
    let context = context(&plugin);
    let lock = |net8: &str| {
        format!(
            "{{\"version\":1,\"dependencies\":{{\
             \"net10.0\":{{\"Newtonsoft.Json\":{{\"type\":\"Direct\",\"requested\":\"[13.0.3, )\",\"resolved\":\"13.0.3\",\"contentHash\":\"x\"}}}},\
             \"net8.0\":{{\"Newtonsoft.Json\":{{\"type\":\"Direct\",\"requested\":\"[{net8}, )\",\"resolved\":\"{net8}\",\"contentHash\":\"y\"}}}}}}}}"
        )
    };
    let fetched = |lock: String| {
        let host = TestHost::new(
            repository()
                .with("src/Lib/packages.lock.json", lock)
                .with("tests/Lib.Tests/packages.lock.json", LIB_LOCK),
        );
        let planned = plugin
            .plan(
                &host,
                &context,
                "tests/Lib.Tests",
                &[left("tests/Lib.Tests", "evaluate/restore", tests_graph())],
            )
            .answered();
        let fetch = named(&planned.actions, "fetch/packages");
        arguments(fetch)
            .into_iter()
            .filter(|a| a.starts_with("Newtonsoft.Json@"))
            .map(str::to_string)
            .collect::<Vec<_>>()
    };
    assert_eq!(
        fetched(lock("12.0.1")),
        ["Newtonsoft.Json@12.0.1", "Newtonsoft.Json@13.0.3"]
    );
    assert_eq!(fetched(lock("13.0.3")), ["Newtonsoft.Json@13.0.3"]);
    // Each version is required at the line of the lock that pins it, and
    // not at the first that names the package: in the lock's dependencies
    // of another package, or its entry for another framework.
    let written = "{\n  \"version\": 1,\n  \"dependencies\": {\n    \"net10.0\": {\n      \"Other\": {\n        \"type\": \"Direct\",\n        \"resolved\": \"1.0.0\",\n        \"dependencies\": {\n          \"Newtonsoft.Json\": \"13.0.1\"\n        }\n      },\n      \"Newtonsoft.Json\": {\n        \"type\": \"Transitive\",\n        \"resolved\": \"13.0.3\"\n      }\n    },\n    \"net8.0\": {\n      \"Newtonsoft.Json\": {\n        \"type\": \"Direct\",\n        \"resolved\": \"12.0.1\"\n      }\n    }\n  }\n}\n";
    let host = TestHost::new(
        repository()
            .with("src/Lib/packages.lock.json", LIB_LOCK)
            .with("tests/Lib.Tests/packages.lock.json", written),
    );
    let planned = planned_whole(&host, &context, evaluated(&[], &[])).answered();
    let lines: Vec<(&str, i32)> = planned
        .replaced()
        .unwrap()
        .requires
        .iter()
        .filter(|r| {
            r.coordinate
                .as_ref()
                .is_some_and(|c| c.name == "Newtonsoft.Json")
        })
        .map(|r| (r.version.as_str(), r.origin.as_ref().unwrap().line))
        .collect();
    assert_eq!(lines, [("12.0.1", 18), ("13.0.3", 12)]);
}

fn pack_plan(packable: &str, test: &str) -> Answer {
    let plugin = TestPlugin::new(crate::served());
    let host = TestHost::new(repository());
    let context = plugin
        .context(Profile::Production)
        .tool("dotnet", "10.0.403")
        .root(ROOT);
    planned_whole(
        &host,
        &context,
        evaluated(
            &[
                ("IsPackable", packable),
                ("IsTestingPlatformApplication", test),
                ("OutputType", "Library"),
            ],
            &[],
        ),
    )
}

#[test]
fn msbuild_decides_whether_a_project_needs_an_apphost() {
    let plan = pack_plan("true", "false").answered();
    for action in &plan.actions {
        assert!(
            !arguments(action)
                .iter()
                .any(|arg| arg.starts_with("-p:UseAppHost=")),
            "{}",
            action.name
        );
    }
}

#[test]
fn production_packs_only_packable_libraries() {
    for (packable, test, ships) in [
        ("true", "false", true),
        ("false", "false", false),
        ("true", "true", false),
    ] {
        let plan = pack_plan(packable, test).answered();
        assert_eq!(
            plan.actions.iter().any(|a| a.is_package() && a.versioned),
            ships
        );
    }
}

#[test]
fn shipping_a_library_preserves_its_references_own_versions() {
    let plan = pack_plan("true", "false").answered();
    let package = plan.actions.iter().find(|a| a.is_package()).unwrap();
    let args = arguments(package);
    assert!(!args.iter().any(|a| a.starts_with("-p:PackageVersion=")));
    let env = &package.command.as_ref().unwrap().environment;
    let xml = std::str::from_utf8(&package.files[0].content).unwrap();
    for (version, guarded) in [
        ("{frontseat.version:msbuild:src/Lib/Lib.csproj}", true),
        ("{frontseat.version}", false),
    ] {
        let key = env.iter().find(|(_, v)| *v == version).unwrap().0;
        assert_eq!(xml.contains(&format!("'$({key})' != '0.0.0-dev'")), guarded);
    }
}

#[test]
fn a_strict_restore_checks_the_locked_packages_before_compiling() {
    let plugin = TestPlugin::new(crate::served());
    let context = context(&plugin);
    let host = TestHost::new(repository());
    let graph = graph(&[(
        "tests/Lib.Tests",
        "Lib.Tests.csproj",
        "Lib.Tests",
        &[],
        &["MSTest.TestFramework"],
        &[],
    )]);
    let graph = tweaked(graph, "tests/Lib.Tests/Lib.Tests.csproj", |p| {
        p["frameworks"]["net10.0"]["frameworkReferences"] =
            serde_json::json!({"Microsoft.AspNetCore.App": {}});
        p["restore"]["warningProperties"] =
            serde_json::json!({"allWarningsAsErrors": true, "warnNotAsError":["NU1901"]});
        p["restore"]["restoreAuditProperties"] =
            serde_json::json!({"enableAudit":"true", "auditMode":"all"});
    });
    let planned = plugin
        .plan(
            &host,
            &context,
            "tests/Lib.Tests",
            &[
                left("tests/Lib.Tests", "evaluate/build", evaluated(&[], &[])),
                left("tests/Lib.Tests", "evaluate/restore", graph),
            ],
        )
        .answered();
    let audit = named(&planned.actions, "fetch/audit");
    assert!(matches!(&audit.kind, Some(frontseat_plugin::ActionKind::Fetch(f)) if f.fresh));
    assert_eq!(audit.inputs, [Input::output("fetch/packages")]);
    assert_eq!(
        audit.outputs,
        [Output::required(".frontseat-dotnet/audited")]
    );
    let xml = std::str::from_utf8(&audit.files[0].content).unwrap();
    assert!(xml.contains("FrameworkReference Include=\"Microsoft.AspNetCore.App\""));
    assert!(xml.contains("RestoreProjectsAuditedCount"));
    assert!(xml.contains("/configuration/auditSources/add"));
    assert!(xml.contains("Include=\"MSTest.TestFramework\" Version=\"[4.5.3]\""));
    assert!(xml.contains("NU1900;NU1905;NU1902;NU1903;NU1904"));
    assert!(!xml.contains("NU1901"));
    assert!(named(&planned.actions, "compile")
        .inputs
        .contains(&Input::output("fetch/audit")));
    assert!(!named(&planned.actions, "evaluate/build")
        .inputs
        .contains(&Input::output("fetch/audit")));
}

#[test]
fn strict_project_references_keep_their_own_audit_policy() {
    let plugin = TestPlugin::new(crate::served());
    let context = context(&plugin);
    let host = TestHost::new(repository().with("src/Lib/packages.lock.json", TESTS_LOCK));
    let mut graph = tests_graph();
    for (path, code) in [
        ("src/Lib/Lib.csproj", "NU1900"),
        ("tests/Lib.Tests/Lib.Tests.csproj", "NU1904"),
    ] {
        graph = tweaked(graph, path, |p| {
            p["restore"]["warningProperties"] = serde_json::json!({"warnAsError":[code]});
            p["restore"]["restoreAuditProperties"] = serde_json::json!({"auditMode":"all"});
        });
    }
    let planned = plugin
        .plan(
            &host,
            &context,
            "tests/Lib.Tests",
            &[left("tests/Lib.Tests", "evaluate/restore", graph)],
        )
        .answered();
    let first = named(&planned.actions, "fetch/audit");
    let second = named(&planned.actions, "fetch/audit/1");
    assert_ne!(first.outputs, second.outputs);
    assert_ne!(first.files[0].content, second.files[0].content);
    for audit in [first, second] {
        assert_eq!(audit.inputs, [Input::output("fetch/packages")]);
    }
}

#[test]
fn a_runtime_lock_can_reuse_only_versions_covered_by_the_framework_audit() {
    let plugin = TestPlugin::new(crate::served());
    let context = context(&plugin);
    let graph = tweaked(tests_graph(), "tests/Lib.Tests/Lib.Tests.csproj", |p| {
        p["restore"]["warningProperties"] = serde_json::json!({"allWarningsAsErrors":true});
        p["restore"]["restoreAuditProperties"] = serde_json::json!({"auditMode":"all"});
    });
    let plan = |target: &str, id: &str, version: &str| {
        let mut lock: serde_json::Value = serde_json::from_str(TESTS_LOCK).unwrap();
        lock["dependencies"][target] =
            serde_json::json!({(id):{"type":"Transitive","resolved":version}});
        let host = TestHost::new(
            repository().with("tests/Lib.Tests/packages.lock.json", lock.to_string()),
        );
        plugin.plan(
            &host,
            &context,
            "tests/Lib.Tests",
            &[left("tests/Lib.Tests", "evaluate/restore", graph.clone())],
        )
    };
    let runtime = "net10.0/win-x86";
    let id = "MSTest.TestFramework";
    let planned = plan(runtime, id, "4.5.3").answered();
    let audit = named(&planned.actions, "fetch/audit");
    let xml = std::str::from_utf8(&audit.files[0].content).unwrap();
    assert_eq!(xml.matches("Include=\"MSTest.TestFramework\"").count(), 1);
    plan(runtime, id, "4.5.4").refused("audit-not-served");
    plan(runtime, "Runtime.Only", "4.5.3").refused("audit-not-served");
    plan("net9.0", id, "4.5.3").refused("audit-not-served");
}

#[test]
fn a_strict_audit_needs_no_packages_only_for_a_complete_package_free_graph() {
    let plugin = TestPlugin::new(crate::served());
    let context = context(&plugin);
    let host = TestHost::new(repository().without("src/Lib/packages.lock.json"));
    let plan = |host: &TestHost, input| {
        let strict = tweaked(input, "src/Lib/Lib.csproj", |p| {
            p["restore"]["warningProperties"] = serde_json::json!({"allWarningsAsErrors": true});
            p["restore"]["restoreAuditProperties"] =
                serde_json::json!({"enableAudit": "true", "auditMode": "all"});
        });
        plugin.plan(
            host,
            &context,
            "src/Lib",
            &[left("src/Lib", "evaluate/restore", strict)],
        )
    };
    let bare = graph(&[("src/Lib", "Lib.csproj", "Lib", &[], &[], &[])]);
    let empty = TestHost::new(repository());
    for h in [&host, &empty] {
        let answer = plan(h, bare.clone()).answered();
        assert_eq!(answer.actions.len(), 1);
        assert_eq!(answer.actions[0].name, "evaluate/build");
    }
    let missing = tweaked(bare.clone(), "src/Lib/Lib.csproj", |p| {
        p.as_object_mut().unwrap().remove("frameworks");
    });
    plan(&host, missing).refused("audit-not-served");
    for pointer in ["/format", "/restore", "/restore/absent"] {
        let mut input: serde_json::Value = serde_json::from_slice(&bare).unwrap();
        match pointer {
            "/restore/absent" => input["restore"]["absent"] = serde_json::json!({}),
            _ => *input.pointer_mut(pointer).unwrap() = serde_json::Value::Null,
        }
        plan(&host, serde_json::to_vec(&input).unwrap()).refused("audit-not-served");
    }
    let missing = tweaked(bare.clone(), "src/Lib/Lib.csproj", |p| {
        p["restore"]["frameworks"]["net10.0"]
            .as_object_mut()
            .unwrap()
            .remove("projectReferences");
    });
    plan(&host, missing).refused("audit-not-served");
    let mismatch = tweaked(bare.clone(), "src/Lib/Lib.csproj", |p| {
        p["restore"]["frameworks"]["net10.0"]["projectReferences"]
            [format!("{ROOT}/src/Lib/Lib.csproj")] =
            serde_json::json!({"projectPath": "missing.csproj"});
    });
    plan(&host, mismatch).refused("audit-not-served");
    let unresolved = graph(&[(
        "src/Lib",
        "Lib.csproj",
        "Lib",
        &["other/Other.csproj"],
        &[],
        &[],
    )]);
    plan(&host, unresolved).refused("audit-not-served");
    let referenced = graph(&[
        (
            "tests/Lib.Tests",
            "Lib.Tests.csproj",
            "Lib.Tests",
            &[],
            &[],
            &[],
        ),
        (
            "src/Lib",
            "Lib.csproj",
            "Lib",
            &["tests/Lib.Tests/Lib.Tests.csproj"],
            &[],
            &[],
        ),
    ]);
    let referenced = tweaked(referenced, "tests/Lib.Tests/Lib.Tests.csproj", |p| {
        p["restore"]["sources"] = serde_json::json!({format!("{ROOT}/feed"): {}});
    });
    let no_lock = TestHost::new(repository().without("tests/Lib.Tests/packages.lock.json"));
    plan(&no_lock, referenced.clone()).answered();
    let local =
        TestHost::new(repository().with("feed/mstest.testframework.4.5.3.nupkg", "package"));
    plan(&local, referenced).refused("audit-not-served");
    let package = graph(&[("src/Lib", "Lib.csproj", "Lib", &[], &["A"], &[])]);
    plan(&empty, package).refused("audit-not-served");
    let download = graph(&[(
        "src/Lib",
        "Lib.csproj",
        "Lib",
        &[],
        &[],
        &[("A", "[1.0.0]")],
    )]);
    plan(&host, download).refused("audit-not-served");
}

#[test]
fn plans_share_only_packages_pinned_for_the_worker_feed() {
    let plugin = TestPlugin::new(crate::served());
    let context = context(&plugin);
    let lock = |byte: &str| TESTS_LOCK.replace("\"x\"", &format!("\"{}AA==\"", byte.repeat(84)));
    let graph = graph(&[(
        "src/Lib",
        "Lib.csproj",
        "Lib",
        &[],
        &["MSTest.TestFramework"],
        &[],
    )]);
    let bare = tweaked(graph.clone(), "src/Lib/Lib.csproj", |p| {
        p["restore"]["configFilePaths"] = serde_json::json!(["/etc/opt/NuGet/Config/nuget.config"]);
        p["restore"]["warningProperties"] = serde_json::json!({"allWarningsAsErrors": true});
        p["restore"]["restoreAuditProperties"] =
            serde_json::json!({"enableAudit":"true","auditMode":"all"});
    });
    let plan = |pin: String, bytes: Vec<u8>, configured: bool| {
        let mut files = repository().with("src/Lib/packages.lock.json", pin);
        if !configured {
            files = files.without("nuget.config");
        }
        let host = TestHost::new(files);
        plugin
            .plan(
                &host,
                &context,
                "src/Lib",
                &[left("src/Lib", "evaluate/restore", bytes)],
            )
            .answered()
    };
    let answer = plan(lock("A"), bare.clone(), false);
    let fetch = answer
        .actions
        .iter()
        .find(|a| a.as_shared_fetch().is_some())
        .expect("shared fetch after evaluation");
    assert!(fetch.inputs.is_empty());
    assert!(arguments(fetch).contains(&"mstest.testframework@4.5.3"));
    for name in ["evaluate/build", "fetch/audit"] {
        assert!(named(&answer.actions, name)
            .inputs
            .contains(&Input::output(&fetch.name)));
    }
    let changed = plan(lock("B"), bare.clone(), false);
    let other = changed
        .actions
        .iter()
        .find(|a| a.as_shared_fetch().is_some())
        .unwrap();
    assert_ne!(fetch.files, other.files);
    assert!(answer.actions.iter().all(|a| a.name != "fetch/packages"));
    let runtime = tweaked(bare.clone(), "src/Lib/Lib.csproj", |p| {
        p["frameworks"]["net10.0"]["downloadDependencies"] =
            serde_json::json!([{"name":"Runtime.Pack", "version":"[10.0.0]"}]);
    });
    let mixed = plan(lock("A"), runtime, false);
    let remaining = arguments(named(&mixed.actions, "fetch/packages"));
    assert!(remaining.contains(&"Runtime.Pack@10.0.0"));
    assert!(!remaining
        .iter()
        .any(|a| a.to_lowercase().contains("mstest")));
    for dependency in [fetch.name.as_str(), "fetch/packages"] {
        assert!(named(&mixed.actions, "evaluate/build")
            .inputs
            .contains(&Input::output(dependency)));
    }
    let extra = tweaked(bare.clone(), "src/Lib/Lib.csproj", |p| {
        p["restore"]["sources"]["https://second.example/v3/index.json"] = serde_json::json!({});
    });
    for local in [
        plan(lock("A"), graph, true),
        plan(TESTS_LOCK.into(), bare, false),
        plan(lock("A"), extra, false),
    ] {
        assert!(named(&local.actions, "fetch/packages").is_fetch());
        assert!(local.actions.iter().all(|a| a.as_shared_fetch().is_none()));
    }
}

#[test]
fn plain_workers_resolve_each_dotnet_action_at_its_own_root() {
    let plugin = TestPlugin::new(crate::served());
    let context = context(&plugin).root("");
    let host = TestHost::new(repository());
    let manifest = "tests/Lib.Tests/Lib.Tests.csproj";
    let evaluation = evaluated(
        &[
            ("MSBuildProjectFullPath", &format!("{ROOT}/{manifest}")),
            (
                "RunArguments",
                &format!("{ROOT} --repo={ROOT} --route=/__frontseat_dotnet_root__/docs"),
            ),
        ],
        &[],
    );
    let moved = String::from_utf8(evaluation)
        .unwrap()
        .replace(ROOT, "/worker/two");
    let planned = planned_whole(&host, &context, moved.into_bytes()).answered();
    for name in ["evaluate/build", "compile", "test"] {
        let command = named(&planned.actions, name).command.as_ref().unwrap();
        assert!(!format!("{command:?}").contains(ROOT));
        assert!(!format!("{command:?}").contains("/worker/two"));
        assert!(command.arguments.iter().all(|arg| !arg.contains('\0')));
    }
    assert!(arguments(named(&planned.actions, "test"))
        .contains(&"--route=/__frontseat_dotnet_root__/docs"));
    let outside = evaluated(
        &[("MSBuildProjectFullPath", &format!("{ROOT}/{manifest}"))],
        &["/outside/untrusted.cs"],
    );
    planned_whole(&host, &context, outside).refused("outside-the-repository-not-served");
}

#[test]
fn plain_vstest_restores_the_requested_configuration() {
    let plugin = TestPlugin::new(crate::served());
    let host = TestHost::new(repository().with("global.json", "{}"));
    let project = format!("{ROOT}/tests/Lib.Tests/Lib.Tests.csproj");
    for (profile, expected) in [
        (Profile::Development, "Debug"),
        (Profile::Production, "Release"),
    ] {
        let context = plugin.context(profile).tool("dotnet", "10.0.403").root("");
        let plan = planned_whole(
            &host,
            &context,
            evaluated(
                &[
                    ("MSBuildProjectFullPath", &project),
                    ("IsTestProject", "true"),
                    ("IsTestingPlatformApplication", ""),
                ],
                &[],
            ),
        )
        .answered();
        let args = arguments(named(&plan.actions, "test"));
        assert!(args.contains(&"Lib.Tests.csproj"));
        assert!(args.contains(&format!("-rp:Configuration={expected}").as_str()));
    }
}
