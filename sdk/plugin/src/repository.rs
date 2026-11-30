use crate::{wire, Error, Profile};

mod document;
pub use document::{line_of, Document, TomlTable};

/// The most bytes of a file a plugin takes from a read: the host answers
/// a larger file as too large, and copies none of it into the module.
pub const READ_AT_MOST: u32 = 4 * 1024 * 1024;

/// The failure of a read of a file larger than a plugin takes
/// ([`READ_AT_MOST`]), as a host answers it.
pub fn too_large(path: &str) -> Error {
    Error::invalid(
        "file-too-large",
        path,
        "the file holds more than the 4 MiB a plugin reads",
        "Keep a file a plugin reads, such as a manifest or a lock, below 4 MiB.",
    )
}

/// The most bytes of what an evaluation left a plugin takes in one run
/// ([`Repository::evaluation_run`]), and the most an evaluation may leave
/// ([`Repository::evaluation`]): a module has 256 MiB of memory in all.
pub const EVALUATION_RUN_AT_MOST: u32 = 4 * 1024 * 1024;
/// The most an evaluation may leave, which a plugin reads in runs.
pub const EVALUATION_AT_MOST: u64 = 64 * 1024 * 1024;

/// What an evaluation left for the project a plugin is asked to plan:
/// the evaluation's project and name, and the file's digest and size,
/// read through [`Repository::evaluation`].
pub use crate::wire::EvaluationResult as Evaluation;

/// What the host serves a plugin while it answers a call.
pub trait Host {
    /// Returns a file of the repository, if it is there.
    fn read(&self, path: &str) -> Result<Option<Vec<u8>>, Error>;
    /// Returns a run of the file an evaluation left, by its digest: up to
    /// `length` bytes from `offset`, fewer only at its end. A host serves
    /// it only while a plugin answers Plan, and only of a file the call
    /// names. A module asks it of the host through an import of its own
    /// (`readevaluation`), which only one that reads an evaluation has, so
    /// this is a method of a host a test gives a plugin alone.
    #[cfg(not(target_arch = "wasm32"))]
    fn read_evaluation(&self, _sha256: &str, _offset: u64, _length: u32) -> Result<Vec<u8>, Error> {
        Err(Error::new(
            crate::Code::FailedPrecondition,
            "no-evaluation",
            "this host serves what an evaluation left only while a plugin answers Plan",
        ))
    }
    /// Returns repository-relative paths beneath a literal directory, sorted.
    /// Patterns are relative to that directory; empty directory means the root.
    fn glob(&self, directory: &str, patterns: &[&str]) -> Result<Vec<String>, Error>;
}

/// A plugin's view of the repository it is asked about.
pub struct Repository<'a> {
    host: &'a dyn Host,
    context: wire::Context,
    matched: std::collections::BTreeSet<String>,
}

impl<'a> Repository<'a> {
    /// Validate the entire option set before any plugin-specific code runs.
    pub(crate) fn validate_context(
        &self,
        declared: &[crate::PluginOption],
    ) -> Result<(), crate::Error> {
        use crate::option_value::Value;
        use crate::wire::option_declaration::Kind;
        self.profile()?;
        for name in self.context.options.keys() {
            if !declared.iter().any(|option| option.name == name) {
                return Err(Self::invalid_option(format!(
                    "the plugin declares no option {name}"
                )));
            }
        }
        for option in declared {
            let value = self.option(option.name)?;
            let kind = match option.kind() {
                Kind::String if !matches!(value, Value::StringValue(_)) => "a string",
                Kind::Bool if !matches!(value, Value::BoolValue(_)) => "a bool",
                Kind::Int if !matches!(value, Value::IntValue(_)) => "an int",
                Kind::StringList if !matches!(value, Value::StringListValue(_)) => "a string list",
                _ => continue,
            };
            return Err(Self::not_of_kind(option.name, kind));
        }
        Ok(())
    }

    /// The platforms what the plugin is asked about is shipped for, as
    /// its entity says, each `<os>/<arch>` as `linux/amd64`; none where
    /// it says none.
    pub fn platforms(&self) -> &[String] {
        &self.context.platforms
    }

