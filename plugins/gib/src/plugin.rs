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
            options: vec![
                PluginOption::new("repository", Value::String(String::new())).entity_settable(),
            ],
            ..Default::default()
        }
    }

    fn analyze(&self, repo: &Repository, root: &str) -> Result<Analysis, Error> {
        let manifest = join(root, build_file::FILE);
        let Some(text) = repo.text(&manifest)? else {
            return Ok(Analysis::default());
        };
        repo.pinned(actions::TOOL, &manifest)?;
        let version = repo
            .exact_version(actions::TOOL)
            .and_then(frontseat_plugin::tool_version::Release::exact);
        let destination = repo.option_str("repository")?;
        if !destination.is_empty() && !frontseat_plugin::image_reference::repository(destination) {
            return Err(Error::invalid(
                "invalid-repository",
                &manifest,
                "image publication requires a registry and repository path without a tag",
                "Set repository to registry/path.",
            ));
        }
        if !destination.is_empty() && !version.is_some_and(|v| v.at_least(0, 1, 3)) {
            return Err(Error::invalid(
                "unsupported-publish-version",
                &manifest,
                "pushing an image requires gib 0.1.3 or later",
                "Pin a gib version with the push command.",
            ));
        }
        let mut platforms: Vec<Option<&str>> =
            repo.platforms().iter().map(|p| Some(p.as_str())).collect();
        if platforms.is_empty() {
            platforms.push(None);
        } else if !version.is_some_and(|v| v.at_least(0, 4, 0)) {
            return Err(Error::invalid(
                "unsupported-platform-version",
                &manifest,
                "building per-platform archives requires gib 0.4.0 or later",
                "Pin a gib version with platform overrides and multi-image push.",
            ));
        }
        let mut project = Project {
            root: root.into(),
            kind: "jib-image".into(),
            name: if root.is_empty() {
                "image".into()
            } else {
                root.into()
            },
            manifest: manifest.clone(),
            ..Default::default()
        };
        let mut push = vec!["gib".to_string(), "push".to_string()];
        for platform in platforms {
            let read = build_file::read(&text, root, platform)?;
            if let Some((key, line)) = read.beyond_jib {
                if !version.is_some_and(|v| v.at_least(0, 6, 0)) {
                    return Err(Error::invalid(
                        "unsupported-copy-version",
                        &manifest,
                        format!("the build file's layers.entries[].files[].{key} is read by gib 0.6.0 or later"),
                        "Pin gib 0.6.0 or later in mise.toml.",
                    )
                    .at_line(&manifest, line));
                }
            }
            let (given, beside) = given(repo, &read)?;
            hidden(repo, &read, &manifest)?;
            directory_base(repo, &read, &manifest)?;
            let image = actions::image(repo, root, &read, &given, beside, platform)?;
            for provision in &image.provides {
                for artifact in &provision.artifacts {
                    push.push(format!("./{}", artifact.output));
                }
            }
            project.actions.extend(image.actions);
            project.provides.extend(image.provides);
            for requirement in image.requires {
                if !project
                    .requires
                    .iter()
                    .any(|other| other.coordinate == requirement.coordinate)
                {
                    project.requires.push(requirement);
                }
            }
        }
        if !destination.is_empty() {
            push.push(format!(
                "{destination}:{}",
                frontseat_plugin::placeholders::VERSION
            ));
            project.actions.push(
                Action::new(kinds::PUBLISH, Command::new(push))
                    .tool(actions::TOOL)
                    .publishes(["DOCKER_CONFIG"]),
            );
        }
        Ok(Analysis {
            projects: vec![project],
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
        match actions
            .iter()
            .find(|action| *action != kinds::PACKAGE && !action.starts_with("package/"))
        {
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

/// The paths beside the image's directory that it reads, and whether
/// the checkout holds any of them. One the checkout does not hold is what
/// another project's action leaves, handed to it by its coordinate. One
/// it holds is read of the repository, which the build is given whole
/// (`actions::image`), as gib in the checkout reads it: the build is kept
/// by what gib touched of it, as every action that reaches no network is.
/// The checkout is asked only where a path beside the directory is read.
fn given<'a>(
    repo: &Repository,
    read: &'a build_file::BuildFile,
) -> Result<(Vec<&'a build_file::Read>, bool), Error> {
    let candidates: Vec<_> = read
        .reads()
        .filter(|read| !read.relative.is_empty() || !read.within)
        .collect();
    if candidates.is_empty() {
        return Ok((candidates, false));
    }
    let held = listed(repo, &candidates)?;
    let mut produced = Vec::new();
    let mut beside = false;
    for read in candidates {
        if held_at(&held, &read.path).is_none() {
            produced.push(read);
        } else if !read.within {
            beside = true;
        }
    }
    Ok((produced, beside))
}
