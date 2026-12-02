//! A package's build as `npm run build` runs it, read by its words alone:
//! the build script, the hooks npm runs around it (`prebuild`,
//! `postbuild`), and each script it runs by name (`npm run build:esm`),
//! with that one's hooks where what runs it runs them, each once. Nothing of it is read as commands,
//! as moon reads a script for its outputs: a tool is known to be run by
//! its name among the words, and where it writes by the words that
//! follow an option of its that says so (`--outDir lib`,
//! `--outfile=dist/a.js`), wherever they are.

use super::Package;
use std::collections::{BTreeSet, VecDeque};

/// What the shell reads otherwise than as a word: where a word ends.
const BETWEEN: &str = "&|;()<>";

/// What the shell takes for quotes: left out of a word.
const QUOTES: [char; 3] = ['\'', '"', '`'];

/// The build of a package, as its words.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Build {
    words: Vec<String>,
    /// Where a command begins among the words: after what the shell
    /// reads otherwise than as a word, or where a script begins.
    begins: Vec<usize>,
}

/// The words of a script, each command's apart: split at what the shell
/// reads otherwise than as a word and at white space, quotes left out.
fn commands(script: &str) -> Vec<Vec<String>> {
    script
        .split(|c: char| BETWEEN.contains(c))
        .map(|command| {
            command
                .split_whitespace()
                .map(|word| word.replace(QUOTES, ""))
                .filter(|word| !word.is_empty())
                .collect::<Vec<_>>()
        })
        .filter(|words| !words.is_empty())
        .collect()
}

/// The options of npm, pnpm and Yarn that have them run a script of
/// other packages (`--filter`, `--workspaces`, `--prefix`, `--cwd`), each
/// manager's, as it reads its options: pnpm's `--parallel` is its
/// `--recursive` (`@pnpm/plugin-commands-script-runners`, its `shorthands`).
const ELSEWHERE: [(&str, &[&str]); 3] = [
    (
        "npm",
        &["--workspace", "-w", "--workspaces", "-ws", "--prefix", "-C"],
    ),
    (
        "pnpm",
        &[
            "--filter",
            "-F",
            "--dir",
            "-C",
            "--recursive",
            "-r",
            "--parallel",
        ],
    ),
    ("yarn", &["--cwd"]),
];

/// The options of [`ELSEWHERE`] that name a directory or select packages
/// by one, whose script is the package's own where it is `.`.
const HERE: [&str; 6] = ["--prefix", "-C", "--dir", "--cwd", "--filter", "-F"];

/// pnpm's options that run a script of the workspace's root, which may be
/// this package or another: no word says which.
const ROOT: [&str; 2] = ["--workspace-root", "-w"];

/// The commands of npm, pnpm and Yarn that run a tool, whose words after
/// them are the tool's.
const EXEC: [&str; 3] = ["exec", "dlx", "x"];

/// What a command that runs npm, pnpm or Yarn has it run.
#[derive(Debug, PartialEq, Eq)]
enum Ran<'a> {
    /// A script of the package, by the manager that runs it: the words
    /// that may be its name, and whether words follow, which the manager
    /// hands the script as its arguments.
    Script {
        runner: &'a str,
        named: Vec<&'a str>,
        given: bool,
    },
    /// Scripts of other packages (`pnpm -r build`, `yarn workspace foo
    /// run lib`): nothing of this package is built.
    Elsewhere,
    /// A script of pnpm's workspace root (`pnpm -w build`): this
    /// package's where it is that root ([`pnpm_root`]), else another's.
    Root,
}

