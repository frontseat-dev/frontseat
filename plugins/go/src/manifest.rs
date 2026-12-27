use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{join, resolve, NOT_FIXTURES};

/// What a go.mod says that this plugin acts on: the module's path and
/// what it requires. The rest it either knows to leave to the go
/// command, which reads the same file when it builds, or refuses.
#[derive(Debug)]
pub(super) struct Module {
    pub(super) path: String,
    /// The line of its module directive.
    pub(super) line: i32,
    /// The go version its go directive says, where it says one.
    pub(super) go: String,
    /// The modules it requires, each with the version its line says and
    /// the line that says so. Under the go command's pruned module graph
    /// (go 1.17 and after) a go.mod requires each module it builds with
    /// at the version that is selected, `// indirect` ones too, and its
    /// go.sum locks it there.
    pub(super) requires: Vec<Required>,
    /// What it replaces by a directory: the module, the directory as the
    /// line writes it, and the line.
    pub(super) replacements: Vec<(String, String, i32)>,
}

/// A module a go.mod requires.
#[derive(Debug, PartialEq, Eq)]
pub(super) struct Required {
    pub(super) path: String,
    /// The version it is required at, as the go command writes one:
    /// v1.2.3.
    pub(super) version: String,
    pub(super) line: i32,
}

/// The directives the go command acts on by itself when it builds, and
/// that change nothing of what a module is handed or what is fetched
/// for it.
const LEFT_TO_GO: &[&str] = &[
    "go",
    "toolchain",
    "godebug",
    "exclude",
    "retract",
    "tool",
    "ignore",
];

/// One directive of a go.mod or a go.work, as the go command's files
/// write them: one to a line, or several of one kind between brackets,
/// with comments after two slashes. `text` is its line without them.
pub(super) struct Directive<'a> {
    pub(super) line: i32,
    pub(super) directive: String,
    pub(super) fields: Vec<&'a str>,
    pub(super) text: &'a str,
}

/// The directives of a go.mod or a go.work, in order.
pub(super) fn directives(raw: &str) -> Vec<Directive<'_>> {
    let mut found = Vec::new();
    let mut block: Option<String> = None;
    for (index, line) in raw.lines().enumerate() {
        let number = i32::try_from(index + 1).unwrap_or(i32::MAX);
        let text = line.split("//").next().unwrap_or("");
        let fields: Vec<&str> = text.split_whitespace().collect();
        let (directive, rest) = match (&block, fields.as_slice()) {
            (_, []) => continue,
            (Some(_), [")"]) => {
                block = None;
                continue;
            }
            (Some(directive), rest) => (directive.clone(), rest.to_vec()),
            (None, [directive, "("]) => {
                block = Some(directive.to_string());
                continue;
            }
            (None, [directive, rest @ ..]) => (directive.to_string(), rest.to_vec()),
        };
        found.push(Directive {
            line: number,
            directive,
            fields: rest,
            text,
        });
    }
    found
}

