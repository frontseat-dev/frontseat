//! What the plugin reads of a project's files as they stand, before any
//! tool has run: the MSBuild SDKs a project file names, which evaluating
//! it resolves from NuGet, and the projects it references by a literal
//! path, whose SDKs evaluating it resolves too; the nearest global.json,
//! which names SDK versions and the test runner; and the NuGet
//! configuration files above a project. Whatever only MSBuild can say of
//! a project is said by its evaluations (`plan.rs`).
use std::collections::{BTreeMap, BTreeSet};

use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{join, resolve};
use serde::Deserialize;

/// The test runner global.json chooses by name: Microsoft.Testing.Platform's
/// own `dotnet test`, in place of VSTest's.
pub(crate) const PLATFORM_RUNNER: &str = "Microsoft.Testing.Platform";

/// The spellings NuGet looks for its configuration by, in a directory.
pub(crate) const NUGET_CONFIGS: [&str; 3] = ["nuget.config", "NuGet.config", "NuGet.Config"];

/// An MSBuild SDK that evaluating a project resolves from NuGet: one named
/// with a version, in the project file or by global.json.
#[derive(Clone, Debug, PartialEq, Eq, PartialOrd, Ord)]
pub(crate) struct Sdk {
    pub(crate) name: String,
    pub(crate) version: String,
}

impl Sdk {
    /// The SDK as `dotnet package download` is told it: `name@version`.
    pub(crate) fn package(&self) -> String {
        format!("{}@{}", self.name, self.version)
    }
}

/// A project file as it stands: the SDKs it names, each with its version
/// where it says one, and the project files it references by a path
/// written plainly, relative to the repository.
pub(crate) struct ProjectFile {
    pub(crate) sdks: Vec<(String, Option<String>)>,
    pub(crate) references: Vec<String>,
}

/// global.json as the .NET SDK reads it: what this plugin reads of it.
#[derive(Debug, Default, Deserialize)]
pub(crate) struct GlobalJson {
    #[serde(rename = "msbuild-sdks", default)]
    pub(crate) msbuild_sdks: BTreeMap<String, String>,
    #[serde(default)]
    pub(crate) test: Option<TestSettings>,
}

#[derive(Debug, Default, Deserialize)]
pub(crate) struct TestSettings {
    #[serde(default)]
    pub(crate) runner: Option<String>,
}

/// The directory a repository-relative file is in ("" at the root).
pub(crate) fn directory_of(path: &str) -> &str {
    path.rsplit_once('/').map_or("", |(directory, _)| directory)
}

/// The directories from `directory` up to the repository's root, the
/// nearest first.
pub(crate) fn upwards(directory: &str) -> Vec<String> {
    let mut out = vec![directory.to_string()];
    let mut at = directory;
    while !at.is_empty() {
        at = directory_of(at);
        out.push(at.to_string());
    }
    out
}

/// The nearest global.json at or above a directory, as the .NET SDK
/// finds it from where a command runs, with where it is.
pub(crate) fn global_json(
    repo: &Repository,
    directory: &str,
) -> Result<Option<(String, GlobalJson)>, Error> {
    for at in upwards(directory) {
        let path = join(&at, "global.json");
        if let Some(read) = repo.json::<GlobalJson>(&path)? {
            return Ok(Some((path, read.value)));
        }
    }
    Ok(None)
}

/// The NuGet configuration files at and above a directory, each as the
/// repository names it: NuGet reads every one of them, from where it
/// runs up to the file system's root.
pub(crate) fn nuget_configs(repo: &Repository, directory: &str) -> Result<Vec<String>, Error> {
    let mut found = Vec::new();
    for at in upwards(directory) {
        found.extend(repo.glob(&at, &NUGET_CONFIGS)?);
    }
    Ok(found)
}

/// Whether a name is one NuGet gives a package or a version: letters,
/// digits and `._-+`, as nothing else reaches a command line from it.
pub(crate) fn package_word(word: &str) -> bool {
    !word.is_empty()
        && !word.starts_with(['-', '.'])
        && word
            .bytes()
            .all(|b| b.is_ascii_alphanumeric() || b"._-+".contains(&b))
}

