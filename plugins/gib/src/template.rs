//! A build file's parameters, filled as gib fills them before it reads
//! the file: a port of gib's `gib/buildfile/template.go` (v0.5.0), which
//! is commons-text's StringSubstitutorReader over a StringSubstitutor that
//! fails on a variable it cannot resolve, as Jib reads a build file. It
//! is held to gib's own cases (`testdata/substitute.json`, gib's golden
//! of what Jib makes of each).

use std::collections::BTreeMap;

/// A build file's text with its parameters filled, and the line of the
/// file each of its lines begins on: what is read of it is said where
/// it is written.
pub(crate) struct Filled {
    pub(crate) text: String,
    lines: Vec<i32>,
}

impl Filled {
    /// The line of the file that a line of the filled text, from 1,
    /// begins on; past its end, the last.
    pub(crate) fn line(&self, filled: u64) -> i32 {
        let index = usize::try_from(filled)
            .unwrap_or(usize::MAX)
            .saturating_sub(1);
        self.lines
            .get(index)
            .or(self.lines.last())
            .copied()
            .unwrap_or(1)
    }
}

/// Fills a build file's parameters. The text passes through until a
/// variable starts, `${` or the escaped `$${`, is read on to the `}` that
/// balances it, and that stretch alone is substituted; a stretch that
/// never balances is substituted with the rest of the text.
#[cfg(test)]
pub(crate) fn substitute(text: &str, params: &BTreeMap<String, String>) -> Result<String, String> {
    fill(text, params).map(|filled| filled.text)
}

/// Fills a build file's parameters as [`substitute`] does, keeping the
/// line of the file each line of what it makes begins on: a line of the
/// text passed through is its own, and one that a filled stretch begins
/// is the line the stretch began on.
pub(crate) fn fill(text: &str, params: &BTreeMap<String, String>) -> Result<Filled, String> {
    let text = text.as_bytes();
    let mut out = Lines {
        bytes: Vec::with_capacity(text.len()),
        lines: vec![1],
        text,
        at: 0,
        line: 1,
    };
    let mut i = 0;
    while i < text.len() {
        let mut j = i;
        while j < text.len() && !text[j..].starts_with(b"${") && !text[j..].starts_with(b"$${") {
            j += 1;
        }
        out.passed(i, j);
        if j == text.len() {
            break;
        }
        let Some(end) = balanced(text, j) else {
            out.filled(j, &replace(&text[j..], params)?);
            break;
        };
        // The reader substitutes the stretch with the character after
        // it, which no substitution changes, and then reads on from that
        // character.
        let segment = &text[j..(end + 1).min(text.len())];
        let replaced = replace(segment, params)?;
        out.filled(j, &replaced[..replaced.len() - (segment.len() - (end - j))]);
        i = end;
    }
    Ok(Filled {
        text: String::from_utf8(out.bytes).map_err(|error| error.to_string())?,
        lines: out.lines,
    })
}

/// What filling makes, and the line of the file each of its lines
/// begins on, as it is made from the start of the file to its end.
struct Lines<'a> {
    bytes: Vec<u8>,
    lines: Vec<i32>,
    text: &'a [u8],
    /// How far into the file its lines are counted, and the line there.
    at: usize,
    line: i32,
}

impl Lines<'_> {
    /// The line of the file a byte of it is on, counted on from the last
    /// asked, which is never further.
    fn of(&mut self, position: usize) -> i32 {
        let counted = self.text[self.at..position]
            .iter()
            .filter(|byte| **byte == b'\n')
            .count();
        self.line = self
            .line
            .saturating_add(i32::try_from(counted).unwrap_or(i32::MAX));
        self.at = position;
        self.line
    }

    /// The file's text from one byte to another, passed through.
    fn passed(&mut self, from: usize, to: usize) {
        for position in from..to {
            let byte = self.text[position];
            self.bytes.push(byte);
            if byte == b'\n' {
                let line = self.of(position).saturating_add(1);
                self.lines.push(line);
            }
        }
    }

    /// What a stretch of the file that begins at a byte was filled with.
    fn filled(&mut self, from: usize, with: &[u8]) {
        let line = self.of(from);
        for byte in with {
            self.bytes.push(*byte);
            if *byte == b'\n' {
                self.lines.push(line);
            }
        }
    }
}

/// The end of the variable that starts at `j`, just past the `}` that
/// closes it, counting each `${` and `$${` before it as one more to
/// close; none where the text ends first.
fn balanced(s: &[u8], j: usize) -> Option<usize> {
    let mut pos = j + 2;
    if s[j + 1] == b'$' {
        pos += 1;
    }
    let mut open = 1;
    while pos < s.len() {
        if s[pos] == b'}' {
            open -= 1;
            pos += 1;
            if open == 0 {
                return Some(pos);
            }
        } else if s[pos..].starts_with(b"${") {
            open += 1;
            pos += 2;
        } else if s[pos..].starts_with(b"$${") {
            open += 1;
            pos += 3;
        } else {
            pos += 1;
        }
    }
    None
}

