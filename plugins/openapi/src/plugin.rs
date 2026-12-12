use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{beneath, literal};

use crate::{refs, spec};

pub(crate) struct OpenApiPlugin;

/// The ecosystem of the coordinate a spec is required by: its path in the
/// repository is its name.
pub(crate) const ECOSYSTEM: &str = "openapi";

/// The input set a spec hands over: it and every file it reaches.
const SPEC: &str = "spec";

impl Plugin for OpenApiPlugin {
    fn describe(&self) -> Description {
        let mut interests = vec![format!("**/{}", spec::CATALOG)];
        interests.extend(spec::NAMES.map(|name| format!("**/{name}")));
        interests.push("!**/node_modules/**".into());
        Description {
            name: "openapi".into(),
            interests,
            ..Default::default()
        }
    }

    fn analyze(&self, repo: &Repository, root: &str) -> Result<Analysis, Error> {
        let Some(found) = spec::find(repo, root)? else {
            return Ok(Analysis::default());
        };
        let reached = refs::closure(repo, &found.path)?;
        let mut inputs = Vec::with_capacity(reached.len());
        for file in &reached {
            // A Provision hands an input set, and an input set is of files
            // beneath its project: a file above it would reach no one that
            // requires the spec (Project.workspace_files are staged for
            // the project's own actions alone, and it has none).
            let Some(within) = beneath(root, file) else {
                return Err(Error::not_served(
                    "references-outside-project",
                    format!("the spec {} reaches {file}, which is not beneath its directory, and what requires the spec would not be handed it", found.path),
                )
                .at(&found.path)
                .help("Keep every file a spec refers to beneath the spec's directory."));
            };
            inputs.push(Input::source(literal(within)));
        }
        Ok(Analysis {
            projects: vec![Project {
                root: root.into(),
                kind: "openapi-spec".into(),
                name: found.name,
                manifest: found.path.clone(),
                provides: vec![Provision {
                    coordinate: Some(Coordinate {
                        ecosystem: ECOSYSTEM.into(),
                        name: found.path,
                    }),
                    sources: SPEC.into(),
                    ..Default::default()
                }],
                input_sets: vec![InputSet {
                    name: SPEC.into(),
                    inputs,
                    accepts_generated: false,
                    excerpted: Vec::new(),
                }],
                ..Default::default()
            }],
            ..Default::default()
        })
    }
}

#[cfg(test)]
mod tests {
    use frontseat_plugin::prelude::*;
    use frontseat_plugin::AnalyzeResponse;
    use frontseat_plugin_test::{Answer, Files, TestHost, TestPlugin};

    const SPEC: &str = "openapi: 3.1.0\ninfo: {title: Orders, version: 1.0.0}\ncomponents:\n  schemas:\n    Pet: {$ref: 'schemas/pet.yaml'}\n";

    fn analyzed(files: Files, root: &str) -> Answer<AnalyzeResponse> {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        plugin.analyze(&TestHost::new(files), &context, &[root])
    }

    fn project(files: Files, root: &str) -> Option<Project> {
        analyzed(files, root).answered().analyses[0]
            .projects
            .first()
            .cloned()
    }

    /// A spec named by its file's name is a project that hands over
    /// itself and the files it refers to, by its path: what refers to
    /// nothing is not handed, and a file of the name that is no OpenAPI
    /// document is no project.
    #[test]
    fn a_spec_is_a_project_that_hands_over_what_it_reaches() {
        let files = Files::new()
            .with("orders/openapi.yaml", SPEC)
            .with("orders/schemas/pet.yaml", "type: object\n")
            .with("orders/notes.yaml", "type: object\n");
        let found = project(files, "orders").unwrap();
        assert_eq!(
            (
                found.kind.as_str(),
                found.name.as_str(),
                found.manifest.as_str()
            ),
            ("openapi-spec", "orders", "orders/openapi.yaml")
        );
        assert_eq!(
            found.input_sets,
            [InputSet {
                name: "spec".into(),
                inputs: vec![
                    Input::source("openapi.yaml"),
                    Input::source("schemas/pet.yaml")
                ],
                accepts_generated: false,
                excerpted: Vec::new(),
            }]
        );
        assert_eq!(
            found.provides,
            [Provision {
                coordinate: Some(Coordinate {
                    ecosystem: "openapi".into(),
                    name: "orders/openapi.yaml".into()
                }),
                sources: "spec".into(),
                ..Default::default()
            }]
        );
        assert!(found.workspace_files.is_empty() && found.actions.is_empty());
        let not_a_spec = Files::new().with("tool/openapi.yaml", "generatorName: go\n");
        assert!(project(not_a_spec, "tool").is_none());
    }

