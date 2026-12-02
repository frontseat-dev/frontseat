//! A package's script as the shell npm runs it with reads it: the
//! commands it runs one after another, each its words, quotes read as the
//! shell reads them, and the program each runs through the wrappers
//! packages commonly write before it (`npx`, `npm exec`, `pnpm exec`,
//! `yarn`, `cross-env`, `env`, an assignment).

/// One command of a script: what it sets in the environment of the
/// program it runs, the program, and the program's arguments.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Run {
    /// What the command sets in the program's environment, in order:
    /// `NODE_ENV=production tsc`, `cross-env NODE_ENV=production tsc`.
    pub environment: Vec<(String, String)>,
    /// The program, as the script names it once its wrappers are read:
    /// `tsc` of `npx tsc`.
    pub program: String,
    /// The program's arguments, unquoted.
    pub arguments: Vec<String>,
}

/// Whether `script` names `program` as a word of it, quoted or not: what
/// says a script may run it, before [`commands`] reads it.
#[must_use]
pub fn mentions(script: &str, program: &str) -> bool {
    script
        .split(|c: char| c.is_whitespace() || "&|;()'\"`".contains(c))
        .any(|word| word == program)
}

/// The commands `script` runs, one after another, each only where the one
/// before it succeeded (`a && b`), as the shell npm runs a script with
/// reads it: words split at white space, single quotes holding what they
/// hold, double quotes holding what they hold where it is no expansion or
/// escape. Anything else the shell reads otherwise than as words of
/// commands run so (`|`, `||`, `;`, `&`, a redirection, a subshell, an
/// expansion, an escape, a comment, a home directory's `~`) is refused,
/// saying what it is, since what such a script runs is not read here.
pub fn commands(script: &str) -> Result<Vec<Run>, String> {
    let mut commands = Vec::new();
    let mut words: Vec<Word> = Vec::new();
    let mut word: Option<Word> = None;
    let mut chars = script.chars().peekable();
    while let Some(c) = chars.next() {
        match c {
            '\'' => {
                let word = word.get_or_insert_with(Word::default);
                word.quoted.get_or_insert(word.text.len());
                loop {
                    match chars.next() {
                        Some('\'') => break,
                        Some(c) => word.text.push(c),
                        None => return Err("a quote that is not closed".into()),
                    }
                }
            }
            '"' => {
                let word = word.get_or_insert_with(Word::default);
                word.quoted.get_or_insert(word.text.len());
                loop {
                    match chars.next() {
                        Some('"') => break,
                        Some('$' | '`' | '\\') => {
                            return Err("an expansion or an escape within double quotes".into())
                        }
                        Some(c) => word.text.push(c),
                        None => return Err("a quote that is not closed".into()),
                    }
                }
            }
            '&' if chars.peek() == Some(&'&') => {
                chars.next();
                words.extend(word.take());
                commands.push(run(std::mem::take(&mut words))?);
            }
            c if c.is_whitespace() && c != '\n' => words.extend(word.take()),
            '#' | '~' if word.is_none() => {
                return Err(format!(
                    "{c} at the start of a word, which the shell reads otherwise"
                ))
            }
            '|' | '&' | ';' | '<' | '>' | '(' | ')' | '$' | '`' | '\\' | '\n' => {
                return Err(format!(
                    "{}, which the shell reads otherwise than as a word",
                    c.escape_default()
                ))
            }
            c => word.get_or_insert_with(Word::default).text.push(c),
        }
    }
    words.extend(word.take());
    commands.push(run(words)?);
    Ok(commands)
}

/// A word of a script as the shell reads it, and where in it a quote
/// first began: an assignment is a name and an `=` before any quote.
#[derive(Default)]
struct Word {
    text: String,
    quoted: Option<usize>,
}

impl Word {
    /// The name and value this word assigns, where it is an assignment
    /// (`NODE_ENV=production`).
    fn assignment(&self) -> Option<(String, String)> {
        let (name, value) = self.text.split_once('=')?;
        let named = name
            .chars()
            .enumerate()
            .all(|(i, c)| c == '_' || c.is_ascii_alphabetic() || (i > 0 && c.is_ascii_digit()));
        (!name.is_empty() && named && self.quoted.is_none_or(|at| at > name.len()))
            .then(|| (name.to_string(), value.to_string()))
    }
}

