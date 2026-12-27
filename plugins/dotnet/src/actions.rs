//! MSBuild evaluates imports and wildcards with the repository available.
//! Offline restores use the fetched packages and enforce the lock.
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

/// The TRX report a test of Microsoft.Testing.Platform writes, by its
/// name, in the directory of its results.
const REPORT: &str = "test.trx";

/// Where a test of Microsoft.Testing.Platform writes its results, for a
/// framework where the project builds for several.
fn results(piece: Option<&str>) -> String {
    match piece {
        Some(framework) => format!("{KEPT}/results/{framework}"),
        None => format!("{KEPT}/results"),
    }
}

/// What the SDK fetch leaves: a packages folder of the SDKs alone.
pub(crate) fn sdks() -> String {
    format!("{KEPT}/sdks/")
}

/// What a fetch of packages leaves: a folder of packages of its own,
/// one for each set of sources its project's restore graph reads, the
/// project's own the first.
pub(crate) fn packages(group: usize) -> String {
    format!("{KEPT}/packages/{group}/")
}

/// The packages folder an offline restore extracts into: the action's
/// own, which a restore whose packages are all in the folders fetched
/// leaves empty.
fn restored() -> String {
    format!("{KEPT}/restored")
}

/// The file the restore graph's evaluation leaves.
pub(crate) fn restore_graph() -> String {
    format!("{KEPT}/restore.json")
}

/// The file the build's evaluation of a framework leaves: in the
/// project's own directory, as MSBuild writes what it was asked into a
/// directory that is there, and fails where none is
/// (`-getResultOutputFile`); a project that has no package to fetch has
/// nothing of the plugin's beneath it before. A project of one framework
/// has one, whichever way it names it.
pub(crate) fn evaluation(framework: Option<&str>) -> String {
    match framework {
        Some(framework) => format!("{KEPT}.evaluation.{framework}.json"),
        None => format!("{KEPT}.evaluation.json"),
    }
}

/// An action's name for a framework of a project: the kind alone where
/// the project builds for one, a piece of it for each where it builds for
/// several.
pub(crate) fn named(kind: &str, framework: Option<&str>) -> String {
    match framework {
        Some(framework) => format!("{kind}/{framework}"),
        None => kind.to_string(),
    }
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

/// What a project's fetches left, each a folder of packages beneath it:
/// the folders, and the fetches that left them.
#[derive(Clone, Debug, Default)]
pub(crate) struct Fetched {
    pub(crate) folders: Vec<String>,
    pub(crate) fetches: Vec<String>,
    /// The folders of the repository, relative to it, that another
    /// project's sources name: read where they are, as NuGet reads a
    /// local source, since a fetch can name none of them.
    pub(crate) sources: Vec<String>,
}

/// The same command, offline, for a command that runs MSBuild: what was
/// fetched is NuGet's fallback folders, which it reads in place, and no
/// source is reached but the folders of the repository another project's
/// sources name; what is restored is held to each project's lock.
/// These are global properties (`-p:`), which no project file,
/// Directory.Build.props or response file sets otherwise; the compiler
/// runs in the build's own process.
fn offline(mut command: Command, at: &At, fetched: &Fetched) -> Command {
    let restored = at.root(&restored());
    // The sources: the folders of the repository another project's
    // sources name, where there are any, else the restore's own folder,
    // which names no source of the repository's configuration and is
    // read for nothing. A property's value names several apart by ";",
    // which MSBuild's command line takes for another property unescaped.
    let mut sources: Vec<String> = fetched
        .sources
        .iter()
        .map(|folder| join(at.top, folder))
        .collect();
    if sources.is_empty() {
        sources.push(restored.clone());
    }
    command.arguments.extend([
        format!("-p:RestorePackagesPath={restored}"),
        format!("-p:RestoreSources={}", sources.join("%3B")),
        "-p:RestoreLockedMode=true".to_string(),
        // NuGet resolves again what a lock holds where the project asks it
        // to (RestoreForceEvaluate), and the lock no longer holds it.
        "-p:RestoreForceEvaluate=false".to_string(),
        "-p:UseSharedCompilation=false".to_string(),
    ]);
    if !fetched.folders.is_empty() {
        let folders: Vec<String> = fetched.folders.iter().map(|f| at.root(f)).collect();
        command
            .arguments
            .push(format!("-p:RestoreFallbackFolders={}", folders.join("%3B")));
    }
    held(command, at, fetched)
}

/// The same command, told where the packages are: NuGet, and the SDK
/// resolver MSBuild finds a NuGet SDK by, read its packages folder and
/// its fallback folders from the environment.
fn held(command: Command, at: &At, fetched: &Fetched) -> Command {
    let folders: Vec<String> = fetched.folders.iter().map(|f| at.root(f)).collect();
    let command = quiet(command).env("NUGET_PACKAGES", at.root(&restored()));
    if folders.is_empty() {
        command
    } else {
        command.env("NUGET_FALLBACK_PACKAGES", folders.join(";"))
    }
}

// Only the worker knows its absolute root on standard REAPI.
// NUL is impossible in an OS path or argument. Split on it while
// constructing the command so it never crosses the plugin boundary.
const ROOT: &str = "\0";

pub(crate) fn top<'a>(repo: &'a Repository) -> &'a str {
    if repo.root().is_empty() {
        ROOT
    } else {
        repo.root()
    }
}

