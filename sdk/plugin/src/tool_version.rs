//! A tool's version as a repository pins it (in `mise.toml`), read where a
//! plugin needs to know which release of the tool its actions run: one
//! that has a feature it relies on, or one before a bug it avoids. The pin
//! is what `Repository::tool_version` or `Repository::pinned` answers.

/// One release of a tool, exactly as a pin names it: its major, minor and
/// patch numbers, and whether it is a pre-release of them. Which
/// pre-release it is is not kept, so two pre-releases of the same numbers
/// are equal: compare releases with `at_least`.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct Release {
    /// The first number: `4` of `4.19.0`.
    pub major: u64,
    /// The second number: `19` of `4.19.0`.
    pub minor: u64,
    /// The third number: `0` of `4.19.0`.
    pub patch: u64,
    /// Whether this is a pre-release, which comes before the release of
    /// the same numbers.
    pub pre_release: bool,
}

impl Release {
    /// Reads a pin that names exactly one release: `MAJOR.MINOR.PATCH`,
    /// then nothing, or a pre-release written as semver writes one
    /// (`4.19.0-rc.1`, as npm packages are versioned) or as PEP 440 does
    /// (`0.9.0rc1`, `0.9.0a2`, `0.9.0b3`, as Python's are), then, either
    /// way, a build (`+…`), which does not change which release it is.
    ///
    /// A pin that names no one release is `None`: fewer numbers (`4.19`,
    /// which mise resolves to the newest `4.19.x`), none (`latest`), a
    /// prefix (`v4.19.0`) or anything else after the numbers.
    #[must_use]
    pub fn exact(pin: &str) -> Option<Release> {
        let (numbers, pre_release) = numbered(pin)?;
        let [major, minor, patch] = numbers[..] else {
            return None;
        };
        Some(Release {
            major,
            minor,
            patch,
            pre_release,
        })
    }

    /// Whether this release is the one of these numbers or a later one. A
    /// pre-release of them comes before it: `4.18.1-rc.1` is not at least
    /// `4.18.1`.
    #[must_use]
    pub fn at_least(&self, major: u64, minor: u64, patch: u64) -> bool {
        let numbers = (self.major, self.minor, self.patch);
        numbers > (major, minor, patch) || (numbers == (major, minor, patch) && !self.pre_release)
    }
}

/// The major of a pin of plain dotted numbers, however many it names
/// (`1`, `1.22`, `1.22.22`), written then as [`Release::exact`] reads
/// what follows a release's numbers: `1` of `1.22`, which mise resolves
/// to the newest `1.22.x`, whose major is known all the same. None where
/// the pin names no numbers (`latest`, an address) or more than three.
#[must_use]
pub fn major(pin: &str) -> Option<u64> {
    let (numbers, _) = numbered(pin)?;
    (numbers.len() <= 3).then(|| numbers[0])
}

/// The numbers a pin begins with and whether a pre-release follows them,
/// written as [`Release::exact`] says; none where anything else follows.
fn numbered(pin: &str) -> Option<(Vec<u64>, bool)> {
    let version = match pin.split_once('+') {
        Some((_, "")) => return None,
        Some((version, _)) => version,
        None => pin,
    };
    let end = version
        .find(|c: char| !c.is_ascii_digit() && c != '.')
        .unwrap_or(version.len());
    let (numbers, rest) = version.split_at(end);
    let numbers = numbers
        .split('.')
        .map(|number| number.parse::<u64>().ok())
        .collect::<Option<Vec<u64>>>()?;
    let pre_release = match rest {
        "" => false,
        _ if rest.len() > 1 && rest.starts_with('-') => true,
        _ => {
            let digits = ["rc", "a", "b"]
                .iter()
                .find_map(|phase| rest.strip_prefix(phase))?;
            if digits.is_empty() || !digits.bytes().all(|b| b.is_ascii_digit()) {
                return None;
            }
            true
        }
    };
    Some((numbers, pre_release))
}

#[cfg(test)]
mod tests {
    use super::Release;

    /// A pin of one release is read with whether it is a pre-release,
    /// written either way; one of no one release is none.
    #[test]
    fn a_pin_of_one_release_is_read_and_another_is_none() {
        let release = |major, minor, patch, pre_release| {
            Some(Release {
                major,
                minor,
                patch,
                pre_release,
            })
        };
        for (pin, read) in [
            ("4.19.0", release(4, 19, 0, false)),
            ("4.19.0+build.7", release(4, 19, 0, false)),
            ("4.18.1-rc.1", release(4, 18, 1, true)),
            ("4.18.1-rc.1+build", release(4, 18, 1, true)),
            ("0.9.0rc1", release(0, 9, 0, true)),
            ("0.9.0a2", release(0, 9, 0, true)),
            ("0.9.0b3+local", release(0, 9, 0, true)),
            ("4.19", None),
            ("4", None),
            ("latest", None),
            ("v4.19.0", None),
            ("4.19.0.1", None),
            ("4.19.0-", None),
            ("4.19.0+", None),
            ("4.19.0rc", None),
            ("4.19.0x", None),
            ("4.19.0.post1", None),
            ("4..0", None),
            ("", None),
        ] {
            assert_eq!(Release::exact(pin), read, "{pin}");
        }
    }

    /// The major of a pin of plain dotted numbers is read however many it
    /// names, a pre-release and a build after them too; a pin of no
    /// numbers, or of more than a release has, has none.
    #[test]
    fn the_major_of_a_pin_is_read_however_many_numbers_it_names() {
        for (pin, read) in [
            ("1", Some(1)),
            ("1.22", Some(1)),
            ("1.22.22", Some(1)),
            ("4.5", Some(4)),
            ("4.19.0-rc.1+build", Some(4)),
            ("0.9.0rc1", Some(0)),
            ("4.0-rc.1", Some(4)),
            ("latest", None),
            ("v4.19.0", None),
            ("https://example.com/yarn-1.22.22.tgz", None),
            ("4.19.0.1", None),
            ("4..0", None),
            ("4.19.0x", None),
            ("", None),
        ] {
            assert_eq!(super::major(pin), read, "{pin}");
        }
    }

    /// A release is at least the one of its numbers, and a later one is
    /// too; a pre-release of them, and an earlier release, are not.
    #[test]
    fn a_pre_release_comes_before_its_release() {
        let at_least = |pin: &str| Release::exact(pin).unwrap().at_least(0, 8, 14);
        for pin in ["0.8.14", "0.8.15", "0.9.0rc1", "1.0.0", "0.8.14+local"] {
            assert!(at_least(pin), "{pin}");
        }
        for pin in ["0.8.13", "0.8.14rc1", "0.8.14-rc.1", "0.7.99"] {
            assert!(!at_least(pin), "{pin}");
        }
    }
}
