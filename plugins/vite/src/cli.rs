//! Vite's command line, as Vite reads it: by cac 7 (`cacjs/cac` at
//! v7.1.1, 16499bf, which Vite 8.4.1 depends on, `^7.1.1`), whose fork of
//! mri reads the words, with the options Vite declares
//! (`packages/vite/src/node/cli.ts` at v8.4.1, eab6b3bb).

/// What a word gives an option, as cac's mri reads it.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(crate) enum Given<'a> {
    /// No word: the option alone, `true`, or `--no-` before it, `false`.
    Flag(bool),
    /// A word: after `=`, or the next word where it is no option.
    Word(&'a str),
}

/// The options declared to take no value, as cac tells mri of them: the
/// shortest of each option's names, and its others, each camelcased
/// (`--bypass-lock` is told as `bypassLock`); mri compares a name as it
/// is written. Every command's: Vite's own, and cac's `--help` and
/// `--version`.
const GLOBAL_FLAGS: [&str; 6] = ["clearScreen", "bypassLock", "h", "help", "v", "version"];

/// Vite's commands, in the order cac tries them: the names a command is
/// matched by, and the options it declares to take no value. The dev
/// server is the default command (`[root]`), matched by its aliases, or
/// by no command matching.
const COMMANDS: [(&[&str], &[&str]); 4] = [
    (
        &["serve", "dev"],
        &["cors", "strictPort", "force", "experimentalBundle"],
    ),
    (&["build"], &["emptyOutDir", "w", "watch", "app"]),
    (&["optimize"], &["force"]),
    (&["preview"], &["strictPort"]),
];

/// What a command that runs Vite runs.
#[derive(Debug, PartialEq, Eq)]
pub(crate) enum Vite<'a> {
    /// `vite build`: the words left after the command (a root), and each
    /// option, by its name camelcased as cac names it, with what it was
    /// given, in order.
    Build {
        args: Vec<&'a str>,
        options: Vec<(String, Given<'a>)>,
    },
    /// The dev server, or `vite preview`: neither ends.
    Serves,
    /// `vite optimize`, which builds nothing.
    Other,
    /// Help, or the version where no command is named, which cac prints
    /// in place of running any: by the option that asks for it.
    Prints(&'static str),
}

/// What `words`, what a command gives `vite`, run, as cac reads them:
/// each command is tried in turn, its words read with the options it
/// declares, and the last whose first word names it is run; the dev
/// server where none is. `None` where the words hold `--`: cac takes it
/// and every word after it out before it reads them, so they name no
/// command and no option, and a `--` of npm's, which npm takes out,
/// cannot be told from Vite's.
pub(crate) fn read(words: &[String]) -> Option<Vite<'_>> {
    if words.iter().any(|word| word == "--") {
        return None;
    }
    let mut run = Vite::Serves;
    let flags = |declared: &[&'static str]| -> Vec<&'static str> {
        GLOBAL_FLAGS.iter().chain(declared).copied().collect()
    };
    // The dev server is the default command: its options are read where
    // no command is matched.
    let mut read = mri(words, &flags(COMMANDS[0].1)).1;
    let mut matched = false;
    for (names, declared) in COMMANDS {
        let (args, options) = mri(words, &flags(declared));
        if !args.first().is_some_and(|first| names.contains(first)) {
            continue;
        }
        matched = true;
        read.clone_from(&options);
        run = match names[0] {
            "build" => Vite::Build {
                args: args[1..].to_vec(),
                options: options
                    .into_iter()
                    .map(|(name, given)| (camelcase(name), given))
                    .collect(),
            },
            "optimize" => Vite::Other,
            _ => Vite::Serves,
        };
    }
    // cac prints help whatever the command, and the version where none
    // was matched, the default's or none, and runs nothing.
    let asked = |names: [&str; 2]| {
        read.iter()
            .any(|(name, given)| names.contains(name) && *given != Given::Flag(false))
    };
    if asked(["h", "help"]) {
        return Some(Vite::Prints("--help"));
    }
    if !matched && asked(["v", "version"]) {
        return Some(Vite::Prints("--version"));
    }
    Some(run)
}

/// `words` as cac's mri reads them (`src/mri.ts`): the words that are
/// no option nor an option's value, and each option as written with what
/// it was given. An option takes the next word, where it is the last of
/// its word and the next is no option; one named in `flags` gives that
/// word back unless it is `true` or `false`. `--no-x` takes none, and of
/// `-abc` only the last takes one.
fn mri<'a>(words: &'a [String], flags: &[&str]) -> (Vec<&'a str>, Vec<(&'a str, Given<'a>)>) {
    let mut args = Vec::new();
    let mut options = Vec::new();
    let mut at = 0;
    while at < words.len() {
        let word = words[at].as_str();
        at += 1;
        let dashes = word.len() - word.trim_start_matches('-').len();
        if dashes == 0 {
            args.push(word);
            continue;
        }
        let rest = &word[dashes..];
        if let Some(name) = rest.strip_prefix("no-") {
            options.push((name, Given::Flag(false)));
            continue;
        }
        // mri looks for `=` from the second character of the name on.
        let eq = rest
            .char_indices()
            .skip(1)
            .find(|(_, c)| *c == '=')
            .map_or(rest.len(), |(found, _)| found);
        let name = &rest[..eq];
        let inline = rest.get(eq + 1..).unwrap_or("");
        let given = if !inline.is_empty() {
            Given::Word(inline)
        } else if at == words.len() || words[at].starts_with('-') {
            Given::Flag(true)
        } else {
            at += 1;
            Given::Word(&words[at - 1])
        };
        let names: Vec<&str> = if dashes == 2 {
            vec![name]
        } else {
            name.char_indices()
                .map(|(from, c)| &name[from..from + c.len_utf8()])
                .collect()
        };
        let last = names.len().saturating_sub(1);
        for (n, flag) in names.into_iter().enumerate() {
            let given = if n < last { Given::Flag(true) } else { given };
            let given = match given {
                Given::Word("true") if flags.contains(&flag) => Given::Flag(true),
                Given::Word("false") if flags.contains(&flag) => Given::Flag(false),
                Given::Word(word) if flags.contains(&flag) => {
                    args.push(word);
                    Given::Flag(true)
                }
                given => given,
            };
            options.push((flag, given));
        }
    }
    (args, options)
}