    /// An API entity of type openapi names the spec of its catalog file's
    /// directory, and names the project, whatever the spec's file is
    /// called; one of another type names none, and the file named
    /// openapi.yaml is the spec then.
    #[test]
    fn an_api_entity_names_the_spec_of_its_directory() {
        let catalog = |kind: &str, definition: &str| {
            format!("apiVersion: backstage.io/v1alpha1\nkind: Component\nmetadata: {{name: orders-service}}\nspec: {{type: service}}\n---\napiVersion: backstage.io/v1alpha1\nkind: API\nmetadata: {{name: orders-api}}\nspec:\n  type: {kind}\n  definition: {definition}\n")
        };
        for definition in ["orders.yaml", "./orders.yaml", "{$text: ./orders.yaml}"] {
            let files = Files::new()
                .with("orders/catalog-info.yaml", catalog("openapi", definition))
                .with("orders/orders.yaml", "openapi: 3.1.0\n")
                .with("orders/openapi.yaml", "openapi: 3.1.0\n");
            let found = project(files, "orders").unwrap();
            assert_eq!(
                (found.name.as_str(), found.manifest.as_str()),
                ("orders-api", "orders/orders.yaml"),
                "{definition}"
            );
        }
        let files = Files::new()
            .with("orders/catalog-info.yaml", catalog("grpc", "orders.proto"))
            .with("orders/openapi.yaml", "openapi: 3.1.0\n");
        let found = project(files, "orders").unwrap();
        assert_eq!(found.manifest, "orders/openapi.yaml");
    }

    /// What a directory says that names no one spec of its own, or a spec
    /// whose references reach above it, is refused by name; the control
    /// is the first test, of one spec whose references stay beneath it.
    #[test]
    fn what_names_no_one_spec_of_its_directory_is_refused_by_name() {
        let entity = |definition: &str| {
            format!("apiVersion: backstage.io/v1alpha1\nkind: API\nmetadata: {{name: orders-api}}\nspec: {{type: openapi, lifecycle: x, owner: y, definition: '{definition}'}}\n")
        };
        for (files, reason) in [
            (
                Files::new().with("orders/catalog-info.yaml", entity("spec/openapi.yaml")).with("orders/spec/openapi.yaml", "openapi: 3.1.0\n"),
                "definition-elsewhere-not-served",
            ),
            (
                Files::new().with("orders/catalog-info.yaml", entity("https://user:s3cr3t@example.com/openapi.yaml")),
                "remote-references-not-served",
            ),
            (
                Files::new().with("orders/catalog-info.yaml", entity("../../openapi.yaml")),
                "reference-outside-repository",
            ),
            (
                Files::new().with("orders/catalog-info.yaml", entity("openapi.yaml")),
                "missing-reference",
            ),
            (
                Files::new().with("orders/catalog-info.yaml", entity("notes.yaml")).with("orders/notes.yaml", "title: notes\n"),
                "invalid-manifest",
            ),
            (
                Files::new().with("orders/openapi.yaml", "openapi: 3.1.0\n").with("orders/openapi.json", "{\"openapi\": \"3.1.0\"}"),
                "several-specs-not-served",
            ),
            (
                Files::new()
                    .with("orders/openapi.yaml", "openapi: 3.1.0\ncomponents: {schemas: {Error: {$ref: '../shared/error.yaml'}}}\n")
                    .with("shared/error.yaml", "type: object\n"),
                "references-outside-project-not-served",
            ),
        ] {
            let refused = analyzed(files, "orders").refused(reason);
            // No refusal repeats what it refused: a value may hold a
            // credential.
            assert!(!refused.to_string().contains("s3cr3t"), "{refused}");
        }
    }
}