pub(crate) struct At<'a> {
    pub(crate) top: &'a str,
    pub(crate) project: &'a str,
}

impl At<'_> {
    /// NuGet requires absolute paths, including each entry in its lists.
    /// Pass project values as arguments without reinterpreting shell syntax.
    fn command(&self, mut command: Command) -> Result<Command, Error> {
        if self.top != ROOT {
            return Ok(command);
        }
        let up = frontseat_plugin::repository::up_from(&join(self.project, &command.directory))?;
        let mut args = vec![
            "sh".into(),
            "-ec".into(),
            String::new(),
            "dotnet".into(),
            format!("{up}."),
        ];
        // Only positional indices and plugin-owned variable names enter
        // the script. All values, even those with quotes, remain data.
        let mut word = |value: &str| {
            let mut quoted = String::from("\"");
            for (i, part) in value.split(ROOT).enumerate() {
                if i != 0 {
                    quoted.push_str("${root}");
                }
                if !part.is_empty() {
                    quoted.push_str(&format!("${{{}}}", args.len() - 3));
                    args.push(part.to_owned());
                }
            }
            quoted.push('"');
            quoted
        };
        let mut script = String::from("root=$(cd \"$1\" && pwd -P)\n");
        command.environment.retain(|name, value| {
            if value.contains(ROOT) {
                script.push_str(&format!("export {name}={}\n", word(value)));
                false
            } else {
                true
            }
        });
        script.push_str("exec");
        for arg in &command.arguments {
            script.push(' ');
            script.push_str(&word(arg));
        }
        args[2] = script;
        command.arguments = args;
        Ok(command)
    }

    /// Where something beneath the project is, beneath the root.
    fn root(&self, kept: &str) -> String {
        join(self.top, &join(self.project, kept.trim_end_matches('/')))
    }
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

/// A fetch of packages restoring the project brings: those of the
/// projects of its restore graph that read one set of sources, each its
/// lock pins and each one MSBuild asks to download whole
/// (`PackageDownload`), named exactly by the restore graph its evaluation
/// said. The project's own set is read as NuGet reads it, from the
/// configuration files above the project; another, as the restore graph
/// says NuGet reads it for those projects (`-s`), since NuGet restores
/// each project from its own sources.
pub(crate) struct Download {
    pub(crate) group: usize,
    pub(crate) packages: BTreeSet<String>,
    pub(crate) sources: Option<Vec<String>>,
    pub(crate) inputs: Vec<String>,
}

