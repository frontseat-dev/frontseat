//! What pytest collects of a uv workspace where the whole workspace is
//! run from its root: the configuration file it takes there, the names of
//! a test module, where it looks and what it leaves out. All of it is read
//! as pytest reads it, without running Python. What only Python could
//! say (a plugin that is not known to leave collection alone, a conftest's
//! hook, an option or a value this does not read) makes it unreadable, and
//! the workspace is then tested as one run (`None`), so that no test is
//! dropped.

use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{beneath, join, literal, resolve, NOT_FIXTURES};
use frontseat_plugin::toml::{Table, Value};
use std::collections::BTreeMap;

/// The files pytest takes its configuration from whatever they hold, in
/// the order it looks for them in a directory.
const OWN: [&str; 4] = ["pytest.toml", ".pytest.toml", "pytest.ini", ".pytest.ini"];

/// The files after `pyproject.toml` that pytest takes its configuration
/// from only where they hold a section of it: `[pytest]` and
/// `[tool:pytest]`.
const SHARED: [&str; 2] = ["tox.ini", "setup.cfg"];

/// What names a test module where nothing configures otherwise
/// (`python_files`).
const MODULES: [&str; 2] = ["test_*.py", "*_test.py"];

/// What names a text file of doctests pytest collects whatever is
/// configured (`--doctest-glob`'s default).
const DOCTESTS: &str = "test*.txt";

/// The directories pytest does not look into where nothing configures
/// otherwise (`norecursedirs`).
const NORECURSE: [&str; 9] = [
    "*.egg",
    ".*",
    "_darcs",
    "build",
    "CVS",
    "dist",
    "node_modules",
    "venv",
    "{arch}",
];

/// What a conftest says that changes what pytest collects, or loads a
/// plugin that may: a hook of collection, the lists it leaves out, a
/// plugin named, an option it adds to the command line.
const HOOKS: [&str; 7] = [
    "pytest_ignore_collect",
    "collect_ignore",
    "pytest_collect",
    "pytest_pycollect",
    "pytest_plugins",
    "pytest_load_initial_conftests",
    "pytest_cmdline",
];

/// The plugins of pytest known to leave alone which files it collects.
/// Any other the workspace locks (`pytest-*`) may collect others, as
/// pytest-mypy or pytest-ruff collects every module.
const QUIET: [&str; 19] = [
    "pytest-asyncio",
    "pytest-benchmark",
    "pytest-cov",
    "pytest-env",
    "pytest-forked",
    "pytest-html",
    "pytest-httpx",
    "pytest-instafail",
    "pytest-metadata",
    "pytest-mock",
    "pytest-order",
    "pytest-randomly",
    "pytest-repeat",
    "pytest-rerunfailures",
    "pytest-socket",
    "pytest-subtests",
    "pytest-sugar",
    "pytest-timeout",
    "pytest-xdist",
];

/// Plugins of pytest named otherwise that collect files of their own.
const COLLECTING: [&str; 2] = ["nbval", "xdoctest"];

/// The options of pytest that take their value as the next argument and
/// change nothing of what is collected from which files.
const VALUED: [&str; 26] = [
    "-k",
    "-m",
    "-W",
    "-r",
    "-n",
    "--tb",
    "--maxfail",
    "--durations",
    "--durations-min",
    "--capture",
    "--import-mode",
    "--junitxml",
    "--junit-xml",
    "--junit-prefix",
    "--color",
    "--basetemp",
    "--log-level",
    "--log-cli-level",
    "--log-format",
    "--log-date-format",
    "--log-file",
    "--deselect",
    "--cov",
    "--cov-report",
    "--timeout",
    "--dist",
];

/// The options of pytest that change where it is rooted, what it is
/// configured by, which plugins it loads or which files it collects: an
/// argument that begins with one of them makes the configuration
/// unreadable.
const UNREAD: [&str; 10] = [
    "-c",
    "--config-file",
    "--rootdir",
    "--confcutdir",
    "-o",
    "--override-ini",
    "--pyargs",
    "--doctest-modules",
    "--doctest-glob",
    "--ignore-glob",
];