    /// The way the source is to be built. A plugin declares the commands
    /// of this profile: development is quick to build and easy to debug,
    /// production is compiled for speed and for safety. The host must supply
    /// one explicitly; unspecified and unknown values are refused.
    pub fn profile(&self) -> Result<Profile, Error> {
        match Profile::try_from(self.context.profile) {
            Ok(profile @ (Profile::Development | Profile::Production)) => Ok(profile),
            _ => Err(Error::new(
                crate::Code::InvalidArgument,
                "invalid-profile",
                format!(
                    "unknown or unspecified build profile {}",
                    self.context.profile
                ),
            )
            .help("Supply the development or production profile.")),
        }
    }

    /// Returns an option or an explicit error. Unknown and mistyped options
    /// never become a zero, empty string or empty list.
    fn option(&self, name: &str) -> Result<&crate::option_value::Value, crate::Error> {
        self.context
            .options
            .get(name)
            .and_then(|v| v.value.as_ref())
            .ok_or_else(|| Self::invalid_option(format!("option {name} was given no value")))
    }

    /// An option the call's context does not give as the plugin declares
    /// it.
    fn invalid_option(message: String) -> crate::Error {
        crate::Error::new(crate::Code::InvalidArgument, "invalid-option", message)
            .help("Give each option the plugin declares a value of the kind it declares, and no other option.")
    }

    /// An option given as another kind than declared. The kinds are named
    /// as the contract names them: string, bool, int, string list.
    fn not_of_kind(name: &str, kind: &str) -> crate::Error {
        Self::invalid_option(format!("option {name} is not {kind}"))
    }

    /// Returns a string option, refusing a missing value or another kind.
    pub fn option_str(&self, name: &str) -> Result<&str, crate::Error> {
        match self.option(name)? {
            crate::option_value::Value::StringValue(value) => Ok(value),
            _ => Err(Self::not_of_kind(name, "a string")),
        }
    }

    /// Returns a boolean option, preserving false as a present value.
    pub fn option_bool(&self, name: &str) -> Result<bool, crate::Error> {
        match self.option(name)? {
            crate::option_value::Value::BoolValue(value) => Ok(*value),
            _ => Err(Self::not_of_kind(name, "a bool")),
        }
    }

    /// Returns an exact signed 64-bit integer option.
    pub fn option_int(&self, name: &str) -> Result<i64, crate::Error> {
        match self.option(name)? {
            crate::option_value::Value::IntValue(value) => Ok(*value),
            _ => Err(Self::not_of_kind(name, "an int")),
        }
    }

    /// Returns a list option with its entries and order intact.
    pub fn option_list(&self, name: &str) -> Result<&[String], crate::Error> {
        match self.option(name)? {
            crate::option_value::Value::StringListValue(value) => Ok(&value.values),
            _ => Err(Self::not_of_kind(name, "a string list")),
        }
    }

    /// The view a call's context and a host give.
    pub fn new(host: &'a dyn Host, context: Option<wire::Context>) -> Self {
        Repository {
            host,
            context: context.unwrap_or_default(),
            matched: std::collections::BTreeSet::new(),
        }
    }

    /// The view of an analysis, told the files the plugin's interests
    /// selected in the roots it is asked about.
    pub(crate) fn matching(mut self, matched: Vec<String>) -> Self {
        self.matched = matched.into_iter().collect();
        self
    }

    /// Whether a file, relative to the repository, is one the plugin's
    /// interests select directly in a root it is asked to analyze: what
    /// made the root one, known without reading it. Outside an analysis,
    /// none is.
    pub fn matched(&self, path: &str) -> bool {
        self.matched.contains(path)
    }

    /// Returns a file, relative to the repository, if it is there.
    pub fn read(&self, path: &str) -> Result<Option<Vec<u8>>, Error> {
        self.host.read(path)
    }

    /// Returns repository-relative files selected beneath a literal directory.
    pub fn glob(&self, directory: &str, patterns: &[&str]) -> Result<Vec<String>, Error> {
        self.host.glob(directory, patterns)
    }

