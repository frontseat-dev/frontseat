//! What a Jib build file names that gib reads when it builds: the base
//! image and the files of each layer, as paths from the file's own
//! directory, where gib runs. Everything else in the file is gib's to
//! read, and to refuse.

use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{beneath, join, resolve, yaml_of};
use frontseat_plugin::yaml::Spanned;
use serde::Deserialize;
use std::collections::BTreeMap;

use crate::template;
use frontseat_plugin::image_reference as reference;

/// The build file gib reads where it is told none: `<context>/jib.yaml`.
pub(crate) const FILE: &str = "jib.yaml";

/// The platform gib builds for where the build file names none, as Jib.
const PLATFORM: &str = "linux/amd64";

#[derive(Deserialize)]
struct Written {
    from: Option<From>,
    layers: Option<Layers>,
}

#[derive(Deserialize)]
struct From {
    image: Option<Spanned<String>>,
    platforms: Option<Spanned<Vec<Platform>>>,
}

#[derive(Deserialize)]
struct Platform {
    os: Option<Spanned<String>>,
    architecture: Option<Spanned<String>>,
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
    src: Option<Spanned<String>>,
    // gib's own keys, said whatever their value, null and false too: a
    // gib that does not read them refuses the key itself.
    #[serde(default, deserialize_with = "said")]
    extract: Option<Spanned<Option<bool>>>,
    #[serde(default, deserialize_with = "said")]
    preserve: Option<Spanned<Option<bool>>>,
}

/// A key that is written, whatever its value.
fn said<'de, D: serde::Deserializer<'de>>(
    written: D,
) -> Result<Option<Spanned<Option<bool>>>, D::Error> {
    Spanned::<Option<bool>>::deserialize(written).map(Some)
}

/// A path the build file names, as gib reads it: from the repository's
/// root (`path`); from the file's directory (`relative`, "" for the
/// directory itself), where it is beneath that directory (`within`); and
/// the field and line it is written at, which a refusal of it says in its
/// place, since a path may hold anything.
#[derive(Clone, Debug, PartialEq)]
pub(crate) struct Read {
    pub(crate) relative: String,
    pub(crate) path: String,
    pub(crate) within: bool,
    pub(crate) field: &'static str,
    pub(crate) line: i32,
}

/// The fields of a build file that name what gib reads.
const IMAGE: &str = "from.image";
const SRC: &str = "layers.entries[].files[].src";

/// What an image starts from.
pub(crate) enum Base {
    /// Nothing: `scratch`, or no `from` at all.
    Scratch,
    /// A tarball, `tar://`.
    Tarball(Read),
    /// An image of a registry, named by its digest, pulled for the
    /// platform gib builds for; the line it is named on, and whether its
    /// digest is one crane reads only from a version on (`LATER_DIGEST`).
    Registry {
        reference: String,
        platform: String,
        line: i32,
        later: bool,
    },
}