/// Whether the workspace's lock holds a plugin of pytest that may collect
/// files pytest's own names do not.
pub(crate) fn collecting<'a>(mut packages: impl Iterator<Item = &'a str>) -> bool {
    packages.any(|name| {
        COLLECTING.contains(&name)
            || (name.starts_with("pytest-") || name.starts_with("pytest_"))
                && !QUIET.contains(&name)
    })
}

/// What pytest collects where the workspace at `root` is run whole from
/// it, as its configuration says.
pub(crate) struct Collection {
    /// The file pytest takes its configuration from, relative to the root.
    pub(crate) file: String,
    /// Each module of tests pytest's names select, relative to the root.
    pub(crate) modules: Vec<String>,
    /// Where pytest looks, relative to the root (`testpaths`), or none,
    /// where it looks in the whole root.
    pub(crate) testpaths: Option<Vec<String>>,
    norecurse: Vec<String>,
    ignored: Vec<String>,
}

/// A value of pytest's configuration: a text in an INI file or a TOML
/// string, a TOML list of strings, or anything else.
enum Setting {
    Text(String),
    List(Vec<String>),
    Other,
}

impl Setting {
    fn of(value: &Value) -> Self {
        match value {
            Value::String(text) => Self::Text(text.clone()),
            Value::Array(values) => values
                .iter()
                .map(|value| value.as_str().map(String::from))
                .collect::<Option<Vec<String>>>()
                .map_or(Self::Other, Self::List),
            _ => Self::Other,
        }
    }

    /// The arguments it is read as, pytest's `args`: a text split as a
    /// shell splits it, here only where it holds no quote or escape, which
    /// would be read otherwise; a list as it is.
    fn arguments(&self) -> Option<Vec<String>> {
        match self {
            Self::Text(text) if !text.contains(['"', '\'', '\\']) => {
                Some(text.split_whitespace().map(String::from).collect())
            }
            Self::List(values) => Some(values.clone()),
            _ => None,
        }
    }
}

type Settings = BTreeMap<String, Setting>;

fn settings_of(table: &Table) -> Settings {
    table
        .iter()
        .map(|(key, value)| (key.clone(), Setting::of(value)))
        .collect()
}

/// The configuration a pyproject.toml's `[tool.pytest]` gives pytest, read
/// as pytest reads it: its own keys natively, or `ini_options`; none where
/// it gives none, and an error (`Err`) where pytest would refuse it.
fn of_pyproject(pytest: Option<&Value>) -> Result<Option<Settings>, ()> {
    let Some(pytest) = pytest else {
        return Ok(None);
    };
    let table = pytest.as_table().ok_or(())?;
    let ini = table.get("ini_options");
    let native = table.keys().any(|key| key != "ini_options");
    match (ini, native) {
        (Some(_), true) => Err(()),
        (Some(ini), false) => ini.as_table().map(settings_of).map(Some).ok_or(()),
        (None, true) => Ok(Some(settings_of(table))),
        (None, false) => Ok(None),
    }
}

