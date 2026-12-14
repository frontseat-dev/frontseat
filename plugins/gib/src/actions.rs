//! The actions of an image: gib pulling the image it starts from, where
//! that is a registry's (crane, where the repository pins a gib older than
//! `gib pull`), and gib building it from its build file into a tarball,
//! which is what its project ships.

use frontseat_plugin::kinds;
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{home_from, join, literal};

use crate::build_file::{Base, BuildFile, Read, FILE, LATER_DIGEST};

/// The tool every image is built with: the gib the repository pins.
pub(crate) const TOOL: &str = "gib";

/// The tool a base image of a registry is pulled with where the
/// repository pins a gib older than `PULLS`: the crane the repository
/// pins.
pub(crate) const PULL: &str = "crane";

/// The first gib that pulls a base image itself (`gib pull`), writing the
/// tarball crane writes, byte for byte, through the mirrors the worker's
/// registries.conf names.
const PULLS: (u64, u64, u64) = (0, 7, 0);

/// Whether the gib the repository pins pulls a base image itself: one of
/// no exact version is taken for one that does not.
fn gib_pulls(repo: &Repository) -> bool {
    let (major, minor, patch) = PULLS;
    repo.exact_version(TOOL)
        .and_then(frontseat_plugin::tool_version::Release::exact)
        .is_some_and(|v| v.at_least(major, minor, patch))
}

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

/// Whether a crane of the version the repository pins reads a digest of
/// sha384 or sha512: one of no version this reads is taken for one that
/// does not.
fn reads_later_digests(crane: &str) -> bool {
    let first = semver::Version::parse(LATER_DIGEST).ok();
    let pinned = semver::Version::parse(crane.trim_start_matches('v')).ok();
    matches!((pinned, first), (Some(pinned), Some(first)) if pinned >= first)
}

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
/// directory. A generated file is required by its repository-relative path.
/// Where a layer copies a path of the checkout beside the directory
/// (`beside`), the build is given the repository whole, and is kept by
/// what gib touched of it.
/// A fetch pulls the registry base by digest for the selected platform.
/// The offline package action reads that base and the staged layer inputs.
pub(crate) fn image(
    repo: &Repository,
    root: &str,
    build_file: &BuildFile,
    given: &[&Read],
    beside: bool,
    target_platform: Option<&str>,
) -> Result<Image, Error> {
    let manifest = join(root, FILE);
    let suffix = target_platform.map(|platform| platform.replace('/', "-"));
    let mut tarball = tarball(root);
    let mut package = kinds::PACKAGE.to_string();
    let mut fetch = FETCH.to_string();
    let mut base_archive = PULLED.to_string();
    if let Some(suffix) = suffix {
        tarball = format!("{}-{suffix}.tar", tarball.trim_end_matches(".tar"));
        package = format!("{package}/{suffix}");
        fetch = format!("{fetch}/{suffix}");
        base_archive = format!("gib-base-{suffix}.tar");
    }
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
    if let Some(platform) = target_platform {
        let (os, arch) = platform.split_once('/').expect("validated platform");
        arguments.extend([
            "--platform".into(),
            platform.into(),
            "--parameter".into(),
            format!("os={os}"),
            "--parameter".into(),
            format!("arch={arch}"),
        ]);
    }
    let mut inputs = vec![FILE.to_string()];
    let mut dependencies: Vec<Input> = Vec::new();
    let mut reads: Vec<String> = Vec::new();
    let mut requires: Vec<Requirement> = Vec::new();
    let mut actions = Vec::new();
    if let Base::Registry {
        reference,
        platform,
        line,
        later,
    } = &build_file.base
    {
        // gib pulls the base where it can, and crane, the same bytes,
        // where the repository pins an older gib.
        let pull = if gib_pulls(repo) {
            TOOL
        } else {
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
            PULL
        };
        let pulled = format!("{}/{base_archive}", home_from(root)?);
        arguments.extend(["--from".into(), format!("tar://{pulled}")]);
        actions.push(
            Action::new(
                &fetch,
                Command::new([
                    pull,
                    "pull",
                    "--platform",
                    platform,
                    "--",
                    reference,
                    &pulled,
                ]),
            )
            .tool(pull)
            .output(Output::required(format!("~/{base_archive}")))
            .fetch(),
        );
        dependencies.push(Input::output(&fetch));
    }
    for read in build_file.reads() {
        if given.contains(&read) {
            let coordinate = Coordinate::file(read.path.clone());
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
        // A path of the checkout beside the directory is read of the
        // repository, given whole, and said to be read there, so that a
        // copy where another action leaves what it makes is refused.
        if !read.within {
            reads.push(literal(&read.path));
            reads.push(format!("{}/**", literal(&read.path)));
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
    if beside {
        reads.dedup();
        dependencies.push(Input::whole_repository_reading(reads));
    }
    actions.push(
        Action::new(&package, Command::new(arguments))
            .tool(TOOL)
            .inputs(inputs.into_iter().map(Input::source).chain(dependencies))
            .output(Output::required(tarball.clone()))
            .package(),
    );
    Ok(Image {
        actions,
        requires,
        provides: vec![Provision {
            coordinate: Some(Coordinate::file(join(root, &tarball))),
            sources: String::new(),
            artifacts: vec![OutputRef {
                action: package,
                output: tarball,
            }],
            ..Default::default()
        }],
    })
}
