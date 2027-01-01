//! What a frontseat plugin's unit tests are written with.
//!
//! A test holds a repository in memory ([`Files`]), serves it through a
//! host that reads and globs as the real host does, records what was
//! read and fails when it is told to ([`TestHost`]), and asks the plugin
//! as the host asks it ([`TestPlugin`]): through the SDK's own dispatch,
//! each call encoded and its answer decoded, so the SDK checks options
//! and profiles and encodes a refusal as it does in a module.
//!
//! ```
//! use frontseat_plugin::prelude::*;
//! use frontseat_plugin_test::{Files, TestHost, TestPlugin};
//!
//! struct Modules;
//! impl Plugin for Modules {
//!     fn describe(&self) -> Description {
//!         Description { name: "modules".into(), interests: vec!["**/go.mod".into()], ..Default::default() }
//!     }
//!     fn analyze(&self, repo: &Repository, root: &str) -> Result<Analysis, Error> {
//!         if repo.read(&format!("{root}/go.mod"))?.is_none() {
//!             return Err(Error::invalid("missing-manifest", root, "there is no go.mod", "Add one."));
//!         }
//!         Ok(Analysis::default())
//!     }
//! }
//!
//! let plugin = TestPlugin::new(Modules);
//! let context = plugin.context(Profile::Development);
//! let host = TestHost::new(Files::new().with("app/go.mod", "module example.com/app\n"));
//! plugin.analyze(&host, &context, &["app"]).answered();
//! let refused = plugin.analyze(&TestHost::empty(), &context, &["app"]).refused("missing-manifest");
//! assert_eq!(refused.path, "app");
//! ```
//!
//! # What it cannot check
//!
//! It runs the plugin natively, on the machine that builds it, and so
//! checks the plugin's own logic and the SDK's half of the contract. It
//! cannot check what only the real host shows of the built module:
//!
//! - the module's 32-bit word: a number cut by `as usize` is whole here
//!   and cut there;
//! - the memory a module is given (256 MiB), and what it does when that
//!   runs out;
//! - the shapes of the module's exports;
//! - the host's own checks of an answer, such as what an analysis and a
//!   service must be;
//! - cancellation, and calls made at once.
//!
//! Those are checked by running the built `.wasm` in the host.

mod evaluated;
mod glob;

pub use evaluated::Written;

use std::cell::RefCell;
use std::collections::BTreeMap;
use std::path::Path;

use frontseat_plugin::{
    wire, AnalyzeResponse, ArrangeResponse, BranchRequest, BranchResponse, Code, DescribeResponse,
    EntityDependencies, Error, Evaluation, Handoff, Host, PlanResponse, Plugin, Printed, Profile,
    ReconcileResponse, ReportResponse, Repository, Service, ServiceResponse, Value, VersionRequest,
    VersionResponse,
};
use prost::Message;

/// What a project says it is: its root, its name and its kind.
pub fn said(project: &frontseat_plugin::Project) -> (&str, &str, &str) {
    (&project.root, &project.name, &project.kind)
}

/// The action of `actions` named `name`.
#[track_caller]
pub fn named<'a>(
    actions: &'a [frontseat_plugin::Action],
    name: &str,
) -> &'a frontseat_plugin::Action {
    actions
        .iter()
        .find(|action| action.name == name)
        .unwrap_or_else(|| {
            panic!(
                "no action {name} among {:?}",
                actions
                    .iter()
                    .map(|action| &action.name)
                    .collect::<Vec<_>>()
            )
        })
}

/// The install of a project that fetches and then installs what it
/// fetched (its action `install`), and the fetch it reads, which reaches
/// the network.
#[track_caller]
pub fn fetch_and_install(
    project: &frontseat_plugin::Project,
) -> (&frontseat_plugin::Action, &frontseat_plugin::Action) {
    let install = named(&project.actions, "install");
    let fetches: Vec<&frontseat_plugin::Action> = install
        .inputs
        .iter()
        .filter_map(|input| match input.kind.as_ref() {
            Some(frontseat_plugin::wire::input::Kind::Output(read)) => project
                .actions
                .iter()
                .find(|action| &action.name == read && action.is_fetch()),
            _ => None,
        })
        .collect();
    let [fetch] = fetches[..] else {
        panic!("the install reads not one fetch: {:?}", project.actions)
    };
    (fetch, install)
}

/// The patterns of the repository's files an action reads (its source
/// inputs), in the order it declares them.
pub fn sources(action: &frontseat_plugin::Action) -> Vec<&str> {
    action
        .inputs
        .iter()
        .filter_map(|input| match input.kind.as_ref() {
            Some(frontseat_plugin::wire::input::Kind::Source(pattern)) => Some(pattern.as_str()),
            _ => None,
        })
        .collect()
}

/// The paths an action leaves (its outputs), in the order it declares
/// them.
pub fn outputs(action: &frontseat_plugin::Action) -> Vec<&str> {
    action
        .outputs
        .iter()
        .map(|output| output.path.as_str())
        .collect()
}

// Match pluginhost.Leaves, including reports that are not declared outputs.
fn action_leaves(action: &frontseat_plugin::Action) -> Vec<&str> {
    use frontseat_plugin::{
        wire::{export::Contents, result_source::Source},
        ActionKind,
    };
    fn file(source: &frontseat_plugin::ResultSource) -> Option<&str> {
        match source.source.as_ref()? {
            Source::File(path) => Some(path),
            _ => None,
        }
    }
    let mut paths = outputs(action);
    match &action.kind {
        Some(ActionKind::Evaluate(evaluation)) => {
            paths.push(&evaluation.directory);
            paths.extend(evaluation.result.as_ref().and_then(file));
        }
        Some(ActionKind::Test(test)) => {
            paths.extend(
                test.report
                    .as_ref()
                    .and_then(|r| r.source.as_ref())
                    .and_then(file),
            );
        }
        _ => {}
    }
    for export in &action.exports {
        match &export.contents {
            Some(Contents::Path(path)) => paths.push(path),
            Some(Contents::Reported(r)) => paths.extend(r.report.as_ref().and_then(file)),
            None => {}
        }
    }
    paths
}

/// A repository held in memory: each file's bytes by its path relative
/// to the root, with slashes.
#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct Files(BTreeMap<String, Vec<u8>>);

impl Files {
    /// A repository with no file in it.
    pub fn new() -> Self {
        Self::default()
    }

