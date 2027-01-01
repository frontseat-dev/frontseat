//! Constructors for what a plugin declares: an action, the command it
//! runs and what it leaves.
//!
//! ```
//! use frontseat_plugin::prelude::*;
//!
//! let install = Action::new("install", Command::new(["npm", "ci", "--offline"]).env("CI", "1"))
//!     .tool("node")
//!     .inputs([Input::source("package.json"), Input::output("fetch")])
//!     .output(Output::optional("node_modules/"));
//! assert_eq!(install.tools, ["node"]);
//! ```
use crate::{
    wire::{
        export::Contents, result_source::Source, Coverage, Evaluate, Export, ExportRef,
        ReportedExport, ResultSource, StandardOutput, TestReport,
    },
    Action, ActionKind, Build, Changes, Check, Command, Download, Fetch, File, Input, Output,
    Package, Program, Publish, SharedBuild, SharedFetch, Test,
};

impl ResultSource {
    /// A file the command writes, relative to its project, never in its
    /// home. It is cleared before the command runs, so only this run's
    /// file is read.
    pub fn file(path: impl Into<String>) -> Self {
        Self {
            source: Some(Source::File(path.into())),
        }
    }

    /// What the command prints to its standard output, byte for byte.
    pub fn stdout() -> Self {
        Self {
            source: Some(Source::Stdout(StandardOutput {})),
        }
    }
}

impl ExportRef {
    /// The export `export` of the action `action` of the same project.
    pub fn new(action: impl Into<String>, export: impl Into<String>) -> Self {
        Self {
            action: action.into(),
            export: export.into(),
        }
    }
}

impl Command {
    /// A command of these arguments, the program first, in no
    /// environment of its own and run in its project's directory.
    pub fn new<A: Into<String>>(arguments: impl IntoIterator<Item = A>) -> Self {
        Self {
            arguments: arguments.into_iter().map(Into::into).collect(),
            ..Default::default()
        }
    }

    /// The same command, with a variable set in its environment.
    #[must_use]
    pub fn env(mut self, name: impl Into<String>, value: impl Into<String>) -> Self {
        self.environment.insert(name.into(), value.into());
        self
    }

    /// The same command, run in a directory relative to its project's.
    #[must_use]
    pub fn directory(mut self, directory: impl Into<String>) -> Self {
        self.directory = directory.into();
        self
    }
}

impl Output {
    /// What an action must leave: it fails where it leaves none.
    pub fn required(path: impl Into<String>) -> Self {
        Self {
            path: path.into(),
            optional: false,
        }
    }

    /// What an action may leave, or not.
    pub fn optional(path: impl Into<String>) -> Self {
        Self {
            path: path.into(),
            optional: true,
        }
    }
}

impl Action {
    /// An action of a name that runs a command: a step of a build,
    /// reading nothing, with no tool and leaving nothing until it is told
    /// so.
    pub fn new(name: impl Into<String>, command: Command) -> Self {
        Self {
            name: name.into(),
            command: Some(command),
            kind: Some(ActionKind::Build(Build {})),
            ..Default::default()
        }
    }

    /// Package the directories of one producer as a tar file. With one
    /// directory the archive starts at its contents (an OCI layout, for
    /// example). With several, preserve their paths to distinguish them.
    /// Paths are arguments, including when they came from a build tool.
    pub fn archive(&self, name: &str, file: &str, directories: &[&str]) -> Self {
        // The grid supplies BusyBox tar. Use only its portable options.
        let mut command = Command::new(["tar", "-cf", &format!("./{file}")]);
        if let [directory] = directories {
            command
                .arguments
                .extend(["-C".into(), (*directory).into(), ".".into()]);
        } else {
            command.arguments.push("--".into());
            command
                .arguments
                .extend(directories.iter().map(|d| (*d).to_string()));
        }
        Self::new(name, command)
            .inputs([Input::output(&self.name)])
            .output(Output::required(file))
            .package()
    }

    /// The action of a name and kind that `plugin` knows is the
    /// project's and cannot serve, saying why as a call's failure says it:
    /// a run asked for it fails it, running nothing of it and saying `why`,
    /// as a build that failed and never as a test that failed, and runs the
    /// rest. It says nothing more, which the host holds it to.
    #[must_use]
    pub fn refused(
        name: impl Into<String>,
        kind: ActionKind,
        plugin: &str,
        why: crate::Error,
    ) -> Self {
        Self {
            name: name.into(),
            kind: Some(kind),
            refusal: Some(why.into_status(plugin)),
            ..Default::default()
        }
    }

