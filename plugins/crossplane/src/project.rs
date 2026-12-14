//! A Crossplane project, `crossplane-project.yaml`, as the plugin reads
//! it, and its actions: its package, which `crossplane project build`
//! builds of its APIs and of the runtime image of each of its functions,
//! and its publish, which `crossplane project push` pushes.
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{join, literal, plain};
use frontseat_plugin::{kinds, placeholders, Repository};
use serde::Deserialize;

use crate::actions::{excluded, TOOL};

/// The file a project is in, at its root, as `crossplane project build`
/// reads it by default.
pub(crate) const FILE: &str = "crossplane-project.yaml";

/// What a project's file says it is.
const API_VERSION: &str = "dev.crossplane.io/v1alpha1";

/// The variable the push reads the registry's credentials from: the
/// directory of Docker's `config.json`, as every client of a registry
/// Crossplane's is built on reads it.
const DOCKER_CONFIG: &str = "DOCKER_CONFIG";

/// The schema languages Crossplane generates in its own process: the
/// others run a container (`runner.RealSchemaRunner`), which an action is
/// given none of.
const LANGUAGES: [&str; 2] = ["go", "json"];

/// What a project is: its name, which its package file is named for, the
/// repository it is pushed to, and the runtime image of each function of
/// it for each architecture, relative to its root, with the line of the
/// project's file that says it.
#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) struct CrossplaneProject {
    pub(crate) name: String,
    pub(crate) repository: String,
    pub(crate) runtimes: Vec<(String, i32)>,
    /// The directories it reads its objects of besides its own root, as
    /// its paths name them, relative to its root: each read whole, a
    /// hidden one among them.
    pub(crate) read: Vec<String>,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct Written {
    #[serde(default)]
    metadata: Named,
    #[serde(default)]
    spec: Spec,
}

#[derive(Default, Deserialize)]
struct Named {
    #[serde(default)]
    name: String,
}

#[derive(Default, Deserialize)]
#[serde(rename_all = "camelCase")]
struct Spec {
    #[serde(default)]
    repository: String,
    #[serde(default)]
    dependencies: Vec<serde_json::Value>,
    functions: Option<Vec<Function>>,
    #[serde(default)]
    paths: Paths,
    architectures: Option<Vec<String>>,
    schemas: Option<Schemas>,
}

#[derive(Default, Deserialize)]
struct Paths {
    apis: Option<String>,
    functions: Option<String>,
    examples: Option<String>,
    operations: Option<String>,
    schemas: Option<String>,
    tests: Option<String>,
}