    /// Adds a file, or replaces it; the path is relative to the
    /// repository, with slashes.
    #[must_use]
    pub fn with(mut self, path: &str, contents: impl Into<Vec<u8>>) -> Self {
        self.0.insert(path.into(), contents.into());
        self
    }

    /// Takes a file away, if it is there.
    #[must_use]
    pub fn without(mut self, path: &str) -> Self {
        self.0.remove(path);
        self
    }

    /// The files an action's inputs select, as the host selects them:
    /// its sets resolved and its `source` and `source_all` patterns, in
    /// order, beneath its project, sorted; what another action left is
    /// no file of the repository.
    pub fn selected(
        &self,
        project: &frontseat_plugin::Project,
        action: &frontseat_plugin::Action,
    ) -> Vec<String> {
        use frontseat_plugin::wire::input::Kind;
        fn patterns(
            inputs: &[frontseat_plugin::wire::Input],
            sets: &[frontseat_plugin::wire::InputSet],
            into: &mut Vec<String>,
        ) {
            for input in inputs {
                match input.kind.as_ref() {
                    Some(Kind::Source(pattern)) => into.push(pattern.clone()),
                    Some(Kind::SourceAll(pattern)) => into.push(format!("{}{pattern}", glob::ALL)),
                    Some(Kind::InputSet(name)) => {
                        if let Some(set) = sets.iter().find(|set| &set.name == name) {
                            patterns(&set.inputs, sets, into);
                        }
                    }
                    _ => {}
                }
            }
        }
        let mut selecting = Vec::new();
        patterns(&action.inputs, &project.input_sets, &mut selecting);
        let selecting: Vec<&str> = selecting.iter().map(String::as_str).collect();
        let repository = action.inputs.iter().find_map(|input| match &input.kind {
            Some(Kind::Repository(input)) if input.only_reads => {
                Some(input.reads.iter().map(String::as_str).collect::<Vec<_>>())
            }
            Some(Kind::Repository(_)) => Some(vec!["**"]),
            _ => None,
        });
        // Only this project's actions are known to this helper.
        let mut leaves = std::collections::BTreeSet::new();
        if repository.is_some() {
            leaves.insert(".frontseat".to_owned());
            for declared in project.actions.iter().chain([action]) {
                for path in action_leaves(declared) {
                    if !path.is_empty() && !path.starts_with("~/") {
                        leaves.insert(frontseat_plugin::repository::join(
                            &project.root,
                            path.trim_end_matches('/'),
                        ));
                    }
                }
            }
        }
        let excluded = |file: &str| {
            Path::new(file)
                .ancestors()
                .any(|p| p.to_str().is_some_and(|p| leaves.contains(p)))
        };
        let root = if action.is_shared_build() {
            ""
        } else {
            &project.root
        };
        self.0
            .keys()
            .filter(|file| repository.is_none() || !excluded(file))
            .filter(|file| {
                glob::listed(root, file, &selecting)
                    || repository
                        .as_ref()
                        .is_some_and(|patterns| glob::listed("", file, patterns))
            })
            .cloned()
            .collect()
    }

    /// Reads a directory on disk, such as `testdata/valid`, into memory:
    /// each file beneath it, by its path relative to it. A link is read
    /// as the host reads one: as the file it leads to, where that is a
    /// file within the directory read, and as nothing otherwise; one to a
    /// directory is not entered. A name that is not UTF-8 is an error,
    /// since a repository's paths are text.
    pub fn from_dir(dir: impl AsRef<Path>) -> std::io::Result<Self> {
        fn walk(root: &Path, dir: &Path, beneath: &str, files: &mut Files) -> std::io::Result<()> {
            for entry in std::fs::read_dir(dir)? {
                let entry = entry?;
                let name = entry.file_name().into_string().map_err(|_| {
                    let place = if beneath.is_empty() {
                        "at the top of the directory read".to_string()
                    } else {
                        format!("in {beneath}")
                    };
                    std::io::Error::new(
                        std::io::ErrorKind::InvalidData,
                        format!("a file's name {place} is not UTF-8"),
                    )
                })?;
                let relative = frontseat_plugin::repository::join(beneath, &name);
                // The entry's own kind, which follows no link.
                let kind = entry.file_type()?;
                if kind.is_dir() {
                    walk(root, &entry.path(), &relative, files)?;
                } else if kind.is_file() {
                    files.0.insert(relative, std::fs::read(entry.path())?);
                } else if kind.is_symlink() {
                    if let Ok(target) = std::fs::canonicalize(entry.path()) {
                        if target.starts_with(root) && target.is_file() {
                            files.0.insert(relative, std::fs::read(&target)?);
                        }
                    }
                }
            }
            Ok(())
        }
        let root = std::fs::canonicalize(dir.as_ref())?;
        let mut files = Files::new();
        walk(&root, &root, "", &mut files)?;
        Ok(files)
    }
}

/// One thing the plugin read through the host, as the host records it.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Read {
    /// A file was asked for; `found` says whether it was there.
    File { path: String, found: bool },
    /// Files beneath a directory were listed by patterns; `found` says
    /// whether any matched.
    Glob {
        directory: String,
        patterns: Vec<String>,
        found: bool,
    },
}

/// A host that serves [`Files`] as the real host does, records what is
/// read, and fails when it is told to. A read or a listing that fails is
/// not recorded, as the host records none.
///
/// The real host fails the call a read it could not serve was made in,
/// whatever the plugin does after, and tells the module nothing of it.
/// A call asked through [`TestPlugin`] fails with it too; the plugin is
/// told of it here, as an error, so a plugin that reads past a failure,
/// taking it for a file that is not there, is answered with the failure
/// all the same, and code of the plugin's may run that would not run in
/// the host.
#[derive(Default)]
pub struct TestHost {
    metadata: Files,
    files: Files,
    everything: Option<Error>,
    reads_failing: BTreeMap<String, Error>,
    globs_failing: BTreeMap<String, Error>,
    reads: RefCell<Vec<Read>>,
    failed: RefCell<Option<Error>>,
}

impl TestHost {
    /// Supply precomputed command results by repository-relative path.
    pub fn with_metadata(mut self, metadata: Files) -> Self {
        self.metadata = metadata;
        self
    }

    /// A host serving these files.
    pub fn new(files: Files) -> Self {
        Self {
            files,
            ..Self::default()
        }
    }

    /// A host of an empty repository.
    pub fn empty() -> Self {
        Self::default()
    }