impl Download {
    /// The fetch's name: the project's own, and a piece for each other.
    pub(crate) fn name(&self) -> String {
        match self.group {
            0 => FETCH_PACKAGES.to_string(),
            group => format!("{FETCH_PACKAGES}/{group}"),
        }
    }
}

/// The fetch of a group of packages.
pub(crate) fn fetch_packages(download: &Download) -> Action {
    let mut action = self::download(
        &download.name(),
        download.packages.iter().cloned(),
        &packages(download.group),
        &download.inputs,
    );
    if let (Some(sources), Some(command)) = (&download.sources, action.command.as_mut()) {
        for source in sources {
            command.arguments.extend(["-s".to_string(), source.clone()]);
        }
    }
    action
}

pub(crate) const SHARED_PACKAGES: &str = ".frontseat-nuget";

pub(crate) fn shared_package(
    name: &str,
    id: &str,
    version: &str,
    hash: &str,
    global: Option<frontseat_plugin::File>,
) -> Result<Action, Error> {
    let into = join(
        &frontseat_plugin::repository::home_from("")?,
        SHARED_PACKAGES,
    );
    let output = format!("~/{SHARED_PACKAGES}/{id}/{version}/");
    Ok(Action {
        command: Some(download_command(
            std::iter::once(format!("{id}@{version}")),
            &into,
        )),
        tools: vec![DOTNET.into()],
        // NuGet checks the package against its lock during offline restore.
        // Include its content hash in the fetch input tree as well: a
        // changed pin must never reuse bytes fetched for the old lock.
        ..Action::shared_fetch(name, [output])
            .files(global)
            .file(frontseat_plugin::File {
                path: "nuget.contentHash".into(),
                content: hash.as_bytes().to_vec(),
                ..Default::default()
            })
    })
}

fn download(
    name: &str,
    packages: impl Iterator<Item = String>,
    into: &str,
    inputs: &[String],
) -> Action {
    Action::new(name, download_command(packages, into))
        .tool(DOTNET)
        .inputs(inputs.iter().map(Input::source))
        .output(Output::required(into))
        .fetch()
}

fn download_command(packages: impl Iterator<Item = String>, into: &str) -> Command {
    let mut arguments: Vec<String> = [DOTNET, "package", "download"]
        .into_iter()
        .map(String::from)
        .chain(packages)
        .collect();
    // NuGet filters out prereleases even for an exact id@version.
    if arguments.iter().any(|arg| {
        arg.split_once('@')
            .is_some_and(|(_, version)| version.split('+').next().unwrap_or_default().contains('-'))
    }) {
        arguments.push("--prerelease".into());
    }
    arguments.extend(["-o".into(), into.trim_end_matches('/').into()]);
    quiet(Command::new(arguments))
}

/// The evaluation of the project's restore graph: MSBuild writes the
/// graph NuGet would restore, every project it references among it, each
/// with its lock, its sources, its frameworks and what it downloads,
/// without restoring.
pub(crate) fn evaluate_restore(
    repo: &Repository,
    root: &str,
    manifest: &str,
    fetched: bool,
) -> Result<Action, Error> {
    let at = At {
        top: top(repo),
        project: root,
    };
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
        format!("-p:RestoreGraphOutputPath={}", at.root(&restore_graph())),
        format!("-p:Configuration={}", configuration(repo.profile()?)),
    ]);
    let command = quiet(command).env("NUGET_PACKAGES", at.root(&sdks()));
    let mut action = Action::new(EVALUATE_RESTORE, at.command(command)?)
        .tool(DOTNET)
        .evaluate(ResultSource::file(restore_graph()))
        .inputs([Input::whole_repository()]);
    if fetched {
        action = action.inputs([Input::output(FETCH_SDKS)]);
    }
    Ok(action)
}

/// MSBuild in its own process alone: `dotnet build` and `dotnet test`
/// ask it for a node of each processor, and MSBuild reaches a node of
/// another process by a socket it binds beneath /tmp whatever `TMPDIR`
/// says (`NamedPipeUtil.GetPlatformSpecificPipeName`), where an action may
/// not write: the build waits for that node for ever. `dotnet msbuild`
/// builds in one node already.
const ONE_NODE: &str = "-maxCpuCount:1";