    /// Returns a run of what an evaluation left, while the plugin plans a
    /// project ([`crate::Plugin::plan`]): up to `length` bytes, at most
    /// [`EVALUATION_RUN_AT_MOST`], from `offset`; fewer only at its end.
    /// A plugin that parses as it reads holds less at once than one that
    /// reads the whole.
    pub fn evaluation_run(
        &self,
        evaluation: &Evaluation,
        offset: u64,
        length: u32,
    ) -> Result<Vec<u8>, Error> {
        let length = length.min(EVALUATION_RUN_AT_MOST);
        // In a module, through the host's import, which only a module
        // that reads an evaluation imports; elsewhere, of the host given.
        #[cfg(target_arch = "wasm32")]
        {
            crate::abi::read_evaluation(&evaluation.sha256, offset, length)
        }
        #[cfg(not(target_arch = "wasm32"))]
        {
            self.host
                .read_evaluation(&evaluation.sha256, offset, length)
        }
    }

    /// Returns the whole of what an evaluation left, read in runs, while
    /// the plugin plans a project ([`crate::Plugin::plan`]). It is at most
    /// [`EVALUATION_AT_MOST`]; the host fails a build whose evaluation
    /// leaves more before it asks.
    pub fn evaluation(&self, evaluation: &Evaluation) -> Result<Vec<u8>, Error> {
        let size = evaluation.size.min(EVALUATION_AT_MOST);
        let mut whole = Vec::with_capacity(usize::try_from(size).unwrap_or(0));
        while (whole.len() as u64) < size {
            let run =
                self.evaluation_run(evaluation, whole.len() as u64, EVALUATION_RUN_AT_MOST)?;
            if run.is_empty() {
                break;
            }
            whole.extend_from_slice(&run);
        }
        if (whole.len() as u64) != evaluation.size {
            return Err(Error::new(
                crate::Code::Internal,
                "evaluation-cut",
                format!(
                    "the evaluation {} of {:?} left {} bytes, and {} were read",
                    evaluation.action,
                    evaluation.root,
                    evaluation.size,
                    whole.len()
                ),
            ));
        }
        Ok(whole)
    }

    /// The one absolute root every action of the grid runs at, as the
    /// host says it (`Context.root`): what an evaluation's tool names
    /// paths beneath, which a plan says relative to the repository.
    pub fn root(&self) -> &str {
        &self.context.root
    }

    /// Returns the version the repository pins for a tool.
    pub fn tool_version(&self, tool: &str) -> Option<&str> {
        self.context.tools.get(tool).map(String::as_str)
    }

    /// Returns the version the repository pins for a tool its actions
    /// run, or refuses, about the file named, as every plugin refuses a
    /// repository that pins none (`unpinned-tool`).
    pub fn pinned(&self, tool: &str, path: &str) -> Result<&str, Error> {
        self.tool_version(tool).ok_or_else(|| {
            Error::invalid(
                "unpinned-tool",
                path,
                format!("the repository pins no {tool}, which this project's actions run"),
                format!("Pin {tool} in mise.toml."),
            )
        })
    }

    /// Returns the directories beneath a project's root that hold a
    /// project of their own, each by its manifest's name ("go.mod",
    /// "Cargo.toml"), relative to the root and sorted; the root's own is
    /// not one. What the patterns `also_excluded` exclude, and every
    /// fixture ([`NOT_FIXTURES`]), is not looked at.
    pub fn nested(
        &self,
        root: &str,
        manifest: &str,
        also_excluded: &[&str],
    ) -> Result<Vec<String>, Error> {
        let anywhere = format!("**/{}", literal(manifest));
        let patterns: Vec<&str> = [anywhere.as_str()]
            .into_iter()
            .chain(also_excluded.iter().copied())
            .chain([NOT_FIXTURES])
            .collect();
        let mut nested: Vec<String> = self
            .glob(root, &patterns)?
            .iter()
            .filter_map(|file| beneath(root, file)?.strip_suffix(&format!("/{manifest}")))
            .map(String::from)
            .collect();
        nested.sort();
        Ok(nested)
    }
}

/// The pattern that leaves every fixture out: a `testdata` directory
/// holds fixtures, to every plugin, and what is in one is no project.
/// The SDK adds it to every plugin's interests; a plugin writes it where
/// it selects files of its own, in an input set or a glob.
pub const NOT_FIXTURES: &str = "!**/testdata/**";

/// Joins a repository-relative directory and a relative file name.
/// This preserves the names supplied by the caller; the host confines access.
#[must_use]
pub fn join(dir: &str, file: &str) -> String {
    if dir.is_empty() {
        file.into()
    } else {
        format!("{dir}/{file}")
    }
}

