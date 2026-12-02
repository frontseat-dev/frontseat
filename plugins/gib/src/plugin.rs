use frontseat_plugin::kinds;
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{join, literal};

use crate::{actions, build_file};

pub(crate) struct GibPlugin;

impl Plugin for GibPlugin {
    fn describe(&self) -> Description {
        Description {
            name: "gib".into(),
            // An image is found by its build file, where gib looks for it
            // in the directory it builds.
            interests: vec![format!("**/{}", build_file::FILE)],
            ..Default::default()
        }
    }

    fn analyze(&self, repo: &Repository, root: &str) -> Result<Analysis, Error> {
        let Some(read) = build_file::read(repo, root)? else {
            return Ok(Analysis::default());
        };
        let manifest = join(root, build_file::FILE);
        // Its tool is pinned, or the image is refused here, before
        // anything is built.
        repo.pinned(actions::TOOL, &manifest)?;
        let given = given(repo, &read, &manifest)?;
        let image = actions::image(repo, root, &read, &given)?;
        Ok(Analysis {
            projects: vec![Project {
                root: root.into(),
                kind: "jib-image".into(),
                name: if root.is_empty() {
                    "image".into()
                } else {
                    root.into()
                },
                manifest,
                actions: image.actions,
                requires: image.requires,
                provides: image.provides,
                ..Default::default()
            }],
            ..Default::default()
        })
    }

    /// An image's build is handed what other images leave where they
    /// leave it, and needs nothing written beside it.
    fn arrange(
        &self,
        _repo: &Repository,
        _root: &str,
        actions: &[String],
        _handed: &[Handoff],
    ) -> Result<Vec<File>, Error> {
        match actions.iter().find(|action| *action != kinds::PACKAGE) {
            None => Ok(Vec::new()),
            Some(other) => Err(Error::new(
                Code::InvalidArgument,
                "unsupported-arrangement",
                format!("{other} is no action of an image that is handed what it reads"),
            )
            .help("Arrange only an image's package.")),
        }
    }
}

/// The paths beside the image's directory that it reads: each what
/// another project's action leaves, since only that is handed to it. One
/// the checkout holds is refused by name: an action is given no file of
/// the checkout beside its project. The checkout is asked only where a
/// path beside the directory is read.
fn given<'a>(
    repo: &Repository,
    read: &'a build_file::BuildFile,
    manifest: &str,
) -> Result<Vec<&'a build_file::Read>, Error> {
    let beside: Vec<&build_file::Read> = read.reads().filter(|read| !read.within).collect();
    if beside.is_empty() {
        return Ok(beside);
    }
    let patterns: Vec<String> = beside
        .iter()
        .map(|read| format!("{}/**", literal(&read.path)))
        .collect();
    let patterns: Vec<&str> = patterns.iter().map(String::as_str).collect();
    let held = repo.glob("", &patterns)?;
    if let Some(read) = beside.iter().find(|read| {
        held.iter()
            .any(|file| file == &read.path || file.starts_with(&format!("{}/", read.path)))
    }) {
        return Err(Error::not_served(
            "path-outside-project",
            format!(
                "the build file's {} reads a path of the checkout beside its directory, and an action is given no file of the checkout outside its project",
                read.field
            ),
        )
        .at_line(manifest, read.line));
    }
    Ok(beside)
}