#[derive(Deserialize)]
struct Schemas {
    languages: Option<Vec<String>>,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct Function {
    #[serde(default)]
    source: String,
    tarball: Option<Tarball>,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct Tarball {
    #[serde(default)]
    path_prefix: String,
}

const HELP: &str = "Write the project as `crossplane project init` does: apiVersion dev.crossplane.io/v1alpha1, kind Project, metadata.name and spec.repository.";

/// The project whose file is at the root, or none where there is none, or
/// it is another tool's. One that is wrong is refused, saying where; one
/// whose build would reach the network or a container runtime is refused
/// as not served.
pub(crate) fn read(repo: &Repository, root: &str) -> Result<Option<CrossplaneProject>, Error> {
    let path = join(root, FILE);
    let Some(document) = repo.yaml::<serde_json::Value>(&path)? else {
        return Ok(None);
    };
    let text = document.text;
    let invalid = |message: &str| Error::invalid("invalid-manifest", &path, message, HELP);
    if document.value["apiVersion"] != API_VERSION || document.value["kind"] != "Project" {
        return Ok(None);
    }
    let written = serde_json::from_value::<Written>(document.value.clone())
        .map_err(|error| invalid(&format!("the project's file is not a project's: {error}")))?;
    // Crossplane reads the file as Go's JSON does, a field by its name in
    // any case: one written in another case than its own is read by it and
    // by nothing here, so it is refused.
    if let Some(field) = cased_otherwise(&document.value) {
        return Err(invalid(&format!("the project writes the field {field} in another case than Crossplane names it, which Crossplane reads as it and this plugin does not")));
    }
    let not_served = |what: &str, message: &str| Error::not_served(what, message).at(&path);
    if repo
        .yaml::<serde_json::Value>(&join(root, crate::manifest::FILE))?
        .is_some()
    {
        return Err(invalid("the directory holds a package's metadata (crossplane.yaml) too, which a project's build makes of the project itself"));
    }
    let name = written.metadata.name;
    if !crate::manifest::is_name(&name) {
        return Err(invalid("the project's metadata.name is not a name its package file can be named for and shipped as: letters, digits and \"._+-\", of at most 250, beginning with neither '-' nor '.'"));
    }
    let repository = written.spec.repository;
    if !is_repository(&repository) {
        return Err(invalid("the project's spec.repository is not a repository of a registry: a host and a path of lower-case letters, digits and \"._-/:\""));
    }
    if !written.spec.dependencies.is_empty() {
        return Err(not_served(
                "project-dependencies",
            "the project's dependencies are resolved from their registries as it is built, which an action reaches none of",
        ));
    }
    let languages = written.spec.schemas.and_then(|schemas| schemas.languages);
    match languages {
        Some(languages) if languages.iter().all(|l| LANGUAGES.contains(&l.as_str())) => {}
        _ => {
            return Err(not_served(
                "schema-languages",
                "the project generates schemas of a language Crossplane generates in a container (or of every language, where spec.schemas.languages says none), which an action is given none of: say spec.schemas.languages, of go and json",
            ))
        }
    }
    let architectures = written
        .spec
        .architectures
        .unwrap_or_else(|| vec!["amd64".into(), "arm64".into()]);
    if architectures.is_empty()
        || !architectures.iter().all(|a| {
            !a.is_empty()
                && a.bytes()
                    .all(|b| b.is_ascii_lowercase() || b.is_ascii_digit())
        })
    {
        return Err(invalid("the project's spec.architectures are not architectures: each lower-case letters and digits, as amd64"));
    }
    let paths = &written.spec.paths;
    let mut read = Vec::new();
    for (field, written, default) in [
        ("apis", &paths.apis, "apis"),
        ("functions", &paths.functions, "functions"),
        ("examples", &paths.examples, "examples"),
        ("operations", &paths.operations, "operations"),
        ("schemas", &paths.schemas, "schemas"),
        ("tests", &paths.tests, "tests"),
    ] {
        let directory = written.as_deref().unwrap_or(default);
        // The APIs may be the project's root itself, "/".
        if field == "apis" && directory == "/" {
            continue;
        }
        if !plain(directory) || directory.split('/').any(|part| part == ".") {
            return Err(invalid(&format!(
                "the project's spec.paths.{field} is not a path beneath the project"
            )));
        }
        if matches!(field, "apis" | "examples" | "operations") {
            read.push(directory.to_string());
        }
    }
    // Crossplane builds each directory beneath its functions' path as a
    // function of its own, from source, where spec.functions says none.
    let functions = written.spec.functions.unwrap_or_default();
    if functions.is_empty() {
        let directory = paths.functions.as_deref().unwrap_or("functions");
        let directly = format!("{}/*/*", literal(directory));
        let beneath = format!("{}/*/*/**", literal(directory));
        if !repo.glob(root, &[&directly])?.is_empty() || !repo.glob(root, &[&beneath])?.is_empty() {
            return Err(not_served(
                "function-sources",
                "the project's functions are built from their sources, which nothing of the build does yet: say each in spec.functions, of the source Tarball",
            ));
        }
    }
    let mut runtimes = Vec::new();
    for function in functions {
        let prefix = match (function.source.as_str(), function.tarball) {
            ("Tarball", Some(tarball)) => tarball.path_prefix,
            ("Tarball", None) => {
                return Err(invalid(
                    "a function of the source Tarball says no tarball",
                ))
            }
            _ => {
                return Err(not_served(
                    "function-sources",
                    "a function of the project is built from its source, which nothing of the build does yet: give its runtime image as a Tarball",
                ))
            }
        };
        if !plain(&prefix) || prefix.split('/').any(|part| part == ".") {
            return Err(invalid(
                "a function's tarball.pathPrefix is not a path beneath the project",
            ));
        }
        let line = frontseat_plugin::repository::line_of(&text, text.find(prefix.as_str()));
        for architecture in &architectures {
            runtimes.push((format!("{prefix}-{architecture}"), line));
        }
    }
    Ok(Some(CrossplaneProject {
        name,
        repository,
        runtimes,
        read,
    }))
}

/// A field of the project's file, of those Crossplane reads, written in
/// another case than its own (`Dependencies`), by where it is.
fn cased_otherwise(value: &serde_json::Value) -> Option<String> {
    const TOP: &[&str] = &["apiVersion", "kind", "metadata", "spec"];
    const METADATA: &[&str] = &["name"];
    const SPEC: &[&str] = &[
        "repository",
        "crossplane",
        "dependencies",
        "functions",
        "paths",
        "architectures",
        "schemas",
        "imageConfigs",
        "maintainer",
        "source",
        "license",
        "description",
        "readme",
    ];
    const PATHS: &[&str] = &[
        "apis",
        "functions",
        "examples",
        "tests",
        "operations",
        "schemas",
    ];
    const SCHEMAS: &[&str] = &["languages"];
    const FUNCTION: &[&str] = &["source", "directory", "tarball"];
    const TARBALL: &[&str] = &["name", "pathPrefix"];
    fn otherwise(value: &serde_json::Value, at: &str, known: &[&str]) -> Option<String> {
        let map = value.as_object()?;
        map.keys().find_map(|key| {
            known
                .iter()
                .any(|k| k.eq_ignore_ascii_case(key) && k != key)
                .then(|| format!("{at}{key}"))
        })
    }
    let spec = &value["spec"];
    otherwise(value, "", TOP)
        .or_else(|| otherwise(&value["metadata"], "metadata.", METADATA))
        .or_else(|| otherwise(spec, "spec.", SPEC))
        .or_else(|| otherwise(&spec["paths"], "spec.paths.", PATHS))
        .or_else(|| otherwise(&spec["schemas"], "spec.schemas.", SCHEMAS))
        .or_else(|| {
            spec["functions"].as_array()?.iter().find_map(|function| {
                otherwise(function, "spec.functions[].", FUNCTION).or_else(|| {
                    otherwise(&function["tarball"], "spec.functions[].tarball.", TARBALL)
                })
            })
        })
}

/// Whether a repository is one of a registry, as an image's reference
/// names it, and nothing a YAML file it is written into reads otherwise.
fn is_repository(repository: &str) -> bool {
    !repository.is_empty()
        && repository.len() <= 255
        && repository.contains('/')
        && !repository.starts_with(['/', '-', '.'])
        && repository
            .bytes()
            .all(|b| b.is_ascii_lowercase() || b.is_ascii_digit() || b"._-/:".contains(&b))
}

/// What a project's package is arranged: it is handed the runtime images
/// other projects leave, where they leave them, which its functions'
/// pathPrefix finds, and nothing is written beside it. No other action
/// of a project is handed anything.
pub(crate) fn arranged(actions: &[String]) -> Result<Vec<File>, Error> {
    kinds::handed_as_left(actions, kinds::PACKAGE, "a Crossplane project")
}

/// The actions of a project at a root, and what it requires of others: the
/// runtime image of each function for each architecture that the checkout
/// does not hold, which another project's package leaves.
pub(crate) fn actions(
    repo: &Repository,
    root: &str,
    project: &CrossplaneProject,
) -> Result<(Vec<Action>, Vec<Requirement>), Error> {
    let manifest = join(root, FILE);
    let excluded = excluded(repo, root)?;
    let mut patterns: Vec<String> = vec!["**/*.yaml".into(), "**/*.yml".into()];
    for directory in &project.read {
        // A directory its paths name is read whole, a hidden one among
        // them, which no pattern of the root's reaches.
        patterns.push(format!("{}/**", literal(directory)));
    }
    let mut inputs: Vec<Input> = patterns
        .iter()
        .map(String::as_str)
        .chain(excluded.iter().map(String::as_str))
        .map(Input::source)
        .collect();
    let mut requires = Vec::new();
    for (runtime, line) in &project.runtimes {
        // Crossplane reads <prefix>-<arch>.tar, else .tar.gz: one the
        // checkout holds is read of it; one it does not is what another
        // project's package leaves, handed to this one by its path.
        let tar = format!("{runtime}.tar");
        let held = repo.glob(root, &[&literal(&tar), &literal(&format!("{tar}.gz"))])?;
        if !held.is_empty() {
            inputs.extend(held.iter().map(|file| {
                Input::source(literal(
                    frontseat_plugin::repository::beneath(root, file).unwrap_or(file),
                ))
            }));
            continue;
        }
        let coordinate = Coordinate::file(join(root, &tar));
        requires.push(Requirement {
            coordinate: Some(coordinate.clone()),
            origin: Some(Origin {
                path: manifest.clone(),
                line: *line,
            }),
            version: String::new(),
            outside: false,
        });
        inputs.push(Input::dependency(coordinate, "{root}"));
    }
    let file = format!("{}.xpkg", project.name);
    let package = Action::new(
        kinds::PACKAGE,
        Command::new([TOOL, "project", "build", "-f", FILE, "-o", "."]),
    )
    .tool(TOOL)
    .inputs(inputs)
    .output(Output::required(&file))
    .package();
    // What the push reads of the project is its name and its repository,
    // written for it beside what it is given: the package the release
    // shipped, pushed at the release's version.
    // Each value quoted, so that YAML reads it as the string it is: a
    // name "null" is that name.
    let quoted = |value: &str| serde_json::Value::String(value.into()).to_string();
    let written = format!(
        "apiVersion: {API_VERSION}\nkind: Project\nmetadata:\n  name: {}\nspec:\n  repository: {}\n",
        quoted(&project.name),
        quoted(&project.repository)
    );
    let publish = Action::new(
        format!("{}/crossplane", kinds::PUBLISH),
        Command::new([
            TOOL.to_string(),
            "project".into(),
            "push".into(),
            "-f".into(),
            format!("{}/{FILE}", placeholders::FILES),
            "--package-file".into(),
            file,
            "--tag".into(),
            placeholders::VERSION.into(),
        ]),
    )
    .tool(TOOL)
    .file(File {
        path: FILE.into(),
        content: written.into_bytes(),
        ..Default::default()
    })
    .publishes([DOCKER_CONFIG]);
    Ok((vec![package, publish], requires))
}

#[cfg(test)]
mod tests {
    use frontseat_plugin::prelude::*;
    use frontseat_plugin_test::Files;

    const PROJECT: &str = "apiVersion: dev.crossplane.io/v1alpha1\nkind: Project\nmetadata:\n  name: fleet\nspec:\n  repository: ghcr.io/example/fleet\n  architectures: [amd64, arm64]\n  schemas:\n    languages: [go, json]\n  functions:\n    - source: Tarball\n      tarball:\n        name: function\n        pathPrefix: runtime/function\n";
    const XRD: &str = "apiVersion: apiextensions.crossplane.io/v2\nkind: CompositeResourceDefinition\nmetadata:\n  name: xnets.example.org\n";

    fn files(project: &str) -> Files {
        Files::new()
            .with("fn/crossplane-project.yaml", project)
            .with("fn/apis/xrd.yaml", XRD)
    }

    fn analyzed(files: Files) -> frontseat_plugin_test::Answer<frontseat_plugin::AnalyzeResponse> {
        crate::analyzed(files, "fn")
    }

    fn project(files: Files) -> Project {
        analyzed(files)
            .answered()
            .analyses
            .remove(0)
            .projects
            .remove(0)
    }

    fn arguments(action: &Action) -> Vec<&str> {
        action
            .command
            .as_ref()
            .unwrap()
            .arguments
            .iter()
            .map(String::as_str)
            .collect()
    }

    fn named<'a>(project: &'a Project, name: &str) -> &'a Action {
        project.actions.iter().find(|a| a.name == name).unwrap()
    }