/// A build file as its build reads it: what its image starts from, and
/// the file or directory each copy of a layer names.
pub(crate) struct BuildFile {
    pub(crate) base: Base,
    pub(crate) sources: Vec<Read>,
    /// The first copy that says `extract` or `preserve`, gib's own keys,
    /// which Jib does not read, whatever their value: the key and the
    /// line it is written on.
    pub(crate) beyond_jib: Option<(&'static str, i32)>,
}

impl BuildFile {
    /// Every path of the repository the build reads.
    pub(crate) fn reads(&self) -> impl Iterator<Item = &Read> {
        let base = match &self.base {
            Base::Tarball(read) => Some(read),
            _ => None,
        };
        base.into_iter().chain(&self.sources)
    }
}

/// Reads the build file of a directory, where it has one, and refuses by
/// name what it says that no action is given: a base named by a tag,
/// which moves, or read from a Docker daemon; a path that is absolute,
/// leaves the repository or is where frontseat places what an action is
/// given. It is read as gib reads it: its parameters filled first, with
/// none given, as a build gives gib none.
pub(crate) fn read(text: &str, root: &str, target: Option<&str>) -> Result<BuildFile, Error> {
    let path = join(root, FILE);
    let mut parameters = BTreeMap::new();
    if let Some(target) = target {
        let (os, arch) = target
            .split_once('/')
            .filter(|(os, arch)| word(os) && word(arch))
            .ok_or_else(|| {
                Error::invalid(
                    "invalid-platform",
                    &path,
                    "the target platform is not an operating system and architecture",
                    "Use os/arch.",
                )
            })?;
        parameters.insert("os".into(), os.into());
        parameters.insert("arch".into(), arch.into());
    }
    // gib fills every ${name} of the file's text, comments too, before it
    // reads the YAML; a name with no default it cannot fill, as gib
    // cannot, and fails the build. What gib says of it repeats the
    // file's text, and is not said.
    let mut filled = template::fill(text, &parameters).map_err(|unfilled| {
        let refused = Error::invalid(
            "unfilled-parameter",
            &path,
            "the build file names a parameter of no default, which gib cannot fill",
            "Give each parameter a default, ${name:-value}: a build gives gib no parameter.",
        );
        match unfilled.line {
            0 => refused,
            line => refused.at_line(&path, line),
        }
    })?;
    // What is read of it is said at the line of the file it is on, and
    // not the filled text's, which a parameter may have made shorter. What
    // the YAML reader says of it repeats what is written, and says the
    // filled text's line: it is said in the plugin's words alone.
    let read = std::mem::take(&mut filled.text);
    let document = yaml_of::<Written>(&path, read).map_err(|error| {
        let refused = Error::invalid(
            &error.reason,
            &path,
            "the build file is not YAML of the form gib reads",
            "Write the build file as gib reads it: YAML, each key once, each value of the kind its field takes.",
        );
        match u64::try_from(error.line) {
            Ok(at) if at > 0 => refused.at_line(&path, filled.line(at)),
            _ => refused,
        }
    })?;
    let line = |at: &Spanned<String>| filled.line(at.referenced.line());
    let at = |field: &'static str, written: &Spanned<String>| {
        place(root, &written.value, &path, field, line(written))
    };
    let from = document.value.from;
    let platforms = from.as_ref().and_then(|from| from.platforms.as_ref());
    // gib writes no tarball of an image for several platforms, and fails
    // such a build whatever it starts from.
    if let Some(several) =
        platforms.filter(|platforms| target.is_none() && platforms.value.len() > 1)
    {
        return Err(Error::not_served(
            "platforms",
            "the build file names several from.platforms, and gib writes no tarball of an image for several",
        )
        .at_line(&path, filled.line(several.referenced.line()))
        .help("Name one platform in from.platforms, or none for linux/amd64, in each build file."));
    }
    let platforms = platforms
        .filter(|_| target.is_none())
        .map(|platforms| &platforms.value);
    let platform = match platforms.and_then(|platforms| platforms.first()) {
        None => target.unwrap_or(PLATFORM).into(),
        Some(first) => {
            let part = |field: &str, written: &Option<Spanned<String>>| match written {
                Some(written) if word(&written.value) => Ok(written.value.clone()),
                _ => {
                    let refused = Error::invalid(
                        "invalid-platform",
                        &path,
                        format!("the build file's from.platforms[].{field} is no word of lowercase letters and digits, as a platform's is"),
                        "Name the platform as Go does, os: linux and architecture: amd64.",
                    );
                    // One not written is said at the platform's other.
                    Err(
                        match written
                            .as_ref()
                            .or(first.os.as_ref())
                            .or(first.architecture.as_ref())
                        {
                            Some(written) => refused.at_line(&path, line(written)),
                            None => refused,
                        },
                    )
                }
            };
            format!(
                "{}/{}",
                part("os", &first.os)?,
                part("architecture", &first.architecture)?
            )
        }
    };
    let base = match from.and_then(|from| from.image) {
        None => Base::Scratch,
        Some(image) => base(&image, platform, &path, line(&image), &|tarball| {
            at(IMAGE, tarball)
        })?,
    };
    let mut sources = Vec::new();
    let mut beyond_jib = None;
    for copy in document
        .value
        .layers
        .and_then(|layers| layers.entries)
        .into_iter()
        .flatten()
        .flat_map(|entry| entry.files.unwrap_or_default())
    {
        if let Some(src) = copy.src {
            sources.push(at(SRC, &src)?);
        }
        for (key, set) in [("extract", &copy.extract), ("preserve", &copy.preserve)] {
            if let Some(set) = set.as_ref() {
                beyond_jib.get_or_insert((key, filled.line(set.referenced.line())));
            }
        }
    }
    Ok(BuildFile {
        base,
        sources,
        beyond_jib,
    })
}