/// StringSubstitutor.replace, with `${` and `}` around a name, `:-`
/// before a default, `$` escaping, values substituted in turn, and no
/// substitution inside a name.
fn replace(s: &[u8], params: &BTreeMap<String, String>) -> Result<Vec<u8>, String> {
    let mut replacer = Replacer {
        b: s.to_vec(),
        params,
        prior: None,
    };
    replacer.substitute(0, s.len())?;
    Ok(replacer.b)
}

struct Replacer<'a> {
    b: Vec<u8>,
    params: &'a BTreeMap<String, String>,
    prior: Option<Vec<String>>,
}

impl Replacer<'_> {
    fn prefix_at(&self, pos: usize, end: usize) -> bool {
        pos + 1 < end && self.b[pos] == b'$' && self.b[pos + 1] == b'{'
    }

    /// Substitutes in `b[offset..offset + length]` and gives the change in
    /// its length.
    fn substitute(&mut self, offset: usize, length: usize) -> Result<isize, String> {
        let mut change: isize = 0;
        let mut end = offset + length;
        let mut pos = offset;
        let mut escape: Option<usize> = None;
        'outer: while pos < end {
            if !self.prefix_at(pos, end) {
                pos += 1;
                continue;
            }
            if pos > offset && self.b[pos - 1] == b'$' {
                escape = Some(pos - 1);
            }
            let start = pos;
            pos += 2;
            while pos < end {
                if self.b[pos] != b'}' {
                    pos += 1;
                    continue;
                }
                if let Some(at) = escape.take() {
                    self.b.remove(at);
                    change -= 1;
                    end -= 1;
                    pos = start + 1;
                    continue 'outer;
                }
                let expression = String::from_utf8_lossy(&self.b[start + 2..pos]).into_owned();
                pos += 1;
                let stop = pos;
                let (mut name, mut default) = (expression.clone(), None);
                let bytes = expression.as_bytes();
                for i in 0..bytes.len() {
                    if bytes[i..].starts_with(b"${") {
                        break;
                    }
                    if bytes[i..].starts_with(b":-") {
                        name = expression[..i].to_string();
                        default = Some(expression[i + 2..].to_string());
                        break;
                    }
                }
                let prior = self.prior.get_or_insert_with(|| {
                    let until = (offset + length).min(self.b.len());
                    vec![String::from_utf8_lossy(&self.b[offset..until]).into_owned()]
                });
                if prior.contains(&name) {
                    return Err(format!(
                        "Infinite loop in property interpolation of {}: {}",
                        prior[0],
                        prior[1..].join("->")
                    ));
                }
                prior.push(name.clone());
                let Some(value) = self.params.get(&name).cloned().or(default) else {
                    return Err(format!(
                        "Cannot resolve variable '{name}' (enableSubstitutionInVariables=false)."
                    ));
                };
                self.b.splice(start..stop, value.bytes());
                let mut c = self.substitute(start, value.len())?;
                c += value.len() as isize - (stop - start) as isize;
                pos = pos.wrapping_add_signed(c);
                end = end.wrapping_add_signed(c);
                change += c;
                if let Some(prior) = self.prior.as_mut() {
                    prior.pop();
                }
                break;
            }
        }
        Ok(change)
    }
}

#[cfg(test)]
mod tests {
    use super::substitute;
    use serde::Deserialize;
    use std::collections::BTreeMap;

    #[derive(Deserialize)]
    struct Golden {
        params: BTreeMap<String, String>,
        cases: Vec<Case>,
    }

    #[derive(Deserialize)]
    struct Case {
        #[serde(rename = "in")]
        input: String,
        out: Option<String>,
        err: Option<String>,
    }

    /// Every case of gib's own golden, of what Jib makes of a build
    /// file's text, is filled as gib fills it.
    #[test]
    fn parameters_are_filled_as_gib_fills_them() {
        let golden: Golden =
            serde_json::from_str(include_str!("../testdata/substitute.json")).unwrap();
        assert!(golden.cases.len() > 1000);
        for case in &golden.cases {
            let got = substitute(&case.input, &golden.params);
            match (&case.out, &case.err) {
                (_, Some(err)) => assert_eq!(got.as_ref(), Err(err), "{:?}", case.input),
                (Some(out), None) => assert_eq!(got.as_ref(), Ok(out), "{:?}", case.input),
                (None, None) => panic!("a case says nothing: {:?}", case.input),
            }
        }
    }

    /// With no parameter given, as a build is: a default is its value, an
    /// escape the text it escapes, and a name with neither is refused.
    #[test]
    fn with_no_parameter_a_default_and_an_escape_are_filled() {
        let none = BTreeMap::new();
        assert_eq!(
            substitute("user: ${who:-nobody}", &none).unwrap(),
            "user: nobody"
        );
        assert_eq!(substitute("user: $${who}", &none).unwrap(), "user: ${who}");
        assert_eq!(substitute("user: ${who", &none).unwrap(), "user: ${who");
        assert!(substitute("user: ${who}", &none).is_err());
    }
}