    /// Reading this path fails with this error instead of returning the
    /// file.
    #[must_use]
    pub fn fail_read(mut self, path: &str, error: Error) -> Self {
        self.reads_failing.insert(path.into(), error);
        self
    }

    /// Listing beneath this directory fails with this error, whatever the
    /// patterns.
    #[must_use]
    pub fn fail_glob(mut self, directory: &str, error: Error) -> Self {
        self.globs_failing.insert(directory.into(), error);
        self
    }

    /// Every read and every listing fails with this error, as when the
    /// source is unavailable.
    #[must_use]
    pub fn fail_everything(mut self, error: Error) -> Self {
        self.everything = Some(error);
        self
    }

    /// What the plugin read, in the order it read it.
    pub fn reads(&self) -> Vec<Read> {
        self.reads.borrow().clone()
    }

    fn failing(&self, of: &BTreeMap<String, Error>, key: &str) -> Result<(), Error> {
        match self.everything.as_ref().or_else(|| of.get(key)) {
            Some(error) => Err(self.fail(error.clone())),
            None => Ok(()),
        }
    }

    /// Notes the first failure of a call, which the call ends with, and
    /// returns it, which the plugin is told here and not in the host.
    fn fail(&self, error: Error) -> Error {
        self.failed
            .borrow_mut()
            .get_or_insert_with(|| error.clone());
        error
    }
}

impl Host for TestHost {
    fn metadata(&self, path: &str) -> Result<Option<Vec<u8>>, Error> {
        Ok(self.metadata.0.get(path).cloned())
    }

    fn read(&self, path: &str) -> Result<Option<Vec<u8>>, Error> {
        self.failing(&self.reads_failing, path)?;
        // The host reads a file of the repository, and fails the call for
        // a path that leaves it and for a directory: neither is a file
        // that is not there.
        let Some(within) = frontseat_plugin::repository::resolve("", path) else {
            return Err(self.fail(
                Error::new(
                    Code::InvalidArgument,
                    "read-outside-repository",
                    "a read's path leaves the repository",
                )
                .help("Read a file by its path relative to the repository's root."),
            ));
        };
        let directory = format!("{within}/");
        if within.is_empty() || self.files.0.keys().any(|file| file.starts_with(&directory)) {
            return Err(self.fail(
                Error::new(
                    Code::InvalidArgument,
                    "read-of-directory",
                    "a read's path is a directory, not a file",
                )
                .help("Read a file; list a directory's files with a glob."),
            ));
        }
        // The file is the one at the path as the host cleans it, and
        // what is closed is not there to a run, whatever names it.
        let found = if glob::closed(&within) {
            None
        } else {
            self.files.0.get(&within).cloned()
        };
        self.reads.borrow_mut().push(Read::File {
            path: within.clone(),
            found: found.is_some(),
        });
        // The host answers a file larger than a plugin takes as too
        // large, and the SDK says so to the plugin, which may go on.
        let most =
            usize::try_from(frontseat_plugin::repository::READ_AT_MOST).unwrap_or(usize::MAX);
        if found.as_ref().is_some_and(|content| content.len() > most) {
            return Err(frontseat_plugin::repository::too_large(path));
        }
        Ok(found)
    }

    fn glob(&self, directory: &str, patterns: &[&str]) -> Result<Vec<String>, Error> {
        self.failing(&self.globs_failing, directory)?;
        // The host globs beneath a directory of the repository, and
        // fails the call for one that is not.
        if !directory.is_empty() && frontseat_plugin::repository::resolve("", directory).is_none() {
            return Err(self.fail(
                Error::new(
                    Code::InvalidArgument,
                    "glob-outside-repository",
                    "a glob's directory leaves the repository",
                )
                .help("Glob beneath a directory relative to the repository's root."),
            ));
        }
        // The files are held sorted, so what is selected is too.
        let written = glob::written(patterns);
        let paths: Vec<String> = self
            .files
            .0
            .keys()
            .filter(|file| glob::listed(directory, file, &written))
            .cloned()
            .collect();
        self.reads.borrow_mut().push(Read::Glob {
            directory: directory.into(),
            patterns: patterns.iter().map(|p| p.to_string()).collect(),
            found: !paths.is_empty(),
        });
        Ok(paths)
    }
}

/// A call's context: its profile, the options it is given and the tools
/// the repository pins.
#[derive(Clone, Debug, Default, PartialEq)]
pub struct TestContext(wire::Context);

impl TestContext {
    /// Sets an option. The SDK refuses a call whose option is not of the
    /// kind the plugin declares, or is one it does not declare.
    #[must_use]
    pub fn option(mut self, name: &str, value: impl Into<Value>) -> Self {
        self.0.options.insert(name.into(), value.into().into());
        self
    }

    /// Sets the default worker independently of shipping targets.
    #[must_use]
    pub fn execution_platform(mut self, platform: &str) -> Self {
        self.0.execution_platform = platform.into();
        self
    }

    /// Adds a platform what the plugin is asked about is shipped for, as
    /// its entity's catalog file would say it: `linux/amd64`.
    #[must_use]
    pub fn platform(mut self, platform: &str) -> Self {
        self.0.platforms.push(platform.into());
        self
    }

    /// Pins a tool at a version, as the repository's mise configuration
    /// would.
    #[must_use]
    pub fn tool(mut self, name: &str, version: &str) -> Self {
        self.0.tools.insert(name.into(), version.into());
        self
    }

    /// Says the version the repository's mise.lock resolves a tool to,
    /// as the host does (`Context.locked`): what a worker runs, where
    /// the tool's pin selects less than one version.
    #[must_use]
    pub fn locked(mut self, name: &str, version: &str) -> Self {
        self.0.locked.insert(name.into(), version.into());
        self
    }

    /// Tells the plugin the one root every action of the grid runs at, as
    /// the host does from Analyze on (`Context.root`): what an
    /// evaluation's tool names its files beneath.
    #[must_use]
    pub fn root(mut self, root: &str) -> Self {
        self.0.root = root.into();
        self
    }

    /// The repository a plugin's own functions are given, read through
    /// this host with this context, for a test of what the plugin does
    /// below its calls.
    pub fn repository<'a>(&self, host: &'a TestHost) -> Repository<'a> {
        Repository::new(host, Some(self.0.clone()))
    }
}