/// The section `wanted` of an INI file, as pytest reads one (iniconfig): a
/// section is `[name]`; a value `name = value` or `name: value`, which a
/// line that begins with white space continues; a line that begins with
/// `#` or `;` is a comment. None where it has no such section; an error
/// where pytest would refuse the file.
fn ini_section(text: &str, wanted: &str) -> Result<Option<BTreeMap<String, String>>, ()> {
    let mut sections: Vec<&str> = Vec::new();
    let mut found: Option<BTreeMap<String, String>> = None;
    // The section and name of the value a continuation continues.
    let mut last: Option<(usize, String)> = None;
    let mut names: Vec<String> = Vec::new();
    let mut values: BTreeMap<(usize, String), String> = BTreeMap::new();
    for line in text.lines() {
        let content = line.trim_start();
        if content.is_empty() || content.starts_with(['#', ';']) {
            continue;
        }
        let line = line.trim_end();
        let continued = if line.starts_with('[') {
            let header = line
                .split('#')
                .next()
                .unwrap_or("")
                .split(';')
                .next()
                .unwrap_or("")
                .trim_end();
            if let Some(name) = header.strip_suffix(']').map(|header| &header[1..]) {
                if name.is_empty() || sections.contains(&name) {
                    return Err(());
                }
                sections.push(name);
                names.clear();
                last = None;
                continue;
            }
            line.trim()
        } else if !line.starts_with(char::is_whitespace) {
            let (name, value) = match line.split_once('=') {
                Some((name, value)) if !name.contains(':') => (name, value),
                _ => line.split_once(':').ok_or(())?,
            };
            let section = sections.len().checked_sub(1).ok_or(())?;
            let name = name.trim().to_string();
            if names.contains(&name) {
                return Err(());
            }
            names.push(name.clone());
            values.insert((section, name.clone()), value.trim().to_string());
            last = Some((section, name));
            continue;
        } else {
            line.trim()
        };
        let key = last.as_ref().ok_or(())?;
        let value = values.get_mut(key).ok_or(())?;
        if value.is_empty() {
            continued.clone_into(value);
        } else {
            value.push('\n');
            value.push_str(continued);
        }
    }
    if let Some(index) = sections.iter().position(|name| *name == wanted) {
        found = Some(
            values
                .into_iter()
                .filter(|((section, _), _)| *section == index)
                .map(|((_, name), value)| (name, value))
                .collect(),
        );
    }
    Ok(found)
}

fn texts(section: BTreeMap<String, String>) -> Settings {
    section
        .into_iter()
        .map(|(key, value)| (key, Setting::Text(value)))
        .collect()
}

/// What pytest reads in a file found by its name in a directory: its
/// configuration, none where it holds none of pytest's, or an error where
/// pytest would refuse it or it could not be read as pytest reads it.
fn configuration(repo: &Repository, path: &str, name: &str) -> Result<Option<Settings>, ()> {
    match name {
        "pytest.toml" | ".pytest.toml" => {
            let table = repo.toml_table(path).map_err(|_| ())?.ok_or(())?;
            match table.get("pytest") {
                Some(Value::Table(pytest)) => Ok(Some(settings_of(pytest))),
                Some(_) => Err(()),
                None if table.values().any(|value| !value.is_table()) => Err(()),
                None => Ok(Some(Settings::new())),
            }
        }
        "pytest.ini" | ".pytest.ini" => {
            let text = repo.text(path).map_err(|_| ())?.ok_or(())?;
            Ok(Some(
                ini_section(&text, "pytest")?.map_or_else(Settings::new, texts),
            ))
        }
        "pyproject.toml" => {
            let table = repo.toml_table(path).map_err(|_| ())?.ok_or(())?;
            of_pyproject(
                table
                    .get("tool")
                    .and_then(Value::as_table)
                    .and_then(|tool| tool.get("pytest")),
            )
        }
        "tox.ini" => {
            let text = repo.text(path).map_err(|_| ())?.ok_or(())?;
            Ok(ini_section(&text, "pytest")?.map(texts))
        }
        _ => {
            let text = repo.text(path).map_err(|_| ())?.ok_or(())?;
            if ini_section(&text, "pytest")?.is_some() {
                return Err(());
            }
            Ok(ini_section(&text, "tool:pytest")?.map(texts))
        }
    }
}

/// The directories above `root` up to the repository's, nearest first.
fn above(root: &str) -> Vec<&str> {
    if root.is_empty() {
        return Vec::new();
    }
    let mut directories: Vec<&str> = root.match_indices('/').map(|(at, _)| &root[..at]).collect();
    directories.reverse();
    directories.push("");
    directories
}

