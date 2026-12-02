//! A `pnpm-lock.yaml` of version 9.0, read line by line in the one layout
//! pnpm writes it: a section's name at the start of a line, an entry's
//! key two spaces in, its fields four. A workspace's lock may hold more
//! than a YAML document the SDK reads may say; only what the plugin holds
//! the lock to is read here, and pnpm reads the rest. What a refusal says
//! names its line and never repeats what is written there.

use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::resolve;

/// Where npm's registry serves a package's tarball.
const REGISTRY: &str = "https://registry.npmjs.org/";

const HELP: &str = "Lock every dependency with `pnpm install` of pnpm 9 or later: packages of npm's registry, each with its integrity, and the workspace's own packages beneath its root.";

/// The directories of the workspace's packages the lock installs, each
/// relative to the workspace's root and sorted, the root's own (`.`)
/// left out; after holding every package the lock names to what the
/// fetch can check: one of npm's registry with its integrity.
pub(super) fn importers(path: &str, text: &str) -> Result<Vec<String>, Error> {
    let mut version = None;
    let mut section = "";
    let mut importers = Vec::new();
    let mut importer = String::new();
    // The package whose fields are read, by the line its key is on, and
    // whether it said how it is resolved.
    let mut package: Option<(i32, bool)> = None;
    let close = |package: Option<(i32, bool)>| match package {
        Some((line, false)) => Err(invalid(path, line, "a package says no resolution")),
        _ => Ok(()),
    };
    for (index, line) in text.lines().enumerate() {
        let number = i32::try_from(index + 1).unwrap_or(i32::MAX);
        if line.trim().is_empty() || line.trim_start().starts_with('#') {
            continue;
        }
        if !line.starts_with(' ') {
            close(package.take())?;
            let (name, value) = line.split_once(':').unwrap_or((line, ""));
            if name == "lockfileVersion" {
                version = Some(value.trim().trim_matches(['\'', '"']).to_string());
            }
            section = match name {
                "importers" => "importers",
                "packages" => "packages",
                _ => "",
            };
            continue;
        }
        let entry = line
            .strip_prefix("  ")
            .filter(|rest| !rest.starts_with(' '));
        match (section, entry) {
            ("importers", Some(key)) => {
                importer = unquoted(key.rsplit_once(':').map_or(key, |(key, _)| key)).to_string();
                if importer != "." {
                    if resolve("", &importer).is_none() {
                        return Err(not_served(
                            path,
                            number,
                            "a package beyond the workspace's root",
                        ));
                    }
                    importers.push(importer.clone());
                }
            }
            ("importers", None) => {
                // A dependency linked to a directory, which pnpm links
                // where the importer is: one beyond the root is read from
                // where no action of the workspace is given it.
                let field = line.trim_start();
                if let Some(target) = field.strip_prefix("version: link:") {
                    if resolve(&importer, unquoted(target.trim())).is_none() {
                        return Err(not_served(
                            path,
                            number,
                            "a link beyond the workspace's root",
                        ));
                    }
                }
                if field.starts_with("version: file:") {
                    return Err(not_served(path, number, "a file or a directory"));
                }
            }
            ("packages", Some(_)) => {
                close(package.take())?;
                package = Some((number, false));
            }
            ("packages", None) => {
                let Some(current) = package.as_mut() else {
                    continue;
                };
                let Some(resolution) = line.strip_prefix("    resolution:").map(str::trim) else {
                    continue;
                };
                current.1 = true;
                checked(path, number, resolution)?;
            }
            _ => {}
        }
    }
    close(package)?;
    if version.as_deref() != Some("9.0") {
        return Err(invalid(
            path,
            1,
            "the lock is of another version than 9.0, which pnpm 9 and later write",
        ));
    }
    importers.sort();
    Ok(importers)
}

/// Holds a package's resolution, as pnpm writes it on one line
/// (`{integrity: sha512-…}`), to one of npm's registry checked by its
/// integrity: no tarball, git repository or directory, which pnpm would
/// fetch from where it names.
fn checked(path: &str, line: i32, resolution: &str) -> Result<(), Error> {
    let Some(fields) = resolution
        .strip_prefix('{')
        .and_then(|rest| rest.strip_suffix('}'))
    else {
        return Err(invalid(
            path,
            line,
            "a package's resolution is not written as pnpm writes it",
        ));
    };
    let mut integrity = None;
    for field in fields.split(',') {
        let (name, value) = field.split_once(':').unwrap_or((field, ""));
        match name.trim() {
            "integrity" => integrity = Some(value.trim()),
            // A package npm's registry serves from a tarball of its own,
            // which pnpm names beside its integrity; checked as any other.
            "tarball" if value.trim().starts_with(REGISTRY) => {}
            _ => {
                return Err(not_served(
                    path,
                    line,
                    "a tarball, a git repository or a directory",
                ))
            }
        }
    }
    let verified = integrity.is_some_and(|value| {
        frontseat_plugin::checksum::decode(value, "sha512", 64).is_some()
            || frontseat_plugin::checksum::decode(value, "sha1", 20).is_some()
    });
    if !verified {
        return Err(invalid(
            path,
            line,
            "a package is locked with no integrity pnpm can check",
        ));
    }
    Ok(())
}