impl Module {
    /// Reads a go.mod: directives one to a line, or several of one kind
    /// between brackets, with comments after two slashes.
    ///
    /// Unversioned filesystem replacements are verified against discovery
    /// before the module is admitted. Other replacements remain unsupported.
    pub(super) fn parse(file: &str, raw: &str) -> Result<Module, Error> {
        let mut module = Module {
            path: String::new(),
            line: 0,
            go: String::new(),
            requires: Vec::new(),
            replacements: Vec::new(),
        };
        for Directive {
            line: number,
            directive,
            fields: rest,
            text,
        } in directives(raw)
        {
            let rest = rest.as_slice();
            match (directive.as_str(), rest) {
                ("go", [version]) => module.go = (*version).to_string(),
                ("module", [path]) => {
                    module.path = unquoted(path);
                    module.line = number;
                }
                ("require", [path, version, ..]) => module.requires.push(Required {
                    path: unquoted(path),
                    version: unquoted(version),
                    line: number,
                }),
                ("replace", [name, "=>", target])
                    if local_module_path(name)
                        && (*target == "."
                            || *target == ".."
                            || target.starts_with("./")
                            || target.starts_with("../"))
                        && !target.contains(['\\', '"', '`']) =>
                {
                    if module.replaces(name) {
                        return Err(replacement_error(
                            file,
                            number,
                            format!("multiple replacements for {name}"),
                        ));
                    }
                    module
                        .replacements
                        .push(((*name).into(), (*target).into(), number));
                }
                ("replace", _) => {
                    return Err(Error::not_served("directive", "only an unversioned replacement by a relative directory in this repository is supported")
                        .at_line(file, number)
                        .help("Name the module and its relative directory."));
                }
                (known, _) if LEFT_TO_GO.contains(&known) => {}
                _ => {
                    return Err(Error::not_served("directive", format!("the go.mod holds a line this plugin does not read: {}", text.trim()))
                        .at_line(file, number)
                        .help("A go.mod holds module, go, toolchain, godebug, require, exclude, retract, tool and ignore."));
                }
            }
        }
        if module.path.is_empty() {
            return Err(Error::invalid(
                "invalid-manifest",
                file,
                "the go.mod names no module",
                "Add a module directive, e.g. `module example.com/hello`.",
            ));
        }
        Ok(module)
    }

    pub(super) fn read(
        repo: &Repository,
        root: &str,
        file: &str,
        raw: &str,
    ) -> Result<Self, Error> {
        let module = Self::parse(file, raw)?;
        if module.replacements.is_empty() {
            return Ok(module);
        }
        // A readable file can also be ignored, or be a fixture. Only a manifest
        // in Go's discovery set establishes a provider in this repository.
        let manifests = repo.glob("", &["**/go.mod", NOT_FIXTURES])?;
        // A replacement the repository's go.work replaces again is the
        // go.work's, and the go command passes by the module's.
        let overridden = crate::work::of(repo, root)?
            .map(|w| w.replaced)
            .unwrap_or_default();
        for (name, relative, line) in &module.replacements {
            if overridden.contains(name) {
                continue;
            }
            let refuse = |why: &str| {
                replacement_error(
                    file,
                    *line,
                    format!("replacement of {name} by {relative}: {why}"),
                )
            };
            let directory = resolve(root, relative)
                .ok_or_else(|| refuse("the directory is outside the repository"))?;
            let target = join(&directory, "go.mod");
            if file == target || !manifests.contains(&target) {
                return Err(refuse(
                    "the directory must hold another discovered Go module",
                ));
            }
            let source = repo
                .text(&target)?
                .ok_or_else(|| refuse("the target go.mod is missing"))?;
            if Self::parse(&target, &source)?.path != *name {
                return Err(refuse("the target go.mod declares a different module"));
            }
        }
        Ok(module)
    }

    /// Where its listings are to be given the whole repository: a module
    /// of a go before graphs were pruned (1.17) that replaces another by
    /// a directory, whose go command reads the go.mod of each module of
    /// its graph, there, before it lists anything. Its root, where so.
    pub(super) fn unpruned_replacing<'a>(&self, root: &'a str) -> Option<&'a str> {
        let numbers = crate::graph::numbers(&self.go);
        (!self.replacements.is_empty() && numbers.as_slice() < [1, 17].as_slice()).then_some(root)
    }

    /// Whether it replaces a module by a directory.
    pub(super) fn replaces(&self, path: &str) -> bool {
        self.replacements.iter().any(|(name, _, _)| name == path)
    }
}

fn replacement_error(file: &str, line: i32, why: String) -> Error {
    Error::invalid(
        "invalid-local-replacement",
        file,
        why,
        "Point the replacement at the named module’s go.mod inside this repository.",
    )
    .at_line(file, line)
}

/// A path as a go.mod writes one: bare, or as a Go string where it holds
/// what a bare one may not.
pub(super) fn unquoted(path: &str) -> String {
    path.trim_matches(|quote| quote == '"' || quote == '`')
        .to_string()
}