/// Whether `name` matches `pattern` as Python's fnmatch matches a name:
/// `*` any text, `?` any one character, `[...]` one of a set, `[!...]`
/// one not of it.
fn fnmatch(pattern: &str, name: &str) -> bool {
    let pattern: Vec<char> = pattern.chars().collect();
    let name: Vec<char> = name.chars().collect();
    fn at(pattern: &[char], name: &[char]) -> bool {
        match pattern.first() {
            None => name.is_empty(),
            Some('*') => (0..=name.len()).any(|skip| at(&pattern[1..], &name[skip..])),
            Some('?') => !name.is_empty() && at(&pattern[1..], &name[1..]),
            Some('[') => {
                let negated = pattern.get(1) == Some(&'!');
                let start = if negated { 2 } else { 1 };
                // A `]` first in the set is one of it.
                let Some(end) = pattern
                    .iter()
                    .skip(start + 1)
                    .position(|c| *c == ']')
                    .map(|end| end + start + 1)
                else {
                    return name.first() == Some(&'[') && at(&pattern[1..], &name[1..]);
                };
                let Some(c) = name.first() else {
                    return false;
                };
                let set = &pattern[start..end];
                let mut within = false;
                let mut i = 0;
                while i < set.len() {
                    if i + 2 < set.len() && set[i + 1] == '-' {
                        within |= set[i] <= *c && *c <= set[i + 2];
                        i += 3;
                    } else {
                        within |= set[i] == *c;
                        i += 1;
                    }
                }
                within != negated && at(&pattern[end + 1..], &name[1..])
            }
            Some(c) => name.first() == Some(c) && at(&pattern[1..], &name[1..]),
        }
    }
    at(&pattern, &name)
}

/// Whether what is in `directories`, relative to the root, is anyone's:
/// a virtual environment, node_modules and a fixture (`testdata`) are no
/// one's.
fn anyones(directories: &str) -> bool {
    !directories
        .split('/')
        .any(|part| matches!(part, ".venv" | "node_modules" | "testdata"))
}

/// Whether the file at `path`, relative to the root, is a module of tests
/// by one of the names given or a text of doctests by pytest's, and
/// anyone's.
fn module(path: &str, names: &[&str]) -> bool {
    let (directories, name) = path.rsplit_once('/').unwrap_or(("", path));
    names
        .iter()
        .chain(&[DOCTESTS])
        .any(|pattern| fnmatch(pattern, name))
        && anyones(directories)
}

/// Whether a name of a module pytest's `python_files` gives can be
/// selected as pytest selects it: a name, which a pattern of a path, or
/// one a pattern of the repository reads otherwise, is not.
fn selectable(pattern: &str) -> bool {
    !pattern.is_empty() && !pattern.contains(['/', '{', '}', '\\'])
}

/// The paths pytest is told to leave out by its configuration's
/// `addopts`, relative to the root, or none where they say what is not
/// read here: an option that changes where pytest is rooted or what it
/// loads or collects, an option not known to take the next argument as
/// its value, or a path to collect.
fn ignored(addopts: Option<&Setting>) -> Option<Vec<String>> {
    let arguments = match addopts {
        Some(setting) => setting.arguments()?,
        None => Vec::new(),
    };
    let mut ignored = Vec::new();
    let mut arguments = arguments.iter();
    while let Some(argument) = arguments.next() {
        let path = if let Some(path) = argument.strip_prefix("--ignore=") {
            path
        } else if argument == "--ignore" {
            arguments.next()?
        } else if argument == "-p" {
            if !arguments.next()?.starts_with("no:") {
                return None;
            }
            continue;
        } else if let Some(plugin) = argument.strip_prefix("-p") {
            if !plugin.starts_with("no:") {
                return None;
            }
            continue;
        } else if UNREAD
            .iter()
            .any(|option| argument == option || argument.starts_with(&format!("{option}=")))
            || (argument.starts_with("-c") || argument.starts_with("-o"))
                && !argument.starts_with("--")
            || !argument.starts_with('-')
        {
            return None;
        } else {
            if VALUED.contains(&argument.as_str()) {
                arguments.next()?;
            }
            continue;
        };
        // A path outside the root leaves nothing of it out.
        if let Some(path) = resolve("", path) {
            ignored.push(path);
        }
    }
    Some(ignored)
}