    /// The build of a name that would generate from a generator
    /// configuration (`configuration`, relative to the repository), which
    /// `plugin` cannot serve, saying why: as [`Action::refused`], naming the
    /// file it refuses, so that the host knows it takes part. Every run
    /// that selects anything of its repository fails.
    #[must_use]
    pub fn refused_generator(
        name: impl Into<String>,
        configuration: impl Into<String>,
        plugin: &str,
        why: crate::Error,
    ) -> Self {
        Self {
            changes: Some(Changes {
                configuration: configuration.into(),
                ..Default::default()
            }),
            ..Self::refused(name, ActionKind::Build(Build {}), plugin, why)
        }
    }

    /// Estimated total CPU and memory for the tool and its children.
    #[must_use]
    pub fn resources(mut self, cpu: u32, memory_bytes: u64) -> Self {
        self.resources = Some(crate::wire::ActionResources { cpu, memory_bytes });
        self
    }

    /// The same action, run with a tool the repository pins.
    #[must_use]
    pub fn tool(mut self, tool: impl Into<String>) -> Self {
        self.tools.push(tool.into());
        self
    }

    /// The same action, reading these besides what it reads.
    #[must_use]
    pub fn inputs(mut self, inputs: impl IntoIterator<Item = Input>) -> Self {
        self.inputs.extend(inputs);
        self
    }

    /// The same action, leaving this besides what it leaves.
    #[must_use]
    pub fn output(mut self, output: Output) -> Self {
        self.outputs.push(output);
        self
    }

    /// Collect native dependency evidence for one target after a build.
    /// The file and target are project-relative. The tool writes the
    /// target and its prerequisites relative to the repository root.
    /// The first 64 reports fit the host's per-action collection budget.
    #[must_use]
    pub fn depfile(mut self, file: impl Into<String>, target: impl Into<String>) -> Self {
        if self.depfiles.len() >= 64 {
            return self;
        }
        self.depfiles.push(crate::wire::Depfile {
            file: file.into(),
            target: target.into(),
        });
        self
    }

    /// The same action, as one that publishes what a release shipped:
    /// no build runs it, and a release does, where the daemon is, once
    /// its tags are pushed. `environment` names the variables of where
    /// the daemon runs that its tool reads a token from, as `GH_TOKEN`.
    #[must_use]
    pub fn publishes<V: Into<String>>(mut self, environment: impl IntoIterator<Item = V>) -> Self {
        self.kind = Some(ActionKind::Publish(Publish {
            environment: environment.into_iter().map(Into::into).collect(),
        }));
        self
    }

    /// The same action, as a check: it says whether the project is as it
    /// should be, and what it found ([`crate::Plugin::report`]). A fix
    /// said before is kept.
    #[must_use]
    pub fn check(mut self) -> Self {
        if !matches!(self.kind, Some(ActionKind::Check(_))) {
            self.kind = Some(ActionKind::Check(Check::default()));
        }
        self
    }

    /// The same action, given the version of the release it is built
    /// for: the host fills what its command names of it
    /// ([`crate::placeholders`]), in its arguments and the values of its
    /// environment. Say so only of the action that writes the version
    /// into what it makes, and name at least one: every other action
    /// stays the same action from one release to the next.
    #[must_use]
    pub fn versioned(mut self) -> Self {
        self.versioned = true;
        self
    }

    /// The same action, as one that makes what its project ships: each
    /// file it leaves is an artifact of the release that builds it, of
    /// the Component that owns its project, by the name the tool gave
    /// it, and each file within a directory it leaves by its path from
    /// that directory. It leaves at least one, each sure to be left. Declare it for the production profile alone where it
    /// costs what a development build should not pay.
    #[must_use]
    pub fn package(mut self) -> Self {
        self.kind = Some(ActionKind::Package(Package {}));
        self
    }

    /// The same action, as a program to run and no step of a build: a
    /// run runs it, where the daemon is, and no build does. Name it
    /// `run/` and what it runs.
    #[must_use]
    pub fn program(mut self) -> Self {
        self.kind = Some(ActionKind::Program(Program {}));
        self
    }

