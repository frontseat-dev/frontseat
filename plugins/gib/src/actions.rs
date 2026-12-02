//! The actions of an image: crane pulling the image it starts from, where
//! that is a registry's, and gib building it from its build file into a
//! tarball, which is what its project ships.

use frontseat_plugin::kinds;
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{join, literal};

use crate::build_file::{Base, BuildFile, Read, FILE, LATER_DIGEST};

/// The tool every image is built with: the gib the repository pins.
pub(crate) const TOOL: &str = "gib";

/// The tool a base image of a registry is pulled with: the crane the
/// repository pins.
pub(crate) const PULL: &str = "crane";

/// The name the tarball gives its image, which gib requires of a
/// tarball: the same for every image, so that nothing of where the
/// image is built is in it.
const NAME: &str = "image";

/// The fetch of the image a build starts from.
const FETCH: &str = "fetch/base";

/// Where the fetch leaves the base it pulled: in its home, which the
/// build that reads it is given as its own, so that no layer of the
/// image copies it.
const PULLED: &str = "gib-base.tar";

/// An action's home, from the top of its root, where its repository is:
/// a tool that is told a path, and reads no `HOME`, is told it from its
/// project's directory through this.
const HOME: &str = ".frontseat/home";

/// Whether a crane of the version the repository pins reads a digest of
/// sha384 or sha512: one of no version this reads is taken for one that
/// does not.
fn reads_later_digests(crane: &str) -> bool {
    let first = semver::Version::parse(LATER_DIGEST).ok();
    let pinned = semver::Version::parse(crane.trim_start_matches('v')).ok();
    matches!((pinned, first), (Some(pinned), Some(first)) if pinned >= first)
}

/// The pulled base, from the image's directory, as crane writes it and
/// gib reads it: each of them is told a path, and neither reads `~`.
fn pulled(root: &str) -> String {
    let up = root
        .split('/')
        .filter(|part| !part.is_empty())
        .map(|_| "../")
        .collect::<String>();
    format!("{up}{HOME}/{PULLED}")
}

/// What a file another action leaves is required by: its path from the
/// repository's root. An image provides its tarball so, and requires so
/// each path it reads that is beside its directory and not of the
/// checkout.
const LEFT: &str = "file";

/// The tarball an image is written to: named for its directory from the
/// repository's root, each "/" a "-", so that two images of a release
/// are two artifacts (`svc-a/image` writes `svc-a-image.tar`), or
/// `image.tar` for one at the repository's root.
pub(crate) fn tarball(root: &str) -> String {
    if root.is_empty() {
        return format!("{NAME}.tar");
    }
    format!("{}.tar", root.replace('/', "-"))
}

/// What another project's action leaves at a path of the repository,
/// as an image requires it and provides its own tarball.
pub(crate) fn left(path: &str) -> Coordinate {
    Coordinate {
        ecosystem: LEFT.into(),
        name: path.into(),
    }
}

/// An image: its actions, what it requires of other projects and what
/// it provides them.
pub(crate) struct Image {
    pub(crate) actions: Vec<Action>,
    pub(crate) requires: Vec<Requirement>,
    pub(crate) provides: Vec<Provision>,
}