/// What a go.sum locks: each module at each version, with the lines of
/// the go.sum that say so, in the order the go.sum first names each.
/// Go needs older metadata too when it selects versions, even without
/// their archives: an entry may lock a module's go.mod alone.
#[derive(Default)]
pub(super) struct Locked {
    pub(super) entries: Vec<Entry>,
}

/// One module at one version, as a go.sum locks it.
pub(super) struct Entry {
    /// The module and version, as the go command is asked for it:
    /// example.com/dep@v1.2.3.
    pub(super) module: String,
    /// The module's path alone: example.com/dep.
    pub(super) path: String,
    /// The version alone: v1.2.3.
    pub(super) version: String,
    /// Whether the go.sum locks the module's archive, and not its go.mod
    /// alone.
    pub(super) archive: bool,
    /// Whether its go.mod is fetched: where the go.sum locks the go.mod
    /// too, or the module is built in a workspace (`crate::work::locked`).
    /// Built alone, the go command refuses a module whose go.mod the
    /// go.sum does not lock before it reads that go.mod (Go 1.27.3,
    /// `src/cmd/go/internal/modload/modfile.go`, `goModSummary`,
    /// `mustHaveSums`), so nothing of it is fetched for it; in a workspace
    /// it reads the go.mod from the cache, as a checkout's fetches it.
    pub(super) go_mod: bool,
    /// The go.sum's lines of it, in the order the go command writes them
    /// and each once, ending in a newline: all the go command is told of
    /// it when it fetches it. Two go.sums that lock it alike give it alike.
    pub(super) lines: String,
}

/// Reads the go.sum of the module at a root, or says it locks nothing
/// where there is none.
pub(super) fn locked(repo: &Repository, root: &str, module: &Module) -> Result<Locked, Error> {
    let file = join(root, "go.sum");
    match repo.text(&file)? {
        Some(raw) => {
            let mut locked = Locked::parse(&file, &raw)?;
            locked.entries.retain(|entry| !module.replaces(&entry.path));
            Ok(locked)
        }
        None => Ok(Locked::default()),
    }
}

impl Locked {
    pub(super) fn parse(file: &str, raw: &str) -> Result<Locked, Error> {
        let mut sums = Sums::default();
        sums.read(file, raw)?;
        Ok(sums.finish())
    }
}

/// Index each module version once across the sum files of one read.
/// Keep first-seen order in the result and discard the index after parsing.
#[derive(Default)]
pub(super) struct Sums {
    locked: Locked,
    at: std::collections::BTreeMap<String, (usize, std::collections::BTreeSet<String>)>,
}

impl Sums {
    pub(super) fn read(&mut self, file: &str, raw: &str) -> Result<(), Error> {
        let refused = |number: i32, line: &str, what: &str| {
            Error::invalid(
                "invalid-manifest",
                file,
                format!("the go.sum holds a line that {what}: {}", line.trim()),
                "Write the go.sum as the go command does: `go mod tidy`.",
            )
            .at_line(file, number)
        };
        let Self { locked, at } = self;
        for (number, line) in (1..).zip(raw.lines()) {
            let fields: Vec<_> = line.split_whitespace().collect();
            // A line is a module, a version and a hash, as the go command
            // writes it and refuses it otherwise; one that is not would be
            // fetched as a module that is no module.
            if fields.is_empty() {
                continue;
            }
            let [module, version, _checksum] = fields.as_slice() else {
                return Err(refused(
                    number,
                    line,
                    "is not a module, a version and a hash",
                ));
            };
            let (version, archive) = match version.strip_suffix("/go.mod") {
                Some(version) => (version, false),
                None => (*version, true),
            };
            // What is fetched is named on the go command's command line: a
            // path or a version it would not write in a go.sum is refused
            // here, where the line is, and never asked of the network.
            if !module_path(module) {
                return Err(refused(number, line, "names no module path"));
            }
            if !canonical(version) {
                return Err(refused(
                    number,
                    line,
                    "names no version, as the go command writes one",
                ));
            }
            if !of_major(version, path_major(module).unwrap_or("")) {
                return Err(refused(
                    number,
                    line,
                    "names a version its module path does not allow",
                ));
            }
            let both = format!("{module}@{version}");
            let (i, lines) = at.entry(both.clone()).or_insert_with(|| {
                locked.entries.push(Entry {
                    module: both,
                    path: module.to_string(),
                    version: version.to_string(),
                    archive: false,
                    go_mod: false,
                    lines: String::new(),
                });
                (locked.entries.len() - 1, Default::default())
            });
            let entry = &mut locked.entries[*i];
            entry.archive |= archive;
            entry.go_mod |= !archive;
            lines.insert(fields.join(" "));
        }
        Ok(())
    }

