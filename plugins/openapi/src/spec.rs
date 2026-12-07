//! Which file of a directory is its spec: the one an API entity of its
//! catalog file names, or else the one named `openapi.yaml`,
//! `openapi.yml` or `openapi.json`.
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{join, literal, resolve};
use serde::de::IgnoredAny;
use serde::Deserialize;
use serde_saphyr::Spanned;

use crate::refs;

/// The catalog file of a directory, whose API entities may name its spec.
pub(crate) const CATALOG: &str = "catalog-info.yaml";

/// The names a spec is found by where no entity names one.
pub(crate) const NAMES: [&str; 3] = ["openapi.yaml", "openapi.yml", "openapi.json"];

/// A document of a catalog file, as far as an OpenAPI spec is named in it.
#[derive(Deserialize)]
struct Document {
    #[serde(default)]
    kind: String,
    #[serde(default)]
    metadata: Metadata,
    #[serde(default)]
    spec: Specification,
}

#[derive(Default, Deserialize)]
struct Metadata {
    #[serde(default)]
    name: String,
}

#[derive(Default, Deserialize)]
struct Specification {
    #[serde(default, rename = "type")]
    kind: String,
    definition: Option<Spanned<Definition>>,
}

/// An API's definition: a path from the catalog file, as this
/// repository writes one, or Backstage's substitution of a file's text.
#[derive(Deserialize)]
#[serde(untagged)]
enum Definition {
    Path(String),
    Text {
        #[serde(rename = "$text")]
        text: String,
    },
    Other(IgnoredAny),
}

/// A directory's spec: its file and what the project is named.
pub(crate) struct Spec {
    pub path: String,
    pub name: String,
}

const HELP: &str = "Name one OpenAPI document of this directory, in the API entity's spec.definition or as openapi.yaml.";

/// The spec of a directory, if it has one.
pub(crate) fn find(repo: &Repository, root: &str) -> Result<Option<Spec>, Error> {
    let catalog = join(root, CATALOG);
    let mut named = Vec::new();
    if let Some(documents) = repo.yaml_stream::<Document>(&catalog)? {
        for document in documents.value {
            if document.kind != "API" || document.spec.kind != "openapi" {
                continue;
            }
            let Some(definition) = document.spec.definition else {
                return Err(Error::invalid(
                    "invalid-manifest",
                    &catalog,
                    "an OpenAPI entity's spec.definition names no file",
                    HELP,
                ));
            };
            let line = i32::try_from(definition.referenced.line()).unwrap_or(0);
            let written = match definition.value {
                Definition::Path(path) | Definition::Text { text: path } => path,
                _ => {
                    return Err(Error::invalid(
                        "invalid-manifest",
                        &catalog,
                        "an OpenAPI entity's spec.definition names no file",
                        HELP,
                    )
                    .at_line(&catalog, line))
                }
            };
            named.push((written, line, document.metadata.name));
        }
    }
    if named.len() > 1 {
        return Err(several(&catalog));
    }
    if let Some((written, line, name)) = named.pop() {
        return named_by_entity(repo, root, &catalog, (&written, line), name).map(Some);
    }
    let patterns = NAMES.map(literal);
    let found: Vec<String> = repo
        .glob(root, &patterns.each_ref().map(String::as_str))?
        .into_iter()
        .filter(|file| {
            file.rsplit('/')
                .next()
                .is_some_and(|name| NAMES.contains(&name))
                && refs::parent(file) == root
        })
        .collect();
    if found.len() > 1 {
        return Err(several(&found[1]));
    }
    let Some(path) = found.into_iter().next() else {
        return Ok(None);
    };
    // A file of the name that is no OpenAPI document is none of this
    // plugin's: a tool's own file may be called so.
    if is_openapi(repo, &path)? != Some(true) {
        return Ok(None);
    }
    let name = if root.is_empty() {
        "openapi".into()
    } else {
        root.into()
    };
    Ok(Some(Spec { path, name }))
}

/// The spec an entity names: a file beside its catalog file, and an
/// OpenAPI document.
fn named_by_entity(
    repo: &Repository,
    root: &str,
    catalog: &str,
    (written, line): (&str, i32),
    name: String,
) -> Result<Spec, Error> {
    if refs::schemed(written) {
        return Err(refs::remote(catalog, line, "the entity's definition"));
    }
    let Some(path) = resolve(root, written).filter(|path| !path.is_empty()) else {
        return Err(refs::outside(catalog, line, "the entity's definition"));
    };
    // A spec is the project of its own directory, so that a directory is
    // one spec whichever way it was found.
    if refs::parent(&path) != root {
        return Err(Error::not_served(
            "definition-elsewhere",
            "the entity's definition is not beside the catalog file that names it",
        )
        .at_line(catalog, line)
        .help("Keep the catalog file of an OpenAPI entity beside its spec."));
    }
    let Some(openapi) = is_openapi(repo, &path)? else {
        return Err(refs::missing(catalog, line, "the entity's definition"));
    };
    if !openapi {
        return Err(Error::invalid(
            "invalid-manifest",
            &path,
            "an OpenAPI entity's definition says neither openapi nor swagger at its top",
            HELP,
        ));
    }
    let name = if name.is_empty() { path.clone() } else { name };
    Ok(Spec { path, name })
}

fn several(path: &str) -> Error {
    Error::not_served(
        "several-specs",
        "a directory holds one OpenAPI spec as a project, and this one names more",
    )
    .at(path)
    .help("Keep each spec in a directory of its own.")
}

/// Whether a document is OpenAPI's or Swagger's, by what it says at its
/// top; none where it is not there.
fn is_openapi(repo: &Repository, path: &str) -> Result<Option<bool>, Error> {
    Ok(refs::document(repo, path)?
        .map(|value| value.get("openapi").is_some() || value.get("swagger").is_some()))
}