    /// The same action, as one that runs tests.
    #[must_use]
    pub fn test(mut self) -> Self {
        if !matches!(self.kind, Some(ActionKind::Test(_))) {
            self.kind = Some(ActionKind::Test(Test::default()));
        }
        self
    }

    /// The same action, as a test that has nothing to do where an output
    /// it reads, which its action may pass without leaving, was not left:
    /// it is then not run, and ends as idle.
    #[must_use]
    pub fn idle_without_inputs(self) -> Self {
        let mut test = self.test();
        if let Some(ActionKind::Test(kind)) = test.kind.as_mut() {
            kind.idle_without_inputs = true;
        }
        test
    }

    /// The same action, as a test held to its runner's own report of the
    /// run, written where `source` says: the plugin reads it
    /// ([`crate::Plugin::test_result`]) into whether tests ran. A test
    /// that says none passes or fails by its exit code alone.
    #[must_use]
    pub fn test_report(self, source: ResultSource) -> Self {
        let mut test = self.test();
        if let Some(ActionKind::Test(kind)) = test.kind.as_mut() {
            kind.report.get_or_insert_with(TestReport::default).source = Some(source);
        }
        test
    }

    /// The same test, whose runner ends a run of no tests with `code`
    /// whatever it is told, as pytest ends 5 where it collected none. It
    /// is said only with [`Action::test_report`]: the report, and not the
    /// code, says whether tests ran.
    #[must_use]
    pub fn no_tests_exit_code(self, code: i32) -> Self {
        let mut test = self.test();
        if let Some(ActionKind::Test(kind)) = test.kind.as_mut() {
            kind.report
                .get_or_insert_with(TestReport::default)
                .no_tests_exit_code = code;
        }
        test
    }

    /// The same action, exporting `path` (a file, or a directory ending
    /// in "/"), relative to its project, under `name`: what others depend
    /// on by that name before what it holds is known. The path is one
    /// your command sets or the repository declares, never one read from
    /// a script.
    #[must_use]
    pub fn export(mut self, name: impl Into<String>, path: impl Into<String>) -> Self {
        self.exports.push(Export {
            name: name.into(),
            contents: Some(Contents::Path(path.into())),
        });
        self
    }

    /// The same action, exporting under `name` the files its tool's
    /// report names beneath the directory `within`, relative to its
    /// project, which it also declares a required output:
    /// [`crate::Plugin::exported`] reads the report.
    #[must_use]
    pub fn export_reported(
        mut self,
        name: impl Into<String>,
        report: ResultSource,
        within: impl Into<String>,
    ) -> Self {
        let within = within.into();
        let directory = if within.ends_with('/') {
            within.clone()
        } else {
            format!("{within}/")
        };
        self.outputs.push(Output::required(directory));
        self.exports.push(Export {
            name: name.into(),
            contents: Some(Contents::Reported(ReportedExport {
                report: Some(report),
                within,
            })),
        });
        self
    }

    /// The same action, as a fetch of what its project's lock names, with
    /// the ecosystem's own tool: the one kind of project action that
    /// reaches outside its sandbox.
    #[must_use]
    pub fn fetch(mut self) -> Self {
        self.kind = Some(ActionKind::Fetch(Fetch { fresh: false }));
        self
    }

    /// Fetch current information such as advisories on every run.
    #[must_use]
    pub fn fresh_fetch(mut self) -> Self {
        self.kind = Some(ActionKind::Fetch(Fetch { fresh: true }));
        self
    }

    /// The same action, as a check with a command that changes the files
    /// it found wrong where the checkout is, rewriting those the patterns
    /// select, besides any said before.
    #[must_use]
    pub fn fix<P: Into<String>>(
        mut self,
        command: Command,
        rewrites: impl IntoIterator<Item = P>,
    ) -> Self {
        let mut check = match self.kind.take() {
            Some(ActionKind::Check(check)) => check,
            _ => Check::default(),
        };
        check.fix = Some(command);
        check.rewrites.extend(rewrites.into_iter().map(Into::into));
        self.kind = Some(ActionKind::Check(check));
        self
    }