/// The actions of an image. Its build runs in its directory, offline:
/// gib reads the build file, what the image starts from and each file
/// or directory a layer copies, and writes the image into a tarball. A
/// path of the directory is read as the checkout lists it, every file
/// beneath a directory a layer copies, whatever a layer's includes and
/// excludes keep of it, so the build is never kept for less than gib
/// read; the checkout lists no hidden directory, ignored path or empty
/// directory, and gib on the grid copies none. A path beside the directory that
/// the checkout does not hold (`given`) is required by its path, and
/// handed to the image where it is, built first, where a project of the
/// repository provides it: another image's tarball. Nothing else provides
/// one yet, and one nothing provides is not there when gib runs. A base of a registry is pulled by its digest, for the platform gib
/// builds for, by a fetch, the one action that reaches the network, and
/// the build reads the tarball it pulled in its place.
pub(crate) fn image(
    repo: &Repository,
    root: &str,
    build_file: &BuildFile,
    given: &[&Read],
) -> Result<Image, Error> {
    let manifest = join(root, FILE);
    let tarball = tarball(root);
    if let Some(read) = build_file
        .reads()
        .find(|read| read.path == join(root, &tarball))
    {
        return Err(Error::not_served(
            "read-tarball",
            format!(
                "the build file's {} reads the tarball the image is written to",
                read.field
            ),
        )
        .at_line(&manifest, read.line));
    }
    let target = format!("tar://{tarball}");
    let mut arguments = vec![
        TOOL.to_string(),
        "build".into(),
        "--build-file".into(),
        FILE.into(),
        "--target".into(),
        target,
        "--name".into(),
        NAME.into(),
    ];
    let mut inputs = vec![FILE.to_string()];
    let mut dependencies: Vec<Input> = Vec::new();
    let mut requires: Vec<Requirement> = Vec::new();
    let mut actions = Vec::new();
    if let Base::Registry {
        reference,
        platform,
        line,
        later,
    } = &build_file.base
    {
        let crane = repo.pinned(PULL, &manifest)?;
        if *later && !reads_later_digests(crane) {
            return Err(Error::invalid(
                "old-crane",
                &manifest,
                format!("the build file's from.image names a digest of sha384 or sha512, which crane reads from {LATER_DIGEST} on, and the repository pins an older crane"),
                format!("Pin crane {LATER_DIGEST} or later in mise.toml, or name the base by its sha256 digest."),
            )
            .at_line(&manifest, *line));
        }
        let pulled = pulled(root);
        arguments.extend(["--from".into(), format!("tar://{pulled}")]);
        actions.push(
            Action::new(
                FETCH,
                Command::new([
                    PULL,
                    "pull",
                    "--platform",
                    platform,
                    "--",
                    reference,
                    &pulled,
                ]),
            )
            .tool(PULL)
            .output(Output::required(format!("~/{PULLED}")))
            .fetch(),
        );
        dependencies.push(Input::output(FETCH));
    }
    for read in build_file.reads() {
        if given.contains(&read) {
            let coordinate = left(&read.path);
            if requires
                .iter()
                .any(|required| required.coordinate.as_ref() == Some(&coordinate))
            {
                continue;
            }
            requires.push(Requirement {
                coordinate: Some(coordinate.clone()),
                origin: Some(Origin {
                    path: manifest.clone(),
                    line: read.line,
                }),
                version: String::new(),
                outside: false,
            });
            dependencies.push(Input::dependency(coordinate, "{root}"));
            continue;
        }
        // A path is a file or a directory, and the build file does not
        // say which: "a/**" is a itself and whatever is beneath it. A
        // tarball is a file.
        inputs.push(match (&build_file.base, read.relative.as_str()) {
            (Base::Tarball(base), _) if base == read => literal(&read.relative),
            (_, "") => "**".into(),
            (_, relative) => format!("{}/**", literal(relative)),
        });
    }
    // The whole directory is read as the checkout holds it, but for the
    // tarball the image is written to, which a build left there may
    // hold: the one path of the directory a layer can read and gib
    // refuses, since no other layer is that tarball's directory.
    if inputs.iter().any(|pattern| pattern == "**") {
        inputs.push(format!("!{}", literal(&tarball)));
    }
    let mut seen = std::collections::BTreeSet::new();
    inputs.retain(|pattern| seen.insert(pattern.clone()));
    actions.push(
        Action::new(kinds::PACKAGE, Command::new(arguments))
            .tool(TOOL)
            .inputs(inputs.into_iter().map(Input::source).chain(dependencies))
            .output(Output::required(tarball.clone()))
            .package(),
    );
    Ok(Image {
        actions,
        requires,
        provides: vec![Provision {
            coordinate: Some(left(&join(root, &tarball))),
            sources: String::new(),
            artifacts: vec![OutputRef {
                action: kinds::PACKAGE.into(),
                output: tarball,
            }],
        }],
    })
}