/// What the plugin answered, decoded as the host decodes it: the
/// response, or the refusal read back by the SDK's own decoder
/// ([`Error::from_status`]), its reason as its author wrote it.
///
/// An answer not looked at is a warning, which the gate fails on:
///
/// ```compile_fail
/// #![deny(unused_must_use)]
/// # use frontseat_plugin::prelude::*;
/// # use frontseat_plugin_test::{TestHost, TestPlugin};
/// # struct Empty;
/// # impl Plugin for Empty {
/// #     fn describe(&self) -> Description {
/// #         Description { name: "empty".into(), ..Default::default() }
/// #     }
/// # }
/// let plugin = TestPlugin::new(Empty);
/// let context = plugin.context(Profile::Development);
/// plugin.analyze(&TestHost::empty(), &context, &[""]);
/// ```
///
/// and one looked at is none:
///
/// ```
/// #![deny(unused_must_use)]
/// # use frontseat_plugin::prelude::*;
/// # use frontseat_plugin_test::{TestHost, TestPlugin};
/// # struct Empty;
/// # impl Plugin for Empty {
/// #     fn describe(&self) -> Description {
/// #         Description { name: "empty".into(), ..Default::default() }
/// #     }
/// # }
/// let plugin = TestPlugin::new(Empty);
/// let context = plugin.context(Profile::Development);
/// plugin.analyze(&TestHost::empty(), &context, &[""]).answered();
/// ```
#[derive(Debug)]
#[must_use = "an answer is checked with answered(), refused() or unsupported()"]
pub struct Answer<T> {
    /// The response, or the refusal.
    pub result: Result<T, Error>,
    /// The method it answers.
    method: String,
    /// Whether the call failed for what the host could not serve, and
    /// not as the plugin answered.
    host_failed: bool,
}

impl Answer<ReportResponse> {
    /// Assert that the runner completed its report and ran exactly this many tests.
    #[track_caller]
    pub fn assert_executed(self, executed: u64) {
        assert_eq!(
            self.answered().test,
            Some(wire::TestResult {
                executed,
                complete: true
            })
        );
    }
}

impl Answer<AnalyzeResponse> {
    /// The projects the plugin found, at each root it was asked of in
    /// turn; panics as [`Answer::answered`] does where it refused.
    #[track_caller]
    pub fn projects(self) -> Vec<frontseat_plugin::Project> {
        self.answered()
            .analyses
            .into_iter()
            .flat_map(|analysis| analysis.projects)
            .collect()
    }
}

impl<T> Answer<T> {
    /// The response; panics with the refusal's reason, message and help
    /// if it was refused.
    #[track_caller]
    pub fn answered(self) -> T {
        match self.result {
            Ok(response) => response,
            Err(refusal) if self.host_failed => panic!(
                "the host could not serve what the plugin read, {:?} for the reason {}: {refusal}",
                refusal.code, refusal.reason
            ),
            Err(refusal) => panic!(
                "the plugin refused, {:?} for the reason {}: {refusal}",
                refusal.code, refusal.reason
            ),
        }
    }

    /// The refusal; panics if the plugin answered, or refused for another
    /// reason. The reason is as the plugin wrote it, `invalid-manifest`.
    #[track_caller]
    pub fn refused(self, reason: &str) -> Error {
        match self.result {
            Ok(_) => panic!("the plugin answered, and was to refuse with {reason}"),
            Err(refusal) => {
                assert_eq!(
                    refusal.reason, reason,
                    "refused for another reason: {refusal:?}"
                );
                refusal
            }
        }
    }

    /// Panics unless the call was answered as the host reads a method
    /// unserved: `UNIMPLEMENTED`, for the method's own reason or the
    /// SDK's `method-not-served`. `UNIMPLEMENTED` for another reason is a
    /// failure of the call, as the host reads it.
    #[track_caller]
    pub fn unsupported(self) {
        // The reason the host reads as the method unserved, of each
        // method a plugin may leave (build/engine/pluginhost/error.go).
        let reason = match self.method.as_str() {
            "Plan" => "plan-not-served",
            "Report" => "report-not-served",
            "Reconcile" => "reconcile-not-served",
            "Service" => "service-not-served",
            "Branch" => "branching-strategy-not-served",
            "Version" => "versioning-strategy-not-served",
            _ => "method-not-served",
        };
        match self.result {
            Ok(_) => panic!("the plugin answered, and was to say it serves no such call"),
            Err(refusal) => assert!(
                refusal.code == Code::Unimplemented
                    && (refusal.reason == reason || refusal.reason == "method-not-served"),
                "refused, and not as {} unserved, which is UNIMPLEMENTED for the reason {reason}: {refusal:?}",
                self.method
            ),
        }
    }
}

type Provider = fn(&[u8]) -> Vec<u8>;

/// A plugin asked as the host asks it: each call encoded, answered
/// through the SDK's dispatch, and the answer decoded.
pub struct TestPlugin<P> {
    plugin: P,
    embedded: BTreeMap<String, Provider>,
}

impl<P: Plugin> TestPlugin<P> {
    /// Wraps a plugin, usually `crate::served()`.
    pub fn new(plugin: P) -> Self {
        Self {
            plugin,
            embedded: BTreeMap::new(),
        }
    }

    /// Run the provider's native build in tests, with the same stdin as WASI.
    #[must_use]
    pub fn with_provider(mut self, name: &str, provider: Provider) -> Self {
        self.embedded.insert(name.into(), provider);
        self
    }

    fn ask<Response: Message + Default>(
        &self,
        host: &TestHost,
        method: &str,
        request: impl Message,
    ) -> Answer<Response> {
        host.failed.take();
        let call = wire::Call {
            method: method.into(),
            request: request.encode_to_vec(),
        }
        .encode_to_vec();
        let reply = wire::Reply::decode(
            frontseat_plugin::abi::answer(&self.plugin, host, &call).as_slice(),
        )
        .expect("the plugin's reply decodes");
        // What the host could not serve fails the call, whatever the
        // plugin answered.
        if let Some(failure) = host.failed.take() {
            return Answer {
                result: Err(failure),
                method: method.into(),
                host_failed: true,
            };
        }
        Answer {
            method: method.into(),
            host_failed: false,
            result: match reply.result.expect("the plugin replied with something") {
                wire::reply::Result::Response(bytes) => {
                    Ok(Response::decode(bytes.as_slice()).expect("the plugin's response decodes"))
                }
                wire::reply::Result::Error(status) => Err(Error::from_status(status)),
            },
        }
    }