    /// A Crossplane project is a project of its own kind, named as it is,
    /// whose package `crossplane project build` builds offline, of its
    /// APIs and the runtime image of each function for each architecture,
    /// each required by its path of what another project's package leaves.
    #[test]
    fn a_project_is_packaged_of_the_runtime_image_of_each_function() {
        let project = project(files(PROJECT));
        assert_eq!(
            (
                project.kind.as_str(),
                project.name.as_str(),
                project.manifest.as_str()
            ),
            ("crossplane-project", "fleet", "fn/crossplane-project.yaml")
        );
        let package = named(&project, "package");
        assert!(package.is_package());
        assert_eq!(
            arguments(package),
            [
                "crossplane",
                "project",
                "build",
                "-f",
                "crossplane-project.yaml",
                "-o",
                "."
            ]
        );
        assert_eq!(package.outputs, [Output::required("fleet.xpkg")]);
        let required: Vec<&str> = project
            .requires
            .iter()
            .map(|r| r.coordinate.as_ref().unwrap().name.as_str())
            .collect();
        assert_eq!(
            required,
            [
                "fn/runtime/function-amd64.tar",
                "fn/runtime/function-arm64.tar"
            ]
        );
        assert!(project
            .requires
            .iter()
            .all(|r| r.origin.as_ref().unwrap().line == 14));
        for coordinate in project
            .requires
            .iter()
            .map(|r| r.coordinate.clone().unwrap())
        {
            assert!(package
                .inputs
                .contains(&Input::dependency(coordinate, "{root}")));
        }
    }