    /// A shared fetch: an action that brings what a lock names from
    /// outside, shared by every project of the repository that locks it
    /// alike, and leaving each of `outputs`, which it must. The plugin
    /// says how it fetches: a command, or what it downloads
    /// ([`Action::download`]), with the files it is told
    /// ([`Action::file`]):
    ///
    /// ```
    /// # use frontseat_plugin::prelude::*;
    /// let fetch = Action::shared_fetch("fetch/itoa@1.0.18", ["~/.cargo/vendor/itoa-1.0.18/"])
    ///     .download(Download { url: "https://static.crates.io/crates/itoa/1.0.18/download".into(), ..Default::default() });
    /// assert!(fetch.as_shared_fetch().is_some_and(|shared| shared.downloads.len() == 1));
    /// ```
    pub fn shared_fetch<O: Into<String>>(
        name: impl Into<String>,
        outputs: impl IntoIterator<Item = O>,
    ) -> Self {
        Self {
            name: name.into(),
            outputs: outputs.into_iter().map(Output::required).collect(),
            kind: Some(ActionKind::SharedFetch(SharedFetch::default())),
            ..Default::default()
        }
    }

    /// A shared build: a step of a build that belongs to no project, made
    /// once for every project of the repository that declares it alike,
    /// as the standard library a compiler is given is the same for every
    /// module built with the same flags. It runs offline at the repository
    /// root and leaves `outputs` in its home (`~/...`). Inputs may name
    /// individual repository files and other shared actions by name.
    /// Every declaration of the same shared build must agree. An action reads
    /// what it leaves by its name ([`Input::output`]), and it runs only
    /// where one the build asked for does:
    ///
    /// ```
    /// # use frontseat_plugin::prelude::*;
    /// let std = Action::shared_build("compile/std", Command::new(["go", "build", "std"]), ["~/.cache/go-build/"])
    ///     .tool("go");
    /// assert!(std.is_shared_build());
    /// ```
    pub fn shared_build<O: Into<String>>(
        name: impl Into<String>,
        command: Command,
        outputs: impl IntoIterator<Item = O>,
    ) -> Self {
        Self {
            name: name.into(),
            command: Some(command),
            outputs: outputs.into_iter().map(Output::required).collect(),
            kind: Some(ActionKind::SharedBuild(SharedBuild {})),
            ..Default::default()
        }
    }

    /// The same action, told a file: written into its directory, or its
    /// home (`~/...`), before it runs, and part of what the action is.
    /// It is what the plugin computed for its tool to read, as the
    /// import configuration a compiler is given for one package, or
    /// what a shared fetch is told of the lock entry it fetches. Only a
    /// build, a package, a check with no fix, a fresh fetch, a shared fetch and what
    /// publishes are given files; what publishes finds its own in
    /// [`crate::placeholders::FILES`]:
    ///
    /// ```
    /// # use frontseat_plugin::prelude::*;
    /// let compile = Action::new("compile/internal/ui", Command::new(["go", "tool", "compile", "-importcfg", "importcfg"]))
    ///     .file(File { path: "importcfg".into(), content: b"packagefile fmt=~/std/fmt.a\n".to_vec(), ..Default::default() });
    /// assert_eq!(compile.files[0].path, "importcfg");
    /// ```
    #[must_use]
    pub fn file(mut self, file: File) -> Self {
        self.files.push(file);
        self
    }

    /// The same action, run on a worker of `platform`, `<os>/<arch>` as
    /// `linux/amd64`, one its project ships for (`Context.platforms`),
    /// with its tools installed for it: for a tool that makes what it
    /// ships for the machine it runs on alone, as a package manager
    /// builds a native module for its own. An action that says none runs
    /// on the grid's own workers. A build, a test, a check without a fix,
    /// a fetch and a package say one.
    ///
    /// ```
    /// # use frontseat_plugin::prelude::*;
    /// let install = Action::new("install/production-linux-amd64", Command::new(["yarn", "workspaces", "focus"]))
    ///     .on("linux/amd64");
    /// assert_eq!(install.platform, "linux/amd64");
    /// ```
    #[must_use]
    pub fn on(mut self, platform: impl Into<String>) -> Self {
        self.platform = platform.into();
        self
    }

    /// The same build, generating source in place ([`Changes`]): it may
    /// create, change or remove the paths of its project that `patterns`
    /// select, its result is what it changed, and only `frontseat
    /// generate` runs it. `configuration` is the generator configuration
    /// it generates from, relative to the repository, or empty.
    ///
    /// ```
    /// # use frontseat_plugin::prelude::*;
    /// let generate = Action::new("generate", Command::new(["go", "generate", "./..."]))
    ///     .changes(["**", "!sub/**"], "");
    /// assert_eq!(generate.changes.unwrap().patterns, ["**", "!sub/**"]);
    /// ```
    #[must_use]
    pub fn changes<P: Into<String>>(
        mut self,
        patterns: impl IntoIterator<Item = P>,
        configuration: impl Into<String>,
    ) -> Self {
        self.changes = Some(Changes {
            patterns: patterns.into_iter().map(Into::into).collect(),
            configuration: configuration.into(),
        });
        self
    }