/// MSBuild's file logger, told to write each error, and nothing else, to
/// standard error.
const ERRORS_TO_STDERR: &str = "-flp:LogFile=/dev/stderr;ErrorsOnly";

/// What the build's evaluation asks MSBuild of the project once restored.
pub(crate) const PROPERTIES: [&str; 13] = [
    "IsPackable",
    "TargetFramework",
    "TargetPath",
    "TargetDir",
    "BaseIntermediateOutputPath",
    "OutputType",
    "IsTestProject",
    "IsTestingPlatformApplication",
    "NetCoreRoot",
    "RunCommand",
    "RunArguments",
    "RunWorkingDirectory",
    "AppDesignerFolder",
];
pub(crate) const ITEMS: [&str; 5] = [
    "ProjectReference",
    "Compile",
    "Content",
    "None",
    "TestingPlatformBuilderHook",
];

/// The evaluation of the project as it builds for a framework (one of
/// its restore graph's): an offline restore, then what MSBuild says of
/// the project restored, built for that framework (its output, whether
/// it is a test and what it references), written whole to a file.
/// `piece` is the framework where the project builds for several.
pub(crate) fn evaluate_build(
    repo: &Repository,
    root: &str,
    manifest: &str,
    framework: &str,
    piece: Option<&str>,
    fetched: &Fetched,
) -> Result<Action, Error> {
    let at = At {
        top: top(repo),
        project: root,
    };
    let mut arguments: Vec<String> = vec![
        DOTNET.into(),
        "msbuild".into(),
        file_name(manifest).into(),
        "-nologo".into(),
        "-fl".into(),
        ERRORS_TO_STDERR.into(),
        "-restore".into(),
        // The cheapest target that runs once the project is restored, so
        // that what follows is said of the project restored, and the one
        // that says how `dotnet test` runs a program of
        // Microsoft.Testing.Platform (RunCommand, RunArguments,
        // RunWorkingDirectory).
        "-t:GetTargetPath;ComputeRunArguments".into(),
        format!("-p:Configuration={}", configuration(repo.profile()?)),
        // What MSBuild says of a framework's build: a project that names
        // its frameworks says nothing of an output of its own.
        format!("-p:TargetFramework={framework}"),
    ];
    if repo.root().is_empty() {
        arguments.push("-getProperty:MSBuildProjectFullPath".into());
    }
    arguments.extend(PROPERTIES.iter().map(|p| format!("-getProperty:{p}")));
    arguments.extend(ITEMS.iter().map(|i| format!("-getItem:{i}")));
    arguments.push(format!(
        "-getResultOutputFile:{}",
        at.root(&evaluation(piece))
    ));
    let mut command = offline(Command::new(arguments), &at, fetched);
    restore_whole(&mut command);
    Ok(
        Action::new(named(EVALUATE_BUILD, piece), at.command(command)?)
            .tool(DOTNET)
            .evaluate(ResultSource::file(evaluation(piece)))
            .inputs([Input::whole_repository()])
            .inputs(fetched.fetches.iter().map(Input::output)),
    )
}

/// The restore of a command that builds one framework, told every global
/// property but the framework (`-restoreProperty`, which MSBuild's restore
/// takes in place of the global properties wherever one is given): NuGet
/// restores the project whole, every framework of it, as its lock holds
/// them, and a restore of one framework of several is refused against the
/// lock (NU1004). The .NET SDK does the same: `dotnet build -f` restores
/// apart, without `TargetFramework` (`RestoringCommand`'s
/// `PropertiesToExcludeFromRestore`).
fn restore_whole(command: &mut Command) {
    let restored: Vec<String> = command
        .arguments
        .iter()
        .filter_map(|argument| argument.strip_prefix("-p:"))
        .filter(|property| !property.starts_with("TargetFramework="))
        .map(|property| format!("-rp:{property}"))
        .collect();
    command.arguments.extend(restored);
}