    pub(super) fn finish(mut self) -> Locked {
        // In the order the go command writes them, each once.
        for (i, lines) in self.at.into_values() {
            let entry = &mut self.locked.entries[i];
            for line in lines {
                entry.lines.push_str(&line);
                entry.lines.push('\n');
            }
        }
        self.locked
    }
}

/// Whether a module path is one the go command takes, as
/// golang.org/x/mod/module.CheckPath has it (v0.42.0): elements of ASCII
/// letters, digits and "-._~", none empty, all dots, or beginning or
/// ending with a dot, none a name Windows reserves or ending in a tilde
/// and digits; the first a host name, lower-case, with a dot, not
/// beginning with a dash; and a major-version suffix, if any, that is
/// one (path_major).
fn module_path(path: &str) -> bool {
    let first = path.split('/').next().unwrap_or("");
    if !first.contains('.') || first.starts_with('-') {
        return false;
    }
    first
        .bytes()
        .all(|b| b.is_ascii_lowercase() || b.is_ascii_digit() || b == b'-' || b == b'.')
        && local_module_path(path)
        && path_major(path).is_some()
}

// A local module may have a first element such as "utils".
fn local_module_path(path: &str) -> bool {
    for element in path.split('/') {
        if element.is_empty()
            || element.starts_with('.')
            || element.ends_with('.')
            || !element
                .bytes()
                .all(|b| b.is_ascii_alphanumeric() || b"-._~".contains(&b))
        {
            return false;
        }
        let short = element.split('.').next().unwrap_or("");
        if RESERVED.iter().any(|name| name.eq_ignore_ascii_case(short)) {
            return false;
        }
        if let Some(tilde) = short.rfind('~') {
            let suffix = &short[tilde + 1..];
            if !suffix.is_empty() && suffix.bytes().all(|b| b.is_ascii_digit()) {
                return false;
            }
        }
    }
    true
}

/// The names Windows reserves, which no element of a module path is.
const RESERVED: &[&str] = &[
    "CON", "PRN", "AUX", "NUL", "COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8",
    "COM9", "LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9",
];

/// The major-version suffix of a module path, as
/// golang.org/x/mod/module.SplitPathVersion has it: "/v2" and above, or
/// gopkg.in's ".v0" and up, which every gopkg.in path has; "" where there
/// is none; and None where the path ends in one that is no major version,
/// such as "/v1" or "/v02".
fn path_major(path: &str) -> Option<&str> {
    let bytes = path.as_bytes();
    if path.starts_with("gopkg.in/") {
        let end = path.strip_suffix("-unstable").map_or(path.len(), str::len);
        let mut i = end;
        while i > 0 && bytes[i - 1].is_ascii_digit() {
            i -= 1;
        }
        if i <= 1 || bytes[i - 1] != b'v' || bytes[i - 2] != b'.' {
            return None;
        }
        // As x/mod has it: the suffix with "-unstable", none but ".v0"
        // beginning with a 0.
        let major = &path[i - 2..];
        if major.len() <= 2 || (major.as_bytes()[2] == b'0' && major != ".v0") {
            return None;
        }
        return Some(major);
    }
    let mut i = bytes.len();
    let mut dot = false;
    while i > 0 && (bytes[i - 1].is_ascii_digit() || bytes[i - 1] == b'.') {
        dot |= bytes[i - 1] == b'.';
        i -= 1;
    }
    if i <= 1 || i == bytes.len() || bytes[i - 1] != b'v' || bytes[i - 2] != b'/' {
        return Some("");
    }
    let major = &path[i - 2..];
    if dot || major.len() <= 2 || major.as_bytes()[2] == b'0' || major == "/v1" {
        return None;
    }
    Some(major)
}

