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
        hidden(repo, &read, &manifest)?;
        directory_base(repo, &read, &manifest)?;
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

/// Refuses by name a path the build file reads, in the image's directory
/// or beside it, that is hidden or beneath a hidden directory, where the
/// checkout lists nothing of it: an action is given none, where gib in
/// the checkout would read it, and nothing provides one beside. A hidden
/// file the checkout lists is read; the checkout is asked of a path whose
/// last part alone is hidden, to tell which it is.
fn hidden(repo: &Repository, read: &build_file::BuildFile, manifest: &str) -> Result<(), Error> {
    for read in read.reads() {
        let parts: Vec<&str> = read.path.split('/').collect();
        let Some(at) = parts.iter().position(|part| part.starts_with('.')) else {
            continue;
        };
        if at + 1 == parts.len() && repo.glob("", &[&literal(&read.path)])?.contains(&read.path) {
            continue;
        }
        return Err(Error::not_served(
            "hidden-path",
            format!(
                "the build file's {} reads a hidden path that the checkout lists nothing of, and an action is given only what it lists",
                read.field
            ),
        )
        .at_line(manifest, read.line)
        .help("Read a path that is not hidden: an action is given no hidden directory of the checkout."));
    }
    Ok(())
}

/// Refuses by name a base that is a directory the checkout holds in the
/// image's directory: it is no tarball, and the build would be given no
/// file of it. One beside the directory is what another action leaves,
/// and is a file.
fn directory_base(
    repo: &Repository,
    read: &build_file::BuildFile,
    manifest: &str,
) -> Result<(), Error> {
    let build_file::Base::Tarball(base) = &read.base else {
        return Ok(());
    };
    if !base.within {
        return Ok(());
    }
    let held = listed(repo, &[base])?;
    if held_at(&held, &base.path) != Some(Held::Beneath) {
        return Ok(());
    }
    Err(build_file::directory_base(manifest, base.line))
}

/// How the checkout holds a path: a file at it, or files beneath it, a
/// directory.
#[derive(Clone, Copy, Debug, PartialEq)]
enum Held {
    At,
    Beneath,
}

/// What the checkout lists at or beneath each path the build file reads.
fn listed(repo: &Repository, reads: &[&build_file::Read]) -> Result<Vec<String>, Error> {
    let patterns: Vec<String> = reads
        .iter()
        .map(|read| format!("{}/**", literal(&read.path)))
        .collect();
    let patterns: Vec<&str> = patterns.iter().map(String::as_str).collect();
    repo.glob("", &patterns)
}

/// How what the checkout lists (`listed`) holds a path, if it does.
fn held_at(held: &[String], path: &str) -> Option<Held> {
    let beneath = format!("{path}/");
    held.iter().find_map(|file| {
        if file == path {
            Some(Held::At)
        } else if file.starts_with(&beneath) {
            Some(Held::Beneath)
        } else {
            None
        }
    })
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
    let held = listed(repo, &beside)?;
    if let Some(read) = beside
        .iter()
        .find(|read| held_at(&held, &read.path).is_some())
    {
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