    /// A runtime image the checkout holds is read of it, and required of
    /// no one.
    #[test]
    fn a_runtime_image_the_checkout_holds_is_read_of_it() {
        let project = project(
            files(PROJECT)
                .with("fn/runtime/function-amd64.tar", "image")
                .with("fn/runtime/function-arm64.tar.gz", "image"),
        );
        assert!(project.requires.is_empty());
        let package = named(&project, "package");
        assert!(package
            .inputs
            .contains(&Input::source("runtime/function-amd64.tar")));
        assert!(package
            .inputs
            .contains(&Input::source("runtime/function-arm64.tar.gz")));
    }

    /// Its publish pushes the package a release shipped, at the release's
    /// version, to the project's repository, which a file of its own says,
    /// and is given the registry's credentials by DOCKER_CONFIG.
    #[test]
    fn a_project_is_published_by_crossplanes_push_at_the_releases_version() {
        let project = project(files(PROJECT));
        let publish = named(&project, "publish/crossplane");
        assert_eq!(
            arguments(publish),
            [
                "crossplane",
                "project",
                "push",
                "-f",
                "{frontseat.files}/crossplane-project.yaml",
                "--package-file",
                "fleet.xpkg",
                "--tag",
                "{frontseat.version}"
            ]
        );
        assert_eq!(
            String::from_utf8(publish.files[0].content.clone()).unwrap(),
            "apiVersion: dev.crossplane.io/v1alpha1\nkind: Project\nmetadata:\n  name: \"fleet\"\nspec:\n  repository: \"ghcr.io/example/fleet\"\n"
        );
        match publish.kind.as_ref().unwrap() {
            frontseat_plugin::ActionKind::Publish(publish) => {
                assert_eq!(publish.environment, ["DOCKER_CONFIG"]);
            }
            other => panic!("{other:?}"),
        }
    }