    /// The same action, told each of `files` ([`Action::file`]).
    #[must_use]
    pub fn files(mut self, files: impl IntoIterator<Item = File>) -> Self {
        self.files.extend(files);
        self
    }

    /// Declare a tool for a shared fetch and select the regular files it uses
    /// relative to the installation. Other tools are supplied whole.
    #[must_use]
    pub fn fetch_tool_files(
        mut self,
        tool: impl Into<String>,
        paths: impl IntoIterator<Item = impl Into<String>>,
    ) -> Self {
        let tool = tool.into();
        self.shared().tool_files.insert(
            tool.clone(),
            crate::wire::ToolFiles {
                paths: paths.into_iter().map(Into::into).collect(),
            },
        );
        self.tool(tool)
    }

    /// The same shared fetch, bringing a download from outside.
    #[must_use]
    pub fn download(mut self, download: Download) -> Self {
        self.shared().downloads.push(download);
        self
    }

    /// What the action says of itself as a shared fetch, which it is
    /// made where it was not (what it downloads).
    fn shared(&mut self) -> &mut SharedFetch {
        if !matches!(self.kind, Some(ActionKind::SharedFetch(_))) {
            self.kind = Some(ActionKind::SharedFetch(SharedFetch::default()));
        }
        match self.kind.as_mut() {
            Some(ActionKind::SharedFetch(shared)) => shared,
            _ => unreachable!("the action was made a shared fetch"),
        }
    }

    /// The same action, as an evaluation: it asks the project's own tool
    /// what the project is made of, for [`crate::Plugin::plan`] to read,
    /// and is no step of a build. It is given the whole repository, or,
    /// where its tool reads nothing above its project, its project's own
    /// directory (`**`, less each project of the plugin nested in it,
    /// `!<directory>/**` after it), what
    /// a fetch of its project left and what one requirement of its
    /// project's hands where its provider is built before anything is
    /// planned (a package's installation, from which a JavaScript tool
    /// loads its configuration), and says what its project is made of
    /// where `result` says: a file it writes, or its standard output, as
    /// `go list -json` prints what it says. Name it
    /// [`crate::kinds::EVALUATE`].
    ///
    /// ```
    /// # use frontseat_plugin::prelude::*;
    /// let list = Action::new(frontseat_plugin::kinds::EVALUATE, Command::new(["go", "list", "-json", "./..."]))
    ///     .evaluate(ResultSource::stdout())
    ///     .inputs([Input::whole_repository()]);
    /// assert!(list.as_evaluation().is_some_and(|evaluation| evaluation.result.is_some()));
    /// ```
    #[must_use]
    pub fn evaluate(mut self, result: ResultSource) -> Self {
        self.evaluation().result = Some(result);
        self
    }

    /// Run this follow-up evaluation when the build selects one of these
    /// build or package actions of the same project, including prerequisites.
    #[must_use]
    pub fn when_selected(mut self, names: impl IntoIterator<Item = impl Into<String>>) -> Self {
        self.evaluation().when_selected = names.into_iter().map(Into::into).collect();
        self
    }

    /// The same evaluation, with a directory, relative to its project,
    /// that its tool fills with files of its own making for the
    /// project's Plan to read beside the result: each file left beneath
    /// it that `files` selects (patterns relative to the directory, the
    /// last to match deciding, `!` excluding) comes to
    /// [`crate::Plugin::plan`] as an evaluation result whose `path` is
    /// that file's, relative to the project; whatever else the tool left
    /// there is neither given nor counted. It is cleared before the tool
    /// runs, and what is given counts within the result's 16 MiB. The go
    /// command fills a cache it is told is there with the test main it
    /// generates for each package, each a file whose name ends in `-d`,
    /// beside records of when it wrote each, which change from run to run:
    ///
    /// ```
    /// # use frontseat_plugin::prelude::*;
    /// let list = Action::new(frontseat_plugin::kinds::EVALUATE, Command::new(["go", "list", "-test", "./..."]).env("GOCACHE", "_evaluated"))
    ///     .evaluate(ResultSource::stdout())
    ///     .plan_directory("_evaluated", ["**/*-d"]);
    /// assert_eq!(list.as_evaluation().map(|evaluation| evaluation.directory.as_str()), Some("_evaluated"));
    /// ```
    #[must_use]
    pub fn plan_directory(
        mut self,
        directory: impl Into<String>,
        files: impl IntoIterator<Item = impl Into<String>>,
    ) -> Self {
        let evaluation = self.evaluation();
        evaluation.directory = directory.into();
        evaluation.files = files.into_iter().map(Into::into).collect();
        self
    }