/// Whether a canonical version is one a module path allows, as
/// golang.org/x/mod/module.CheckPathMajor has it: v0 or v1, or
/// "+incompatible", where the path has no major-version suffix; that
/// major version where it has one; and, for gopkg.in's ".v1", the
/// v0.0.0 pseudo-versions an old bug wrote.
fn of_major(version: &str, major: &str) -> bool {
    let major = if major.starts_with(".v") {
        major.strip_suffix("-unstable").unwrap_or(major)
    } else {
        major
    };
    if version.starts_with("v0.0.0-") && major == ".v1" {
        return true;
    }
    let of = version.split(['.', '-', '+']).next().unwrap_or("");
    match major {
        "" => of == "v0" || of == "v1" || version.ends_with("+incompatible"),
        _ => of == &major[1..],
    }
}

/// Whether a version is canonical semantic versioning, as
/// golang.org/x/mod/semver.Canonical writes it: v, three numbers with no
/// leading zero, an optional pre-release of dot-separated identifiers,
/// and no build metadata but "+incompatible".
fn canonical(version: &str) -> bool {
    let Some(rest) = version.strip_prefix('v') else {
        return false;
    };
    let rest = rest.strip_suffix("+incompatible").unwrap_or(rest);
    let (core, pre) = rest.split_once('-').unwrap_or((rest, ""));
    if core.split('.').count() != 3 || !core.split('.').all(number) {
        return false;
    }
    if rest.contains('-') {
        for id in pre.split('.') {
            let digits = id.bytes().all(|b| b.is_ascii_digit());
            if id.is_empty()
                || !id.bytes().all(|b| b.is_ascii_alphanumeric() || b == b'-')
                || (digits && !number(id))
            {
                return false;
            }
        }
    }
    true
}

/// Whether a number is written as semantic versioning writes one: digits,
/// with no leading zero.
fn number(n: &str) -> bool {
    !n.is_empty() && n.bytes().all(|b| b.is_ascii_digit()) && (n == "0" || !n.starts_with('0'))
}

#[cfg(test)]
mod tests {
    use super::{Locked, Module, Required};
    use frontseat_plugin::Code;

    #[test]
    fn workspace_sums_share_one_index_and_keep_file_local_errors() {
        let mut sums = super::Sums::default();
        sums.read("go.work.sum", "z.com/x v1.0.0/go.mod h1:B=\n")
            .unwrap();
        sums.read("a/go.sum", "a.com/y v1.0.0 h1:Y=\nz.com/x v1.0.0 h1:A=\n")
            .unwrap();
        sums.read("b/go.sum", "z.com/x v1.0.0 h1:A=\nz.com/x v1.1.0 h1:C=\n")
            .unwrap();
        assert_eq!(sums.at.len(), 3);
        assert_eq!(sums.at["z.com/x@v1.0.0"].1.len(), 2);
        let entries = sums.finish().entries;
        assert_eq!(
            entries
                .iter()
                .map(|e| e.module.as_str())
                .collect::<Vec<_>>(),
            ["z.com/x@v1.0.0", "a.com/y@v1.0.0", "z.com/x@v1.1.0"]
        );
        assert!(entries[0].archive && entries[0].go_mod);
        assert_eq!(
            entries[0].lines,
            "z.com/x v1.0.0 h1:A=\nz.com/x v1.0.0/go.mod h1:B=\n"
        );

        let mut sums = super::Sums::default();
        sums.read("go.work.sum", &entries[0].lines).unwrap();
        let err = sums.read("b/go.sum", "\nbad line").unwrap_err();
        assert_eq!((err.path.as_str(), err.line), ("b/go.sum", 2));
    }