/// What a command has a package manager run: the first of npm, pnpm and
/// Yarn among its words, and the first word after `run` (`run-script`)
/// that is no option (`npm --loglevel warn run a`); or, for pnpm and
/// Yarn, which run a script by its name alone, the first word after the
/// manager that is no option (`yarn a`). Where an option is written just
/// before that word, it may be the option's value (`npm --loglevel warn
/// lib`), and the next such word may be the script too: each is said.
/// What follows the script is the script's arguments, as each manager
/// hands them on (npm, lib/commands/run.js), but npm's own options, which
/// npm reads wherever they are before `--`. The manager's options are
/// read before the script, and for npm after it too, never among a
/// tool's words after `exec`; one that selects other packages, or Yarn's
/// `workspace` and `workspaces` commands, runs nothing of this one, but
/// where the package it names is `.`.
fn run(words: &[String]) -> Option<Ran<'_>> {
    let at = words
        .iter()
        .position(|word| ["npm", "pnpm", "yarn"].contains(&word.as_str()))?;
    let runner = words[at].as_str();
    let rest = &words[at + 1..];
    let options = ELSEWHERE
        .iter()
        .find_map(|(manager, options)| (*manager == runner).then_some(*options))
        .unwrap_or_default();
    // Where the manager's own words end, and where its `run` is.
    let ends = rest
        .iter()
        .position(|word| word == "--")
        .unwrap_or(rest.len());
    let mut own = ends;
    let mut sub = None;
    let mut executes = false;
    let mut valued = false;
    for (n, word) in rest[..ends].iter().enumerate() {
        if word.starts_with('-') {
            valued = !word.contains('=');
            continue;
        }
        if std::mem::take(&mut valued) {
            continue;
        }
        let word = word.as_str();
        if executes {
            continue;
        }
        if sub.is_none() && ["run", "run-script"].contains(&word) {
            sub = Some(n);
            continue;
        }
        if sub.is_none() && EXEC.contains(&word) {
            match runner {
                // npm reads its options wherever they are before `--`,
                // after `exec` too (`npm exec -ws -- tsc`).
                "npm" => {
                    executes = true;
                    continue;
                }
                // pnpm reads its options between `exec` and the command
                // (`pnpm exec -r tsc`).
                "pnpm" => {
                    own = rest[n + 1..ends]
                        .iter()
                        .position(|word| !word.starts_with('-'))
                        .map_or(ends, |command| n + 1 + command);
                }
                _ => own = n,
            }
            break;
        }
        if runner == "yarn" && sub.is_none() && ["workspace", "workspaces"].contains(&word) {
            return Some(Ran::Elsewhere);
        }
        if runner != "npm" {
            own = n;
            break;
        }
    }
    for (n, word) in rest[..own].iter().enumerate() {
        let (name, value) = word.split_once('=').map_or(
            (word.as_str(), rest.get(n + 1).map(String::as_str)),
            |(name, value)| (name, Some(value)),
        );
        if runner == "pnpm" && ROOT.contains(&name) {
            return Some(Ran::Root);
        }
        // A directory or a filter named is the package's own where it is
        // `.`.
        let here = HERE.contains(&name) && value.is_some_and(|value| [".", "./"].contains(&value));
        if options.contains(&name) && !here {
            return Some(Ran::Elsewhere);
        }
    }
    if executes {
        return None;
    }
    let after = match sub {
        Some(run) => &rest[run + 1..],
        None if runner != "npm" => rest,
        None => return None,
    };
    let mut named = Vec::new();
    // Whether the word before is an option that may take the next, and
    // one that takes it (a directory, `-C .`).
    let mut valued = false;
    let mut takes = false;
    let mut words = after.iter();
    for word in words.by_ref() {
        if word.starts_with('-') {
            valued = !word.contains('=');
            takes = valued && HERE.contains(&word.as_str());
            continue;
        }
        if std::mem::take(&mut takes) {
            valued = false;
            continue;
        }
        named.push(word.as_str());
        if !valued {
            break;
        }
        valued = false;
    }
    named.first()?;
    let given = if runner == "npm" {
        let mut words = words.skip_while(|word| word.starts_with('-') && *word != "--");
        words.next().is_some()
    } else {
        words.next().is_some()
    };
    Some(Ran::Script {
        runner,
        named,
        given,
    })
}

/// The workspace manifests pnpm takes for misnamed, and refuses
/// (`BAD_WORKSPACE_MANIFEST_NAME`) where one is nearer than a manifest
/// named right (`@pnpm/find-workspace-dir`, at c7c97c30d).
const MISNAMED: [&str; 7] = [
    "pnpm-workspaces.yaml",
    "pnpm-workspaces.yml",
    "pnpm-workspace.yml",
    ".pnpm-workspace.yaml",
    ".pnpm-workspace.yml",
    ".pnpm-workspaces.yaml",
    ".pnpm-workspaces.yml",
];

/// The files mise reads its settings from in a directory, of which a
/// repository's say an action's environment (`mise env`); those of an
/// environment of mise's (`mise.<env>.toml`, a directory's `conf.d`) are
/// found by [`MISE_FOUND`].
const MISE: [&str; 12] = [
    "mise.toml",
    ".mise.toml",
    "mise.local.toml",
    ".mise.local.toml",
    "mise/config.toml",
    "mise/config.local.toml",
    ".mise/config.toml",
    ".mise/config.local.toml",
    ".config/mise.toml",
    ".config/mise.local.toml",
    ".config/mise/config.toml",
    ".config/mise/config.local.toml",
];

/// The patterns of mise's settings files that are not named alone.
const MISE_FOUND: [&str; 3] = ["mise.*.toml", ".mise.*.toml", ".config/mise/conf.d/*.toml"];

/// Whether mise's settings from the package at `root` up to the
/// repository's may set where pnpm's workspace is
/// (`NPM_CONFIG_WORKSPACE_DIR`, in either case): by naming it, or by
/// reading an environment from a file or a script (`_.file`,
/// `_.source`), which may set anything. The settings of mise outside
/// the repository are the worker's, which set nothing of it.
fn workspace_dir_may_be_set(repo: &crate::Repository, root: &str) -> Result<bool, crate::Error> {
    let mut at = root;
    loop {
        let mut files: Vec<String> = MISE
            .iter()
            .map(|file| crate::repository::join(at, file))
            .collect();
        files.extend(repo.glob(at, &MISE_FOUND)?);
        for file in files {
            if let Some(text) = repo.text(&file)? {
                let text = text.to_ascii_lowercase();
                if ["workspace_dir", "_.file", "_.source", "_ =", "_="]
                    .iter()
                    .any(|said| text.contains(said))
                {
                    return Ok(true);
                }
            }
        }
        if at.is_empty() {
            return Ok(false);
        }
        at = at.rsplit_once('/').map_or("", |(parent, _)| parent);
    }
}