/// An option's name as cac gives it to Vite: camelcased (`out-dir` is
/// `outDir`) up to its first `.`, as cac's `/([a-z])-([a-z])/g` replaces:
/// a letter that ends one match begins no other (`a-b-c` is `aB-c`).
pub(crate) fn camelcase(name: &str) -> String {
    let (head, tail) = name
        .split_once('.')
        .map_or((name, None), |(head, tail)| (head, Some(tail)));
    let chars: Vec<char> = head.chars().collect();
    let mut out = String::new();
    let mut at = 0;
    while at < chars.len() {
        if let [first, '-', second, ..] = chars[at..] {
            if first.is_ascii_lowercase() && second.is_ascii_lowercase() {
                out.push(first);
                out.push(second.to_ascii_uppercase());
                at += 3;
                continue;
            }
        }
        out.push(chars[at]);
        at += 1;
    }
    if let Some(tail) = tail {
        out.push('.');
        out.push_str(tail);
    }
    out
}

/// Whether a value cac's mri reads as a number is written as that
/// number: an integer of no leading zero, exact in a double (at most 15
/// digits), whose `String(+val)` is the word itself, so that Vite reads
/// it as written.
pub(crate) fn canonical(value: &str) -> bool {
    (value == "0" || !value.starts_with('0'))
        && !value.is_empty()
        && value.len() <= 15
        && value.chars().all(|c| c.is_ascii_digit())
}

/// Whether cac's mri reads a value as a number (`Number.isFinite(+val)`),
/// which Vite is then given in its place: JavaScript's reading of a
/// string as a number, of which none but a decimal, `0x`, `0o` or `0b`
/// literal, or no word at all, is finite.
pub(crate) fn numeric(value: &str) -> bool {
    let value = value.trim_matches(|c: char| c.is_whitespace() || c == '\u{feff}');
    if value.is_empty() {
        return true;
    }
    for (prefix, radix) in [("0x", 16), ("0o", 8), ("0b", 2)] {
        if let Some(digits) = value
            .get(..2)
            .filter(|head| head.eq_ignore_ascii_case(prefix))
            .and_then(|_| value.get(2..))
        {
            return !digits.is_empty()
                && digits.chars().all(|c| c.is_digit(radix))
                && digits
                    .chars()
                    .try_fold(0f64, |n, c| {
                        let n = n * f64::from(radix) + f64::from(c.to_digit(radix)?);
                        n.is_finite().then_some(n)
                    })
                    .is_some();
        }
    }
    let unsigned = value.strip_prefix(['+', '-']).unwrap_or(value);
    let (mantissa, exponent) = unsigned
        .split_once(['e', 'E'])
        .map_or((unsigned, None), |(mantissa, exponent)| {
            (mantissa, Some(exponent))
        });
    let (whole, fraction) = mantissa.split_once('.').unwrap_or((mantissa, ""));
    let digits = |part: &str| part.chars().all(|c| c.is_ascii_digit());
    let decimal = (!whole.is_empty() || !fraction.is_empty())
        && digits(whole)
        && digits(fraction)
        && exponent.is_none_or(|exponent| {
            let exponent = exponent.strip_prefix(['+', '-']).unwrap_or(exponent);
            !exponent.is_empty() && digits(exponent)
        });
    decimal && value.parse::<f64>().is_ok_and(f64::is_finite)
}