    /// The same evaluation, covering another project the plugin found
    /// (`root`, relative to the repository), for which it leaves
    /// `output`, beneath its own project: a Maven reactor's module.
    #[must_use]
    pub fn covers(mut self, root: impl Into<String>, output: impl Into<String>) -> Self {
        let output = output.into();
        self.outputs.push(Output::required(output.clone()));
        self.evaluation().covers.push(Coverage {
            root: root.into(),
            output,
        });
        self
    }

    /// What the action says as an evaluation, where it is one: the
    /// projects it covers.
    pub fn as_evaluation(&self) -> Option<&Evaluate> {
        match &self.kind {
            Some(ActionKind::Evaluate(evaluate)) => Some(evaluate),
            _ => None,
        }
    }

    /// The action's evaluation, made one where it was not.
    fn evaluation(&mut self) -> &mut Evaluate {
        if !matches!(self.kind, Some(ActionKind::Evaluate(_))) {
            self.kind = Some(ActionKind::Evaluate(Evaluate::default()));
        }
        match self.kind.as_mut() {
            Some(ActionKind::Evaluate(evaluate)) => evaluate,
            _ => unreachable!("the action was made an evaluation"),
        }
    }

    /// What the action says as a test, where it is one.
    pub fn as_test(&self) -> Option<&Test> {
        match &self.kind {
            Some(ActionKind::Test(test)) => Some(test),
            _ => None,
        }
    }

    /// What the action says as a check, where it is one: its fix and
    /// what the fix may change.
    pub fn as_check(&self) -> Option<&Check> {
        match &self.kind {
            Some(ActionKind::Check(check)) => Some(check),
            _ => None,
        }
    }

    /// What the action says as a shared fetch, where it is one: its
    /// downloads.
    pub fn as_shared_fetch(&self) -> Option<&SharedFetch> {
        match &self.kind {
            Some(ActionKind::SharedFetch(shared)) => Some(shared),
            _ => None,
        }
    }

    /// What the action says as what publishes, where it publishes.
    pub fn as_publish(&self) -> Option<&Publish> {
        match &self.kind {
            Some(ActionKind::Publish(publish)) => Some(publish),
            _ => None,
        }
    }

    /// Whether the action is a shared build, which belongs to no project.
    pub fn is_shared_build(&self) -> bool {
        matches!(self.kind, Some(ActionKind::SharedBuild(_)))
    }

    /// Whether the action is a fetch of its project's own lock.
    pub fn is_fetch(&self) -> bool {
        matches!(self.kind, Some(ActionKind::Fetch(_)))
    }

    /// Whether the action is a program to run.
    pub fn is_program(&self) -> bool {
        matches!(self.kind, Some(ActionKind::Program(_)))
    }

    /// Whether the action makes what its project ships.
    pub fn is_package(&self) -> bool {
        matches!(self.kind, Some(ActionKind::Package(_)))
    }
}

#[cfg(test)]
mod tests {
    use crate::wire::{export::Contents, ReportedExport, ResultSource, TestReport};
    use crate::{
        Action, ActionKind, Build, Check, Command, File, Input, Output, SharedBuild, SharedFetch,
        Test,
    };

    #[test]
    fn an_export_is_a_path_or_what_a_report_names_within_an_output() {
        let built = Action::new("compile", Command::new(["c"]))
            .export("dist", "dist/")
            .export_reported("wasm", ResultSource::stdout(), "target");
        assert_eq!(built.outputs, [Output::required("target/")]);
        assert_eq!(
            built.exports[0].contents,
            Some(Contents::Path("dist/".into()))
        );
        assert_eq!(
            built.exports[1].contents,
            Some(Contents::Reported(ReportedExport {
                report: Some(ResultSource::stdout()),
                within: "target".into(),
            }))
        );
    }