impl Collection {
    /// What pytest collects of the workspace at `root`, whose
    /// `pyproject.toml` says `pytest` of its `[tool]`; none where what it
    /// collects is not read here.
    pub(crate) fn read(
        repo: &Repository,
        root: &str,
        pytest: Option<&Value>,
    ) -> Result<Option<Self>, Error> {
        let at = literal(root);
        let above = above(root);
        // One look finds every file pytest's configuration may be in, in
        // the root and above it, every conftest, and the modules pytest's
        // own names select, each told apart here by its name, as is a
        // fixture: a pattern of each would cost the host one of its own.
        let mut patterns: Vec<String> = ["**/*test*", "tox.ini", "setup.cfg"]
            .iter()
            .map(|name| join(&at, name))
            .collect();
        for directory in &above {
            for name in ["*.ini", "*.toml", "setup.cfg"] {
                patterns.push(join(&literal(directory), name));
            }
        }
        let patterns: Vec<&str> = patterns.iter().map(String::as_str).collect();
        let found = repo.glob("", &patterns)?;
        let has = |path: &str| found.iter().any(|file| file == path);

        // The root's configuration is the first of pytest's files there
        // that holds it; where none does, pytest looks above, and takes the
        // root's pyproject.toml, of none, only where nothing above holds
        // one either.
        let mut settings: Option<(String, Settings)> = None;
        for name in OWN.iter().chain(&["pyproject.toml"]).chain(&SHARED) {
            let read = if *name == "pyproject.toml" {
                of_pyproject(pytest)
            } else if has(&join(root, name)) {
                configuration(repo, &join(root, name), name)
            } else {
                continue;
            };
            match read {
                Err(()) => return Ok(None),
                Ok(Some(read)) => {
                    settings = Some(((*name).to_string(), read));
                    break;
                }
                Ok(None) => {}
            }
        }
        let (file, settings) = match settings {
            Some(settings) => settings,
            None => {
                for directory in &above {
                    for name in OWN.iter().chain(&["pyproject.toml"]).chain(&SHARED) {
                        let path = join(directory, name);
                        if has(&path) && !matches!(configuration(repo, &path, name), Ok(None)) {
                            return Ok(None);
                        }
                    }
                }
                ("pyproject.toml".to_string(), Settings::new())
            }
        };

        // A conftest that changes what is collected, or loads a plugin.
        for conftest in found.iter().filter(|file| {
            beneath(root, file).is_some_and(|inner| {
                let (directories, name) = inner.rsplit_once('/').unwrap_or(("", inner));
                name == "conftest.py" && anyones(directories)
            })
        }) {
            let Some(text) = repo.read(conftest)? else {
                continue;
            };
            if HOOKS.iter().any(|hook| {
                text.windows(hook.len())
                    .any(|window| window == hook.as_bytes())
            }) {
                return Ok(None);
            }
        }

        let Some(ignored) = ignored(settings.get("addopts")) else {
            return Ok(None);
        };
        let testpaths = match settings.get("testpaths") {
            None => None,
            Some(setting) => {
                let Some(paths) = setting.arguments() else {
                    return Ok(None);
                };
                let mut resolved = Vec::new();
                for path in &paths {
                    match resolve("", path) {
                        Some(path) if !path.contains(['*', '?', '[']) => resolved.push(path),
                        _ => return Ok(None),
                    }
                }
                (!resolved.is_empty()).then_some(resolved)
            }
        };
        let norecurse = match settings.get("norecursedirs") {
            None => NORECURSE.iter().map(|name| (*name).to_string()).collect(),
            Some(setting) => match setting.arguments() {
                Some(names) => names,
                None => return Ok(None),
            },
        };
        let modules = match settings.get("python_files") {
            None => found
                .iter()
                .filter_map(|file| beneath(root, file))
                .filter(|inner| module(inner, &MODULES))
                .map(String::from)
                .collect(),
            Some(setting) => {
                let Some(names) = setting.arguments() else {
                    return Ok(None);
                };
                if !names.iter().all(|name| selectable(name)) {
                    return Ok(None);
                }
                let names: Vec<&str> = names.iter().map(String::as_str).collect();
                let patterns: Vec<String> = names
                    .iter()
                    .chain(&[DOCTESTS])
                    .map(|name| format!("**/{name}"))
                    .chain([NOT_FIXTURES.into()])
                    .collect();
                let patterns: Vec<&str> = patterns.iter().map(String::as_str).collect();
                repo.glob(root, &patterns)?
                    .iter()
                    .filter_map(|file| beneath(root, file))
                    .filter(|inner| module(inner, &names))
                    .map(String::from)
                    .collect()
            }
        };
        Ok(Some(Self {
            file,
            modules,
            testpaths,
            norecurse,
            ignored,
        }))
    }