    /// Panics unless the plugin's README says its options as the plugin
    /// declares them: under `## Options`, a table of one row for each
    /// option, in the order declared, whose first four cells are its name
    /// (`` `name` ``), its kind (string, bool, int or string list, and
    /// what follows of it), its default (`` `10m` ``, `` `[]` ``) and who
    /// may set it ("the repository", or "the repository or an entity");
    /// or "None." where it declares none. What a person reads of an option is then what
    /// the host is told of it.
    ///
    /// ```
    /// # use frontseat_plugin::prelude::*;
    /// struct Shards;
    /// impl Plugin for Shards {
    ///     fn describe(&self) -> Description {
    ///         let shards = PluginOption::new("shards", 1).entity_settable();
    ///         Description { name: "shards".into(), options: vec![shards], ..Default::default() }
    ///     }
    /// }
    /// let readme = "## Options\n\n| Option | Kind | Default | Set by | What it does |\n|---|---|---|---|---|\n| `shards` | int | `1` | the repository or an entity | How many. |\n";
    /// frontseat_plugin_test::TestPlugin::new(Shards).readme_says_its_options(readme);
    /// ```
    #[track_caller]
    pub fn readme_says_its_options(&self, readme: &str) {
        let section: Vec<&str> = readme
            .lines()
            .skip_while(|line| line.trim() != "## Options")
            .skip(1)
            .take_while(|line| !line.starts_with("## "))
            .collect();
        assert!(!section.is_empty(), "the README has no section ## Options");
        let options = self.describe().options;
        if options.is_empty() {
            assert!(
                section.iter().any(|line| line.starts_with("None.")),
                "the plugin declares no option, and its README's options do not say None."
            );
            return;
        }
        let rows: Vec<Vec<&str>> = section
            .iter()
            .filter(|line| line.starts_with("| `"))
            .map(|line| line.trim_matches('|').split(" | ").map(str::trim).collect())
            .collect();
        let said: Vec<&str> = rows.iter().map(|row| row[0].trim_matches('`')).collect();
        let declared: Vec<&str> = options.iter().map(|option| option.name.as_str()).collect();
        assert_eq!(
            said, declared,
            "the README's options are not the plugin's, in its order"
        );
        for (row, option) in rows.iter().zip(&options) {
            let name = &option.name;
            assert!(
                row.len() >= 4,
                "the README's row of {name} says less than its name, kind, default and who sets it"
            );
            let default = option.default.clone().unwrap_or_default().value;
            let (kind, written) = written_default(default.as_ref());
            assert!(
                row[1].starts_with(kind),
                "the README says {name} is {}, and the plugin declares {kind}",
                row[1]
            );
            assert_eq!(
                row[2],
                format!("`{written}`"),
                "the README's default of {name}"
            );
            let set_by = if option.entity_settable {
                "the repository or an entity"
            } else {
                "the repository"
            };
            assert_eq!(row[3], set_by, "who the README says sets {name}");
        }
    }

    /// What the plugin says it is. The host it is given fails any read,
    /// as the real one does.
    #[track_caller]
    pub fn describe(&self) -> DescribeResponse {
        self.ask(&unreadable(), "Describe", wire::DescribeRequest {})
            .answered()
    }

    /// A context with this profile and every option at its declared
    /// default, as the host fills it.
    #[track_caller]
    pub fn context(&self, profile: Profile) -> TestContext {
        TestContext(wire::Context {
            profile: profile as i32,
            options: self
                .describe()
                .options
                .into_iter()
                .map(|option| (option.name, option.default.unwrap_or_default()))
                .collect(),
            ..Default::default()
        })
    }

    /// Asks Analyze of these roots of `files`, in development, the
    /// repository pinning each of `tools` at its version.
    pub fn analyze_pinning(
        &self,
        files: Files,
        tools: &[(&str, &str)],
        roots: &[&str],
    ) -> Answer<AnalyzeResponse> {
        let context = tools.iter().fold(
            self.context(Profile::Development),
            |context, (tool, version)| context.tool(tool, version),
        );
        self.analyze(&self.prepare(TestHost::new(files)), &context, roots)
    }

    /// Run the declared single-file metadata queries for this test fixture.
    ///
    /// # Panics
    ///
    /// If the declared tool cannot read the fixture.
    #[must_use]
    pub fn prepare(&self, mut host: TestHost) -> TestHost {
        use std::sync::atomic::{AtomicUsize, Ordering};
        static NEXT: AtomicUsize = AtomicUsize::new(0);
        let description = self.describe();
        let interests: Vec<_> = description.interests.iter().map(String::as_str).collect();
        for query in description.metadata {
            for (path, content) in &host.files.0 {
                if path.rsplit('/').next() != Some(query.filename.as_str())
                    || !glob::listed("", path, &interests)
                {
                    continue;
                }
                if !query.embedded.is_empty() {
                    if let Some(run) = self.embedded.get(&query.embedded) {
                        host.metadata.0.insert(path.clone(), run(content));
                    }
                    assert!(
                        host.metadata.0.contains_key(path),
                        "{path}: supply the embedded provider result with TestHost::with_metadata"
                    );
                    continue;
                }
                let id = NEXT.fetch_add(1, Ordering::Relaxed);
                let input = Written::new(&format!("metadata-{id}"), &[]);
                assert!(std::path::Path::new(path)
                    .components()
                    .all(|part| matches!(part, std::path::Component::Normal(_))));
                let file = input.root.join(path);
                std::fs::create_dir_all(file.parent().unwrap()).unwrap();
                std::fs::write(file, content).unwrap();
                let result = std::process::Command::new(&query.tool)
                    .current_dir(&input.root)
                    .envs(&query.environment)
                    .args(&query.arguments)
                    .arg(format!("./{path}"))
                    .output()
                    .unwrap();
                assert!(
                    result.status.success(),
                    "{path}: {}",
                    String::from_utf8_lossy(&result.stderr)
                );
                host.metadata.0.insert(path.clone(), result.stdout);
            }
        }
        host
    }

    /// Asks Analyze of these roots.
    pub fn analyze(
        &self,
        host: &TestHost,
        context: &TestContext,
        roots: &[&str],
    ) -> Answer<AnalyzeResponse> {
        // The files the plugin's interests select directly in the roots
        // asked about, as the host tells them: none asked of the host.
        let interests = self.describe().interests;
        let matched = self.matched(host, &interests, roots);
        self.ask(
            host,
            "Analyze",
            wire::AnalyzeRequest {
                context: Some(context.0.clone()),
                roots: roots.iter().map(|root| root.to_string()).collect(),
                matched,
            },
        )
    }