    #[test]
    fn an_action_is_built_as_it_is_said() {
        let built = Action::new(
            "lint",
            Command::new(["tool", "lint"])
                .env("A", "1")
                .directory("sub"),
        )
        .tool("tool")
        .inputs([Input::set("sources")])
        .output(Output::optional("report/"))
        .check()
        .fix(Command::new(["tool", "fix"]), ["**/*.x"]);
        assert_eq!(
            built,
            Action {
                name: "lint".into(),
                command: Some(Command {
                    arguments: vec!["tool".into(), "lint".into()],
                    environment: [("A".to_string(), "1".to_string())].into(),
                    directory: "sub".into(),
                }),
                tools: vec!["tool".into()],
                inputs: vec![Input::set("sources")],
                outputs: vec![Output {
                    path: "report/".into(),
                    optional: true
                }],
                kind: Some(ActionKind::Check(Check {
                    fix: Some(Command {
                        arguments: vec!["tool".into(), "fix".into()],
                        ..Default::default()
                    }),
                    rewrites: vec!["**/*.x".into()],
                })),
                ..Default::default()
            }
        );
        assert!(Action::new("test", Command::new(["t"]))
            .test()
            .as_test()
            .is_some());
        assert_eq!(
            Action::new("test", Command::new(["t"]))
                .idle_without_inputs()
                .kind,
            Some(ActionKind::Test(Test {
                idle_without_inputs: true,
                ..Default::default()
            }))
        );
        assert_eq!(
            Action::new("test", Command::new(["t"]))
                .test_report(ResultSource::file("report.xml"))
                .no_tests_exit_code(5)
                .kind,
            Some(ActionKind::Test(Test {
                report: Some(TestReport {
                    source: Some(ResultSource::file("report.xml")),
                    no_tests_exit_code: 5,
                }),
                ..Default::default()
            }))
        );
    }

    #[test]
    fn an_action_is_of_one_kind_the_last_said() {
        let plain = Action::new("compile", Command::new(["c"]));
        assert!(matches!(plain.kind, Some(ActionKind::Build(_))));
        let fixed = Action::new("format", Command::new(["f"]))
            .fix(Command::new(["f", "-w"]), ["*"])
            .check();
        assert!(fixed.as_check().is_some_and(|check| check.fix.is_some()));
        let package = fixed.package();
        assert!(package.is_package() && package.as_check().is_none());
    }

    #[test]
    fn a_shared_build_runs_its_command_and_leaves_what_it_must() {
        let built = Action::shared_build(
            "compile/std",
            Command::new(["go", "build", "std"]),
            ["~/c/"],
        );
        assert_eq!(
            built,
            Action {
                name: "compile/std".into(),
                command: Some(Command::new(["go", "build", "std"])),
                outputs: vec![Output {
                    path: "~/c/".into(),
                    optional: false
                }],
                kind: Some(ActionKind::SharedBuild(SharedBuild {})),
                ..Default::default()
            }
        );
        assert!(built.is_shared_build() && built.as_shared_fetch().is_none());
    }

    #[test]
    fn a_file_told_to_an_action_leaves_its_kind_as_it_was() {
        let file = |path: &str| File {
            path: path.into(),
            ..Default::default()
        };
        let compile = Action::new("compile/a", Command::new(["go", "tool", "compile"]))
            .file(file("importcfg"))
            .files([file("~/embedcfg")]);
        assert!(compile.as_shared_fetch().is_none() && !compile.is_shared_build());
        assert_eq!(compile.kind, Some(ActionKind::Build(Build {})));
        assert_eq!(compile.files, [file("importcfg"), file("~/embedcfg")]);
        let fetch = Action::shared_fetch("fetch/a", ["~/a/"]).file(file("~/a/x"));
        assert!(fetch.as_shared_fetch().is_some() && fetch.files == [file("~/a/x")]);
    }

    #[test]
    fn a_shared_fetch_leaves_what_it_must() {
        let fetch = Action::shared_fetch("fetch/a", ["~/a/", "~/b"]);
        assert_eq!(
            fetch,
            Action {
                name: "fetch/a".into(),
                outputs: vec![
                    Output {
                        path: "~/a/".into(),
                        optional: false
                    },
                    Output {
                        path: "~/b".into(),
                        optional: false
                    },
                ],
                kind: Some(ActionKind::SharedFetch(SharedFetch::default())),
                ..Default::default()
            }
        );
    }
}