    /// Whether pytest, run over the whole workspace, collects the module
    /// at `path`, relative to the root: one beneath a path it is told to
    /// leave out, beneath no path it looks in (`testpaths`), or beneath a
    /// directory it does not look into on the way there
    /// (`norecursedirs`), it does not.
    pub(crate) fn collects(&self, path: &str) -> bool {
        let within = |directory: &str| directory == path || beneath(directory, path).is_some();
        if self.ignored.iter().any(|ignored| within(ignored)) {
            return false;
        }
        let inner = match &self.testpaths {
            None => path,
            Some(testpaths) => match testpaths.iter().find(|testpath| within(testpath)) {
                Some(testpath) => beneath(testpath, path).unwrap_or(""),
                None => return false,
            },
        };
        let directories = inner
            .rsplit_once('/')
            .map_or("", |(directories, _)| directories);
        !directories
            .split('/')
            .filter(|name| !name.is_empty())
            .any(|name| self.norecurse.iter().any(|pattern| fnmatch(pattern, name)))
    }
}

#[cfg(test)]
mod tests {
    use super::{fnmatch, ignored, ini_section, Setting};

    /// An INI file is read as pytest reads one: comments, both ways of
    /// naming a value, continued values; a file pytest refuses is
    /// refused.
    #[test]
    fn an_ini_file_is_read_as_pytest_reads_one() {
        let text = "# a comment\n[tox]\nenv = py\n\n[pytest]\npython_files: tests.py\n  check_*.py\n; another\ntestpaths = a b\n";
        let section = ini_section(text, "pytest").unwrap().unwrap();
        assert_eq!(section["python_files"], "tests.py\ncheck_*.py");
        assert_eq!(section["testpaths"], "a b");
        assert!(ini_section(text, "tool:pytest").unwrap().is_none());
        for refused in [
            "  continued\n",
            "name = value\n",
            "[a]\n[a]\n",
            "[a]\nx = 1\nx = 2\n",
            "[a]\nnothing\n",
        ] {
            assert!(ini_section(refused, "a").is_err(), "{refused:?}");
        }
    }

    /// A name matches as Python's fnmatch matches it.
    #[test]
    fn a_name_matches_as_fnmatch_matches_it() {
        for (pattern, name) in [
            (".*", ".venv"),
            ("*.egg", "x.egg"),
            ("b?ild", "build"),
            ("[bc]uild", "build"),
            ("[!a]x", "bx"),
            ("[a-c]", "b"),
            ("{arch}", "{arch}"),
        ] {
            assert!(fnmatch(pattern, name), "{pattern} {name}");
        }
        for (pattern, name) in [
            (".*", "venv"),
            ("build", "builds"),
            ("[!b]uild", "build"),
            ("[a-c]", "d"),
        ] {
            assert!(!fnmatch(pattern, name), "{pattern} {name}");
        }
    }

    /// What addopts leaves out is read, and options that change nothing
    /// collected are passed over; one that does, or a path to collect,
    /// makes them unread.
    #[test]
    fn addopts_are_read_for_what_they_leave_out() {
        let text = |text: &str| Setting::Text(text.into());
        assert_eq!(
            ignored(Some(&text(
                "-q --ignore=a --ignore b/./c -m slow -pno:cacheprovider -p no:randomly"
            ))),
            Some(vec!["a".into(), "b/c".into()])
        );
        for unread in [
            "-p xdist",
            "-pxdist",
            "tests",
            "--doctest-modules",
            "-c other.ini",
            "-o python_files=x.py",
            "--rootdir=x",
            "--unknown value",
            "'-q'",
        ] {
            assert_eq!(ignored(Some(&text(unread))), None, "{unread}");
        }
    }
}
