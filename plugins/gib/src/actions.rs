//! The action of an image: gib building it from its build file into a
//! tarball, which is what its project ships.

use frontseat_plugin::kinds;
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::literal;

use crate::build_file::{BuildFile, FILE};

/// The tool every image is built with: the gib the repository pins.
pub(crate) const TOOL: &str = "gib";

/// The name the tarball gives its image, which gib requires of a
/// tarball: the same for every image, so that nothing of where the
/// image is built is in it.
const NAME: &str = "image";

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

/// The build of an image, from its directory, offline: gib reads the
/// build file, the tarball the image starts from and each file or
/// directory a layer copies, and writes the image into a tarball. What a
/// layer copies is read whole, whatever its includes and excludes keep
/// of it, so an action is never kept for less than gib read.
/// The tarball is written where the build reads nothing: one the build
/// file names, as its base or what a layer copies, is refused by name.
pub(crate) fn package(root: &str, build_file: &BuildFile, path: &str) -> Result<Action, Error> {
    let tarball = tarball(root);
    if build_file
        .base
        .iter()
        .chain(&build_file.sources)
        .any(|read| *read == tarball)
    {
        return Err(Error::not_served(
            "read-tarball",
            format!("the build file reads {tarball:?}, the tarball the image is written to"),
        )
        .at(path));
    }
    let target = format!("tar://{tarball}");
    let command = Command::new([
        TOOL,
        "build",
        "--build-file",
        FILE,
        "--target",
        &target,
        "--name",
        NAME,
    ]);
    let mut patterns = vec![FILE.to_string()];
    patterns.extend(build_file.base.iter().map(|base| literal(base)));
    // A path is a file or a directory, and the build file does not say
    // which: "a/**" is a itself and whatever is beneath it.
    patterns.extend(build_file.sources.iter().map(|source| {
        if source.is_empty() {
            "**".to_string()
        } else {
            format!("{}/**", literal(source))
        }
    }));
    let mut seen = std::collections::BTreeSet::new();
    patterns.retain(|pattern| seen.insert(pattern.clone()));
    Ok(Action::new(kinds::PACKAGE, command)
        .tool(TOOL)
        .inputs(patterns.into_iter().map(Input::source))
        .output(Output::required(tarball))
        .package())
}
