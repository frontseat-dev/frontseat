//! What a Jib build file names that gib reads when it builds: the base
//! image and the files of each layer, as paths from the file's own
//! directory, where gib runs. Everything else in the file is gib's to
//! read, and to refuse.

use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::join;
use serde::Deserialize;

/// The build file gib reads where it is told none: `<context>/jib.yaml`.
pub(crate) const FILE: &str = "jib.yaml";

#[derive(Deserialize)]
struct Written {
    from: Option<From>,
    layers: Option<Layers>,
}

#[derive(Deserialize)]
struct From {
    image: Option<String>,
}

#[derive(Deserialize)]
struct Layers {
    entries: Option<Vec<Entry>>,
}

#[derive(Deserialize)]
struct Entry {
    files: Option<Vec<Copy>>,
}

#[derive(Deserialize)]
struct Copy {
    src: Option<String>,
}

/// A build file as its build reads it: the tarball its image starts
/// from, where it starts from one, and the file or directory each copy
/// of a layer names, each relative to the file's directory, "" being the
/// directory itself.
pub(crate) struct BuildFile {
    pub(crate) base: Option<String>,
    pub(crate) sources: Vec<String>,
}

/// Reads the build file of a directory, where it has one, and refuses by
/// name what it says that no action is given: a parameter, filled from
/// gib's command line; a base from a registry or a Docker daemon; a path
/// that is not beneath its directory.
pub(crate) fn read(repo: &Repository, root: &str) -> Result<Option<BuildFile>, Error> {
    let path = join(root, FILE);
    let Some(document) = repo.yaml::<Written>(&path)? else {
        return Ok(None);
    };
    // gib fills every ${name} of the file's text, comments too, before it
    // reads the YAML, from what its command line gives it.
    if document.text.contains("${") {
        return Err(Error::not_served(
            "parameters",
            "the build file holds ${...}, which gib fills from its command line, and no action is given a parameter",
        )
        .at(&path));
    }
    let written = document.value;
    let base = match written.from.and_then(|from| from.image) {
        None => None,
        Some(image) => base(&image, &path)?,
    };
    let mut sources = Vec::new();
    for copy in written
        .layers
        .and_then(|layers| layers.entries)
        .into_iter()
        .flatten()
        .flat_map(|entry| entry.files.unwrap_or_default())
    {
        if let Some(src) = copy.src {
            sources.push(beneath(&src, &path)?);
        }
    }
    // What frontseat places in an action's root, its tools and its home,
    // is beneath .frontseat at the repository's root, and a checkout's
    // version control beside it is not in the root at all: a layer of the
    // repository's root, or of .frontseat, would copy what gib in the
    // checkout would not.
    if let Some(read) = base
        .iter()
        .chain(&sources)
        .map(|read| join(root, read))
        .find(|read| read.is_empty() || read == ".frontseat" || read.starts_with(".frontseat/"))
    {
        let what = if read.is_empty() {
            "the repository's root"
        } else {
            read.as_str()
        };
        return Err(Error::not_served(
            "repository-root-layer",
            format!("the build file reads {what}, where an action is given what gib in the checkout is not"),
        )
        .at(&path));
    }
    Ok(Some(BuildFile { base, sources }))
}

/// The tarball an image starts from, or none where it starts from
/// nothing; a base gib would bring from elsewhere is refused by name.
fn base(image: &str, path: &str) -> Result<Option<String>, Error> {
    if let Some(tarball) = image.strip_prefix("tar://") {
        return beneath(tarball, path).map(Some);
    }
    if image.starts_with("docker://") {
        return Err(Error::not_served(
            "docker-base",
            format!("the base image {image:?} is read from a Docker daemon, which no action has"),
        )
        .at(path));
    }
    if image.strip_prefix("registry://").unwrap_or(image) == "scratch" {
        return Ok(None);
    }
    Err(Error::not_served(
        "registry-base",
        format!("the base image {image:?} is pulled from a registry, and no action fetches one yet; build from scratch or from a tarball the repository holds (tar://)"),
    )
    .at(path))
}

/// A path the build file names, as it is beneath the file's directory:
/// its "." and empty parts left out. One that is absolute, or that has a
/// ".." part, reads what is not beneath the directory, which no action
/// is given, and is refused by name.
fn beneath(written: &str, path: &str) -> Result<String, Error> {
    let parts: Vec<&str> = written
        .split('/')
        .filter(|part| !part.is_empty() && *part != ".")
        .collect();
    if written.starts_with('/') || parts.contains(&"..") {
        return Err(Error::not_served(
            "path-outside-project",
            format!("the build file names {written:?}, which is not beneath its directory, and an action is given only what is"),
        )
        .at(path));
    }
    Ok(parts.join("/"))
}
