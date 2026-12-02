//! A package's build as `npm run build` runs it, read by its words alone:
//! the build script, the hooks npm runs around it (`prebuild`,
//! `postbuild`), and each script it runs by name (`npm run build:esm`),
//! with that one's hooks, each once. Nothing of it is read as commands,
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

impl Build {
    /// The build of `package`: none where it has no build script.
    #[must_use]
    pub fn of(package: &Package) -> Option<Self> {
        package.scripts.get("build")?;
        let mut words = Vec::new();
        let mut begins = Vec::new();
        let mut read = BTreeSet::new();
        // Each script to read, and whether what runs it runs its hooks:
        // npm does (`npm run build`, as the compile runs the build);
        // pnpm, and Yarn from its second version, do not.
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
                    for (at, word) in these.iter().enumerate().skip(1) {
                        let before = these[at - 1].as_str();
                        let runner = if ["run", "run-script"].contains(&before) && at > 1 {
                            these[at - 2].as_str()
                        } else {
                            before
                        };
                        let named = ["run", "run-script", "yarn", "pnpm"].contains(&before);
                        if named && package.scripts.contains_key(word) {
                            next.push_back((word.clone(), runner == "npm"));
                        }
                    }
                    begins.push(words.len());
                    words.extend(these);
                }
            }
        }
        Some(Self { words, begins })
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

    fn build(scripts: &str) -> Option<Build> {
        let package: Package =
            serde_json::from_str(&format!(r#"{{"name":"web","scripts":{{{scripts}}}}}"#)).unwrap();
        Build::of(&package)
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
    /// does; pnpm, and Yarn from its second version, do not. The control:
    /// the build's own hooks, which npm runs for `npm run build`.
    #[test]
    fn hooks_are_read_where_the_package_manager_runs_them() {
        let read = build(
            r#""build":"npm run a && pnpm run b && yarn c && pnpm d","prebuild":"tsc -p p0","prea":"tsc -p p1","a":"x","preb":"tsc -p p2","b":"x","prec":"tsc -p p3","c":"x","pred":"tsc -p p4","d":"x""#,
        )
        .unwrap();
        let mut projects = read.values("tsc", &["-p"], false);
        projects.sort_unstable();
        assert_eq!(projects, ["p0", "p1"]);
    }
}
