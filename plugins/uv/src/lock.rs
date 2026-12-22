//! A `uv.lock`, read as uv writes it (`crates/uv-lock/src/lock/serialize.rs`
//! in uv's source): its version, and each package with where it comes
//! from and the archives it may be installed from. Only what the plugin
//! holds the lock to is read; uv reads the rest.

use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{join, resolve};
use serde::Deserialize;

/// The index every package of a registry must come from: PyPI's, which
/// the grid's fetch reaches.
pub(super) const PYPI: &str = "https://pypi.org/simple";

/// Where PyPI serves the archives its index names.
const FILES: &str = "https://files.pythonhosted.org/";

const HELP: &str = "Lock every dependency with `uv lock`: packages of PyPI, each archive with its sha256, and the workspace's own projects and wheels beneath its root.";

#[derive(Deserialize)]
struct Lock {
    version: u32,
    #[serde(default, rename = "package")]
    packages: Vec<Package>,
    /// What the lock says of the workspace beyond its packages, of which
    /// its members are read, by name, left out where the workspace is its
    /// root's project alone, and the build constraints uv recorded.
    manifest: Option<frontseat_plugin::toml::Table>,
}

#[derive(Deserialize)]
struct Package {
    name: String,
    source: Source,
    sdist: Option<Archive>,
    #[serde(default)]
    wheels: Vec<Archive>,
}

/// Where uv takes a package from: one key of the inline table uv writes,
/// read by uv in this order (`Source` in uv-lock's `lock/mod.rs`, an
/// untagged enum): registry, git, url, path, directory, editable,
/// virtual. A table of more than one is refused, since uv would take the
/// first and the plugin may hold another.
#[derive(Deserialize)]
#[serde(rename_all = "kebab-case")]
struct Source {
    registry: Option<String>,
    editable: Option<String>,
    #[serde(rename = "virtual")]
    virtual_: Option<String>,
    directory: Option<String>,
    git: Option<String>,
    url: Option<String>,
    path: Option<String>,
}

#[derive(Deserialize)]
struct Archive {
    url: Option<String>,
    hash: Option<String>,
}

impl Archive {
    /// Whether uv checks the archive by a sha256 the lock holds.
    fn hashed(&self) -> bool {
        self.hash.as_deref().is_some_and(|hash| {
            hash.strip_prefix("sha256:")
                .is_some_and(|hex| hex.len() == 64 && hex.bytes().all(|b| b.is_ascii_hexdigit()))
        })
    }
}

/// What the plugin reads of a lock: the projects uv takes from the
/// checkout, sorted, the wheels beneath its root a project depends on by
/// path, sorted, each relative to the root, which uv checks by its sha256
/// as it installs each, and whether a project among them is no member of
/// the workspace (`by_path`): one a project depends on by path, which
/// uv's `--no-install-workspace` does not leave out.
pub(super) struct Locked {
    pub(super) members: Vec<Member>,
    pub(super) wheels: Vec<String>,
    pub(super) by_path: bool,
    /// The build constraints uv holds every build of the workspace to,
    /// each a requirement as PEP 508 writes it.
    pub(super) constraints: Vec<String>,
}

/// A project of the workspace that uv takes from the checkout: its
/// directory relative to the workspace's root, and whether uv builds it
/// (an editable or a directory project), which reads its whole directory,
/// or only reads its manifest (a virtual one).
#[derive(Clone, Debug, PartialEq, Eq)]
pub(super) struct Member {
    pub(super) directory: String,
    pub(super) built: bool,
    pub(super) workspace_member: bool,
}

