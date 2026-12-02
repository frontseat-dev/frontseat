//! A JavaScript tool's command line as cac, which tsdown's and Vite's
//! are, parses it (cac 7.1.1, over its own mri): each option by its long
//! name, camel-cased, a dotted one nested, `--no-x` false, a value that
//! JavaScript reads as a finite number a number, and an option the tool
//! says is a boolean followed by no value; and the words that are no
//! option's, in order. A tool is told what its options are (`Cli`), as
//! its own command line tells cac.

/// What an option of a command line is given, as cac gives it, written
/// as JSON for the tool's own API to be given.
#[derive(Debug, Clone, PartialEq)]
pub enum Value {
    /// `--minify`, `--no-config`.
    Bool(bool),
    /// `--concurrency 4`, as JavaScript writes the number.
    Number(String),
    /// `--out-dir lib`.
    Text(String),
    /// An option given more than once.
    List(Vec<Value>),
    /// A dotted option's keys (`--env.API_URL x`).
    Object(Vec<(String, Value)>),
}

impl Value {
    /// The value a word of the command gives an option, as mri reads it:
    /// a number where JavaScript reads it as a finite one.
    fn of(word: &str) -> Self {
        match word.trim().parse::<f64>() {
            Ok(number) if number.is_finite() && !word.trim().is_empty() => {
                Self::Number(format!("{number}"))
            }
            _ => Self::Text(word.to_string()),
        }
    }

    /// Whether JavaScript takes it for true: anything but `false`.
    #[must_use]
    pub fn truthy(&self) -> bool {
        !matches!(self, Self::Bool(false))
    }

    /// The last of what an option given more than once was given, as
    /// a tool that takes the last one reads it (Vite).
    #[must_use]
    pub fn last(self) -> Self {
        match self {
            Self::List(mut values) => values.pop().unwrap_or(Self::Bool(true)),
            value => value,
        }
    }

    /// It as JSON.
    #[must_use]
    pub fn json(&self) -> String {
        let mut out = String::new();
        self.write(&mut out);
        out
    }

    fn write(&self, out: &mut String) {
        match self {
            Self::Bool(value) => out.push_str(if *value { "true" } else { "false" }),
            Self::Number(number) => out.push_str(number),
            Self::Text(text) => string(text, out),
            Self::List(values) => {
                out.push('[');
                for (i, value) in values.iter().enumerate() {
                    if i > 0 {
                        out.push(',');
                    }
                    value.write(out);
                }
                out.push(']');
            }
            Self::Object(fields) => {
                out.push('{');
                for (i, (key, value)) in fields.iter().enumerate() {
                    if i > 0 {
                        out.push(',');
                    }
                    string(key, out);
                    out.push(':');
                    value.write(out);
                }
                out.push('}');
            }
        }
    }
}

/// A word as a JSON string.
fn string(word: &str, out: &mut String) {
    out.push('"');
    for c in word.chars() {
        match c {
            '"' => out.push_str("\\\""),
            '\\' => out.push_str("\\\\"),
            c if u32::from(c) < 0x20 => out.push_str(&format!("\\u{:04x}", u32::from(c))),
            c => out.push(c),
        }
    }
    out.push('"');
}

/// A name as cac camel-cases it (`out-dir` is `outDir`): as
/// `/([a-z])-([a-z])/g` replaces, from the left, each match after the one
/// before it.
fn camel(name: &str) -> String {
    let chars: Vec<char> = name.chars().collect();
    let mut out = String::with_capacity(name.len());
    let mut i = 0;
    while i < chars.len() {
        let joined = chars[i].is_ascii_lowercase()
            && chars.get(i + 1) == Some(&'-')
            && chars.get(i + 2).is_some_and(char::is_ascii_lowercase);
        if joined {
            out.push(chars[i]);
            out.push(chars[i + 2].to_ascii_uppercase());
            i += 3;
        } else {
            out.push(chars[i]);
            i += 1;
        }
    }
    out
}

/// Sets `value` at the dotted `path` of `fields`, as cac sets a dotted
/// option, where it names no key JavaScript reads otherwise: a value set
/// again becomes a list, as mri makes one.
fn set(fields: &mut Vec<(String, Value)>, path: &[String], value: Value) {
    let Some((key, rest)) = path.split_first() else {
        return;
    };
    if ["__proto__", "constructor", "prototype"].contains(&key.as_str()) {
        return;
    }
    let at = fields.iter().position(|(written, _)| written == key);
    if rest.is_empty() {
        match at {
            Some(at) => {
                let old = std::mem::replace(&mut fields[at].1, Value::Bool(false));
                fields[at].1 = match old {
                    Value::List(mut values) => {
                        values.push(value);
                        Value::List(values)
                    }
                    old => Value::List(vec![old, value]),
                };
            }
            None => fields.push((key.clone(), value)),
        }
        return;
    }
    let at = match at {
        Some(at) if matches!(fields[at].1, Value::Object(_)) => at,
        Some(at) => {
            fields[at].1 = Value::Object(Vec::new());
            at
        }
        None => {
            fields.push((key.clone(), Value::Object(Vec::new())));
            fields.len() - 1
        }
    };
    if let Value::Object(inner) = &mut fields[at].1 {
        set(inner, rest, value);
    }
}

