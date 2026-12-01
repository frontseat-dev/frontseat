//! The actions of a .NET project and the commands they run, each with
//! the .NET SDK the repository pins. Every action that runs MSBuild runs
//! at the grid's one root, observed and given the whole repository, as
//! MSBuild reads whatever its imports, wildcards and conditions lead to;
//! and offline: the packages a fetch left are its packages folder and its
//! only source, and its lock is held to (`RestoreLockedMode`). They are
//! told so by MSBuild's global properties, which nothing a repository
//! writes overrides.
use std::collections::BTreeSet;

use frontseat_plugin::prelude::*;
use frontseat_plugin::{kinds, repository::join};

/// The tool every action runs, as the repository pins it in mise.
pub(crate) const DOTNET: &str = "dotnet";

/// Where the plugin keeps what its actions leave beneath a project: a
/// directory MSBuild's default items leave out, as they leave out every
/// directory whose name begins with a dot.
const KEPT: &str = ".frontseat-dotnet";

/// The fetch of the MSBuild SDKs evaluating the project resolves.
pub(crate) const FETCH_SDKS: &str = "fetch/sdk";
/// The fetch of the packages restoring the project brings.
pub(crate) const FETCH_PACKAGES: &str = "fetch/packages";
/// The evaluation of the project's restore graph.
pub(crate) const EVALUATE_RESTORE: &str = "evaluate/restore";
/// The evaluation of the project as it builds, once restored.
pub(crate) const EVALUATE_BUILD: &str = "evaluate/build";

/// What the SDK fetch leaves: a packages folder of the SDKs alone.
pub(crate) fn sdks() -> String {
    format!("{KEPT}/sdks/")
}

/// What the packages fetch leaves: the project's packages folder.
pub(crate) fn packages() -> String {
    format!("{KEPT}/packages/")
}

/// The file the restore graph's evaluation leaves.
pub(crate) fn restore_graph() -> String {
    format!("{KEPT}/restore.json")
}

/// The file the build's evaluation leaves: in the project's own
/// directory, as MSBuild writes what it was asked into a directory that is
/// there, and fails where none is (`-getResultOutputFile`); a project
/// that has no package to fetch has nothing of the plugin's beneath it
/// before.
pub(crate) fn evaluation() -> String {
    format!("{KEPT}.evaluation.json")
}

/// The configuration a profile builds: Debug to develop, Release for
/// production.
pub(crate) fn configuration(profile: Profile) -> &'static str {
    match profile {
        Profile::Production => "Release",
        _ => "Debug",
    }
}

/// The environment of every action: nothing of the .NET SDK's telemetry,
/// first-run experience or update checks, which reach the network, and
/// no MSBuild node or compiler server that outlives the command. NuGet
/// checks a certificate's revocation with what it holds, and the lock's
/// hash of each package is what is held to (NU1403).
fn quiet(command: Command) -> Command {
    command
        .env("DOTNET_CLI_TELEMETRY_OPTOUT", "1")
        .env("DOTNET_NOLOGO", "1")
        .env("DOTNET_SKIP_FIRST_TIME_EXPERIENCE", "1")
        .env("DOTNET_CLI_WORKLOAD_UPDATE_NOTIFY_DISABLE", "1")
        .env("DOTNET_GENERATE_ASPNET_CERTIFICATE", "false")
        .env("TESTINGPLATFORM_TELEMETRY_OPTOUT", "1")
        .env("MSBUILDDISABLENODEREUSE", "1")
        .env("NUGET_CERT_REVOCATION_MODE", "offline")
}

/// The same command, offline, for a command that runs MSBuild: the
/// packages folder at `folder`, beneath the root, is NuGet's packages
/// folder and its only source, and what is restored is held to each
/// project's lock. These are global properties (`-p:`), which no project
/// file, Directory.Build.props or response file sets otherwise; the
/// compiler runs in the build's own process.
///
/// No apphost is written beside a program: the SDK writes one through
/// memory it maps by shm_open, beneath /dev/shm, which the confiner gives
/// an action no write to, and the build fails (MSB4018, "Access to the
/// path is denied"). A test runs its program with `dotnet exec` instead.
fn offline(mut command: Command, folder: &str) -> Command {
    command.arguments.extend([
        format!("-p:RestorePackagesPath={folder}"),
        format!("-p:RestoreSources={folder}"),
        "-p:RestoreLockedMode=true".to_string(),
        "-p:UseSharedCompilation=false".to_string(),
        "-p:UseAppHost=false".to_string(),
    ]);
    held(command, folder)
}