/// What the lock at `root` installs, after holding every package to what
/// the fetch can check: from PyPI with a sha256 for each archive, one of
/// the workspace's own projects beneath its root, or a wheel there with
/// its sha256. What uv would take from elsewhere is refused by name.
pub(super) fn read(repo: &Repository, root: &str) -> Result<Option<Locked>, Error> {
    let path = join(root, "uv.lock");
    let Some(lock) = repo.toml::<Lock>(&path)?.map(|document| document.value) else {
        return Ok(None);
    };
    if lock.version != 1 {
        return Err(Error::invalid(
            "invalid-lock",
            &path,
            "the lock is of a version uv 0.5 and later do not write",
            HELP,
        ));
    }
    let named: Vec<&str> = lock
        .manifest
        .as_ref()
        .and_then(|manifest| manifest.get("members"))
        .and_then(|members| members.as_array())
        .map(|members| {
            members
                .iter()
                .filter_map(|member| member.as_str())
                .collect()
        })
        .unwrap_or_default();
    let constraints = constrained(
        &path,
        lock.manifest
            .as_ref()
            .and_then(|manifest| manifest.get("build-constraints")),
    )?;
    let mut members = Vec::new();
    let mut wheels = Vec::new();
    let mut by_path = false;
    for (index, package) in lock.packages.into_iter().enumerate() {
        let name = called(&package.name, index);
        let source = package.source;
        let keys = [
            source.registry.is_some(),
            source.git.is_some(),
            source.url.is_some(),
            source.path.is_some(),
            source.directory.is_some(),
            source.editable.is_some(),
            source.virtual_.is_some(),
        ];
        if keys.into_iter().filter(|key| *key).count() > 1 {
            return Err(Error::invalid(
                "invalid-lock",
                &path,
                format!("{name} says more than one source, which uv does not write"),
                HELP,
            ));
        }
        let local = [
            (source.directory.as_deref(), true),
            (source.editable.as_deref(), true),
            (source.virtual_.as_deref(), false),
        ]
        .into_iter()
        .find_map(|(directory, built)| directory.map(|directory| (directory, built)));
        if let Some((directory, built)) = local {
            // A project beyond the workspace's root is read from where no
            // action of the workspace is given it.
            let Some(directory) = resolve("", directory) else {
                return Err(not_served(
                    &path,
                    &name,
                    "a project beyond the workspace's root",
                ));
            };
            // A member is one the lock names so, or, where it names none,
            // the root's own project alone, as uv writes a workspace of one.
            let member = if named.is_empty() {
                directory.is_empty()
            } else {
                named.contains(&package.name.as_str())
            };
            by_path |= !member;
            members.push(Member {
                directory,
                built,
                workspace_member: member,
            });
            continue;
        }
        if let Some(file) = source.path.as_deref() {
            wheels.push(wheel(
                &path,
                &name,
                file,
                package.sdist.as_ref(),
                &package.wheels,
            )?);
            continue;
        }
        if source.git.is_some() || source.url.is_some() {
            return Err(not_served(&path, &name, "a git repository or an address"));
        }
        match source.registry.as_deref() {
            Some(PYPI) => {}
            Some(_) => {
                return Err(Error::not_served(
                    "registry",
                    format!("{} is locked from an index other than PyPI's", name),
                )
                .at(&path)
                .help(HELP))
            }
            None => {
                return Err(Error::invalid(
                    "invalid-lock",
                    &path,
                    format!("{name} says no source"),
                    HELP,
                ))
            }
        }
        let archives: Vec<&Archive> = package.sdist.iter().chain(&package.wheels).collect();
        // PyPI serves every archive from its files' host over https; one
        // elsewhere, or over another scheme, is fetched from where the
        // lock names, which the fetch does not reach.
        if archives.iter().any(|archive| {
            archive
                .url
                .as_deref()
                .is_some_and(|url| !url.starts_with(FILES))
        }) {
            return Err(Error::not_served(
                "registry",
                format!(
                    "{} is locked with an archive PyPI's files do not serve",
                    name
                ),
            )
            .at(&path)
            .help(HELP));
        }
        if archives.is_empty()
            || !archives
                .iter()
                .all(|archive| archive.url.is_some() && archive.hashed())
        {
            return Err(Error::invalid(
                "invalid-lock",
                &path,
                format!(
                    "{} is locked with an archive that has no address or no sha256",
                    name
                ),
                HELP,
            ));
        }
    }
    members.sort_by(|a, b| a.directory.cmp(&b.directory));
    wheels.sort();
    wheels.dedup();
    Ok(Some(Locked {
        members,
        wheels,
        by_path,
        constraints,
    }))
}

/// The build constraints the lock records (`[manifest] build-constraints`),
/// which are where `uv sync` takes them from: uv writes there what the
/// workspace's root says (its manifest's `build-constraint-dependencies`,
/// whatever a uv.toml says, and nothing of a member's), and holds every
/// build of the sync to them (`build_constraints` of uv-lock's
/// `lock/mod.rs`, read by uv-environment-operations' `sync.rs` at
/// 9440111cb). Each is a package of PyPI by its name, a specifier, a
/// marker and extras, written as PEP 508 writes a requirement. One that
/// names another source is refused, as one holding hashes is, which the
/// resolve's record would be held to and is not.
fn constrained(
    path: &str,
    constraints: Option<&frontseat_plugin::toml::Value>,
) -> Result<Vec<String>, Error> {
    use frontseat_plugin::toml::Value;
    let Some(constraints) = constraints else {
        return Ok(Vec::new());
    };
    let invalid = |what: &str| {
        Error::invalid(
            "invalid-lock",
            path,
            format!("a build constraint {what}, which uv does not write"),
            HELP,
        )
    };
    let Some(constraints) = constraints.as_array() else {
        return Err(invalid("list is no list"));
    };
    let mut written = Vec::new();
    for constraint in constraints {
        let Some(constraint) = constraint.as_table() else {
            return Err(invalid("is no table"));
        };
        if constraint.contains_key("hashes") {
            return Err(Error::not_served(
                "resolution",
                "the lock holds a build constraint with hashes, to which the resolve's record of what the projects are built with is not held",
            )
            .at(path)
            .help("Constrain what the projects are built with by a version alone, in build-constraint-dependencies."));
        }
        if constraint
            .keys()
            .any(|key| !matches!(key.as_str(), "name" | "specifier" | "marker" | "extras"))
        {
            return Err(Error::not_served(
                "resolution",
                "the lock holds a build constraint of a source other than PyPI, which the resolve cannot hold a build to",
            )
            .at(path)
            .help(HELP));
        }
        // What is written is a line of a requirements file: no part of it
        // may end the line, continue it or comment it.
        let text = |key: &str| match constraint.get(key) {
            None => Ok(None),
            Some(Value::String(text)) if !text.contains(['\n', '\r', '\\', '#']) => {
                Ok(Some(text.as_str()))
            }
            Some(_) => Err(invalid("is not written as uv writes one")),
        };
        let name = text("name")?
            .filter(|name| named(name))
            .ok_or_else(|| invalid("names no package"))?;
        let extras = match constraint.get("extras") {
            None => Vec::new(),
            Some(Value::Array(extras)) => extras
                .iter()
                .map(|extra| extra.as_str().filter(|extra| named(extra)))
                .collect::<Option<Vec<&str>>>()
                .ok_or_else(|| invalid("names an extra that is no name"))?,
            Some(_) => return Err(invalid("names extras that are no list")),
        };
        let mut line = name.to_string();
        if !extras.is_empty() {
            line.push_str(&format!("[{}]", extras.join(",")));
        }
        if let Some(specifier) = text("specifier")? {
            line.push_str(specifier);
        }
        if let Some(marker) = text("marker")? {
            line.push_str(&format!(" ; {marker}"));
        }
        written.push(line);
    }
    written.sort();
    written.dedup();
    Ok(written)
}