    #[test]
    fn a_go_sum_locks_each_module_at_each_version_with_its_own_lines() {
        let locked = Locked::parse("m/go.sum", "a.com/x v1.0.0 h1:A=\nb.com/y/v2 v2.0.0/go.mod h1:B=\n\na.com/x v1.0.0/go.mod h1:C=\na.com/x v1.1.0/go.mod h1:D=\n").unwrap();
        let got: Vec<_> = locked
            .entries
            .iter()
            .map(|e| (e.module.as_str(), e.archive, e.lines.as_str()))
            .collect();
        assert_eq!(
            got,
            [
                (
                    "a.com/x@v1.0.0",
                    true,
                    "a.com/x v1.0.0 h1:A=\na.com/x v1.0.0/go.mod h1:C=\n"
                ),
                (
                    "b.com/y/v2@v2.0.0",
                    false,
                    "b.com/y/v2 v2.0.0/go.mod h1:B=\n"
                ),
                ("a.com/x@v1.1.0", false, "a.com/x v1.1.0/go.mod h1:D=\n"),
            ]
        );
    }
    #[test]
    fn a_go_sum_line_that_is_not_a_module_a_version_and_a_hash_is_refused_where_it_is() {
        for (raw, line) in [
            ("a.com/x v1.0.0 h1:A=\nnot a line here\n", 2),
            ("a.com/x v1.0.0\n", 1),
            ("-x v1.0.0 h1:A=\n", 1),
            ("a.com/x latest h1:A=\n", 1),
            ("a.com/x v1.0.0/go.mod/go.mod h1:A=\n", 1),
            ("a.com/x v1.0 h1:A=\n", 1),
            ("a.com/x v01.0.0 h1:A=\n", 1),
            ("a.com/x v1.0.0+meta h1:A=\n", 1),
            ("a.com/x v1.0.0-01 h1:A=\n", 1),
            ("A.com/x v1.0.0 h1:A=\n", 1),
            ("ab/x v1.0.0 h1:A=\n", 1),
            ("a.com//x v1.0.0 h1:A=\n", 1),
            ("a.com/x/ v1.0.0 h1:A=\n", 1),
            ("a.com/../x v1.0.0 h1:A=\n", 1),
            ("a.com/x@y v1.0.0 h1:A=\n", 1),
            ("a.com/x v1.0.0 h1:A=\na.com/y v1.0.0@latest h1:B=\n", 2),
            ("a.com/x/v1 v1.0.0 h1:A=\n", 1),
            ("a.com/x/v02 v2.0.0 h1:A=\n", 1),
            ("a.com/x/v2.1 v2.0.0 h1:A=\n", 1),
            ("a.com/con v1.0.0 h1:A=\n", 1),
            ("a.com/Lpt1.go v1.0.0 h1:A=\n", 1),
            ("a.com/FOO~1 v1.0.0 h1:A=\n", 1),
            ("a.com/x/... v1.0.0 h1:A=\n", 1),
            ("a.com/x/v2 v1.0.0 h1:A=\n", 1),
            ("a.com/x v2.0.0 h1:A=\n", 1),
            ("gopkg.in/yaml v1.0.0 h1:A=\n", 1),
            ("gopkg.in/yaml.v01 v1.0.0 h1:A=\n", 1),
            ("gopkg.in/yaml.v2 v3.0.0 h1:A=\n", 1),
            ("gopkg.in/x.v0-unstable v0.1.0 h1:A=\n", 1),
        ] {
            let refused = Locked::parse("m/go.sum", raw).err().expect(raw);
            assert_eq!(
                (refused.reason.as_str(), refused.path.as_str(), refused.line),
                ("invalid-manifest", "m/go.sum", line)
            );
        }
    }