#[cfg(test)]
mod tests {
    use super::{camelcase, read, Given, Vite};

    fn words(line: &str) -> Vec<String> {
        line.split_whitespace().map(str::to_string).collect()
    }

    /// What a line runs, as cac reads it: build, serves or other.
    fn runs(line: &str) -> &'static str {
        match read(&words(line)) {
            Some(Vite::Build { .. }) => "build",
            Some(Vite::Serves) => "serves",
            Some(Vite::Other) => "other",
            Some(Vite::Prints(option)) => option,
            None => "unread",
        }
    }

    /// A command is the first word left once the options and what they
    /// take are read, as cac reads them for each command: an option that
    /// declares no value, of the command or every command's, gives the
    /// next word back; any other option takes it, so before `build` the
    /// dev server's options and those cac is not told take no value of
    /// take it, and the dev server runs (`build` its root). The controls:
    /// the options of `build` and every command's that take no value
    /// before it, and `true` or `false` they take.
    #[test]
    fn a_command_is_read_as_cac_reads_it() {
        for line in [
            "build",
            "--clearScreen build",
            "--clearScreen false build",
            "--clearScreen=false build",
            "--app build",
            "--emptyOutDir build",
            "-w build",
            "--watch build",
            "-v build",
            "--bypassLock build",
            "--mode lib build",
            "-m lib build",
            "-l info build",
            "--debug=vite build",
            "--no-force build",
            "build --port 3000",
            "--port 3000 build",
            "-wm lib build",
        ] {
            assert_eq!(runs(line), "build", "vite {line}");
        }
        for line in [
            "",
            "--force build",
            "--bypass-lock build",
            "--cors build",
            "--strictPort build",
            "--experimentalBundle build",
            "--debug build",
            "--clear-screen build",
            "-mw lib build",
            "--port 3000",
            "dev",
            "serve",
            "preview",
            "--strictPort preview",
            "--outDir out preview",
        ] {
            assert_eq!(runs(line), "serves", "vite {line}");
        }
        assert_eq!(runs("optimize"), "other");
        assert_eq!(runs("-v"), "--version");
        assert_eq!(runs("--help=x build"), "--help");
        assert_eq!(runs("--no-help build"), "build");
        assert_eq!(runs("--force optimize"), "other");
    }

    /// cac takes `--` and what follows out of the words before it reads
    /// them, so `vite -- build` runs the dev server, and a `--` npm takes
    /// out cannot be told from it: the words are not read.
    #[test]
    fn words_that_hold_a_double_dash_are_not_read() {
        for line in [
            "-- build",
            "build --",
            "--mode lib -- build",
            "build -- --outDir x",
        ] {
            assert_eq!(runs(line), "unread", "vite {line}");
        }
    }

    /// What `build` is given: a root, and each option by the name Vite
    /// reads it by, with its value.
    #[test]
    fn what_build_is_given_is_read_by_the_names_vite_reads() {
        let given =
            words("--clearScreen false -wm=lib build sub --out-dir dist/x --ssr --sourcemap");
        let Some(Vite::Build { args, options }) = read(&given) else {
            panic!("no build");
        };
        assert_eq!(args, ["sub"]);
        assert_eq!(
            options,
            [
                ("clearScreen".to_string(), Given::Flag(false)),
                ("w".to_string(), Given::Flag(true)),
                ("m".to_string(), Given::Word("lib")),
                ("outDir".to_string(), Given::Word("dist/x")),
                ("ssr".to_string(), Given::Flag(true)),
                ("sourcemap".to_string(), Given::Flag(true)),
            ]
        );
        assert_eq!(camelcase("empty-out-dir"), "emptyOutDir");
        assert_eq!(camelcase("out-Dir"), "out-Dir");
        assert_eq!(camelcase("env.some-thing"), "env.some-thing");
        // cac's /([a-z])-([a-z])/g takes a letter once: of `a-b-c` the
        // `b` that ends one match begins no other.
        assert_eq!(camelcase("a-b-c"), "aB-c");
        assert_eq!(camelcase("out-dir-x"), "outDirX");
    }
}
