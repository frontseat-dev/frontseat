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
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct Written {
    #[serde(default)]
    api_version: String,
    #[serde(default)]
    kind: String,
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
    functions: Option<String>,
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
    let Some(document) = repo.yaml::<Written>(&path)? else {
        return Ok(None);
    };
    let text = document.text;
    let written = document.value;
    if written.api_version != API_VERSION || written.kind != "Project" {
        return Ok(None);
    }
    let invalid = |message: &str| Error::invalid("invalid-manifest", &path, message, HELP);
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
    let functions = match written.spec.functions {
        Some(functions) => functions,
        None => {
            // Crossplane builds each directory of its functions' path as a
            // function of its own, from source.
            let directory = written
                .spec
                .paths
                .functions
                .unwrap_or_else(|| "functions".into());
            let pattern = format!("{}/**", literal(&directory));
            if plain(&directory) && !repo.glob(root, &[&pattern])?.is_empty() {
                return Err(not_served(
                    "function-sources",
                    "the project's functions are built from their sources, which nothing of the build does yet: say each in spec.functions, of the source Tarball",
                ));
            }
            Vec::new()
        }
    };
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
    }))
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
    let mut inputs: Vec<Input> = ["**/*.yaml", "**/*.yml"]
        .into_iter()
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
    let written = format!(
        "apiVersion: {API_VERSION}\nkind: Project\nmetadata:\n  name: {}\nspec:\n  repository: {}\n",
        project.name, project.repository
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
    use frontseat_plugin_test::{Files, TestHost, TestPlugin};

    const PROJECT: &str = "apiVersion: dev.crossplane.io/v1alpha1\nkind: Project\nmetadata:\n  name: fleet\nspec:\n  repository: ghcr.io/example/fleet\n  architectures: [amd64, arm64]\n  schemas:\n    languages: [go, json]\n  functions:\n    - source: Tarball\n      tarball:\n        name: function\n        pathPrefix: runtime/function\n";
    const XRD: &str = "apiVersion: apiextensions.crossplane.io/v2\nkind: CompositeResourceDefinition\nmetadata:\n  name: xnets.example.org\n";

    fn files(project: &str) -> Files {
        Files::new()
            .with("fn/crossplane-project.yaml", project)
            .with("fn/apis/xrd.yaml", XRD)
    }

    fn analyzed(files: Files) -> frontseat_plugin_test::Answer<frontseat_plugin::AnalyzeResponse> {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin
            .context(Profile::Development)
            .tool("crossplane", "2.5.0");
        plugin.analyze(&TestHost::new(files), &context, &["fn"])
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
            "apiVersion: dev.crossplane.io/v1alpha1\nkind: Project\nmetadata:\n  name: fleet\nspec:\n  repository: ghcr.io/example/fleet\n"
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
