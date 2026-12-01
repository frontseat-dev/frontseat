//! What the plugin reads of a project's files as they stand, before any
//! tool has run: the MSBuild SDKs a project file names, which evaluating
//! it resolves from NuGet, and the projects it references by a literal
//! path, whose SDKs evaluating it resolves too; the nearest global.json,
//! which names SDK versions and the test runner; and the NuGet
//! configuration files above a project. Whatever only MSBuild can say of
//! a project is said by its evaluations (`plan.rs`).
use std::collections::{BTreeMap, BTreeSet};

use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::resolve;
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
    /// The files it imports by a path MSBuild needs nothing to expand but
    /// the file's own directory (`$(MSBuildThisFileDirectory)`), relative
    /// to the repository.
    pub(crate) imports: Vec<String>,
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
    above: &mut Above,
) -> Result<Option<(String, GlobalJson)>, Error> {
    let nearest = above
        .at(repo, directory)?
        .into_iter()
        .find(|file| file == "global.json" || file.ends_with("/global.json"));
    let Some(path) = nearest else {
        return Ok(None);
    };
    let Some(text) = repo.text(&path)? else {
        return Ok(None);
    };
    Ok(Some((path.clone(), read_global_json(&path, &text)?)))
}

/// global.json as the .NET SDK reads it: JSON with comments, which
/// System.Text.Json skips for the SDK, and nothing looser. A trailing
/// comma is refused, as the SDK refuses it ("The JSON object contains a
/// trailing comma at the end which is not supported").
fn read_global_json(path: &str, text: &str) -> Result<GlobalJson, Error> {
    let options = jsonc_parser::ParseOptions {
        allow_comments: true,
        allow_trailing_commas: false,
        allow_loose_object_property_names: false,
        allow_missing_commas: false,
        allow_single_quoted_strings: false,
        allow_hexadecimal_numbers: false,
        allow_unary_plus_numbers: false,
        allow_bare_decimal_point_numbers: false,
        allow_non_finite_numbers: false,
        allow_extended_string_escapes: false,
    };
    jsonc_parser::parse_to_serde_value(text, &options).map_err(|error| {
        Error::invalid(
            "invalid-json",
            path,
            error.to_string(),
            "Correct global.json: the .NET SDK reads JSON with comments, and no trailing comma.",
        )
    })
}

/// The files the .NET SDK and NuGet look for by name in each directory
/// above a project: NuGet's configuration files, and what MSBuild imports
/// of every project beneath (`Directory.Build.props`, `.targets`).
const LOOKED_FOR: [&str; 6] = [
    NUGET_CONFIGS[0],
    NUGET_CONFIGS[1],
    NUGET_CONFIGS[2],
    "Directory.Build.props",
    "Directory.Build.targets",
    "global.json",
];

/// What is in each directory, of the files looked for above projects
/// (and global.json, which the .NET SDK finds from where it runs):
/// each directory asked of the host once, whichever project asks.
#[derive(Default)]
pub(crate) struct Above {
    listed: BTreeMap<String, Vec<String>>,
}

impl Above {
    /// The files looked for at and above a directory, the nearest first.
    fn at(&mut self, repo: &Repository, directory: &str) -> Result<Vec<String>, Error> {
        let mut found = Vec::new();
        for at in upwards(directory) {
            if !self.listed.contains_key(&at) {
                let listed = repo.glob(&at, &LOOKED_FOR)?;
                self.listed.insert(at.clone(), listed);
            }
            found.extend(self.listed[&at].iter().cloned());
        }
        Ok(found)
    }

    /// NuGet's configuration files at and above a directory, each as the
    /// repository names it: NuGet reads every one of them, from where it
    /// runs up to the file system's root.
    pub(crate) fn nuget_configs(
        &mut self,
        repo: &Repository,
        directory: &str,
    ) -> Result<Vec<String>, Error> {
        Ok(self
            .at(repo, directory)?
            .into_iter()
            .filter(|file| NUGET_CONFIGS.iter().any(|name| file.ends_with(name)))
            .collect())
    }

    /// The Directory.Build.props and .targets at and above a directory.
    fn imported_by_name(
        &mut self,
        repo: &Repository,
        directory: &str,
    ) -> Result<Vec<String>, Error> {
        Ok(self
            .at(repo, directory)?
            .into_iter()
            .filter(|file| {
                file.ends_with("Directory.Build.props") || file.ends_with("Directory.Build.targets")
            })
            .collect())
    }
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
    let mut imports = Vec::new();
    for node in project.descendants().filter(roxmltree::Node::is_element) {
        if node.tag_name().name() == "Import" && node.attribute("Sdk").is_none() {
            let written = node
                .attribute("Project")
                .unwrap_or_default()
                .replace("$(MSBuildThisFileDirectory)", "")
                .replace('\\', "/");
            if !written.is_empty() && !written.contains(['$', '@', '%', '*', '?']) {
                if let Some(at) = resolve(directory, &written) {
                    imports.push(at);
                }
            }
        }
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
    Ok(Some(ProjectFile {
        sdks,
        references,
        imports,
    }))
}

/// The SDKs evaluating a project resolves from NuGet: those the project
/// file names, those of each project it references literally, and
/// theirs, and those of every file MSBuild imports for them before it
/// could say anything: each `Directory.Build.props` and
/// `Directory.Build.targets` above a project, which the .NET SDK imports
/// by name (each of every directory, so that one that imports its
/// parent's is read too), and what those import by a path; each with its
/// version, from the file or from the nearest global.json's msbuild-sdks.
/// MSBuild cannot say them itself: an evaluation that lacks an SDK fails
/// at its import (MSB4236), and its command line ignores no missing
/// import. An SDK named with no version that
/// global.json does not name either is one the .NET SDK holds itself.
/// A name or version NuGet gives none is refused at the file that says
/// it.
pub(crate) fn sdks_of(
    repo: &Repository,
    projects: &[String],
    global: Option<&(String, GlobalJson)>,
    above: &mut Above,
) -> Result<BTreeSet<Sdk>, Error> {
    let mut found = BTreeSet::new();
    let mut seen = BTreeSet::new();
    let mut pending: Vec<String> = projects.to_vec();
    for project in projects {
        pending.extend(above.imported_by_name(repo, directory_of(project))?);
    }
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
        for reference in &file.references {
            pending.extend(above.imported_by_name(repo, directory_of(reference))?);
        }
        pending.extend(file.references);
        pending.extend(file.imports);
    }
    Ok(found)
}