/// What a tool's command line says of its options, as it tells cac.
pub struct Cli<'a> {
    /// The options that are booleans to mri: the first of each boolean
    /// option's names, the shortest, camel-cased, and its short name.
    pub booleans: &'a [&'a str],
    /// Each short name, and the long name it is.
    pub short: &'a [(&'a str, &'a str)],
    /// Whether what follows a dot is camel-cased too, as tsdown does,
    /// but beneath the options named here, whose keys are the user's.
    pub nested: Option<&'a [&'a str]>,
}

/// A command line as cac parsed it.
#[derive(Debug, Default, PartialEq)]
pub struct Parsed {
    /// The options, by long name, in the order they were first given.
    pub options: Vec<(String, Value)>,
    /// The words that are no option's.
    pub words: Vec<String>,
}

impl Parsed {
    /// Takes the option of `name` out, where it was given.
    pub fn take(&mut self, name: &str) -> Option<Value> {
        let at = self.options.iter().position(|(key, _)| key == name)?;
        Some(self.options.remove(at).1)
    }

    /// Sets the option of `name`, over whatever it was given.
    pub fn put(&mut self, name: &str, value: Value) {
        self.take(name);
        self.options.push((name.to_string(), value));
    }
}

impl Cli<'_> {
    /// `arguments` as cac parses them, up to a `--`.
    #[must_use]
    pub fn parse(&self, arguments: &[String]) -> Parsed {
        let mut parsed = Parsed::default();
        let mut words = arguments.iter().peekable();
        while let Some(word) = words.next() {
            if word == "--" {
                break;
            }
            let dashes = word.chars().take_while(|c| *c == '-').count();
            if dashes == 0 {
                parsed.words.push(word.clone());
                continue;
            }
            let written = &word[dashes..];
            if let Some(negated) = written.strip_prefix("no-") {
                set(&mut parsed.options, &self.path(negated), Value::Bool(false));
                continue;
            }
            let (name, given) = match written.split_once('=') {
                Some((name, value)) if !value.is_empty() => (name, Some(value.to_string())),
                Some((name, _)) => (name, None),
                None => (written, None),
            };
            let value = given.or_else(|| words.next_if(|next| !next.starts_with('-')).cloned());
            let names: Vec<String> = if dashes == 2 {
                vec![name.to_string()]
            } else {
                name.chars().map(String::from).collect()
            };
            for (i, flag) in names.iter().enumerate() {
                let given = if i + 1 < names.len() {
                    None
                } else {
                    value.clone()
                };
                let long = self
                    .short
                    .iter()
                    .find_map(|(short, long)| (short == flag).then_some(*long));
                let boolean = self.booleans.contains(&flag.as_str())
                    || long.is_some_and(|long| self.booleans.contains(&long));
                let value = match given {
                    None => Value::Bool(true),
                    Some(given) if boolean => match given.as_str() {
                        "true" => Value::Bool(true),
                        "false" => Value::Bool(false),
                        _ => {
                            parsed.words.push(given);
                            Value::Bool(true)
                        }
                    },
                    Some(given) => Value::of(&given),
                };
                set(&mut parsed.options, &self.path(long.unwrap_or(flag)), value);
            }
        }
        parsed
    }

    /// The keys of a dotted option's name: the first camel-cased, as cac
    /// does, and the rest too where the tool does so (`nested`).
    fn path(&self, name: &str) -> Vec<String> {
        let mut keys = name.split('.');
        let first = camel(keys.next().unwrap_or_default());
        let deep = self
            .nested
            .is_some_and(|verbatim| !verbatim.contains(&first.as_str()));
        std::iter::once(first)
            .chain(keys.map(|key| if deep { camel(key) } else { key.to_string() }))
            .collect()
    }
}

#[cfg(test)]
mod tests {
    use super::{Cli, Value};

    /// A command line is read as cac reads it with the tool's options:
    /// long names camel-cased, short ones by their long name, a boolean
    /// option given no value, numbers, `--no-`, repeats and dotted
    /// options, nested beneath what the tool camel-cases; the control: a
    /// tool that nests nothing keeps a dotted option's keys as written.
    #[test]
    fn a_command_line_is_read_as_cac_reads_it() {
        let words = |line: &str| line.split(' ').map(String::from).collect::<Vec<_>>();
        let tool = Cli {
            booleans: &["minify", "w", "watch"],
            short: &[("d", "outDir"), ("w", "watch")],
            nested: Some(&["env"]),
        };
        let parsed = tool.parse(&words(
            "src/a.ts --minify src/b.ts -d lib --out-dir=out --concurrency 4 --no-clean --deps.never-bundle x --env.API_URL y -- --ignored",
        ));
        assert_eq!(parsed.words, ["src/a.ts", "src/b.ts"]);
        let json = Value::Object(parsed.options).json();
        assert_eq!(
            json,
            r#"{"minify":true,"outDir":["lib","out"],"concurrency":4,"clean":false,"deps":{"neverBundle":"x"},"env":{"API_URL":"y"}}"#
        );
        let flat = Cli {
            booleans: &[],
            short: &[],
            nested: None,
        };
        assert_eq!(
            Value::Object(flat.parse(&words("--deps.never-bundle x")).options).json(),
            r#"{"deps":{"never-bundle":"x"}}"#
        );
    }
}
