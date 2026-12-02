//! What a workspace's `pyproject.toml`s and its `uv.toml` say that the
//! plugin holds to what the fetch may reach and to what the actions are
//! given: an index or a source other than PyPI, a requirement of an
//! address, a file a project's build reads beyond its directory, and a
//! version read from version control. What a refusal says never repeats
//! what is written there.

use crate::lock::Member;
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{beneath, join, resolve};
use frontseat_plugin::toml::{Table, Value};
use serde::Deserialize;

/// What the plugin reads of a `pyproject.toml`.
#[derive(Deserialize)]
pub(super) struct Manifest {
    pub(super) project: Option<Project>,
    #[serde(rename = "build-system")]
    build_system: Option<BuildSystem>,
    tool: Option<Table>,
}

#[derive(Deserialize)]
pub(super) struct Project {
    pub(super) name: Option<String>,
    readme: Option<Value>,
    license: Option<Value>,
    #[serde(rename = "license-files", default)]
    license_files: Vec<String>,
    #[serde(default)]
    dynamic: Vec<String>,
}

#[derive(Deserialize)]
struct BuildSystem {
    #[serde(default)]
    requires: Vec<String>,
}

const HELP: &str = "Fetch from PyPI alone: leave other indexes, addresses and git repositories out of pyproject.toml and uv.toml.";

/// The settings of uv that say where it fetches from or how it is let
/// through: not served, since a fetch reaches PyPI alone.
const INDEXES: [&str; 9] = [
    "index",
    "index-url",
    "extra-index-url",
    "find-links",
    "allow-insecure-host",
    "keyring-provider",
    "python-install-mirror",
    "pypy-install-mirror",
    "python-downloads-json-url",
];

/// The build backends that read a project's version from version
/// control, which no action is given.
const VERSIONED: [&str; 8] = [
    "setuptools-scm",
    "hatch-vcs",
    "versioningit",
    "uv-dynamic-versioning",
    "poetry-dynamic-versioning",
    "dunamai",
    "setuptools-git-versioning",
    "vcs-versioning",
];

/// Holds uv's settings at the workspace's root (its manifest's
/// `[tool.uv]` and `uv.toml`) and each of its projects' manifests to what
/// the fetch may reach and what a build is given, and returns the files
/// beyond a built project's directory that its build reads, each relative
/// to the workspace's root.
pub(super) fn held(
    repo: &Repository,
    root: &str,
    manifest: &Manifest,
    configured: bool,
    members: &[Member],
) -> Result<Vec<String>, Error> {
    if configured {
        let path = join(root, "uv.toml");
        if let Some(settings) = repo.toml_table(&path)? {
            uv(&settings, &path)?;
        }
    }
    let mut read = Vec::new();
    for member in members {
        let path = join(&join(root, &member.directory), "pyproject.toml");
        let owned;
        let manifest = if member.directory.is_empty() {
            manifest
        } else {
            let Some(document) = repo.toml::<Manifest>(&path)? else {
                continue;
            };
            owned = document.value;
            &owned
        };
        if let Some(settings) = manifest
            .tool
            .as_ref()
            .and_then(|tool| tool.get("uv"))
            .and_then(Value::as_table)
        {
            uv(settings, &path)?;
        }
        if member.built {
            built(manifest, &member.directory, &path, &mut read)?;
        }
    }
    read.sort();
    read.dedup();
    Ok(read)
}