/// Pack the project once across its frameworks. Let MSBuild compile
/// with the planned version, including generated assembly attributes.
/// Only NuGet's package directory is shipped. Restore stays offline.
pub(crate) fn pack(
    repo: &Repository,
    root: &str,
    manifest: &str,
    fetched: &Fetched,
    versions: &[(&str, String)],
) -> Result<Action, Error> {
    let at = At {
        top: top(repo),
        project: root,
    };
    let output = format!("{KEPT}/release/");
    let mut command = Command::new([
        DOTNET,
        "pack",
        file_name(manifest),
        "-c",
        "Release",
        "-o",
        &output,
        ONE_NODE,
    ]);
    let mut files = Vec::new();
    if versions.len() <= 1 {
        for property in ["Version", "PackageVersion"] {
            command.arguments.push(format!(
                "-p:{property}={}",
                frontseat_plugin::placeholders::VERSION
            ));
        }
    } else {
        // Global properties propagate through ProjectReference. NuGet asks
        // each referenced project for PackageVersion, so scope both properties
        // to the manifest MSBuild is evaluating, including cross-targeting.
        let path = format!("{KEPT}/release.targets");
        for hook in [
            "CustomBeforeMicrosoftCommonTargets",
            "CustomBeforeMicrosoftCommonCrossTargetingTargets",
        ] {
            command
                .arguments
                .push(format!("-p:{hook}={}", at.root(&path)));
        }
        let mut xml = String::from("<Project>");
        for (i, (file, version)) in versions.iter().enumerate() {
            command = command
                .env(format!("FsProject{i}"), join(at.top, file))
                .env(format!("FsVersion{i}"), version);
            // A reference outside the plan keeps its own declared version.
            let planned = if *file == manifest {
                String::new()
            } else {
                format!(" And '$(FsVersion{i})' != '0.0.0-dev'")
            };
            xml.push_str(&format!(r#"<PropertyGroup Condition="'$(MSBuildProjectFullPath)' == '$(FsProject{i})'{planned}"><Version>$(FsVersion{i})</Version><PackageVersion>$(FsVersion{i})</PackageVersion></PropertyGroup>"#));
        }
        xml.push_str("</Project>");
        files.push(frontseat_plugin::File {
            path,
            content: xml.into_bytes(),
            ..Default::default()
        });
    }
    Ok(
        Action::new(kinds::PACKAGE, at.command(offline(command, &at, fetched))?)
            .files(files)
            .tool(DOTNET)
            .inputs([Input::whole_repository()])
            .inputs(fetched.fetches.iter().map(Input::output))
            .output(Output::required(output))
            .package()
            .versioned(),
    )
}

/// What a project builds for a framework, as its evaluation said it:
/// where its output and its intermediates are, beneath it, and how it
/// tests.
pub(crate) struct Built<'a> {
    pub(crate) manifest: &'a str,
    pub(crate) framework: String,
    /// The framework, where the project builds for several.
    pub(crate) piece: Option<String>,
    pub(crate) output: String,
    pub(crate) intermediates: String,
    pub(crate) test: Option<Runner>,
    pub(crate) net_core_root: String,
    /// How a test of Microsoft.Testing.Platform runs, as `dotnet test`
    /// runs it: its program and arguments (RunCommand, RunArguments) and
    /// where, beneath the project (RunWorkingDirectory; the project's own
    /// directory, where `dotnet test` is run, where it says none).
    pub(crate) run: Option<(Vec<String>, String)>,
}

/// The test runner a project's tests run on: VSTest, or
/// Microsoft.Testing.Platform where global.json chooses it.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(crate) enum Runner {
    VsTest,
    Platform,
}