    #[test]
    fn what_the_go_command_writes_in_a_go_sum_is_taken() {
        let locked = Locked::parse(
            "m/go.sum",
            concat!(
                "github.com/BurntSushi/toml v1.2.1 h1:A=\n",
                "gopkg.in/check.v1 v0.0.0-20161208181325-20d25e280405 h1:B=\n",
                "github.com/a/b v2.0.0+incompatible h1:C=\n",
                "go.opentelemetry.io/x_y~z v1.0.0-rc.1.0 h1:D=\n",
                "a.com/x/v2 v2.0.0 h1:E=\n",
                "a.com/x/v10 v10.1.0/go.mod h1:F=\n",
                "gopkg.in/yaml.v3 v3.0.1 h1:G=\n",
                "gopkg.in/yaml.v0 v0.1.0 h1:H=\n",
                "gopkg.in/mgo.v2-unstable v2.0.0 h1:I=\n",
                "a.com/console~x v1.0.0 h1:J=\n",
                "a.com/x/v1x v1.0.0 h1:K=\n",
            ),
        )
        .unwrap();
        assert_eq!(locked.entries.len(), 11);
    }

    #[test]
    fn two_go_sums_that_lock_a_module_alike_tell_its_fetch_alike() {
        let tidy = "a.com/x v1.0.0 h1:A=\na.com/x v1.0.0/go.mod h1:C=\n";
        let edited =
            "a.com/x v1.0.0/go.mod h1:C=\na.com/x v1.0.0 h1:A=\na.com/x  v1.0.0/go.mod h1:C=\n";
        let lines = |raw: &str| {
            Locked::parse("m/go.sum", raw).unwrap().entries[0]
                .lines
                .clone()
        };
        assert_eq!(
            lines(tidy),
            "a.com/x v1.0.0 h1:A=\na.com/x v1.0.0/go.mod h1:C=\n"
        );
        assert_eq!(lines(edited), lines(tidy));
        // The control: a different hash is not alike.
        let other = "a.com/x v1.0.0 h1:Z=\na.com/x v1.0.0/go.mod h1:C=\n";
        assert_ne!(lines(other), lines(tidy));
    }

    #[test]
    fn a_go_mod_says_what_the_module_is_and_what_it_requires() {
        let raw = "module \"example.com/hello\" // the module\n\ngo 1.27\ntoolchain go1.27.3\n\nrequire example.com/greet v0.0.0\n\nrequire (\n\tgithub.com/spf13/cobra v1.8.1\n\t\"github.com/spf13/pflag\" v1.0.5 // indirect\n)\n\nexclude (\n\texample.com/old v1.0.0\n)\n\nretract v0.1.0\n";
        let module = Module::parse("hello/go.mod", raw).unwrap();
        assert_eq!(module.path, "example.com/hello");
        let required = |path: &str, version: &str, line| Required {
            path: path.into(),
            version: version.into(),
            line,
        };
        // An indirect requirement is one as any other: the version the
        // module is built with.
        assert_eq!(
            module.requires,
            [
                required("example.com/greet", "v0.0.0", 6),
                required("github.com/spf13/cobra", "v1.8.1", 9),
                required("github.com/spf13/pflag", "v1.0.5", 10),
            ]
        );
    }

    #[test]
    fn a_replacement_is_refused_where_it_is_written() {
        for (raw, line) in [
            ("module example.com/hello\n\nrequire example.com/greet v0.0.0\n\nreplace example.com/greet v0.0.0 => ../greet\n", 5),
            ("module example.com/hello\n\nreplace (\n\texample.com/greet v0.0.0 => example.com/fork v1.0.0\n)\n", 4),
        ] {
            let refused = Module::parse("hello/go.mod", raw).unwrap_err();
            assert_eq!((refused.code, refused.reason.as_str(), refused.path.as_str(), refused.line), (Code::Unimplemented, "directive-not-served", "hello/go.mod", line));
        }
    }

    #[test]
    fn a_line_nobody_knows_is_refused_and_not_read_past() {
        let refused = Module::parse(
            "go.mod",
            "module example.com/hello\n\nvendor example.com/greet\n",
        )
        .unwrap_err();
        assert_eq!(
            (refused.code, refused.reason.as_str(), refused.line),
            (Code::Unimplemented, "directive-not-served", 3)
        );
        assert!(refused.message.contains("vendor example.com/greet"));
    }
}