/// Reads a project file: the SDKs it names (the `Sdk` attribute of its
/// `Project`, each `Name/Version` or `Name`, its `Sdk` elements and the
/// SDK of each `Import`), and the projects it references by a path that
/// names one file and no property, item or wildcard, resolved against
/// its directory. A file that is not MSBuild's XML is refused, as MSBuild
/// refuses to load it.
pub(crate) fn read(repo: &Repository, path: &str) -> Result<Option<ProjectFile>, Error> {
    let Some(text) = repo.text(path)? else {
        return Ok(None);
    };
    let text = text.strip_prefix('\u{feff}').unwrap_or(&text);
    let invalid = |why: String| {
        Error::invalid(
            "invalid-manifest",
            path,
            why,
            "Correct the project file: MSBuild refuses to load it as it is.",
        )
    };
    let document = roxmltree::Document::parse(text).map_err(|error| {
        let line = i32::try_from(error.pos().row).unwrap_or(0);
        invalid(format!(
            "the project file is not XML MSBuild reads: {error}"
        ))
        .at_line(path, line)
    })?;
    let project = document.root_element();
    if project.tag_name().name() != "Project" {
        return Err(invalid(
            "the project file's element is not <Project>".to_string(),
        ));
    }
    let directory = directory_of(path);
    let mut sdks = Vec::new();
    let mut named = |spelled: &str| {
        for one in spelled.split(';').map(str::trim).filter(|s| !s.is_empty()) {
            match one.split_once('/') {
                Some((name, version)) => {
                    sdks.push((name.trim().to_string(), Some(version.trim().to_string())))
                }
                None => sdks.push((one.to_string(), None)),
            }
        }
    };
    if let Some(spelled) = project.attribute("Sdk") {
        named(spelled);
    }
    let mut references = Vec::new();
    for node in project.descendants().filter(roxmltree::Node::is_element) {
        match node.tag_name().name() {
            "Sdk" | "Import" => {
                let name = node.attribute(if node.tag_name().name() == "Sdk" {
                    "Name"
                } else {
                    "Sdk"
                });
                if let Some(name) = name {
                    match node.attribute("Version") {
                        Some(version) => named(&format!("{name}/{version}")),
                        None => named(name),
                    }
                }
            }
            "ProjectReference" => {
                for include in node
                    .attribute("Include")
                    .unwrap_or_default()
                    .split(';')
                    .map(str::trim)
                    .filter(|s| !s.is_empty())
                {
                    // What MSBuild expands only it can say: its evaluation
                    // walks every reference, this reads only a literal one.
                    if include.contains(['$', '@', '%', '*', '?']) {
                        continue;
                    }
                    if let Some(at) = resolve(directory, &include.replace('\\', "/")) {
                        references.push(at);
                    }
                }
            }
            _ => {}
        }
    }
    Ok(Some(ProjectFile { sdks, references }))
}

/// The SDKs evaluating a project resolves from NuGet: those the project
/// file names, and those of each project it references literally, and
/// theirs, each with its version, from the file or from the nearest
/// global.json's msbuild-sdks. An SDK named with no version that
/// global.json does not name either is one the .NET SDK holds itself.
/// A name or version NuGet gives none is refused at the file that says
/// it.
pub(crate) fn sdks_of(
    repo: &Repository,
    projects: &[String],
    global: Option<&(String, GlobalJson)>,
) -> Result<BTreeSet<Sdk>, Error> {
    let mut found = BTreeSet::new();
    let mut seen = BTreeSet::new();
    let mut pending: Vec<String> = projects.to_vec();
    while let Some(path) = pending.pop() {
        if !seen.insert(path.clone()) {
            continue;
        }
        let Some(file) = read(repo, &path)? else {
            continue;
        };
        for (name, version) in file.sdks {
            let version = version
                .or_else(|| global.and_then(|(_, json)| json.msbuild_sdks.get(&name).cloned()));
            let Some(version) = version else { continue };
            if !package_word(&name) || !package_word(&version) {
                return Err(Error::invalid(
                    "invalid-manifest",
                    &path,
                    format!("the MSBuild SDK {name}/{version} is not a NuGet package's name and version"),
                    "Name an MSBuild SDK as NuGet names a package: Name/1.2.3.",
                ));
            }
            found.insert(Sdk { name, version });
        }
        pending.extend(file.references);
    }
    Ok(found)
}