/// Holds uv's settings, a `[tool.uv]` or a `uv.toml`, to PyPI alone.
fn uv(settings: &Table, path: &str) -> Result<(), Error> {
    if let Some(setting) = INDEXES.iter().find(|name| settings.contains_key(**name)) {
        return Err(Error::not_served(
            "registry",
            format!("{setting} says where uv fetches from or how, which is not served: the fetch reaches PyPI alone"),
        )
        .at(path)
        .help(HELP));
    }
    let build = settings
        .get("build-constraint-dependencies")
        .into_iter()
        .chain(
            settings
                .get("extra-build-dependencies")
                .and_then(Value::as_table)
                .into_iter()
                .flat_map(|table| table.values()),
        );
    for requirements in build {
        direct(strings(requirements), path)?;
    }
    for source in settings
        .get("sources")
        .and_then(Value::as_table)
        .into_iter()
        .flat_map(|sources| sources.values())
        .flat_map(|source| match source {
            Value::Array(each) => each.iter().collect(),
            one => vec![one],
        })
    {
        let Some(source) = source.as_table() else {
            continue;
        };
        if source.contains_key("index") {
            return Err(Error::not_served(
                "registry",
                "a source names an index, which is not served: the fetch reaches PyPI alone",
            )
            .at(path)
            .help(HELP));
        }
        if source.contains_key("git") || source.contains_key("url") {
            return Err(Error::not_served(
                "resolution",
                "a source names a git repository or an address, which the fetch cannot bring",
            )
            .at(path)
            .help(HELP));
        }
    }
    Ok(())
}

/// The strings of a list, or none.
fn strings(value: &Value) -> impl Iterator<Item = &str> {
    value
        .as_array()
        .into_iter()
        .flatten()
        .filter_map(Value::as_str)
}

/// Refuses a requirement of an address (`name @ url`), which uv would
/// fetch from where it names, as it builds and with no lock to check it.
fn direct<'a>(requirements: impl IntoIterator<Item = &'a str>, path: &str) -> Result<(), Error> {
    if requirements
        .into_iter()
        .any(|requirement| requirement.contains('@'))
    {
        return Err(Error::not_served(
            "resolution",
            "a build requirement names an address, which the fetch cannot bring",
        )
        .at(path)
        .help(HELP));
    }
    Ok(())
}

/// A requirement's name as Python's packaging normalizes it.
fn named(requirement: &str) -> String {
    requirement
        .trim()
        .chars()
        .take_while(|c| c.is_ascii_alphanumeric() || matches!(c, '-' | '_' | '.'))
        .map(|c| match c {
            '_' | '.' => '-',
            c => c.to_ascii_lowercase(),
        })
        .collect()
}

/// Holds a project uv builds: its build requirements to no address and
/// no version read from version control, which its action is not given;
/// and adds each file its manifest names beyond its directory (a readme,
/// a license, a license's files), refusing one beyond the workspace's
/// root, where no action of the workspace is given it.
fn built(
    manifest: &Manifest,
    directory: &str,
    path: &str,
    read: &mut Vec<String>,
) -> Result<(), Error> {
    let requires = manifest
        .build_system
        .as_ref()
        .map(|system| system.requires.as_slice())
        .unwrap_or_default();
    direct(requires.iter().map(String::as_str), path)?;
    let Some(project) = manifest.project.as_ref() else {
        return Ok(());
    };
    let dynamic = project.dynamic.iter().any(|field| field == "version");
    if dynamic
        && requires
            .iter()
            .any(|requirement| VERSIONED.contains(&named(requirement).as_str()))
    {
        return Err(Error::not_served(
            "version-control",
            "the project's version is read from version control as it is built, and no action is given the repository's history",
        )
        .at(path)
        .help("Write the project's version in its pyproject.toml."));
    }
    let file = |value: &Value| match value {
        Value::String(file) => Some(file.clone()),
        Value::Table(table) => table.get("file").and_then(Value::as_str).map(String::from),
        _ => None,
    };
    let named_files = project
        .readme
        .iter()
        .chain(&project.license)
        .filter_map(file)
        .chain(project.license_files.iter().cloned());
    for named in named_files {
        let Some(at) = resolve(directory, &named) else {
            return Err(Error::not_served(
                "files-beyond-workspace",
                "the project's build reads a file beyond the workspace's root, which no action of the workspace is given",
            )
            .at(path)
            .help("Keep the files a project names in its pyproject.toml beneath the workspace's root."));
        };
        if beneath(directory, &at).is_none() {
            read.push(at);
        }
    }
    Ok(())
}
