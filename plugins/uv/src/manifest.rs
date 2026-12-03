//! What a workspace's `pyproject.toml`s and its `uv.toml` say that the
//! plugin holds to what the fetch may reach and to what the actions are
//! given: an index or a source other than PyPI, a requirement of an
//! address, a file a project's build reads beyond its directory, and a
//! version read from version control, and a build requirement a
//! `setup.py` or `setup.cfg` adds; and what the fetch brings for the
//! install to build the workspace's projects with. What a refusal says
//! never repeats what is written there.

use crate::lock::Member;
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{beneath, join, literal, resolve};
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
    #[serde(rename = "license-files")]
    license_files: Option<Value>,
    #[serde(default)]
    dynamic: Vec<String>,
}

#[derive(Deserialize)]
struct BuildSystem {
    #[serde(default)]
    requires: Vec<String>,
    #[serde(rename = "backend-path")]
    backend_path: Option<Value>,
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

/// The build backend uv builds a project with that names none, as PEP 517
/// says a frontend does.
const LEGACY: &str = "setuptools>=40.8.0";

/// What the workspace's manifests say that the actions need beyond them.
#[derive(Default)]
pub(super) struct Held {
    /// The files beyond a built project's directory that its build reads,
    /// each relative to the workspace's root.
    pub(super) beyond: Vec<String>,
    /// What the projects uv builds are built with, each project's apart,
    /// as uv gives each a build environment of its own: its
    /// `[build-system].requires`, but what uv takes from the workspace,
    /// and what uv's settings add to them or hold them to, which the
    /// fetch brings into the cache for the install to build with
    /// offline. Projects built with the same are one.
    pub(super) building: Vec<Vec<String>>,
    /// What uv's settings at the workspace's root say of how build
    /// requirements are resolved, as `uv pip`'s options (`resolving`).
    pub(super) resolving: Vec<String>,
}

/// Holds uv's settings at the workspace's root (its manifest's
/// `[tool.uv]` and `uv.toml`) and each of its projects' manifests to what
/// the fetch may reach and what a build is given, and returns what the
/// actions need beyond the manifests. `present` is the `setup.py`s and
/// `setup.cfg`s of the projects uv builds that are there, relative to the
/// repository.
pub(super) fn held(
    repo: &Repository,
    root: &str,
    manifest: &Manifest,
    configured: bool,
    present: &[String],
    members: &[Member],
) -> Result<Held, Error> {
    let mut held = Held::default();
    // uv reads its settings at the workspace's root from uv.toml where
    // there is one, and from the manifest's `[tool.uv]` where there is
    // none, which uv.toml masks. Sources are the manifest's alike.
    let tool = |manifest: &Manifest| {
        manifest
            .tool
            .as_ref()
            .and_then(|tool| tool.get("uv"))
            .and_then(Value::as_table)
            .cloned()
    };
    let path = join(root, "pyproject.toml");
    let configured = match configured {
        true => repo.toml_table(&join(root, "uv.toml"))?,
        false => None,
    };
    let settings_path = match configured {
        Some(_) => join(root, "uv.toml"),
        None => path.clone(),
    };
    let settings = configured.or_else(|| tool(manifest));
    // What the settings add to a build's requirements, by the package
    // built: the root's settings alone, as uv reads them, and none of a
    // member's, which uv does not read.
    let mut extra = Vec::new();
    if let Some(settings) = &settings {
        uv(settings, &settings_path)?;
        extra = extras(settings, &settings_path)?;
        held.resolving = resolving(settings);
    }
    let workspace = tool(manifest).unwrap_or_default();
    sources(&workspace, &path)?;
    // Each project of the workspace, by its name as uv normalizes it.
    let mut read = Vec::new();
    for member in members {
        let path = join(&join(root, &member.directory), "pyproject.toml");
        if member.directory.is_empty() {
            read.push((member, path, None));
            continue;
        }
        let Some(document) = repo.toml::<Manifest>(&path)? else {
            continue;
        };
        if let Some(settings) = tool(&document.value) {
            uv(&settings, &path)?;
            sources(&settings, &path)?;
        }
        read.push((member, path, Some(document.value)));
    }
    let name_of = |manifest: &Manifest| {
        manifest
            .project
            .as_ref()
            .and_then(|project| project.name.as_deref())
            .map(named)
    };
    let projects: Vec<(Option<String>, bool)> = read
        .iter()
        .map(|(member, _, owned)| (name_of(owned.as_ref().unwrap_or(manifest)), member.built))
        .collect();
    let empty = Table::new();
    let mut groups = Vec::new();
    for (member, path, owned) in &read {
        if !member.built {
            continue;
        }
        let manifest = owned.as_ref().unwrap_or(manifest);
        let mut requires = built(
            repo,
            root,
            present,
            manifest,
            &member.directory,
            path,
            &mut held,
        )?;
        let name = name_of(manifest);
        if let Some(name) = &name {
            for (package, extra) in &extra {
                if package == name {
                    requires.extend(extra.iter().cloned());
                }
            }
        }
        let own = tool(manifest).unwrap_or_default();
        let own = own
            .get("sources")
            .and_then(Value::as_table)
            .unwrap_or(&empty);
        let shared = workspace
            .get("sources")
            .and_then(Value::as_table)
            .unwrap_or(&empty);
        let mut group = Vec::new();
        for requirement in requires {
            // A member's own sources are read from its directory, and the
            // root's from the root's, as uv reads a source's path.
            let source = own
                .iter()
                .map(|source| (source, member.directory.as_str()))
                .chain(shared.iter().map(|source| (source, "")))
                .find(|((package, _), _)| named(package) == named(&requirement))
                .map(|((_, source), base)| (local(source), base));
            match source {
                None | Some((Local::No, _)) => group.push(requirement),
                // uv builds a project of the workspace it takes a build
                // requirement from with the workspace, with its own
                // build requirements, which are resolved as its own: one
                // of the workspace's (`workspace = true`), or one the lock
                // holds uv builds from the directory a path names.
                Some((Local::Workspace, _))
                    if projects.iter().any(|(project, built)| {
                        *built && project.as_deref() == Some(&named(&requirement))
                    }) => {}
                Some((Local::Path(directory), base))
                    if resolve(base, &directory).is_some_and(|directory| {
                        members
                            .iter()
                            .any(|member| member.built && member.directory == directory)
                    }) => {}
                Some(_) => {
                    return Err(Error::not_served(
                        "resolution",
                        "a build requirement is taken from a path that is no project the lock holds uv builds, or from a project of the workspace uv does not build, which the resolve cannot hold to one build",
                    )
                    .at(path.as_str())
                    .help("Build the project with what it requires of PyPI, or of a project of the workspace uv builds."));
                }
            }
        }
        groups.push(group);
    }
    // What the settings add to a package no project of the workspace is,
    // is resolved apart.
    for (package, extra) in &extra {
        if !projects
            .iter()
            .any(|(project, _)| project.as_deref() == Some(package.as_str()))
        {
            groups.push(extra.clone());
        }
    }
    let mut groups: Vec<Vec<String>> = groups
        .into_iter()
        .filter(|group| !group.is_empty())
        .map(|mut group| {
            group.sort();
            group.dedup();
            group
        })
        .collect();
    groups.sort();
    groups.dedup();
    // A package `dependency-metadata` describes is resolved by what it
    // says in place of what the index does, which the resolve is not
    // given.
    if settings
        .as_ref()
        .and_then(|settings| settings.get("dependency-metadata"))
        .and_then(Value::as_array)
        .into_iter()
        .flatten()
        .filter_map(|entry| entry.get("name").and_then(Value::as_str))
        .any(|name| {
            groups
                .iter()
                .flatten()
                .any(|requirement| named(requirement) == named(name))
        })
    {
        return Err(Error::not_served(
            "settings",
            "dependency-metadata describes a package a build requires, which the resolve is not given",
        )
        .at(path.as_str())
        .help("Leave what a build requires out of dependency-metadata."));
    }
    held.building = groups;
    held.beyond.sort();
    held.beyond.dedup();
    Ok(held)
}

/// What uv's settings say of how a build's requirements are resolved, as
/// the options of `uv pip` that say the same: what `uv sync` resolves
/// them by (uv's `BuildDispatch`, which gives its resolver the settings'
/// `exclude-newer` and build options and nothing else of them,
/// crates/uv-dispatch/src/lib.rs at 9440111cb), each written with its
/// value in one argument, so that no value is read as an option. The
/// resolve and the fetch read no settings of their own (`--no-config`),
/// since `uv pip` reads `[tool.uv.pip]` too, which `uv sync` does not.
fn resolving(settings: &Table) -> Vec<String> {
    let value = |value: &Value| match value {
        Value::String(text) => Some(text.clone()),
        Value::Boolean(false) => Some("false".to_string()),
        _ => None,
    };
    let names = |name: &str| -> Vec<String> {
        settings
            .get(name)
            .and_then(Value::as_array)
            .into_iter()
            .flatten()
            .filter_map(Value::as_str)
            .map(String::from)
            .collect()
    };
    let mut options = Vec::new();
    if let Some(date) = settings.get("exclude-newer").and_then(value) {
        options.push(format!("--exclude-newer={date}"));
    }
    for (package, date) in settings
        .get("exclude-newer-package")
        .and_then(Value::as_table)
        .into_iter()
        .flatten()
    {
        if let Some(date) = value(date) {
            options.push(format!("--exclude-newer-package={package}={date}"));
        }
    }
    let on = |name: &str| settings.get(name).and_then(Value::as_bool) == Some(true);
    if on("no-build") {
        options.push("--no-build".to_string());
    } else {
        options.extend(
            names("no-build-package")
                .into_iter()
                .map(|name| format!("--only-binary={name}")),
        );
        if on("no-binary") {
            options.push("--no-binary=:all:".to_string());
        } else {
            options.extend(
                names("no-binary-package")
                    .into_iter()
                    .map(|name| format!("--no-binary={name}")),
            );
        }
    }
    options
}

/// The settings of uv that move what the actions keep or set what a
/// build runs with: not served.
const SETTINGS: [&str; 2] = ["cache-dir", "extra-build-variables"];

/// Holds uv's settings, a `[tool.uv]` or a `uv.toml`, to PyPI alone and
/// to what moves nothing the actions keep.
fn uv(settings: &Table, path: &str) -> Result<(), Error> {
    if let Some(setting) = INDEXES.iter().find(|name| settings.contains_key(**name)) {
        return Err(Error::not_served(
            "registry",
            format!("{setting} says where uv fetches from or how, which is not served: the fetch reaches PyPI alone"),
        )
        .at(path)
        .help(HELP));
    }
    if let Some(setting) = SETTINGS.iter().find(|name| settings.contains_key(**name)) {
        return Err(Error::not_served(
            "settings",
            format!(
                "{setting} moves uv's cache or sets what a build runs with, which is not served"
            ),
        )
        .at(path)
        .help("Leave cache-dir and extra-build-variables out of pyproject.toml and uv.toml."));
    }
    Ok(())
}

/// What the root's settings add to a build's requirements
/// (`extra-build-dependencies`), by the package built, as uv normalizes
/// its name. What holds every build (`build-constraint-dependencies`) is
/// read from the lock, where uv recorded it.
fn extras(settings: &Table, path: &str) -> Result<Vec<(String, Vec<String>)>, Error> {
    let mut extra = Vec::new();
    for (package, requirements) in settings
        .get("extra-build-dependencies")
        .and_then(Value::as_table)
        .into_iter()
        .flatten()
    {
        // A requirement of a table (`match-runtime`) takes its version
        // from what is installed, which the fetch cannot know.
        if requirements
            .as_array()
            .is_some_and(|each| each.iter().any(|one| !one.is_str()))
        {
            return Err(Error::not_served(
                "resolution",
                "a build requirement is a table, matched to what is installed, which the fetch cannot bring",
            )
            .at(path)
            .help("Name each build requirement as a string."));
        }
        direct(strings(requirements), path)?;
        extra.push((
            named(package),
            strings(requirements).map(String::from).collect(),
        ));
    }
    Ok(extra)
}

/// Whether uv takes a package from the workspace by its source: from one
/// of its projects (`workspace = true`), from a path, from neither, or,
/// of a list of sources, one for each marker, extra or group, from some
/// and not others (`Mixed`).
enum Local {
    No,
    Workspace,
    Path(String),
    Mixed,
}

/// Where a source of `[tool.uv.sources]` takes its package from: a list
/// of sources is the workspace's, or of no path, only where each is.
fn local(source: &Value) -> Local {
    let one = |source: &Value| {
        let table = source.as_table();
        if let Some(path) = table.and_then(|table| table.get("path")) {
            path.as_str()
                .map_or(Local::Mixed, |path| Local::Path(path.to_string()))
        } else if table
            .is_some_and(|table| table.get("workspace").and_then(Value::as_bool) == Some(true))
        {
            Local::Workspace
        } else {
            Local::No
        }
    };
    match source {
        Value::Array(each) => {
            let each: Vec<Local> = each.iter().map(one).collect();
            if each.iter().all(|local| matches!(local, Local::No)) {
                Local::No
            } else if each.iter().all(|local| matches!(local, Local::Workspace)) {
                Local::Workspace
            } else {
                Local::Mixed
            }
        }
        one_source => one(one_source),
    }
}

/// Holds the sources of a `[tool.uv]` to PyPI and the checkout.
fn sources(settings: &Table, path: &str) -> Result<(), Error> {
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
/// fetch from where it names, as it builds and with no lock to check it;
/// and one that is no requirement, as PEP 508 writes one: a name, of
/// letters, digits, `-`, `_` and `.`, begun and ended by a letter or a
/// digit, then nothing or what may follow one (extras, a specifier, a
/// marker, an address), on one line. So nothing the resolve is given is
/// read as an option of a requirements file (`--extra-index-url=…`), an
/// address or a path (`https://…/pkg.whl`, `vendor/thing`), nor a name
/// uv reads as an archive's file (`thing.whl`, `thing.tar.gz`: its
/// `looks_like_archive`, crates/uv-pep508/src/lib.rs at 9440111cb).
fn direct<'a>(requirements: impl IntoIterator<Item = &'a str>, path: &str) -> Result<(), Error> {
    let requirements: Vec<&str> = requirements.into_iter().collect();
    let written = |requirement: &str| {
        let requirement = requirement.trim();
        let name = requirement
            .find(|c: char| !(c.is_ascii_alphanumeric() || matches!(c, '-' | '_' | '.')))
            .unwrap_or(requirement.len());
        let (named, rest) = requirement.split_at(name);
        let archive = [".whl", ".zip", ".tgz", ".tar", ".tar.gz"]
            .iter()
            .any(|extension| named.ends_with(extension));
        !archive
            && named.starts_with(|c: char| c.is_ascii_alphanumeric())
            && named.ends_with(|c: char| c.is_ascii_alphanumeric())
            && (rest.is_empty()
                || rest
                    .trim_start()
                    .starts_with(['[', '(', '<', '>', '=', '!', '~', ';', '@']))
            && !requirement.contains(['\n', '\r'])
    };
    if !requirements.iter().all(|requirement| written(requirement)) {
        return Err(Error::invalid(
            "invalid-manifest",
            path,
            "a build requirement is no requirement: one begins with its name",
            "Name each build requirement as PEP 508 writes one, its name first.",
        ));
    }
    if requirements
        .iter()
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

/// A requirement's name as Python's packaging normalizes it (PEP 503):
/// lower case, each run of `-`, `_` and `.` one `-`.
fn named(requirement: &str) -> String {
    let mut name = String::new();
    for c in requirement
        .trim()
        .chars()
        .take_while(|c| c.is_ascii_alphanumeric() || matches!(c, '-' | '_' | '.'))
    {
        match c {
            '-' | '_' | '.' if name.ends_with('-') => {}
            '-' | '_' | '.' => name.push('-'),
            c => name.push(c.to_ascii_lowercase()),
        }
    }
    name
}

/// Holds a project uv builds: its build requirements to no address, no
/// version read from version control, which its action is not given, and
/// none a `setup.py` or `setup.cfg` adds (`setup_requires`), which only
/// running the build reveals and so no fetch brings; adds its build
/// requirements to what the fetch brings, and each file its manifest
/// names beyond its directory (a readme, a license, a license's files),
/// refusing one beyond the workspace's root, where no action of the
/// workspace is given it.
fn built(
    repo: &Repository,
    root: &str,
    present: &[String],
    manifest: &Manifest,
    directory: &str,
    path: &str,
    held: &mut Held,
) -> Result<Vec<String>, Error> {
    let requires = manifest
        .build_system
        .as_ref()
        .map(|system| system.requires.as_slice())
        .unwrap_or_default();
    direct(requires.iter().map(String::as_str), path)?;
    if manifest
        .build_system
        .as_ref()
        .is_some_and(|system| system.backend_path.is_some())
    {
        return Err(Error::not_served(
            "in-tree-backend",
            "the project is built by a backend of the checkout's own (backend-path), which is not served",
        )
        .at(path)
        .help("Build the project with a backend of PyPI, named in [build-system].requires."));
    }
    let building = match &manifest.build_system {
        Some(_) => requires.to_vec(),
        None => vec![LEGACY.into()],
    };
    for setup in ["setup.py", "setup.cfg"] {
        let file = join(&join(root, directory), setup);
        if !present.contains(&file) {
            continue;
        }
        if repo
            .read(&file)?
            .is_some_and(|text| text.windows(14).any(|w| w == b"setup_requires"))
        {
            return Err(Error::not_served(
                "setup-requires",
                "the project's setup_requires are known only as it is built, so the fetch cannot bring them for the offline install",
            )
            .at(file)
            .help("Name what the project is built with in its pyproject.toml's [build-system].requires."));
        }
    }
    let Some(project) = manifest.project.as_ref() else {
        return Ok(building);
    };
    let dynamic = project.dynamic.iter().any(|field| field == "version");
    // pdm-backend reads the version from version control where its
    // version's source says so.
    let pdm_scm = manifest
        .tool
        .as_ref()
        .and_then(|tool| tool.get("pdm"))
        .and_then(|pdm| pdm.get("version"))
        .and_then(|version| version.get("source"))
        .and_then(Value::as_str)
        == Some("scm");
    if dynamic
        && (pdm_scm
            || requires
                .iter()
                .any(|requirement| VERSIONED.contains(&named(requirement).as_str())))
    {
        return Err(Error::not_served(
            "version-control",
            "the project's version is read from version control as it is built, and no action is given the repository's history",
        )
        .at(path)
        .help("Write the project's version in its pyproject.toml."));
    }
    // A readme or a license is a file: a string, or a table's `file`; a
    // license of a string is an SPDX expression, no file. License files
    // are patterns: a list, or Hatch's table of `paths` and `globs`.
    let file = |value: &Value| match value {
        Value::String(file) => Some(file.clone()),
        Value::Table(table) => table.get("file").and_then(Value::as_str).map(String::from),
        _ => None,
    };
    let license = match &project.license {
        Some(Value::Table(table)) => table.get("file").and_then(Value::as_str).map(String::from),
        _ => None,
    };
    let named_files = project
        .readme
        .iter()
        .filter_map(file)
        .chain(license)
        .map(|name| (name, false));
    let patterns = match &project.license_files {
        Some(Value::Table(table)) => ["paths", "globs"]
            .iter()
            .flat_map(|key| table.get(*key).map(strings).into_iter().flatten())
            .map(|pattern| (pattern.to_string(), true))
            .collect(),
        Some(list) => strings(list)
            .map(|pattern| (pattern.to_string(), true))
            .collect(),
        None => Vec::new(),
    };
    for (named, pattern) in named_files.chain(patterns) {
        let Some(at) = resolve(directory, &named) else {
            return Err(Error::not_served(
                "files-beyond-workspace",
                "the project's build reads a file beyond the workspace's root, which no action of the workspace is given",
            )
            .at(path)
            .help("Keep the files a project names in its pyproject.toml beneath the workspace's root."));
        };
        if !pattern && (at.is_empty() || at == directory || named.ends_with('/')) {
            return Err(Error::invalid(
                "invalid-manifest",
                path,
                "the project's readme or license names a directory, not a file",
                "Name the file in pyproject.toml.",
            ));
        }
        if beneath(directory, &at).is_none() {
            held.beyond.push(if pattern { at } else { literal(&at) });
        }
    }
    Ok(building)
}
