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

const HELP: &str = "Lock every dependency with `pnpm install` of pnpm 9 or later: packages of npm's registry, each with its integrity, and the workspace's own packages, directories and tarballs beneath its root.";

/// What the plugin reads of a lock, each path relative to the
/// workspace's root and sorted: the directories of the workspace's
/// packages it installs, the root's own (`.`) left out; the directories
/// pnpm copies into the install (`{directory: …, type: directory}`): a
/// directory a package depends on by `file:`, and a workspace package
/// another injects that pnpm could not dedupe to a link; and the tarballs
/// a package depends on by `file:`, which pnpm reads as it fetches and as
/// it installs, checking each by its integrity. A workspace package
/// injected and deduped (`link:` beside `injected: true`) is linked, as
/// any other, and copied by no one.
#[derive(Debug, Default, PartialEq)]
pub(super) struct Lock {
    pub(super) archives: frontseat_plugin::javascript::Archives,
    pub(super) importers: Vec<String>,
    pub(super) copied: Vec<String>,
    pub(super) tarballs: Vec<String>,
}

/// Reads a lock, after holding every package it names to what an action
/// is given or the fetch can check: one of npm's registry with its
/// integrity, or a directory or a tarball beneath the workspace's root.
pub(super) fn read(path: &str, text: &str) -> Result<Lock, Error> {
    let mut version = None;
    let mut lock = Lock::default();
    let mut key = "";
    let mut candidates = Vec::new();
    let mut native = std::collections::BTreeSet::new();
    let mut importer = String::new();
    // The package whose fields are read, by the line its key is on, and
    // whether it said how it is resolved.
    let mut package: Option<(i32, bool)> = None;
    let close = |package: Option<(i32, bool)>| match package {
        Some((line, false)) => Err(invalid(path, line, "a package says no resolution")),
        _ => Ok(()),
    };
    for row in frontseat_plugin::javascript::lock_lines(text) {
        let line = row.text;
        let number = row.number;
        if !line.starts_with(' ') {
            close(package.take())?;
            let (name, value) = line.split_once(':').unwrap_or((line, ""));
            if name == "lockfileVersion" {
                version = Some(value.trim().trim_matches(['\'', '"']).to_string());
            }
            continue;
        }
        match (row.section, row.field()) {
            ("importers", Some(_)) => {
                importer = row
                    .importer()
                    .ok_or_else(|| invalid(path, number, "an importer has no key"))?
                    .into_owned();
                if importer != "." {
                    // Neither beyond the root nor the root by another
                    // name, whose manifest is the root's own.
                    if resolve("", &importer).is_none_or(|importer| importer.is_empty()) {
                        return Err(not_served(
                            path,
                            number,
                            "a package beyond the workspace's root",
                        ));
                    }
                    lock.importers.push(importer.clone());
                }
            }
            ("importers", None) => {
                // A dependency linked to a directory, which pnpm links
                // where the importer is: one beyond the root is read from
                // where no action of the workspace is given it.
                let field = line.trim_start();
                if let Some(target) = field.strip_prefix("version: link:") {
                    if resolve(&importer, unquoted(target)).is_none() {
                        return Err(not_served(
                            path,
                            number,
                            "a link beyond the workspace's root",
                        ));
                    }
                }
                // One on a directory or a tarball, written from the
                // root, is held by how its package is resolved.
                if let Some(target) = field.strip_prefix("version: file:") {
                    within(path, number, unquoted(target))?;
                }
            }
            ("snapshots", Some(field)) => {
                key = unquoted(field.split_once(':').map_or(field, |(name, _)| name));
            }
            ("snapshots", None) if line.trim() == "optional: true" => {
                native.insert(key.split_once('(').map_or(key, |(base, _)| base));
            }
            ("packages", Some(field)) => {
                key = unquoted(field.trim_end_matches(':'));
                close(package.take())?;
                package = Some((number, false));
            }
            ("packages", None) => {
                let Some(current) = package.as_mut() else {
                    continue;
                };
                if ["    cpu:", "    os:", "    libc:", "    optional: true"]
                    .iter()
                    .any(|field| line.starts_with(field))
                {
                    native.insert(key);
                }
                let Some(resolution) = line.strip_prefix("    resolution:").map(str::trim) else {
                    continue;
                };
                current.1 = true;
                match checked(path, number, resolution)? {
                    Resolved::Registry(integrity, explicit) => {
                        if let Some(url) = explicit {
                            candidates.push((key, url, integrity));
                        } else if let Some((name, version)) = key.rsplit_once('@') {
                            let base = name.rsplit('/').next().unwrap_or(name);
                            candidates.push((
                                key,
                                format!("{REGISTRY}{name}/-/{base}-{version}.tgz"),
                                integrity,
                            ));
                        }
                    }
                    Resolved::Directory(directory) => lock.copied.push(directory),
                    Resolved::Tarball(tarball) => lock.tarballs.push(tarball),
                }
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
    // Let pnpm decide which optional and platform packages are needed.
    for (id, url, integrity) in candidates {
        if !native.contains(id) {
            lock.archives.add(&url, &integrity);
        }
    }
    for paths in [&mut lock.importers, &mut lock.copied, &mut lock.tarballs] {
        paths.sort();
        paths.dedup();
    }
    Ok(lock)
}

/// How a package is resolved: from npm's registry, or from a directory or
/// a tarball beneath the workspace's root.
enum Resolved {
    Registry(String, Option<String>),
    Directory(String),
    Tarball(String),
}

/// A path the lock writes from the workspace's root, as pnpm writes a
/// `file:` one, its peers after it (`vendor/tool(react@18.0.0)`), held
/// beneath the root: neither beyond it nor the root itself, whose every
/// file the install would be given.
fn within(path: &str, line: i32, target: &str) -> Result<String, Error> {
    let target = target.split_once('(').map_or(target, |(target, _)| target);
    resolve("", target)
        .filter(|target| !target.is_empty())
        .ok_or_else(|| {
            not_served(
                path,
                line,
                "a file or a directory beyond the workspace's root, or the root itself",
            )
        })
}

/// Holds a package's resolution, as pnpm writes it on one line
/// (`{integrity: sha512-…}`), to one of npm's registry checked by its
/// integrity, a directory beneath the root (`{directory: …, type:
/// directory}`) or a tarball there checked by its integrity (`tarball:
/// file:…`): no other tarball, git repository or directory, which pnpm
/// would fetch from where it names.
fn checked(path: &str, line: i32, resolution: &str) -> Result<Resolved, Error> {
    let Some(fields) = flow(resolution) else {
        return Err(invalid(
            path,
            line,
            "a package's resolution is not written as pnpm writes it",
        ));
    };
    let mut integrity = None;
    let mut resolved = None;
    let mut explicit = None;
    let mut directory = None;
    let mut kind = None;
    for (name, value) in &fields {
        let value = value.as_str();
        match name.as_str() {
            "integrity" => integrity = Some(value),
            // A package npm's registry serves from a tarball of its own,
            // which pnpm names beside its integrity; checked as any other.
            "tarball" if value.starts_with(REGISTRY) => explicit = Some(value.to_string()),
            // A tarball of the workspace's, checked by its integrity too.
            "tarball" if value.starts_with("file:") => {
                let file = value.strip_prefix("file:").unwrap_or(value);
                resolved = Some(Resolved::Tarball(within(path, line, file)?));
            }
            "directory" => directory = Some(value),
            "type" => kind = Some(value),
            _ => {
                return Err(not_served(
                    path,
                    line,
                    "a tarball, a git repository or a directory",
                ))
            }
        }
    }
    match (directory, kind) {
        // A directory is copied as it is, and checked by no integrity.
        (Some(directory), Some("directory")) if integrity.is_none() => {
            return Ok(Resolved::Directory(within(path, line, directory)?));
        }
        (None, None) => {}
        _ => {
            return Err(not_served(
                path,
                line,
                "a tarball, a git repository or a directory",
            ))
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
    Ok(resolved
        .unwrap_or_else(|| Resolved::Registry(integrity.unwrap_or_default().to_string(), explicit)))
}

/// The fields of a flow mapping on one line, as pnpm writes a
/// resolution (`{directory: 'vendor/a,b', type: directory}`): each key
/// and its value, a value quoted as YAML quotes it read as YAML reads it
/// (`'it''s'`, `"a\\"b"`). None where it is not one: what is not
/// enclosed in braces, a quote left open, a field of no key.
fn flow(text: &str) -> Option<Vec<(String, String)>> {
    let mut rest = text.strip_prefix('{')?.strip_suffix('}')?.trim();
    let mut fields = Vec::new();
    while !rest.is_empty() {
        let (key, after) = rest.split_once(':')?;
        let key = key.trim();
        if key.is_empty() {
            return None;
        }
        let after = after.trim_start();
        let (value, after) = match after.chars().next() {
            Some('\'') => {
                let mut value = String::new();
                let mut chars = after[1..].char_indices();
                loop {
                    let (at, c) = chars.next()?;
                    if c != '\'' {
                        value.push(c);
                    } else if after[1 + at + 1..].starts_with('\'') {
                        value.push('\'');
                        chars.next();
                    } else {
                        break (value, &after[1 + at + 1..]);
                    }
                }
            }
            Some('"') => {
                let mut escaped = false;
                let end = after[1..].char_indices().find_map(|(at, c)| {
                    let close = c == '"' && !escaped;
                    escaped = c == '\\' && !escaped;
                    close.then_some(1 + at + 1)
                })?;
                let value: String = serde_json::from_str(&after[..end]).ok()?;
                (value, &after[end..])
            }
            _ => {
                let end = after.find(',').unwrap_or(after.len());
                (after[..end].trim().to_string(), &after[end..])
            }
        };
        fields.push((key.to_string(), value));
        let after = after.trim_start();
        rest = match after.strip_prefix(',') {
            Some(next) => next.trim_start(),
            None if after.is_empty() => after,
            None => return None,
        };
    }
    Some(fields)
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

    /// Holds a lock to be refused by its reason at its line, never
    /// repeating what is written there.
    fn refused_at(lock: &str, reason: &str, line: i32) {
        let refused = super::read("pnpm-lock.yaml", lock).expect_err(reason);
        assert_eq!(
            (refused.reason.as_str(), refused.line),
            (reason, line),
            "{refused:?}"
        );
        assert!(!refused.message.contains("secret"), "{refused:?}");
    }

    /// A lock of what pnpm copies into an install, as pnpm 11 writes it:
    /// app injects lib, which pnpm dedupes to a link of the workspace's
    /// package (`dedupe-injected-deps`), and peer, which it copies, its
    /// peers being app's; and app depends on a tarball and on two
    /// directories by `file:`, one whose name pnpm quotes.
    pub(crate) const COPIED: &str = "lockfileVersion: '9.0'

importers:

  .: {}

  packages/app:
    dependencies:
      ab:
        specifier: file:../../vendor/a,b
        version: file:vendor/a,b
      is-number:
        specifier: 7.0.0
        version: 7.0.0
      lib:
        specifier: workspace:*
        version: link:../lib
      peer:
        specifier: workspace:*
        version: file:packages/peer(is-number@7.0.0)
      thing:
        specifier: file:../../vendor/thing-1.0.0.tgz
        version: file:vendor/thing-1.0.0.tgz
      tool:
        specifier: file:../../vendor/tool
        version: file:vendor/tool
    dependenciesMeta:
      lib:
        injected: true
      peer:
        injected: true

  packages/lib: {}

  packages/peer: {}

packages:

  ab@file:vendor/a,b:
    resolution: {directory: 'vendor/a,b', type: directory}

  is-number@7.0.0:
    resolution: {integrity: sha512-41Cifkg6e8TylSpdtTpeLVMqvSBEVzTttHvERD741+pnZ8ANv0004MRL43QKPDlK9cGvNp6NZWZUBlbGXYxxng==}
    engines: {node: '>=0.12.0'}

  peer@file:packages/peer:
    resolution: {directory: packages/peer, type: directory}
    peerDependencies:
      is-number: '*'

  thing@file:vendor/thing-1.0.0.tgz:
    resolution: {integrity: sha512-w93vgFrDDYhRKRi7zpnHnQGwTKpuipgHtEkfmp3FdF/yFS49ukDQZoAIjmzkDI3jylzBQZhAnnsyREmwSGDQyg==, tarball: file:vendor/thing-1.0.0.tgz}
    version: 1.0.0

  tool@file:vendor/tool:
    resolution: {directory: vendor/tool, type: directory}
";

    /// The line of a lock a text is first on.
    fn line_of(lock: &str, text: &str) -> i32 {
        let before = &lock[..lock.find(text).expect(text)];
        i32::try_from(before.matches('\n').count() + 1).unwrap()
    }

    #[test]
    fn optional_and_platform_packages_stay_with_pnpm() {
        let read = |text: &str| super::read("pnpm-lock.yaml", text).unwrap().archives;
        let platform = LOCK.replace("    engines:", "    os: [linux]\n    engines:");
        let optional = LOCK.replace(": {}", ":\n    optional: true");
        assert_ne!(read(LOCK), Default::default());
        assert_eq!(read(&platform), Default::default());
        assert_eq!(read(&optional), Default::default());
    }

    /// What pnpm copies into an install is read: a workspace package it
    /// copies, its peers being its importer's, and a directory and a
    /// tarball beneath the root a package depends on by `file:`, a name
    /// pnpm quotes read as YAML reads it. The control: a workspace package
    /// injected and deduped to a link, as pnpm links it, is copied by no
    /// one. One beyond the root, or the root itself, is refused at its
    /// line, on every path a lock names one by, and so is a tarball of
    /// the workspace's that says no integrity.
    #[test]
    fn what_pnpm_copies_into_an_install_is_read_from_its_lock() {
        let lock = super::read("pnpm-lock.yaml", COPIED).expect("read");
        let mut archives = frontseat_plugin::javascript::Archives::default();
        archives.add("https://registry.npmjs.org/is-number/-/is-number-7.0.0.tgz","sha512-41Cifkg6e8TylSpdtTpeLVMqvSBEVzTttHvERD741+pnZ8ANv0004MRL43QKPDlK9cGvNp6NZWZUBlbGXYxxng==");
        assert_eq!(
            lock,
            super::Lock {
                importers: vec![
                    "packages/app".into(),
                    "packages/lib".into(),
                    "packages/peer".into()
                ],
                copied: vec![
                    "packages/peer".into(),
                    "vendor/a,b".into(),
                    "vendor/tool".into()
                ],
                tarballs: vec!["vendor/thing-1.0.0.tgz".into()],
                archives,
            }
        );
        let quoted = COPIED.replacen("'vendor/a,b'", "'vendor/it''s, \"a\"'", 1);
        assert!(super::read("pnpm-lock.yaml", &quoted)
            .expect("read")
            .copied
            .contains(&"vendor/it's, \"a\"".to_string()));
        for (from, to, reason) in [
            ("directory: vendor/tool", "directory: ../secret", "resolution-not-served"),
            ("directory: vendor/tool", "directory: .", "resolution-not-served"),
            ("directory: vendor/tool", "directory: ''", "resolution-not-served"),
            ("directory: vendor/tool", "directory: 'packages/..'", "resolution-not-served"),
            (
                "tarball: file:vendor/thing-1.0.0.tgz}",
                "tarball: file:../secret.tgz}",
                "resolution-not-served",
            ),
            (
                "tarball: file:vendor/thing-1.0.0.tgz}",
                "tarball: file:.}",
                "resolution-not-served",
            ),
            (
                "{integrity: sha512-w93vgFrDDYhRKRi7zpnHnQGwTKpuipgHtEkfmp3FdF/yFS49ukDQZoAIjmzkDI3jylzBQZhAnnsyREmwSGDQyg==, tarball: file:vendor/thing-1.0.0.tgz}",
                "{tarball: file:vendor/thing-1.0.0.tgz}",
                "invalid-lock",
            ),
            ("version: file:vendor/tool", "version: file:../secret", "resolution-not-served"),
            ("version: file:vendor/tool", "version: file:.", "resolution-not-served"),
            ("version: link:../lib", "version: link:../../../secret", "resolution-not-served"),
            ("  packages/lib: {}", "  packages/..: {}", "resolution-not-served"),
            (
                "{directory: packages/peer, type: directory}",
                "{directory: packages/peer, type: directory, secret: 1}",
                "resolution-not-served",
            ),
            (
                "{directory: packages/peer, type: directory}",
                "{directory: 'packages/peer, type: directory}",
                "invalid-lock",
            ),
        ] {
            let changed = COPIED.replacen(from, to, 1);
            refused_at(&changed, reason, line_of(&changed, to));
        }
    }

    /// The lock pnpm writes is read for its importers; what the fetch
    /// cannot bring as the lock says is refused by its reason, at its
    /// line, never repeating what is written there.
    #[test]
    fn a_lock_is_read_for_its_importers_and_held_to_what_the_fetch_checks() {
        assert_eq!(
            super::read("pnpm-lock.yaml", LOCK).expect("read").importers,
            ["packages/app", "packages/lib"]
        );
        let annotated =
            "lockfileVersion: '9.0'\nimporters:\n  'apps/it''s: demo': {} # owner: team\n  \"apps/a: b\": {}\n";
        assert_eq!(
            super::read("pnpm-lock.yaml", annotated).unwrap().importers,
            ["apps/a: b", "apps/it's: demo"]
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
            refused_at(&LOCK.replacen(from, to, 1), reason, line);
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
        super::read(
            "pnpm-lock.yaml",
            &tarball("https://registry.npmjs.org/is-number/-/is-number-7.0.0.tgz"),
        )
        .expect("a tarball of npm's registry");
        for at in [
            "http://registry.npmjs.org/is-number/-/is-number-7.0.0.tgz",
            "https://example.com/is-number-7.0.0.tgz",
        ] {
            let refused = super::read("pnpm-lock.yaml", &tarball(at)).expect_err(at);
            assert_eq!(refused.reason, "resolution-not-served");
            assert!(!refused.message.contains("example"), "{refused:?}");
        }
        let unresolved = LOCK.replacen(&format!("    resolution: {integrity}\n"), "", 1);
        assert_eq!(
            super::read("pnpm-lock.yaml", &unresolved)
                .expect_err("unresolved")
                .reason,
            "invalid-lock"
        );
    }
}