/// Returns a path relative to a directory it is beneath, or none where
/// it is not beneath it, or is it: the inverse of [`join`]. Beneath the
/// root, the empty directory, is every path but the empty one.
///
/// ```
/// use frontseat_plugin::repository::beneath;
/// assert_eq!(beneath("app", "app/src/main.rs"), Some("src/main.rs"));
/// assert_eq!(beneath("", "go.mod"), Some("go.mod"));
/// assert_eq!(beneath("app", "application/go.mod"), None);
/// ```
#[must_use]
pub fn beneath<'a>(directory: &str, path: &'a str) -> Option<&'a str> {
    if directory.is_empty() {
        return (!path.is_empty()).then_some(path);
    }
    path.strip_prefix(directory)?
        .strip_prefix('/')
        .filter(|rest| !rest.is_empty())
}

/// Returns a path written relative to a directory of the repository as
/// the repository's own, its "." and ".." parts resolved, or none where
/// it is absolute or leaves the repository.
///
/// ```
/// use frontseat_plugin::repository::resolve;
/// assert_eq!(resolve("api", "../lib/./gen").as_deref(), Some("lib/gen"));
/// assert_eq!(resolve("api", "../../gen"), None);
/// ```
#[must_use]
pub fn resolve(directory: &str, relative: &str) -> Option<String> {
    if relative.starts_with('/') {
        return None;
    }
    let mut parts: Vec<&str> = Vec::new();
    for part in directory.split('/').chain(relative.split('/')) {
        match part {
            "" | "." => {}
            ".." => {
                parts.pop()?;
            }
            name => parts.push(name),
        }
    }
    Some(parts.join("/"))
}

/// Whether a path names a file beneath where it is relative to, written
/// plainly: not empty, not absolute, and with no empty or ".." part.
/// What a tool prints is named so before it is a finding of a file.
#[must_use]
pub fn plain(path: &str) -> bool {
    !path.is_empty()
        && !path.starts_with('/')
        && path.split('/').all(|part| part != ".." && !part.is_empty())
}

/// Returns a name as a pattern that matches it and nothing else: what a
/// name read from the disk is written as where a pattern is called for.
/// A name is never a pattern; one that holds what a pattern reads, a
/// `[` or a `*`, is written so that it is read as the name.
#[must_use]
pub fn literal(name: &str) -> String {
    let mut out = String::with_capacity(name.len());
    for (i, c) in name.chars().enumerate() {
        // A pattern that begins with "!" excludes what it matches: a
        // name that begins so is written to be read as the name.
        if matches!(c, '*' | '?' | '[' | ']' | '{' | '}' | '\\') || (i == 0 && c == '!') {
            out.push('\\');
        }
        out.push(c);
    }
    out
}

#[cfg(test)]
mod literal_tests {
    use super::{beneath, literal, plain, resolve};

    #[test]
    fn a_path_is_read_relative_to_a_directory_as_the_repository_names_it() {
        assert_eq!(beneath("proto", "proto/gen/go"), Some("gen/go"));
        assert_eq!(beneath("", "gen/go"), Some("gen/go"));
        for apart in ["proto", "protos/gen", "lib/proto/gen", ""] {
            assert_eq!(beneath("proto", apart), None, "{apart}");
        }
        assert_eq!(resolve("", "a/./b/../c").as_deref(), Some("a/c"));
        assert_eq!(
            resolve("proto/api", "../../lib/gen").as_deref(),
            Some("lib/gen")
        );
        assert_eq!(resolve("api", "..").as_deref(), Some(""));
        for outside in ["../../gen", "/abs"] {
            assert_eq!(resolve("api", outside), None, "{outside}");
        }
        assert!(plain("a/b.go") && plain("a.go"));
        for not in ["", "/a.go", "../a.go", "x/../y.go", "x//y.go", "x/"] {
            assert!(!plain(not), "{not}");
        }
    }

    #[test]
    fn a_name_is_written_as_itself_in_a_pattern() {
        assert_eq!(literal("pkg[1]/a*b"), "pkg\\[1\\]/a\\*b");
        assert_eq!(literal("plain/name.go"), "plain/name.go");
        assert_eq!(literal("{x,y}?\\z"), "\\{x,y\\}\\?\\\\z");
        assert_eq!(literal("!x"), "\\!x");
        assert_eq!(literal("a!b"), "a!b");
    }
}