/// The project's compile and test for a framework: each observed, given
/// the whole repository and the packages fetched. The compile builds the
/// project for the framework, and each project it references, as `dotnet
/// build -f` does, restoring offline first, and leaves the framework's
/// output and the project's intermediates; the test runs what the
/// compile left.
///
/// A test of VSTest runs as `dotnet test --no-build` runs it, a run that
/// discovers no test failing (`RunConfiguration.TreatNoTestsAsError`, as
/// Microsoft.Testing.Platform fails one, exit code 8). A test of
/// Microsoft.Testing.Platform is its own program, which `dotnet test`
/// runs as the project says (RunCommand, RunArguments,
/// RunWorkingDirectory), adding how it reports back to it: a pipe beneath
/// /tmp, which its command line names and an action may not write. So
/// the program is run as that, and passes or fails by its own exit code,
/// as `dotnet test` reads it; and since `dotnet test` fails a run whose
/// session never ended (an `Environment.Exit(0)` in a test), it writes
/// its TRX report, which it writes once its session ends, and the action
/// fails where it left none.
pub(crate) fn built(
    repo: &Repository,
    root: &str,
    built: &Built,
    fetched: &Fetched,
) -> Result<Vec<Action>, Error> {
    let configuration = configuration(repo.profile()?);
    let at = At {
        top: top(repo),
        project: root,
    };
    let file = file_name(built.manifest);
    let piece = built.piece.as_deref();
    let given = |action: Action| {
        action
            .tool(DOTNET)
            .inputs([Input::whole_repository()])
            .inputs(fetched.fetches.iter().map(Input::output))
    };
    let compile_name = named(kinds::COMPILE, piece);
    let compile = given(Action::new(
        compile_name.clone(),
        at.command(offline(
            Command::new([
                DOTNET,
                "build",
                file,
                "-c",
                configuration,
                "-f",
                built.framework.as_str(),
                "-nologo",
                ONE_NODE,
            ]),
            &at,
            fetched,
        ))?,
    ))
    .output(Output::required(built.output.clone()))
    .output(Output::required(built.intermediates.clone()));
    let mut actions = vec![compile];
    if let Some(runner) = built.test {
        let command = match runner {
            Runner::Platform => {
                let (arguments, directory) = built.run.clone().unwrap_or_default();
                let mut command = Command::new(arguments);
                // A native test launcher needs the SDK's runtime location
                // when the tool is installed outside the system directories.
                if !built.net_core_root.is_empty() {
                    command = command.env("DOTNET_ROOT", built.net_core_root.clone());
                }
                command.arguments.extend([
                    "--no-banner".to_string(),
                    "--results-directory".to_string(),
                    at.root(&results(piece)),
                    "--report-trx".to_string(),
                    "--report-trx-filename".to_string(),
                    REPORT.to_string(),
                ]);
                held(command.directory(directory), &at, fetched)
            }
            Runner::VsTest => {
                let mut command = Command::new([
                    DOTNET,
                    "test",
                    file,
                    "-nologo",
                    "-c",
                    configuration,
                    "-f",
                    built.framework.as_str(),
                    "--no-build",
                    ONE_NODE,
                ]);
                if repo.root().is_empty() {
                    // Regenerate NuGet imports for this worker without
                    // writing to obj/ staged from the compile. Running
                    // the project keeps its filters, adapters and settings.
                    command.arguments.extend([
                        "-restore".into(),
                        format!("-rp:Configuration={configuration}"),
                        format!("-p:BaseIntermediateOutputPath={KEPT}/test-obj/"),
                    ]);
                    command = offline(command, &at, fetched);
                    restore_whole(&mut command);
                } else {
                    command = held(command, &at, fetched);
                }
                command.arguments.extend([
                    "--".into(),
                    "RunConfiguration.TreatNoTestsAsError=true".into(),
                ]);
                command
            }
        };
        let mut test = given(Action::new(named(kinds::TEST, piece), at.command(command)?))
            .inputs([Input::output(compile_name)])
            .test();
        if runner == Runner::Platform {
            test = test.output(Output::required(join(&results(piece), REPORT)));
        }
        actions.push(test);
    }
    Ok(actions)
}