/// The root of the pnpm workspace of the package at `root`, as pnpm
/// finds it (`@pnpm/find-workspace-dir`, at c7c97c30d), whose root its
/// `-w` names (`@pnpm/parse-cli-args`): the nearest directory from the
/// package up that holds `pnpm-workspace.yaml`. None where pnpm refuses
/// `-w` (outside any workspace, or where a misnamed manifest is nearer),
/// and none where mise's environment may say the workspace is elsewhere
/// ([`workspace_dir_may_be_set`]), which no file here says whole.
fn pnpm_root(repo: &crate::Repository, root: &str) -> Result<Option<String>, crate::Error> {
    if workspace_dir_may_be_set(repo, root)? {
        return Ok(None);
    }
    let mut at = root;
    loop {
        if repo
            .read(&crate::repository::join(at, "pnpm-workspace.yaml"))?
            .is_some()
        {
            return Ok(Some(at.to_string()));
        }
        for misnamed in MISNAMED {
            if repo.read(&crate::repository::join(at, misnamed))?.is_some() {
                return Ok(None);
            }
        }
        if at.is_empty() {
            return Ok(None);
        }
        at = at.rsplit_once('/').map_or("", |(parent, _)| parent);
    }
}

/// Whether the Yarn that runs a script of `package` at `root` is Yarn 1,
/// which runs a script's hooks as npm does, where Yarn 2 and later do
/// not: as corepack chooses it, by the nearest `packageManager` from the
/// package up (`sources/specUtils.ts`, `loadSpecAndEnv`, at d4dcb1f), the
/// package's own first; else as the lockfile of the Yarn workspace that
/// installs the package, or the package's own, is written (a Yarn 1 lock
/// has no `__metadata`); else as the repository pins it.
fn yarn_classic(
    repo: &crate::Repository,
    root: &str,
    package: &Package,
) -> Result<bool, crate::Error> {
    #[derive(serde::Deserialize)]
    struct Manifest {
        #[serde(rename = "packageManager")]
        package_manager: Option<String>,
    }
    let mut manager = package.package_manager.clone();
    let mut above = root;
    while manager.is_none() && !above.is_empty() {
        above = above.rsplit_once('/').map_or("", |(parent, _)| parent);
        manager = repo
            .json::<Manifest>(&crate::repository::join(above, "package.json"))?
            .and_then(|document| document.value.package_manager);
    }
    if let Some(manager) = manager {
        return Ok(manager
            .strip_prefix("yarn@")
            .is_some_and(|version| version.starts_with("1.")));
    }
    let install = super::install_of(repo, root)?;
    let at = install
        .as_ref()
        .filter(|install| install.manager == super::Manager::Yarn)
        .map_or(root, |install| install.root.as_str());
    let lock = crate::repository::join(at, super::YARN_LOCK);
    if let Some(text) = repo.text(&lock)? {
        return Ok(!text.lines().any(|line| line == "__metadata:"));
    }
    Ok(repo
        .tool_version("yarn")
        .is_some_and(|version| version.starts_with("1.")))
}

impl Build {
    /// The build of `package`, at `root` of `repo`: none where it has no
    /// build script.
    pub fn of(
        repo: &crate::Repository,
        root: &str,
        package: &Package,
    ) -> Result<Option<Self>, crate::Error> {
        if !package.scripts.contains_key("build") {
            return Ok(None);
        }
        // Read only where Yarn runs a script.
        let mut classic = None;
        let mut words = Vec::new();
        let mut begins = Vec::new();
        let mut read = BTreeSet::new();
        // Each script to read, and whether what runs it runs its hooks
        // (`npm run build`, as the compile runs the build, does).
        let mut next = VecDeque::from([("build".to_string(), true)]);
        while let Some((name, hooked)) = next.pop_front() {
            let scripts = if hooked {
                vec![format!("pre{name}"), name.clone(), format!("post{name}")]
            } else {
                vec![name.clone()]
            };
            for script in scripts {
                if !read.insert(script.clone()) {
                    continue;
                }
                let Some(text) = package.scripts.get(&script) else {
                    continue;
                };
                for these in commands(text) {
                    let manifest = crate::repository::join(root, "package.json");
                    // pnpm's root is this package's own where it is the
                    // workspace's root: its words are then read without it.
                    let mut these = these;
                    if let Some(Ran::Root) = run(&these) {
                        if pnpm_root(repo, root)?.as_deref() == Some(root) {
                            these.retain(|word| {
                                !ROOT.contains(
                                    &word.split_once('=').map_or(word.as_str(), |(name, _)| name),
                                )
                            });
                        }
                    }
                    // Not modelled: Frontseat itself builds every
                    // member of a workspace, so a script that has the
                    // manager build other packages (`pnpm -r build`)
                    // is the tool's own way of doing what Frontseat
                    // does, and runs no tool of this package; nor does
                    // one of a pnpm workspace's root from a member, or
                    // from no workspace, where pnpm refuses it.
                    if let Some(Ran::Elsewhere | Ran::Root) = run(&these) {
                        continue;
                    }
                    if let Some(Ran::Script {
                        runner,
                        named,
                        given,
                    }) = run(&these)
                    {
                        let scripts: Vec<&str> = named
                            .iter()
                            .copied()
                            .filter(|named| package.scripts.contains_key(*named))
                            .collect();
                        if given && !scripts.is_empty() {
                            return Err(super::not_served(
                                "build-arguments",
                                &manifest,
                                format!("the build script runs {} by {runner} with arguments, which {runner} hands the script: what it runs is then no word of the script's", scripts.join(", ")),
                                "Write what the script is to be given in the script itself, or a script of its own, and run that one by its name alone.",
                            ));
                        }
                        if named.len() > 1 && !scripts.is_empty() {
                            return Err(super::not_served(
                                "build-arguments",
                                &manifest,
                                format!("the build script runs a script by {runner} after an option that may take the next word as its value, so which of {} it runs is what only {runner} says", named.join(", ")),
                                "Name the script right after the manager or `run` (`pnpm run build:lib`), and the manager's options after it, or run what the script runs in the build itself.",
                            ));
                        }
                        if let ([named], [_]) = (&named[..], &scripts[..]) {
                            let hooked = match runner {
                                "npm" => true,
                                "yarn" => match classic {
                                    Some(classic) => classic,
                                    None => *classic.insert(yarn_classic(repo, root, package)?),
                                },
                                _ => false,
                            };
                            next.push_back((named.to_string(), hooked));
                        }
                    }
                    begins.push(words.len());
                    words.extend(these);
                }
            }
        }
        Ok(Some(Self { words, begins }))
    }