    /// What its build would reach a registry or a container runtime for is
    /// refused as not served, each by its name; the control is
    /// `a_project_is_packaged_of_the_runtime_image_of_each_function`.
    #[test]
    fn what_a_build_would_reach_out_for_is_refused_as_not_served() {
        for (reason, project) in [
            (
                "project-dependencies-not-served",
                PROJECT.replace("  functions:", "  dependencies:\n    - type: xpkg\n      xpkg: {apiVersion: pkg.crossplane.io/v1, kind: Provider, package: xpkg.crossplane.io/x, version: v1}\n  functions:"),
            ),
            ("schema-languages-not-served", PROJECT.replace("    languages: [go, json]\n", "    languages: [go, python]\n")),
            ("schema-languages-not-served", PROJECT.replace("  schemas:\n    languages: [go, json]\n", "")),
            (
                "function-sources-not-served",
                PROJECT.replace("    - source: Tarball\n      tarball:\n        name: function\n        pathPrefix: runtime/function\n", "    - source: Directory\n      directory:\n        name: function\n"),
            ),
        ] {
            let refused = analyzed(files(&project)).refused(reason);
            assert_eq!(refused.path, "fn/crossplane-project.yaml", "{reason}");
        }
        // Functions built of their directories, where it says none.
        let unsaid = PROJECT.split("  functions:").next().unwrap().to_string();
        analyzed(files(&unsaid).with("fn/functions/f/main.go", "package main\n"))
            .refused("function-sources-not-served");
        // The control: none said, and none there.
        assert!(project(files(&unsaid)).requires.is_empty());
    }