/// The same command, told where the packages are: NuGet, and the SDK
/// resolver MSBuild finds a NuGet SDK by, read the packages folder from
/// the environment.
fn held(command: Command, folder: &str) -> Command {
    quiet(command).env("NUGET_PACKAGES", folder)
}

/// Where a folder the plugin keeps beneath a project is, beneath the
/// grid's root, as an action held to the root names it.
fn at_root(repo: &Repository, root: &str, kept: &str) -> String {
    join(repo.root(), &join(root, kept.trim_end_matches('/')))
}

/// The file name of a project's file, which every command names.
pub(crate) fn file_name(manifest: &str) -> &str {
    manifest.rsplit_once('/').map_or(manifest, |(_, name)| name)
}

/// The fetch of the MSBuild SDKs evaluating the project resolves, with
/// the tool's own command for one package: each into the folder the
/// evaluation is told is NuGet's, from the sources NuGet's configuration
/// files above the project name, which it is given (`sources`).
pub(crate) fn fetch_sdks(sdks: &BTreeSet<crate::project::Sdk>, sources: &[String]) -> Action {
    download(
        FETCH_SDKS,
        sdks.iter().map(crate::project::Sdk::package),
        &self::sdks(),
        sources,
    )
}

/// The fetch of every package restoring the project brings: each its
/// lock pins, of it and of every project it references, each package an
/// SDK the project imports reads, and each one MSBuild asks to download
/// whole (`PackageDownload`), named exactly by the restore graph its
/// evaluation said.
pub(crate) fn fetch_packages(packages: &BTreeSet<String>, inputs: &[String]) -> Action {
    download(
        FETCH_PACKAGES,
        packages.iter().cloned(),
        &self::packages(),
        inputs,
    )
}

fn download(
    name: &str,
    packages: impl Iterator<Item = String>,
    into: &str,
    inputs: &[String],
) -> Action {
    let arguments: Vec<String> = [DOTNET, "package", "download"]
        .into_iter()
        .map(String::from)
        .chain(packages)
        .chain(["-o".into(), into.trim_end_matches('/').into()])
        .collect();
    Action::new(name, quiet(Command::new(arguments)))
        .tool(DOTNET)
        .inputs(inputs.iter().map(Input::source))
        .output(Output::required(into))
        .fetch()
}

/// The evaluation of the project's restore graph: MSBuild writes the
/// graph NuGet would restore, every project it references among it, each
/// with its lock, its sources and what it downloads, without restoring.
pub(crate) fn evaluate_restore(
    repo: &Repository,
    root: &str,
    manifest: &str,
    fetched: bool,
) -> Result<Action, Error> {
    let graph = at_root(repo, root, &restore_graph());
    let command = Command::new([
        DOTNET.to_string(),
        "msbuild".into(),
        file_name(manifest).into(),
        "-nologo".into(),
        // MSBuild prints what went wrong where it prints the rest; its
        // own file logger writes the errors alone to standard error,
        // which is what is said where an evaluation fails.
        "-fl".into(),
        ERRORS_TO_STDERR.into(),
        "-t:GenerateRestoreGraphFile".into(),
        format!("-p:RestoreGraphOutputPath={graph}"),
        format!("-p:Configuration={}", configuration(repo.profile()?)),
    ]);
    let command = quiet(command).env("NUGET_PACKAGES", at_root(repo, root, &sdks()));
    let mut action = Action::new(EVALUATE_RESTORE, command)
        .tool(DOTNET)
        .evaluate()
        .inputs([Input::whole_repository()])
        .output(Output::required(restore_graph()));
    if fetched {
        action = action.inputs([Input::output(FETCH_SDKS)]);
    }
    Ok(action)
}

/// MSBuild's file logger, told to write each error, and nothing else, to
/// standard error.
const ERRORS_TO_STDERR: &str = "-flp:LogFile=/dev/stderr;ErrorsOnly";

/// What the build's evaluation asks MSBuild of the project once restored.
pub(crate) const PROPERTIES: [&str; 8] = [
    "TargetFramework",
    "TargetFrameworks",
    "TargetPath",
    "TargetDir",
    "BaseIntermediateOutputPath",
    "OutputType",
    "IsTestProject",
    "IsTestingPlatformApplication",
];
pub(crate) const ITEMS: [&str; 4] = ["ProjectReference", "Compile", "Content", "None"];