    /// Whether the build runs `tool`: names it as a word.
    #[must_use]
    pub fn runs(&self, tool: &str) -> bool {
        self.words.iter().any(|word| word == tool)
    }

    /// The first of the options `names` (`--mode`) the build gives
    /// `tool`, in a command that runs it, alone or with a value
    /// (`--mode=staging`).
    #[must_use]
    pub fn gives<'a>(&self, tool: &str, names: &[&'a str]) -> Option<&'a str> {
        self.given(tool).into_iter().flatten().find_map(|word| {
            let name = word.split_once('=').map_or(word.as_str(), |(name, _)| name);
            names.iter().copied().find(|named| *named == name)
        })
    }

    /// The values the build gives `tool` for the options `names`, in each
    /// command that runs it, in order: what follows `--name=`, or the word
    /// after `--name` in the same command where it is no option; never a
    /// word of another command. `any_case` reads a name whatever its case,
    /// as tsc reads its options.
    #[must_use]
    pub fn values(&self, tool: &str, names: &[&str], any_case: bool) -> Vec<&str> {
        let named = |word: &str| {
            names.iter().any(|name| {
                if any_case {
                    word.eq_ignore_ascii_case(name)
                } else {
                    word == *name
                }
            })
        };
        let mut values = Vec::new();
        for words in self.given(tool) {
            for (at, word) in words.iter().enumerate() {
                match word.split_once('=') {
                    Some((name, value)) if named(name) && !value.is_empty() => values.push(value),
                    Some(_) => {}
                    None if named(word) => {
                        if let Some(next) = words.get(at + 1).filter(|next| !next.starts_with('-'))
                        {
                            values.push(next.as_str());
                        }
                    }
                    None => {}
                }
            }
        }
        values
    }

    /// The paths the build gives `tool` for the options `names`, as
    /// [`Build::values`] reads them; one the shell expands (`$OUT`, `~`,
    /// a command's output) is refused by name
    /// (`build-arguments-not-served`), said of the package's `manifest`
    /// and of the tool as `said`, since where it writes then is what only
    /// running the build says.
    pub fn paths(
        &self,
        (tool, names, any_case): (&str, &[&str], bool),
        (manifest, said): (&str, &str),
    ) -> Result<Vec<&str>, crate::Error> {
        let values = self.values(tool, names, any_case);
        if values
            .iter()
            .any(|value| value.contains('$') || value.starts_with('~'))
        {
            return Err(super::not_served(
                "build-arguments",
                manifest,
                format!("the build script names where {said} writes by what the shell expands, which only running it says"),
                "Name where the tool writes as a path beneath the package.",
            ));
        }
        Ok(values)
    }

    /// Whether a command of the build that runs `tool` watches or serves,
    /// which never ends: gives it `-w`, `--watch` or `--serve`, alone or
    /// with a value.
    #[must_use]
    pub fn watches(&self, tool: &str) -> bool {
        self.given(tool).into_iter().flatten().any(|word| {
            word == "-w"
                || ["--watch", "--serve"].iter().any(|name| {
                    word == name
                        || word
                            .strip_prefix(name)
                            .is_some_and(|rest| rest.starts_with('='))
                })
        })
    }

    /// What follows each word `tool` of the build, up to the end of the
    /// command it is in: the words a command that runs it gives it,
    /// through whatever runs it before (`npx tsc -p a`).
    #[must_use]
    pub fn given(&self, tool: &str) -> Vec<&[String]> {
        let mut given = Vec::new();
        for (at, word) in self.words.iter().enumerate() {
            if word != tool {
                continue;
            }
            let end = self
                .begins
                .iter()
                .copied()
                .find(|begin| *begin > at)
                .unwrap_or(self.words.len());
            given.push(&self.words[at + 1..end]);
        }
        given
    }

    /// Its words, in the order they were read.
    #[must_use]
    pub fn words(&self) -> &[String] {
        &self.words
    }
}