    /// A field Crossplane reads in any case, written in another than its
    /// own, is refused, since only Crossplane would read it; and so is a
    /// path that leads out of the project.
    #[test]
    fn what_only_crossplane_would_read_is_refused() {
        for written in [
            PROJECT.replace(
                "  functions:",
                "  Dependencies:\n    - type: http\n  functions:",
            ),
            PROJECT.replace("pathPrefix:", "PathPrefix:"),
            PROJECT.replace(
                "  functions:",
                "  paths:\n    schemas: ../fn-cache\n  functions:",
            ),
            PROJECT.replace("  architectures: [amd64, arm64]", "  architectures: amd64"),
        ] {
            analyzed(files(&written)).refused("invalid-manifest");
        }
    }

    /// A directory its paths name is read whole, a hidden one among them.
    #[test]
    fn a_directory_its_paths_name_is_read_whole() {
        let written = PROJECT.replace(
            "  functions:",
            "  paths:\n    examples: .examples\n  functions:",
        );
        let package = project(files(&written)).actions.remove(0);
        assert!(package.inputs.contains(&Input::source(".examples/**")));
        assert!(package.inputs.contains(&Input::source("apis/**")));
    }

    /// Functions are found as Crossplane finds them where it says none:
    /// each directory beneath their path, and not a file there; `[]` says
    /// none, as no list does.
    #[test]
    fn functions_said_by_none_are_found_as_crossplane_finds_them() {
        let unsaid = PROJECT.split("  functions:").next().unwrap().to_string();
        assert!(
            project(files(&unsaid).with("fn/functions/README.md", "# none\n"))
                .requires
                .is_empty()
        );
        let empty = format!("{unsaid}  functions: []\n");
        analyzed(files(&empty).with("fn/functions/f/fn.yaml", "a: 1\n"))
            .refused("function-sources-not-served");
    }

    /// The file a publish is given says the name and the repository as the
    /// strings they are.
    #[test]
    fn the_file_a_publish_is_given_says_its_values_as_strings() {
        let written = PROJECT.replace("name: fleet", "name: \"null\"");
        let project = project(files(&written));
        let publish = project
            .actions
            .iter()
            .find(|a| a.name == "publish/crossplane")
            .unwrap();
        let said = String::from_utf8(publish.files[0].content.clone()).unwrap();
        assert!(said.contains("  name: \"null\"\n"), "{said}");
    }

    /// A project beside a package's metadata, a name that cannot be
    /// shipped and a repository that is none are refused as wrong.
    #[test]
    fn a_project_that_is_wrong_is_refused() {
        for files in [
            files(PROJECT).with("fn/crossplane.yaml", "apiVersion: meta.pkg.crossplane.io/v1\nkind: Configuration\nmetadata:\n  name: x\n"),
            files(&PROJECT.replace("name: fleet", "name: -fleet")),
            files(&PROJECT.replace("ghcr.io/example/fleet", "ghcr.io/Example/fleet x")),
            files(&PROJECT.replace("pathPrefix: runtime/function", "pathPrefix: ../function")),
        ] {
            analyzed(files).refused("invalid-manifest");
        }
    }
}