/// The evaluation of the project as it builds: an offline restore, then
/// what MSBuild says of the project as restored (its output, whether it
/// is a test and what it references), written whole to a file.
pub(crate) fn evaluate_build(
    repo: &Repository,
    root: &str,
    manifest: &str,
    fetched: bool,
) -> Result<Action, Error> {
    let mut arguments: Vec<String> = vec![
        DOTNET.into(),
        "msbuild".into(),
        file_name(manifest).into(),
        "-nologo".into(),
        // MSBuild prints what went wrong where it prints the rest; its
        // own file logger writes the errors alone to standard error,
        // which is what is said where an evaluation fails.
        "-fl".into(),
        ERRORS_TO_STDERR.into(),
        "-restore".into(),
        // The cheapest target that runs once the project is restored, so
        // that what follows is said of the project restored.
        "-t:GetTargetPath".into(),
        format!("-p:Configuration={}", configuration(repo.profile()?)),
    ];
    arguments.extend(PROPERTIES.iter().map(|p| format!("-getProperty:{p}")));
    arguments.extend(ITEMS.iter().map(|i| format!("-getItem:{i}")));
    arguments.push(format!(
        "-getResultOutputFile:{}",
        at_root(repo, root, &evaluation())
    ));
    let command = offline(Command::new(arguments), &at_root(repo, root, &packages()));
    let mut action = Action::new(EVALUATE_BUILD, command)
        .tool(DOTNET)
        .evaluate()
        .inputs([Input::whole_repository()])
        .output(Output::required(evaluation()));
    if fetched {
        action = action.inputs([Input::output(FETCH_PACKAGES)]);
    }
    Ok(action)
}

/// What a project builds, as its evaluation said it: where its output and
/// its intermediates are, beneath it, and how it tests.
pub(crate) struct Built<'a> {
    pub(crate) manifest: &'a str,
    pub(crate) output: String,
    pub(crate) intermediates: String,
    /// The file MSBuild builds, relative to the project: what a test of
    /// Microsoft.Testing.Platform runs.
    pub(crate) program: String,
    pub(crate) test: Option<Runner>,
    pub(crate) fetched: bool,
}

/// The test runner a project's tests run on: VSTest, or
/// Microsoft.Testing.Platform where global.json chooses it.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(crate) enum Runner {
    VsTest,
    Platform,
}

/// The project's compile and test: each observed, given the whole
/// repository and the packages fetched. The compile builds the project
/// and each project it references, as `dotnet build` does, restoring
/// offline first, and leaves the project's output and intermediates; the
/// test runs what the compile left.
///
/// A test of VSTest runs as `dotnet test --no-build` runs it. A test of
/// Microsoft.Testing.Platform is its own program, which that `dotnet test`
/// runs as `dotnet exec <program> --no-banner`, adding only how it reports
/// back to it: a pipe beneath /tmp, which its command line names and an
/// action may not write. So the program is run as that, and passes or
/// fails by its own exit code, as `dotnet test` reads it. It runs in the
/// project's directory, where `dotnet test` runs it in its output's: the
/// host places no directory an action runs in where another action's
/// output is held.
pub(crate) fn built(repo: &Repository, root: &str, built: &Built) -> Result<Vec<Action>, Error> {
    let configuration = configuration(repo.profile()?);
    let folder = at_root(repo, root, &packages());
    let file = file_name(built.manifest);
    let given = |action: Action| {
        let action = action
            .tool(DOTNET)
            .observed()
            .inputs([Input::whole_repository()]);
        if built.fetched {
            action.inputs([Input::output(FETCH_PACKAGES)])
        } else {
            action
        }
    };
    let compile = given(Action::new(
        kinds::COMPILE,
        offline(
            Command::new([DOTNET, "build", file, "-c", configuration, "-nologo"]),
            &folder,
        ),
    ))
    .output(Output::required(built.output.clone()))
    .output(Output::required(built.intermediates.clone()));
    let mut actions = vec![compile];
    if let Some(runner) = built.test {
        let command = match runner {
            Runner::Platform => {
                Command::new([DOTNET, "exec", built.program.as_str(), "--no-banner"])
            }
            Runner::VsTest => Command::new([
                DOTNET,
                "test",
                file,
                "-nologo",
                "-c",
                configuration,
                "--no-build",
            ]),
        };
        // A test runs what the compile left and restores nothing; a
        // program of Microsoft.Testing.Platform hands on what it does not
        // know of its command line, so neither is told more.
        actions.push(
            given(Action::new(kinds::TEST, held(command, &folder)))
                .inputs([Input::output(kinds::COMPILE)])
                .test(),
        );
    }
    Ok(actions)
}