#[cfg(test)]
mod tests {
    use super::Build;
    use crate::javascript::Package;

    /// A repository of `files`, each a path and its content, that pins
    /// `tools`.
    struct Files(Vec<(&'static str, &'static str)>);

    impl crate::Host for Files {
        fn read(&self, path: &str) -> Result<Option<Vec<u8>>, crate::Error> {
            Ok(self
                .0
                .iter()
                .find(|(at, _)| *at == path)
                .map(|(_, content)| content.as_bytes().to_vec()))
        }
        fn glob(&self, directory: &str, patterns: &[&str]) -> Result<Vec<String>, crate::Error> {
            Ok(patterns
                .iter()
                .map(|pattern| crate::repository::join(directory, pattern))
                .filter(|path| self.0.iter().any(|(at, _)| at == path))
                .collect())
        }
    }

    /// The build of a package at the repository's root whose `scripts`
    /// are given, in a repository of `files` that pins `tools`.
    fn built(
        scripts: &str,
        manager: Option<&str>,
        files: Vec<(&'static str, &'static str)>,
        tools: &[(&str, &str)],
    ) -> Option<Build> {
        read("", scripts, manager, files, tools).unwrap()
    }

    /// The build of a package at `root` whose `scripts` are given, in a
    /// repository of `files` that pins `tools`, or its refusal.
    fn read(
        root: &str,
        scripts: &str,
        manager: Option<&str>,
        files: Vec<(&'static str, &'static str)>,
        tools: &[(&str, &str)],
    ) -> Result<Option<Build>, crate::Error> {
        let manager = manager.map_or(String::new(), |manager| {
            format!(r#","packageManager":"{manager}""#)
        });
        let package: Package = serde_json::from_str(&format!(
            r#"{{"name":"web","scripts":{{{scripts}}}{manager}}}"#
        ))
        .unwrap();
        let host = Files(files);
        let context = crate::wire::Context {
            tools: tools
                .iter()
                .map(|(tool, version)| ((*tool).into(), (*version).into()))
                .collect(),
            ..Default::default()
        };
        let repo = crate::Repository::new(&host, Some(context));
        Build::of(&repo, root, &package)
    }

    fn build(scripts: &str) -> Option<Build> {
        built(scripts, None, Vec::new(), &[])
    }

    /// A build is read as `npm run build` runs it: the build script, its
    /// hooks, and each script it runs by name with its own hooks, once,
    /// by their words, quotes left out and shell operators between words,
    /// and what a command gives a tool up to the next of them;
    /// the controls: a script it does not run is not read, and a package
    /// with no build script has no build.
    #[test]
    fn a_build_is_read_as_npm_runs_it_by_its_words() {
        let read = build(
            r#""build":"npm run build:esm && npm run build:cjs","prebuild":"rimraf dist","build:esm":"tsc -p tsconfig.esm.json","build:cjs":"tsc -p 'tsconfig.cjs.json'","postbuild:cjs":"node fix.js","typecheck":"tsc --noEmit || true","again":"npm run build""#,
        )
        .unwrap();
        assert!(read.runs("tsc") && read.runs("rimraf") && read.runs("node"));
        let mut projects = read.values("tsc", &["-p", "--project"], true);
        projects.sort_unstable();
        assert_eq!(projects, ["tsconfig.cjs.json", "tsconfig.esm.json"]);
        assert!(!read.words().iter().any(|word| word == "--noEmit"));
        let yarned = build(
            r#""build":"yarn build:a;pnpm run build:b","build:a":"vite build","build:b":"tsdown""#,
        )
        .unwrap();
        assert!(yarned.runs("vite") && yarned.runs("tsdown"));
        assert!(build(r#""dev":"vite""#).is_none());
        let given =
            build(r#""build":"npx tsc -p a src/x.ts && esbuild src/y.ts|tee; tsc""#).unwrap();
        assert_eq!(
            given.given("tsc"),
            [&["-p", "a", "src/x.ts"].map(String::from)[..], &[][..]]
        );
    }

    /// An option's values are read wherever the build gives them, by
    /// `=` or as the word after it, never an option that follows it; one
    /// is read whatever its case where the tool reads it so; watching and
    /// serving are known by their words; a path the shell expands is
    /// refused; the controls: an option given no value has none, a name
    /// that only begins as one is another, and a plain path is read.
    #[test]
    fn an_option_is_read_by_its_words() {
        let read = build(
            r#""build":"esbuild a.ts --outfile=dist/a.js && tsc --OUTDIR lib --outDir -x --outdirs=no""#,
        )
        .unwrap();
        assert_eq!(read.values("esbuild", &["--outfile"], false), ["dist/a.js"]);
        assert_eq!(read.values("tsc", &["--outDir"], true), ["lib"]);
        assert!(read.values("tsc", &["--outDir"], false).is_empty());
        assert_eq!(read.gives("tsc", &["--outdirs"]), Some("--outdirs"));
        assert!(!read.watches("tsc"));
        let expanded = build(r#""build":"tsc --outDir $OUT""#).unwrap();
        assert!(expanded
            .paths(("tsc", &["--outDir"], true), ("app/package.json", "tsc"))
            .is_err());
        assert_eq!(
            read.paths(("tsc", &["--outDir"], true), ("app/package.json", "tsc"))
                .unwrap(),
            ["lib"]
        );
        for (watching, tool) in [
            ("tsc -w", "tsc"),
            ("vite build --watch", "vite"),
            ("esbuild --serve=8000", "esbuild"),
            ("tsdown --watch=src", "tsdown"),
        ] {
            assert!(
                build(&format!(r#""build":"{watching}""#))
                    .unwrap()
                    .watches(tool),
                "{watching}"
            );
        }
        assert!(!build(r#""build":"tsc --watchFile x""#)
            .unwrap()
            .watches("tsc"));
    }

    /// What the build gives a tool is read in the commands that run it
    /// alone, a value never taken from another command: `tsc -d &&
    /// tsdown` gives tsdown no `-d`, `tsc -m commonjs && vite build` gives
    /// Vite no mode, and `gzip -c` is no `-c` of Vite's; nor is a watch of
    /// another tool's the tool's. The controls: each tool's own options
    /// are read.
    #[test]
    fn what_the_build_gives_a_tool_is_read_in_its_own_commands() {
        let read = build(
            r#""build":"tsc -d && tsdown && tsc -m commonjs && vite build && gzip -c dist/a.js && nodemon -w src""#,
        )
        .unwrap();
        assert!(read.values("tsdown", &["-d"], false).is_empty());
        assert!(read.values("vite", &["-m", "--mode"], false).is_empty());
        assert_eq!(read.gives("vite", &["-c"]), None);
        assert!(!read.watches("tsc") && !read.watches("vite"));
        assert_eq!(read.values("tsc", &["-m"], false), ["commonjs"]);
        assert_eq!(read.gives("gzip", &["-c"]), Some("-c"));
        let own = build(r#""build":"tsdown -d lib -m && vite build -m staging""#).unwrap();
        assert_eq!(own.values("tsdown", &["-d"], false), ["lib"]);
        assert_eq!(own.values("vite", &["-m"], false), ["staging"]);
    }

    /// The hooks of a script are read where what runs it runs them: npm
    /// does, however it is told the script (`npm --prefix . run a`,
    /// `cross-env A=1 npm run a`); pnpm does not; Yarn 1 does and Yarn
    /// from its second version does not, Yarn's version read from the
    /// package's `packageManager`, else its lockfile (a Yarn 1 lock has
    /// no `__metadata`), else the repository's pin. The control: the
    /// build's own hooks, which npm runs for `npm run build`.
    #[test]
    fn hooks_are_read_where_the_package_manager_runs_them() {
        const SCRIPTS: &str = r#""build":"npm run a && npm --prefix . run b && cross-env A=1 npm run c && pnpm run d && pnpm e && yarn f && yarn run g","prebuild":"tsc -p p0","prea":"tsc -p a","a":"x","preb":"tsc -p b","b":"x","prec":"tsc -p c","c":"x","pred":"tsc -p d","d":"x","pree":"tsc -p e","e":"x","pref":"tsc -p f","f":"x","preg":"tsc -p g","g":"x""#;
        let projects = |read: Option<Build>| {
            let read = read.unwrap();
            let mut projects: Vec<String> = read
                .values("tsc", &["-p"], false)
                .into_iter()
                .map(String::from)
                .collect();
            projects.sort_unstable();
            projects
        };
        let npm = ["a", "b", "c", "p0"];
        let classic = ["a", "b", "c", "f", "g", "p0"];
        assert_eq!(projects(build(SCRIPTS)), npm, "no Yarn said");
        assert_eq!(
            projects(built(SCRIPTS, Some("yarn@1.22.22"), Vec::new(), &[])),
            classic,
            "Yarn 1 by packageManager"
        );
        assert_eq!(
            projects(built(SCRIPTS, Some("yarn@4.12.0"), Vec::new(), &[])),
            npm,
            "Yarn 4 by packageManager"
        );
        let classic_lock = "# yarn lockfile v1\n\n";
        let berry_lock = "__metadata:\n  version: 8\n";
        assert_eq!(
            projects(built(SCRIPTS, None, vec![("yarn.lock", classic_lock)], &[])),
            classic,
            "a Yarn 1 lock"
        );
        assert_eq!(
            projects(built(
                SCRIPTS,
                None,
                vec![("yarn.lock", berry_lock)],
                &[("yarn", "1.22.22")]
            )),
            npm,
            "a lock of Yarn 2 and later, over the pin"
        );
        assert_eq!(
            projects(built(SCRIPTS, None, Vec::new(), &[("yarn", "1.22.22")])),
            classic,
            "Yarn 1 by the pin"
        );
    }

    /// pnpm's `-w` (`--workspace-root`) runs the script of the workspace's
    /// root, the directory pnpm finds `pnpm-workspace.yaml` in from the
    /// package up (pnpm's `@pnpm/parse-cli-args`, at c7c97c30d): at the root it is
    /// this package's own, and followed; in a member it is another
    /// package's, and runs no tool here; outside any workspace pnpm
    /// refuses it, and it runs none either.
    #[test]
    fn pnpms_workspace_root_is_this_package_only_at_the_root() {
        const SCRIPTS: &str =
            r#""build":"pnpm -w lib && pnpm --workspace-root run lib","lib":"tsc -p lib""#;
        let follows = |root: &str, files: Vec<(&'static str, &'static str)>| {
            !read(root, SCRIPTS, None, files, &[])
                .unwrap()
                .unwrap()
                .values("tsc", &["-p"], false)
                .is_empty()
        };
        let workspace = || vec![("pnpm-workspace.yaml", "packages:\n  - app\n")];
        assert!(follows("", workspace()), "the root's own");
        assert!(!follows("app", workspace()), "a member: the root's");
        assert!(!follows("app", Vec::new()), "no workspace: pnpm refuses it");
        // pnpm refuses a workspace manifest misnamed, nearer than any
        // other; one named right beside it is the workspace's.
        let misnamed = || vec![("pnpm-workspace.yml", "packages: []\n")];
        assert!(!follows("", misnamed()), "misnamed: pnpm refuses it");
        let mut both = misnamed();
        both.extend(workspace());
        assert!(follows("", both), "named right beside one misnamed");
        // Another directory named is another package's, before or after.
        for script in ["pnpm -w -C sub lib", "pnpm -C sub -w lib"] {
            let scripts = format!(r#""build":"{script}","lib":"tsc -p lib""#);
            let read = read("", &scripts, None, workspace(), &[]).unwrap().unwrap();
            assert!(
                !read.runs("tsc") && read.values("tsc", &["-p"], false).is_empty(),
                "{script}"
            );
        }
        // Where the workspace is may be said by mise's environment, which
        // the plugin does not see whole: -w is then read as running no
        // tool here. The control: a mise.toml that says nothing of it.
        for (config, said) in [
            ("[env]\nNPM_CONFIG_WORKSPACE_DIR = \"elsewhere\"\n", true),
            ("[env]\nnpm_config_workspace_dir = \"elsewhere\"\n", true),
            ("[env]\n_.file = \".env\"\n", true),
            ("[tools]\nnode = \"24\"\n", false),
        ] {
            let mut files = workspace();
            files.push(("mise.toml", config));
            assert_eq!(follows("", files), !said, "{config}");
        }
    }

    /// The Yarn that runs a script of a package of a Yarn workspace is
    /// the one corepack chooses, by the nearest `packageManager` from the
    /// package up (corepack, `sources/specUtils.ts` at d4dcb1f): the
    /// package's own, else its workspace root's; else its root's lockfile
    /// says whether it is Yarn 1, which runs the script's hooks. The
    /// control: a package outside any workspace is read by its own.
    #[test]
    fn yarn_is_read_where_the_workspace_that_installs_the_package_says() {
        const SCRIPTS: &str = r#""build":"yarn a","prea":"tsc -p a","a":"x""#;
        const ROOT_CLASSIC: &str =
            r#"{"private":true,"workspaces":["app"],"packageManager":"yarn@1.22.22"}"#;
        const ROOT_BERRY: &str =
            r#"{"private":true,"workspaces":["app"],"packageManager":"yarn@4.5.0"}"#;
        const ROOT: &str = r#"{"private":true,"workspaces":["app"]}"#;
        let named = |manager: Option<&str>, files: Vec<(&'static str, &'static str)>| {
            let mut files = files;
            files.push(("app/package.json", "{}"));
            !read("app", SCRIPTS, manager, files, &[])
                .unwrap()
                .unwrap()
                .values("tsc", &["-p"], false)
                .is_empty()
        };
        let hooked = |files| named(None, files);
        assert!(
            named(
                Some("yarn@1.22.22"),
                vec![("package.json", ROOT_BERRY), ("yarn.lock", "__metadata:\n")]
            ),
            "Yarn 1 by the member's own packageManager, nearer than its root's"
        );
        assert!(
            !named(
                Some("yarn@4.5.0"),
                vec![
                    ("package.json", ROOT_CLASSIC),
                    ("yarn.lock", "# yarn lockfile v1\n")
                ]
            ),
            "Yarn 4 by the member's own packageManager, nearer than its root's"
        );
        assert!(
            hooked(vec![
                ("package.json", ROOT_CLASSIC),
                ("yarn.lock", "__metadata:\n")
            ]),
            "Yarn 1 by the root's packageManager"
        );
        assert!(
            hooked(vec![
                ("package.json", ROOT),
                ("yarn.lock", "# yarn lockfile v1\n")
            ]),
            "a Yarn 1 lock at the root"
        );
        assert!(
            !hooked(vec![("package.json", ROOT), ("yarn.lock", "__metadata:\n")]),
            "a lock of Yarn 2 and later at the root"
        );
        assert!(
            !hooked(vec![("yarn.lock", "# yarn lockfile v1\n")]),
            "no workspace: the package's own, which has no lock"
        );
    }

    /// The build of a package at the repository's root whose build runs
    /// `script`, beside the scripts `lib`, which runs tsc, and `foo`.
    fn running(script: &str) -> Result<Option<Build>, crate::Error> {
        read(
            "",
            &format!(r#""build":"{script}","lib":"tsc -p lib","foo":"x""#),
            None,
            Vec::new(),
            &[],
        )
    }

    /// Whether the build that runs `script` is read through `lib`.
    fn follows(script: &str) -> bool {
        !running(script)
            .unwrap()
            .unwrap()
            .values("tsc", &["-p"], false)
            .is_empty()
    }

    /// The script a manager runs is read where an option before it might
    /// take it as its value only where no word it might be names a script
    /// of the package; where one does, which it runs is refused by name.
    /// The controls: a script named right after the manager or `run`, or
    /// after an option that takes no value.
    #[test]
    fn a_script_a_manager_may_take_for_an_options_value_is_refused_by_name() {
        for script in ["npm run --loglevel warn lib", "pnpm --reporter silent lib"] {
            let refused = running(script).unwrap_err();
            assert_eq!(refused.reason, "build-arguments-not-served", "{script}");
        }
        for script in ["pnpm run lib", "npm run --silent lib", "yarn lib"] {
            assert!(follows(script), "{script}");
        }
    }

    /// A command that has the manager run a script of other packages
    /// (`pnpm -r build`, `npm run build --workspaces`, `yarn workspace foo
    /// run lib`), however the option is written, builds nothing of this
    /// package: it is read as running no tool here, as a monorepo's root
    /// runs its members' builds, each built by its own. A package the
    /// manager is told is this one (`pnpm --filter=.`, `-C .`) is this
    /// one's script. A script run with arguments, which npm,
    /// pnpm and Yarn hand it (`npm run lib extra`): what it is given is
    /// no word of its own. The controls: the script run alone, and a
    /// tool's own options after `exec`, read as the tool's.
    #[test]
    fn a_script_of_other_packages_runs_nothing_here_and_one_given_arguments_is_refused() {
        for script in [
            "pnpm --filter=foo lib",
            "pnpm --filter foo lib",
            "pnpm -F foo run lib",
            "pnpm -r lib",
            "pnpm -r run lib",
            "pnpm --recursive run lib",
            "pnpm --filter ./packages/** lib",
            "pnpm --dir=sub lib",
            "pnpm -C .. lib",
            "npm run lib --workspace foo",
            "npm run lib --workspace=foo",
            "npm run lib -w foo",
            "npm run lib --workspaces --if-present",
            "npm run lib -ws",
            "npm --prefix sub run lib",
            "npm --prefix=sub run lib",
            "yarn --cwd=sub lib",
            "yarn --cwd sub lib",
            "yarn workspace foo lib",
            "yarn workspace foo run lib",
            "yarn workspaces foreach -A run lib",
            "yarn workspaces foreach --all run lib",
            "pnpm --parallel run lib",
            "npm exec --workspaces -- tsc -p lib",
            "npm exec -ws -- tsc -p lib",
            "npm exec -w foo -- tsc -p lib",
            "npm x -ws tsc -p lib",
            "pnpm exec -r tsc -p lib",
            "pnpm exec --parallel tsc -p lib",
            "pnpm exec --filter foo tsc -p lib",
        ] {
            let read = running(script).unwrap().unwrap();
            assert!(!read.runs("tsc"), "{script}");
            assert!(read.values("tsc", &["-p"], false).is_empty(), "{script}");
            assert!(!read.runs("lib") && !read.runs("foo"), "{script}");
        }
        for (script, reason) in [
            ("npm run lib extra", "build-arguments-not-served"),
            ("npm run lib -- --outDir x", "build-arguments-not-served"),
            ("pnpm run lib --outDir x", "build-arguments-not-served"),
            ("yarn lib extra", "build-arguments-not-served"),
        ] {
            let refused = running(script).unwrap_err();
            assert_eq!(refused.reason, reason, "{script}");
        }
        for (script, followed) in [
            ("pnpm run lib", true),
            ("pnpm -C . lib", true),
            ("pnpm --filter=. lib", true),
            ("pnpm --filter . run lib", true),
            ("npm --prefix . run lib", true),
            ("yarn --cwd=./ lib", true),
            ("npm run lib", true),
            ("yarn lib", true),
            ("pnpm exec tsc --outDir x", false),
        ] {
            assert_eq!(follows(script), followed, "{script}");
        }
        for script in [
            "pnpm exec tsc -w -p x",
            "npm exec -- tsc -w -p x",
            "yarn dlx tsc -C x",
        ] {
            assert!(running(script).unwrap().unwrap().runs("tsc"), "{script}");
        }
    }
}