/// What an image starts from; a base that is not the same bytes every
/// time, or that no action has, is refused by name.
fn base(
    written: &Spanned<String>,
    platform: String,
    path: &str,
    line: i32,
    at: &dyn Fn(&Spanned<String>) -> Result<Read, Error>,
) -> Result<Base, Error> {
    let image = written.value.as_str();
    if let Some(tarball) = image.strip_prefix("tar://") {
        let tarball = Spanned::new(tarball.to_string(), written.referenced, written.defined);
        let read = at(&tarball)?;
        // The image's own directory is no tarball, and gib fails on it.
        if read.within && read.relative.is_empty() {
            return Err(directory_base(path, line));
        }
        return Ok(Base::Tarball(read));
    }
    let pin = "A tag moves: pin the base as <image>@sha256:<digest>, the digest `crane digest <image>` says.";
    if image.starts_with("docker://") {
        return Err(Error::not_served(
            "docker-base",
            format!("the build file's {IMAGE} is read from a Docker daemon, which no action has"),
        )
        .at_line(path, line)
        .help(pin));
    }
    let reference = image.strip_prefix("registry://").unwrap_or(image);
    if reference == "scratch" {
        return Ok(Base::Scratch);
    }
    let named = reference
        .rsplit_once('@')
        .map_or(reference, |(name, _)| name);
    if !reference::named(named) {
        return Err(Error::invalid(
            "invalid-base",
            path,
            format!("the build file's {IMAGE} is no image's name as a registry's is written"),
            "Write the base as [<registry>/]<path>[:<tag>]@sha256:<digest>, the path in lowercase.",
        )
        .at_line(path, line));
    }
    if !reference.contains('@') {
        return Err(Error::invalid(
            "unpinned-base",
            path,
            format!("the build file's {IMAGE} names its image by a tag, and a tag moves"),
            pin,
        )
        .at_line(path, line));
    }
    if !pinned(reference) {
        return Err(Error::invalid(
            "invalid-base",
            path,
            format!("the build file's {IMAGE} names a digest crane does not read"),
            format!("Name the digest as sha256:<64 hexadecimal digits>, or, with crane {LATER_DIGEST} or later, sha384:<96> or sha512:<128>, as `crane digest <image>` says it."),
        )
        .at_line(path, line));
    }
    Ok(Base::Registry {
        reference: reference.into(),
        platform,
        line,
        later: !reference.contains("@sha256:"),
    })
}

/// That the base is a directory, the image's own or one in it, which is
/// no tarball.
pub(crate) fn directory_base(path: &str, line: i32) -> Error {
    Error::invalid(
        "directory-base",
        path,
        format!("the build file's {IMAGE} reads a directory as a tarball"),
        "Name a tarball, tar://<file>.tar, from the build file's directory.",
    )
    .at_line(path, line)
}

/// Whether a platform's os or architecture is a word of lowercase letters
/// and digits, as every one Go and the OCI name is, and no longer than
/// any of them.
fn word(written: &str) -> bool {
    (1..=32).contains(&written.len())
        && written
            .bytes()
            .all(|byte| byte.is_ascii_lowercase() || byte.is_ascii_digit())
}

/// The first crane that reads a digest of sha384 or sha512: before it,
/// go-containerregistry's `pkg/name/digest.go` takes sha256 alone.
pub(crate) const LATER_DIGEST: &str = "0.22.1";

/// Whether a reference names its image by a digest crane reads: sha256,
/// in every crane, and sha384 or sha512 from crane 0.22.1 on, in
/// lowercase hexadecimal: the algorithms of go-digest v1.0.0 that
/// go-containerregistry's `name.NewDigest` validates with from then, each
/// of a hash it links (crypto/sha256, crypto/sha512).
fn pinned(reference: &str) -> bool {
    reference
        .rsplit_once('@')
        .and_then(|(name, digest)| digest.split_once(':').map(|split| (name, split)))
        .is_some_and(|(name, (algorithm, hex))| {
            let length = match algorithm {
                "sha256" => 64,
                "sha384" => 96,
                "sha512" => 128,
                _ => return false,
            };
            !name.is_empty()
                && hex.len() == length
                && hex
                    .bytes()
                    .all(|byte| byte.is_ascii_digit() || (b'a'..=b'f').contains(&byte))
        })
}

/// A path the build file names, from its directory and from the
/// repository's root, its "." and empty parts left out. One that is
/// absolute, that climbs after it descends (gib reads `a/../b` only where
/// `a` is there), that leaves the repository, or that is the
/// repository's root or `.frontseat` there, where frontseat places what
/// an action is given, is refused by name.
fn place(
    root: &str,
    written: &str,
    path: &str,
    field: &'static str,
    line: i32,
) -> Result<Read, Error> {
    let parts: Vec<&str> = written
        .split('/')
        .filter(|part| !part.is_empty() && *part != ".")
        .collect();
    let climbs = parts.iter().take_while(|part| **part == "..").count();
    let relative = parts.join("/");
    let resolved = if written.starts_with('/') || parts[climbs..].contains(&"..") {
        None
    } else {
        resolve(root, &relative)
    };
    let Some(resolved) = resolved else {
        return Err(Error::not_served(
            "path-outside-repository",
            format!("the build file's {field} is no path of the repository written plainly, and an action is given only what is"),
        )
        .at_line(path, line));
    };
    if resolved.is_empty() || resolved == ".frontseat" || resolved.starts_with(".frontseat/") {
        return Err(Error::not_served(
            "repository-root-layer",
            format!("the build file's {field} reads the repository's root or .frontseat there, where an action is given what gib in the checkout is not"),
        )
        .at_line(path, line));
    }
    // A path written through "..", back into the directory, is read as the
    // path of the directory it is.
    let within = root.is_empty() || resolved == root || resolved.starts_with(&format!("{root}/"));
    let relative = if within {
        beneath(root, &resolved).unwrap_or_default().to_string()
    } else {
        relative
    };
    Ok(Read {
        relative,
        path: resolved,
        within,
        field,
        line,
    })
}