/// Whether a name is one as Python's packaging writes one: letters,
/// digits, `.`, `_` and `-`, begun and ended by a letter or a digit.
fn named(name: &str) -> bool {
    let edge = |c: u8| c.is_ascii_alphanumeric();
    let bytes = name.as_bytes();
    !bytes.is_empty()
        && bytes.len() <= 128
        && edge(bytes[0])
        && edge(bytes[bytes.len() - 1])
        && bytes
            .iter()
            .all(|c| edge(*c) || matches!(c, b'.' | b'_' | b'-'))
}

/// A package uv takes from a file beneath the workspace's root (`source =
/// { path = … }`): served where it is one wheel the lock holds a sha256
/// of, which uv installs and runs nothing of. An sdist is refused: uv
/// builds it as it fetches, with the network, by a backend its archive
/// alone names, which the plugin does not read.
fn wheel(
    path: &str,
    name: &str,
    file: &str,
    sdist: Option<&Archive>,
    wheels: &[Archive],
) -> Result<String, Error> {
    let Some(file) = resolve("", file).filter(|file| !file.is_empty()) else {
        return Err(not_served(path, name, "a file beyond the workspace's root"));
    };
    if sdist.is_some() {
        return Err(not_served(
            path,
            name,
            "an sdist, whose build requirements only its archive names",
        ));
    }
    match wheels {
        [archive] if archive.url.is_none() && archive.hashed() => Ok(file),
        _ => Err(Error::invalid(
            "invalid-lock",
            path,
            format!("{name} is locked from a file with no wheel of one sha256"),
            HELP,
        )),
    }
}

/// A package as a refusal names it: by its name where it is one, as
/// Python's packaging writes a name, else by its place in the lock, so
/// that a refusal never repeats what else a name holds.
fn called(name: &str, index: usize) -> String {
    if named(name) {
        format!("package {name}")
    } else {
        format!("package {} of the lock", index + 1)
    }
}

fn not_served(path: &str, package: &str, from: &str) -> Error {
    Error::not_served(
        "resolution",
        format!("{package} is locked from {from}, which the fetch cannot bring"),
    )
    .at(path)
    .help(HELP)
}

#[cfg(test)]
pub(super) mod tests {
    /// A workspace's lock as uv 0.13 writes it: a virtual root, a member
    /// built from its directory, and one package of PyPI.
    pub(crate) const LOCK: &str = r#"version = 1
revision = 5
requires-python = ">=3.12"

[manifest]
members = [
    "app",
    "lib",
]

[[package]]
name = "app"
version = "0.1.0"
source = { virtual = "." }
dependencies = [
    { name = "idna" },
    { name = "lib" },
]

[[package]]
name = "idna"
version = "3.10"
source = { registry = "https://pypi.org/simple" }
sdist = { url = "https://files.pythonhosted.org/packages/f1/70/7703c29685631f5a7590aa73f1f1d3fa9a380e654b86af429e0934a32f7d/idna-3.10.tar.gz", hash = "sha256:12f65c9b470abda6dc35cf8e63cc574b1c52b11df2c86030af0ac09b01b13ea9", size = 190490, upload-time = "2024-09-15T18:07:39.745Z" }
wheels = [
    { url = "https://files.pythonhosted.org/packages/76/c6/c88e154df9c4e1a2a66ccf0005a88dfb2650c1dffb6f5ce603dfbd452ce3/idna-3.10-py3-none-any.whl", hash = "sha256:946d195a0d259cbba61165e88e65941f16e9b36ea6ddb97f00452bae8b1287d3", size = 70442, upload-time = "2024-09-15T18:07:37.964Z" },
]

[[package]]
name = "lib"
version = "0.1.0"
source = { editable = "packages/lib" }
"#;
}