    fn matched(&self, host: &TestHost, interests: &[String], roots: &[&str]) -> Vec<String> {
        let patterns: Vec<&str> = interests.iter().map(String::as_str).collect();
        let asked: Vec<&str> = if roots.is_empty() {
            vec![""]
        } else {
            roots.to_vec()
        };
        host.files
            .0
            .keys()
            .filter(|file| {
                let directory = file.rsplit_once('/').map_or("", |(parent, _)| parent);
                asked.contains(&directory) && glob::listed("", file, &patterns)
            })
            .cloned()
            .collect()
    }

    /// Reads catalog descriptors without supplying any project configuration.
    pub fn catalog(&self, host: &TestHost, root: &str) -> Answer<wire::CatalogResponse> {
        let matched = self.matched(host, &self.describe().catalog_interests, &[root]);
        self.ask(
            host,
            "Catalog",
            wire::CatalogRequest {
                root: root.to_owned(),
                matched,
            },
        )
    }

    /// Asks Arrange of a project for the named actions, with what it was
    /// handed.
    pub fn arrange(
        &self,
        host: &TestHost,
        context: &TestContext,
        root: &str,
        actions: &[&str],
        handed: &[Handoff],
    ) -> Answer<ArrangeResponse> {
        self.ask(
            host,
            "Arrange",
            wire::ArrangeRequest {
                context: Some(context.0.clone()),
                root: root.into(),
                actions: actions.iter().map(|action| action.to_string()).collect(),
                handed: handed.to_vec(),
            },
        )
    }

    /// Asks Plan of a project, with what the evaluations that cover it
    /// left, each whole (`content`), as the host gives them in the
    /// request: each one's size is how many bytes it holds.
    pub fn plan(
        &self,
        host: &TestHost,
        context: &TestContext,
        root: &str,
        evaluations: &[Evaluation],
    ) -> Answer<PlanResponse> {
        for evaluation in evaluations {
            assert_eq!(
                evaluation.size,
                evaluation.content.len() as u64,
                "the evaluation {} of {:?} says it left {} bytes, and holds {}",
                evaluation.action,
                evaluation.root,
                evaluation.size,
                evaluation.content.len()
            );
        }
        self.ask(
            host,
            "Plan",
            wire::PlanRequest {
                context: Some(context.0.clone()),
                root: root.into(),
                evaluations: evaluations.to_vec(),
            },
        )
    }

    /// Asks Report of what a project's check printed.
    pub fn report(
        &self,
        host: &TestHost,
        context: &TestContext,
        root: &str,
        action: &str,
        printed: &Printed,
    ) -> Answer<ReportResponse> {
        self.ask(
            host,
            "Report",
            wire::ReportRequest {
                context: Some(context.0.clone()),
                root: root.into(),
                action: action.into(),
                of: Some(wire::report_request::Of::Check(wire::CheckRun {
                    exit_code: printed.exit_code,
                    stdout: printed.stdout.clone(),
                    stderr: printed.stderr.clone(),
                })),
            },
        )
    }

    /// Asks Report of a test's runner's report of a run that ended
    /// `exit_code`, given whole, as the host gives it. It is given a host
    /// that fails any read: the report is all it reads.
    pub fn test_result(
        &self,
        context: &TestContext,
        root: &str,
        action: &str,
        exit_code: i32,
        report: &[u8],
    ) -> Answer<ReportResponse> {
        self.ask_report(
            context,
            root,
            action,
            wire::report_request::Of::Test(wire::TestRun {
                exit_code,
                report: Some(tool_report(report)),
            }),
        )
    }

    /// Asks Report of a tool's report of what the action exports as
    /// `export`, given whole, as the host gives it. It is given a host
    /// that fails any read: the report is all it reads.
    pub fn exported(
        &self,
        context: &TestContext,
        root: &str,
        action: &str,
        export: &str,
        report: &[u8],
    ) -> Answer<ReportResponse> {
        self.ask_report(
            context,
            root,
            action,
            wire::report_request::Of::Export(wire::ExportRun {
                export: export.into(),
                report: Some(tool_report(report)),
            }),
        )
    }

    /// Asks Report of what a tool reported, with a host that fails any
    /// read.
    fn ask_report(
        &self,
        context: &TestContext,
        root: &str,
        action: &str,
        of: wire::report_request::Of,
    ) -> Answer<ReportResponse> {
        self.ask(
            &unreadable(),
            "Report",
            wire::ReportRequest {
                context: Some(context.0.clone()),
                root: root.into(),
                action: action.into(),
                of: Some(of),
            },
        )
    }

    /// Asks Reconcile of the entities found beneath a root.
    pub fn reconcile(
        &self,
        host: &TestHost,
        context: &TestContext,
        root: &str,
        entities: &[EntityDependencies],
    ) -> Answer<ReconcileResponse> {
        self.ask(
            host,
            "Reconcile",
            wire::ReconcileRequest {
                context: Some(context.0.clone()),
                root: root.into(),
                entities: entities.to_vec(),
            },
        )
    }

    /// Asks Branch of a branching strategy. It is given a host that fails
    /// any read.
    pub fn branch(&self, request: BranchRequest) -> Answer<BranchResponse> {
        self.ask(&unreadable(), "Branch", request)
    }

    /// Asks Version of a versioning strategy. It is given a host that
    /// fails any read.
    pub fn version(&self, request: VersionRequest) -> Answer<VersionResponse> {
        self.ask(&unreadable(), "Version", request)
    }

    /// Asks Service of a name the plugin claims, with what was written
    /// beside it. It is given a host that fails any read.
    pub fn service(&self, name: &str, written: Service) -> Answer<ServiceResponse> {
        self.ask(
            &unreadable(),
            "Service",
            wire::ServiceRequest {
                name: name.into(),
                written: Some(written),
            },
        )
    }
}

/// A report as the host gives it, whole and with its size; its digest,
/// which the host keeps the answer by and a plugin never reads, is left
/// unsaid.
fn tool_report(content: &[u8]) -> wire::ToolReport {
    wire::ToolReport {
        sha256: String::new(),
        size: content.len() as u64,
        content: content.to_vec(),
    }
}

/// A host for a call that reads nothing: any read fails.
fn unreadable() -> TestHost {
    TestHost::empty().fail_everything(Error::new(
        Code::FailedPrecondition,
        "unreadable",
        "this call reads nothing of a repository",
    ))
}