fn unquoted(text: &str) -> &str {
    text.trim().trim_matches(['\'', '"'])
}

fn invalid(path: &str, line: i32, message: &str) -> Error {
    Error::invalid("invalid-lock", path, message, HELP).at_line(path, line)
}

fn not_served(path: &str, line: i32, from: &str) -> Error {
    Error::not_served(
        "resolution",
        format!("a package is locked from {from}, which the fetch cannot bring"),
    )
    .at_line(path, line)
    .help(HELP)
}

#[cfg(test)]
pub(super) mod tests {
    /// A workspace's lock as pnpm 9 and later write it: a root of no packages,
    /// app, which links lib and depends on is-number 7, and lib, on
    /// is-number 6.
    pub(crate) const LOCK: &str = "lockfileVersion: '9.0'

settings:
  autoInstallPeers: true
  excludeLinksFromLockfile: false

importers:

  .: {}

  packages/app:
    dependencies:
      is-number:
        specifier: 7.0.0
        version: 7.0.0
      lib:
        specifier: workspace:*
        version: link:../lib

  packages/lib:
    dependencies:
      is-number:
        specifier: 6.0.0
        version: 6.0.0

packages:

  is-number@6.0.0:
    resolution: {integrity: sha512-Wu1VHeILBK8KAWJUAiSZQX94GmOE45Rg6/538fKwiloUu21KncEkYGPqob2oSZ5mUT73vLGrHQjKw3KMPwfDzg==}
    engines: {node: '>=0.10.0'}

  is-number@7.0.0:
    resolution: {integrity: sha512-41Cifkg6e8TylSpdtTpeLVMqvSBEVzTttHvERD741+pnZ8ANv0004MRL43QKPDlK9cGvNp6NZWZUBlbGXYxxng==}
    engines: {node: '>=0.12.0'}

snapshots:

  is-number@6.0.0: {}

  is-number@7.0.0: {}
";

    /// The lock pnpm writes is read for its importers; what the fetch
    /// cannot bring as the lock says is refused by its reason, at its
    /// line, never repeating what is written there.
    #[test]
    fn a_lock_is_read_for_its_importers_and_held_to_what_the_fetch_checks() {
        assert_eq!(
            super::importers("pnpm-lock.yaml", LOCK).expect("read"),
            ["packages/app", "packages/lib"]
        );
        let integrity = "{integrity: sha512-41Cifkg6e8TylSpdtTpeLVMqvSBEVzTttHvERD741+pnZ8ANv0004MRL43QKPDlK9cGvNp6NZWZUBlbGXYxxng==}";
        for (from, to, reason, line) in [
            (
                integrity,
                "{tarball: https://example.com/secret/is-number-7.0.0.tgz}",
                "resolution-not-served",
                33,
            ),
            (
                integrity,
                "{commit: 98e8ff1, repo: https://example.com/secret.git, type: git}",
                "resolution-not-served",
                33,
            ),
            (integrity, "{integrity: sha256-secret}", "invalid-lock", 33),
            (
                "version: link:../lib",
                "version: link:../../../secret",
                "resolution-not-served",
                18,
            ),
            (
                "version: 6.0.0",
                "version: file:../secret",
                "resolution-not-served",
                24,
            ),
            (
                "lockfileVersion: '9.0'",
                "lockfileVersion: '6.0'",
                "invalid-lock",
                1,
            ),
            (
                "  packages/lib:",
                "  ../secret:",
                "resolution-not-served",
                20,
            ),
        ] {
            let lock = LOCK.replacen(from, to, 1);
            let refused = super::importers("pnpm-lock.yaml", &lock).expect_err(to);
            assert_eq!(
                (refused.reason.as_str(), refused.line),
                (reason, line),
                "{to}"
            );
            assert!(!refused.message.contains("secret"), "{refused:?}");
        }
        // A package npm's registry serves from a tarball of its own, over
        // https, is checked by its integrity as any other; one anywhere
        // else, or over another scheme, is refused.
        let tarball = |at: &str| {
            LOCK.replacen(
                integrity,
                &format!("{{integrity: sha512-41Cifkg6e8TylSpdtTpeLVMqvSBEVzTttHvERD741+pnZ8ANv0004MRL43QKPDlK9cGvNp6NZWZUBlbGXYxxng==, tarball: {at}}}"),
                1,
            )
        };
        super::importers(
            "pnpm-lock.yaml",
            &tarball("https://registry.npmjs.org/is-number/-/is-number-7.0.0.tgz"),
        )
        .expect("a tarball of npm's registry");
        for at in [
            "http://registry.npmjs.org/is-number/-/is-number-7.0.0.tgz",
            "https://example.com/is-number-7.0.0.tgz",
        ] {
            let refused = super::importers("pnpm-lock.yaml", &tarball(at)).expect_err(at);
            assert_eq!(refused.reason, "resolution-not-served");
            assert!(!refused.message.contains("example"), "{refused:?}");
        }
        let unresolved = LOCK.replacen(&format!("    resolution: {integrity}\n"), "", 1);
        assert_eq!(
            super::importers("pnpm-lock.yaml", &unresolved)
                .expect_err("unresolved")
                .reason,
            "invalid-lock"
        );
    }
}