/// The command of `words`, its wrappers read through to the program they
/// run. A command of no words (`&& &&`) is refused.
fn run(words: Vec<Word>) -> Result<Run, String> {
    let mut environment = Vec::new();
    let mut words = words.into_iter().peekable();
    let mut assigning = true;
    let mut rest: Vec<String> = Vec::new();
    while let Some(word) = words.next() {
        if assigning {
            if let Some(assigned) = word.assignment() {
                environment.push(assigned);
                continue;
            }
            if word.quoted.is_none() && ["cross-env", "env"].contains(&word.text.as_str()) {
                continue;
            }
        }
        assigning = false;
        rest.push(word.text);
    }
    let mut rest = rest.into_iter();
    let Some(mut program) = rest.next() else {
        return Err("a command of no words".into());
    };
    let mut arguments: Vec<String> = rest.collect();
    // What runs a program of the package's installation, read through to
    // it: npx and npm exec (npm x), pnpm exec, yarn and yarn run.
    loop {
        let skip = match (program.as_str(), arguments.first().map(String::as_str)) {
            ("npx", _) => 0,
            ("npm", Some("exec" | "x")) | ("pnpm" | "yarn", Some("run" | "exec")) => 1,
            ("pnpm" | "yarn", Some(first)) if !first.starts_with('-') => 0,
            _ => break,
        };
        let mut given = arguments.split_off(skip).into_iter();
        let mut next = None;
        while let Some(word) = given.next() {
            match word.as_str() {
                "--" => {
                    next = given.next();
                    break;
                }
                "-p" | "--package" => {
                    given.next();
                }
                "-c" | "--call" => {
                    return Err(format!("{program} given a command line to run"));
                }
                option if option.starts_with('-') => {}
                _ => {
                    next = Some(word);
                    break;
                }
            }
        }
        let Some(next) = next else {
            return Err(format!("{program} given no program to run"));
        };
        program = next;
        arguments = given.collect();
    }
    Ok(Run {
        environment,
        program,
        arguments,
    })
}

#[cfg(test)]
mod tests {
    use super::{commands, mentions, Run};

    fn run(environment: &[(&str, &str)], program: &str, arguments: &[&str]) -> Run {
        Run {
            environment: environment
                .iter()
                .map(|(name, value)| ((*name).into(), (*value).into()))
                .collect(),
            program: program.into(),
            arguments: arguments.iter().map(|word| (*word).into()).collect(),
        }
    }

    /// A script's commands are read as the shell reads them, one after
    /// another, quotes held and wrappers read through to the program;
    /// the controls: what the shell reads otherwise is refused, saying
    /// what.
    #[test]
    fn a_script_is_read_as_the_shell_reads_it() {
        for (script, read) in [
            ("tsc", vec![run(&[], "tsc", &[])]),
            (
                "tsc -p tsconfig.esm.json && tsc -p tsconfig.cjs.json",
                vec![
                    run(&[], "tsc", &["-p", "tsconfig.esm.json"]),
                    run(&[], "tsc", &["-p", "tsconfig.cjs.json"]),
                ],
            ),
            (
                r#"tsdown 'src/*.ts' -p "tsconfig.build.json" --define:x='"y z"'"#,
                vec![run(
                    &[],
                    "tsdown",
                    &[
                        "src/*.ts",
                        "-p",
                        "tsconfig.build.json",
                        "--define:x=\"y z\"",
                    ],
                )],
            ),
            ("npx tsc --noEmit", vec![run(&[], "tsc", &["--noEmit"])]),
            (
                "npx --no-install -p typescript tsc",
                vec![run(&[], "tsc", &[])],
            ),
            ("npm exec -- tsc -b", vec![run(&[], "tsc", &["-b"])]),
            ("pnpm exec tsc", vec![run(&[], "tsc", &[])]),
            ("yarn tsc", vec![run(&[], "tsc", &[])]),
            ("yarn run tsc", vec![run(&[], "tsc", &[])]),
            ("pnpm tsc", vec![run(&[], "tsc", &[])]),
            (
                "cross-env NODE_ENV=production tsdown",
                vec![run(&[("NODE_ENV", "production")], "tsdown", &[])],
            ),
            (
                "NODE_ENV=\"a b\" npx tsdown",
                vec![run(&[("NODE_ENV", "a b")], "tsdown", &[])],
            ),
            (
                "rimraf dist && tsc",
                vec![run(&[], "rimraf", &["dist"]), run(&[], "tsc", &[])],
            ),
            ("tsc --outDir=a=b", vec![run(&[], "tsc", &["--outDir=a=b"])]),
            ("'A=b' tsc", vec![run(&[], "A=b", &["tsc"])]),
        ] {
            assert_eq!(commands(script), Ok(read), "{script}");
        }
        for (script, why) in [
            ("tsc | tee x", "|"),
            ("tsc || true", "|"),
            ("tsc; tsc", ";"),
            ("tsc &", "&"),
            ("tsc > out", ">"),
            ("(tsc)", "("),
            ("tsc -p $P", "$"),
            ("tsc -p \"$P\"", "expansion"),
            ("tsc 'open", "not closed"),
            ("tsc # a comment", "#"),
            ("tsc ~/x", "~"),
            ("tsc && && tsc", "no words"),
            ("npx -c 'tsc'", "command line"),
            ("npx", "no program"),
            ("tsc a\\ b", "\\\\"),
        ] {
            let refused = commands(script).expect_err(script);
            assert!(refused.contains(why), "{script}: {refused}");
        }
        assert!(mentions("rimraf dist && npx tsc", "tsc"));
        assert!(mentions("sh -c 'tsc'", "tsc"));
        assert!(!mentions("vue-tsc --build", "tsc"));
    }
}