/// What the evaluation of the project at `root` left, `content`, as the
/// host hands it to Plan: by the action named `evaluate`, its size the
/// bytes it holds.
#[must_use]
pub fn left(root: &str, content: &str) -> frontseat_plugin::Evaluation {
    frontseat_plugin::Evaluation {
        root: root.into(),
        action: frontseat_plugin::kinds::EVALUATE.into(),
        sha256: String::new(),
        size: content.len() as u64,
        content: content.into(),
        path: String::new(),
    }
}

/// A test, in the crate of the plugin `served()` answers with, that its
/// README says the options the plugin declares, as it declares them
/// ([`TestPlugin::readme_says_its_options`]). Written at the crate's
/// root, for tests alone:
///
/// ```ignore
/// #[cfg(test)]
/// frontseat_plugin_test::readme_says_the_options!();
/// ```
#[macro_export]
macro_rules! readme_says_the_options {
    () => {
        #[test]
        fn the_readme_says_the_options_the_plugin_declares() {
            $crate::TestPlugin::new(served()).readme_says_its_options(include_str!(concat!(
                env!("CARGO_MANIFEST_DIR"),
                "/README.md"
            )));
        }
    };
}

/// The kind of a default as a README names it, and the default as it
/// writes it.
fn written_default(
    value: Option<&frontseat_plugin::option_value::Value>,
) -> (&'static str, String) {
    use frontseat_plugin::option_value::Value;
    match value {
        Some(Value::StringValue(text)) => ("string", text.clone()),
        Some(Value::BoolValue(switch)) => ("bool", switch.to_string()),
        Some(Value::IntValue(number)) => ("int", number.to_string()),
        Some(Value::StringListValue(list)) => {
            ("string list", format!("[{}]", list.values.join(", ")))
        }
        None => ("nothing", String::new()),
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use frontseat_plugin::{Analysis, Description, PluginOption};

    fn unavailable() -> Error {
        Error::new(
            Code::Unavailable,
            "source-unavailable",
            "the source is unavailable",
        )
    }

    #[test]
    fn a_host_serves_its_files_records_what_is_read_and_fails_where_it_is_told() {
        let files = Files::new()
            .with("app/a.go", "a")
            .with("app/b.go", "b")
            .with("lib/c.go", "c");
        let host = TestHost::new(files.clone()).fail_read("app/b.go", unavailable());
        assert_eq!(host.read("app/a.go").unwrap(), Some(b"a".to_vec()));
        assert_eq!(host.read("absent").unwrap(), None);
        assert_eq!(
            host.read("app/b.go").unwrap_err().reason,
            "source-unavailable"
        );
        assert_eq!(
            host.glob("app", &["*.go"]).unwrap(),
            ["app/a.go", "app/b.go"]
        );
        assert!(host.glob("", &["*.rs"]).unwrap().is_empty());
        // What failed is not recorded, as the host records nothing of it.
        assert_eq!(
            host.reads(),
            [
                Read::File {
                    path: "app/a.go".into(),
                    found: true
                },
                Read::File {
                    path: "absent".into(),
                    found: false
                },
                Read::Glob {
                    directory: "app".into(),
                    patterns: vec!["*.go".into()],
                    found: true
                },
                Read::Glob {
                    directory: "".into(),
                    patterns: vec!["*.rs".into()],
                    found: false
                },
            ]
        );
        let host = TestHost::new(files.clone()).fail_glob("lib", unavailable());
        assert!(host.glob("lib", &["*.go"]).is_err());
        assert_eq!(host.glob("app", &["*.go"]).unwrap().len(), 2);
        let host = TestHost::new(files).fail_everything(unavailable());
        assert!(host.read("app/a.go").is_err() && host.glob("app", &["**"]).is_err());
        assert!(host.reads().is_empty());
    }

    /// A read is of the path as the host cleans it, and nothing in a
    /// repository's version control or the host's own place is there, in
    /// any case, as the host reads them. A plain read is the control.
    #[test]
    fn a_read_is_of_the_cleaned_path_and_finds_nothing_closed() {
        let host = TestHost::new(
            Files::new()
                .with("a/b", "b")
                .with("b", "top")
                .with(".git/config", "[core]")
                .with(".GIT/config", "[core]")
                .with(".frontseat/home/.npmrc", "token"),
        );
        assert_eq!(host.read("a/b").unwrap(), Some(b"b".to_vec()));
        assert_eq!(host.read("a/../b").unwrap(), Some(b"top".to_vec()));
        for closed in [
            ".git/config",
            ".GIT/config",
            ".frontseat/home/.npmrc",
            "a/../.git/config",
        ] {
            assert_eq!(host.read(closed).unwrap(), None, "{closed} was read");
        }
    }

    /// An action given the whole repository is given every file the host
    /// lists of it, beyond its project and beneath no directory whose
    /// name begins with a dot. The control: one given its project's
    /// files alone.
    #[test]
    fn shared_build_sources_start_at_the_repository_root() {
        let files = Files::new().with("lib.rs", "").with("app/lib.rs", "");
        let project = frontseat_plugin::Project {
            root: "app".into(),
            ..Default::default()
        };
        let action = frontseat_plugin::Action::shared_build(
            "compile/lib",
            frontseat_plugin::Command::new(["true"]),
            ["~/lib"],
        )
        .inputs([frontseat_plugin::Input::source("lib.rs")]);
        assert_eq!(files.selected(&project, &action), ["lib.rs"]);
    }

    #[test]
    fn an_action_given_the_whole_repository_selects_what_the_host_lists() {
        let files = Files::new()
            .with("Cargo.toml", "")
            .with("app/src/lib.rs", "")
            .with("other/lib.rs", "")
            .with(".cargo/config.toml", "");
        let project = frontseat_plugin::Project {
            root: "app".into(),
            ..Default::default()
        };
        let command = frontseat_plugin::Command::new(["true"]);
        let whole = frontseat_plugin::Action::new("whole", command.clone())
            .inputs([frontseat_plugin::Input::whole_repository()]);
        assert_eq!(
            files.selected(&project, &whole),
            ["Cargo.toml", "app/src/lib.rs", "other/lib.rs"]
        );
        let own = frontseat_plugin::Action::new("own", command)
            .inputs([frontseat_plugin::Input::source("**")]);
        assert_eq!(files.selected(&project, &own), ["app/src/lib.rs"]);
        let narrow =
            frontseat_plugin::Action::new("package", frontseat_plugin::Command::new(["true"]))
                .inputs([frontseat_plugin::Input::repository_sources(["app/**"])])
                .output(frontseat_plugin::Output::required("dist/"))
                .test_report(frontseat_plugin::ResultSource::file("report.json"))
                .export("bundle", "bundle.js")
                .export_reported(
                    "files",
                    frontseat_plugin::ResultSource::file("files.json"),
                    "out",
                );
        let files = files
            .with("app/dist/stale", "")
            .with("app/report.json", "")
            .with("app/bundle.js", "")
            .with("app/files.json", "")
            .with(".frontseat/home/private", "");
        assert_eq!(files.selected(&project, &narrow), ["app/src/lib.rs"]);
    }

    #[test]
    fn files_are_read_from_a_directory_by_their_paths_beneath_it() {
        let files = Files::from_dir(concat!(env!("CARGO_MANIFEST_DIR"), "/src")).unwrap();
        let host = TestHost::new(files);
        assert_eq!(
            host.glob("", &["**"]).unwrap(),
            ["evaluated.rs", "glob.rs", "lib.rs"]
        );
    }

    /// A link is the entry it is, and is not followed: a directory
    /// linked to itself is not walked for ever, and what a link leads to
    /// is not read as a file of the directory.
    #[cfg(unix)]
    #[test]
    fn a_directory_is_read_without_following_its_links() {
        let top =
            std::env::temp_dir().join(format!("frontseat-plugin-test-{}", std::process::id()));
        // One left by a run that panicked is not this run's.
        let _ = std::fs::remove_dir_all(&top);
        let dir = top.join("read");
        std::fs::create_dir_all(dir.join("app")).unwrap();
        std::fs::write(dir.join("app/Makefile"), "test:\n").unwrap();
        std::fs::write(top.join("outside"), "secret\n").unwrap();
        std::os::unix::fs::symlink(&dir, dir.join("app/again")).unwrap();
        std::os::unix::fs::symlink(dir.join("app/Makefile"), dir.join("linked")).unwrap();
        std::os::unix::fs::symlink(top.join("outside"), dir.join("out")).unwrap();
        let read = Files::from_dir(&dir);
        std::fs::remove_dir_all(&top).unwrap();
        assert_eq!(
            read.unwrap(),
            Files::new()
                .with("app/Makefile", "test:\n")
                .with("linked", "test:\n")
        );
    }

    /// A name that is not UTF-8, which Linux allows, is an error that
    /// says where it is and not what it is.
    #[cfg(target_os = "linux")]
    #[test]
    fn a_name_that_is_not_text_is_an_error() {
        use std::os::unix::ffi::OsStrExt;
        let top =
            std::env::temp_dir().join(format!("frontseat-plugin-test-name-{}", std::process::id()));
        let _ = std::fs::remove_dir_all(&top);
        std::fs::create_dir_all(top.join("app")).unwrap();
        std::fs::write(
            top.join("app")
                .join(std::ffi::OsStr::from_bytes(b"\xffname")),
            "",
        )
        .unwrap();
        let read = Files::from_dir(&top);
        std::fs::remove_dir_all(&top).unwrap();
        let error = read.unwrap_err();
        assert_eq!(error.kind(), std::io::ErrorKind::InvalidData);
        assert_eq!(error.to_string(), "a file's name in app is not UTF-8");
    }

    /// A README is held to the options a plugin declares: a row of
    /// another default, of another kind, of another setter, a row
    /// missing, and "None." of a plugin that takes options are each
    /// refused; the control is a README that says them as declared.
    #[test]
    fn a_readme_is_held_to_the_options_the_plugin_declares() {
        let plugin = TestPlugin::new(Manifests);
        let table = |row: &str| {
            format!(
                "## Options\n\n| Option | Kind | Default | Set by | What it does |\n|---|---|---|---|---|\n{row}\n\n## Catalog keys\n"
            )
        };
        plugin.readme_says_its_options(&table(
            "| `strict` | bool | `true` | the repository | Whether a missing manifest is refused. |",
        ));
        for wrong in [
            table("| `strict` | bool | `false` | the repository | x |"),
            table("| `strict` | int | `true` | the repository | x |"),
            table("| `strict` | bool | `true` | the repository or an entity | x |"),
            table("| `lenient` | bool | `true` | the repository | x |"),
            "## Options\n\nNone.\n".to_string(),
            "## Catalog keys\n".to_string(),
        ] {
            let refused = std::panic::catch_unwind(|| plugin.readme_says_its_options(&wrong));
            assert!(refused.is_err(), "{wrong}");
        }
    }

    struct Manifests;
    impl Plugin for Manifests {
        fn describe(&self) -> Description {
            Description {
                name: "manifests".into(),
                options: vec![PluginOption::new("strict", Value::Bool(true))],
                ..Default::default()
            }
        }
        fn analyze(&self, repo: &Repository, root: &str) -> Result<Analysis, Error> {
            if repo.option_bool("strict")? && repo.read(root)?.is_none() {
                return Err(Error::new(
                    Code::FailedPrecondition,
                    "missing-manifest",
                    "there is no manifest",
                )
                .at_line(root, 3)
                .help("Write one."));
            }
            Ok(Analysis::default())
        }
    }

    #[test]
    fn a_plugin_is_asked_with_its_defaults_and_its_refusal_is_decoded_as_a_client_sees_it() {
        let plugin = TestPlugin::new(Manifests);
        let context = plugin.context(Profile::Development);
        let host = TestHost::empty();
        let refused = plugin
            .analyze(&host, &context, &["manifest"])
            .refused("missing-manifest");
        assert_eq!(
            refused,
            Error::new(
                Code::FailedPrecondition,
                "missing-manifest",
                "there is no manifest"
            )
            .at_line("manifest", 3)
            .help("Write one.")
        );
        let lenient = context.clone().option("strict", Value::Bool(false));
        let answered = plugin.analyze(&host, &lenient, &["manifest"]).answered();
        assert_eq!(answered.analyses[0].root, "manifest");
        // The SDK refuses an option of another kind before the plugin reads.
        let reads = host.reads().len();
        plugin
            .analyze(
                &host,
                &context.option("strict", Value::Int(1)),
                &["manifest"],
            )
            .refused("invalid-option");
        assert_eq!(host.reads().len(), reads);
        plugin.branch(BranchRequest::default()).unsupported();
        plugin.service("db", Service::default()).unsupported();
    }
}