/// Audit exactly the versions in one target's lock. No project, imported
/// targets or NuGet configuration from the repository enters this fetch.
/// The worker supplies the advisory source. Only the previously downloaded
/// packages can satisfy restore, even if the machine also lists package feeds.
pub(crate) fn audit(
    pinned: &BTreeSet<(String, String)>,
    errors: &[&str],
    web: bool,
    index: usize,
    shared: &[String],
) -> Action {
    let source = if shared.is_empty() {
        "$(MSBuildThisFileDirectory)packages/0".to_owned()
    } else {
        format!("$(HOME)/{SHARED_PACKAGES}")
    };
    let project = format!("{KEPT}/audit.csproj");
    let (name, marker) = if index == 0 {
        ("fetch/audit".to_string(), "audited".to_string())
    } else {
        (format!("fetch/audit/{index}"), format!("audited-{index}"))
    };
    let mut xml = format!(
        r#"<Project Sdk="Microsoft.NET.Sdk">
  <PropertyGroup>
    <TargetFramework>net10.0</TargetFramework>
    <RestoreConfigFile>/etc/opt/NuGet/Config/nuget.config</RestoreConfigFile>
    <RestoreConfigFile Condition="Exists('/nuget/NuGet/Config/nuget.config')">/nuget/NuGet/Config/nuget.config</RestoreConfigFile>
    <NuGetAuditLevel>low</NuGetAuditLevel>
    <NoWarn></NoWarn>
    <WarningsNotAsErrors></WarningsNotAsErrors>
    <RestoreIgnoreFailedSources>false</RestoreIgnoreFailedSources>
    <RestoreAdditionalProjectSources></RestoreAdditionalProjectSources>
    <RestoreSources>{source}</RestoreSources>
    <NuGetAudit>true</NuGetAudit>
    <NuGetAuditMode>all</NuGetAuditMode>
    <WarningsAsErrors>{}</WarningsAsErrors>
  </PropertyGroup>
  <ItemGroup>
"#,
        errors.join(";")
    );
    // .NET 10 prunes packages supplied by this shared framework.
    if web {
        xml.push_str("    <FrameworkReference Include=\"Microsoft.AspNetCore.App\" />\n");
    }
    // Both fields passed package_word. Neither can contain XML or
    // MSBuild expressions. Exact ranges prevent version substitution.
    for (id, version) in pinned {
        xml.push_str(&format!(
            "    <PackageReference Include=\"{id}\" Version=\"[{version}]\" />\n"
        ));
    }
    xml.push_str(&format!(r#"  </ItemGroup>
  <Target Name="CheckMirror" BeforeTargets="Restore">
    <XmlPeek XmlInputPath="$(RestoreConfigFile)" Query="/configuration/auditSources/add[count(../add)=1 and @value=/configuration/packageSources/add/@value]/@value">
      <Output TaskParameter="Result" ItemName="AuditFeed" />
    </XmlPeek>
    <Error Condition="'@(AuditFeed)' == ''" Text="Configure the worker's NuGet mirror as the audit source." />
  </Target>
  <Target Name="RequireAudit" AfterTargets="Restore">
    <Error Condition="'$(RestoreProjectsAuditedCount)' != '1'" Text="NuGet did not audit the locked packages." />
    <WriteLinesToFile File="$(MSBuildThisFileDirectory){marker}" Lines="$(RestoreProjectsAuditedCount)" Overwrite="true" />
  </Target>
</Project>
"#));
    Action::new(
        name,
        quiet(Command::new([
            DOTNET,
            "restore",
            &project,
            "--force",
            "--no-http-cache",
            ONE_NODE,
        ])),
    )
    .tool(DOTNET)
    .inputs(if shared.is_empty() {
        vec![Input::output(FETCH_PACKAGES)]
    } else {
        shared.iter().map(Input::output).collect()
    })
    .file(frontseat_plugin::File {
        path: project,
        content: xml.into_bytes(),
        ..Default::default()
    })
    .output(Output::required(format!("{KEPT}/{marker}")))
    .fresh_fetch()
}
