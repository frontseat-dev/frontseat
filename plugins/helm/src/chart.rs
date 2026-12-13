//! A chart as Helm reads one: its name from Chart.yaml, its
//! dependencies from Chart.yaml or, where it is there, requirements.yaml,
//! and its lock from Chart.lock or, where it is there, requirements.lock.
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{beneath, join, resolve};
use serde::Deserialize;
use serde_saphyr::Spanned;

/// The ecosystem a chart is provided and required in, by its directory:
/// a file:// dependency names a directory, and two charts of one name, in
/// two directories, are two charts.
pub(crate) const ECOSYSTEM: &str = "helm";

/// What a chart of a directory is provided and required by: the
/// directory, relative to the repository, or "." for its root.
pub(crate) fn coordinate_of(directory: &str) -> Coordinate {
    Coordinate {
        ecosystem: ECOSYSTEM.into(),
        name: if directory.is_empty() {
            ".".into()
        } else {
            directory.into()
        },
    }
}

/// What a Chart.yaml says that the plugin reads; the rest is Helm's.
#[derive(Deserialize)]
struct Metadata {
    #[serde(default)]
    name: Option<String>,
    #[serde(default)]
    dependencies: Option<Vec<Spanned<Dependency>>>,
}

/// A requirements.yaml, which Helm reads over Chart.yaml's dependencies
/// where it says some, whatever the chart's apiVersion.
#[derive(Deserialize)]
struct Requirements {
    /// Absent, Chart.yaml's dependencies hold; null, there are none.
    #[serde(default, deserialize_with = "said")]
    dependencies: Option<Option<Vec<Spanned<Dependency>>>>,
}

/// A key said, null or not: what Helm's loader takes over what it read
/// before.
fn said<'de, D, T>(deserializer: D) -> Result<Option<T>, D::Error>
where
    D: serde::Deserializer<'de>,
    T: Deserialize<'de>,
{
    T::deserialize(deserializer).map(Some)
}

#[derive(Deserialize)]
struct Dependency {
    #[serde(default)]
    name: Option<String>,
    #[serde(default)]
    version: Option<String>,
    #[serde(default)]
    repository: Option<String>,
    #[serde(default)]
    alias: Option<String>,
}

/// A Chart.lock or a requirements.lock: what `helm dependency update`
/// resolved each dependency to.
#[derive(Deserialize)]
struct Lock {
    #[serde(default)]
    dependencies: Option<Vec<Locked>>,
}

#[derive(Deserialize)]
struct Locked {
    #[serde(default)]
    name: Option<String>,
    #[serde(default)]
    version: Option<String>,
}

/// The first document of a YAML file Helm reads, as Helm unmarshals one:
/// none where the file is not there, and an empty one where it holds no
/// document, or only comments.
fn first<T: serde::de::DeserializeOwned>(
    repo: &Repository,
    path: &str,
) -> Result<Option<Option<T>>, Error> {
    Ok(repo
        .yaml_stream::<T>(path)?
        .map(|read| read.value.into_iter().next()))
}

/// A dependency of a chart on another chart of the repository, named by
/// `file://` and outside the chart's own directory.
pub(crate) struct Local {
    /// The chart's name, which the dependency names it by.
    pub name: String,
    /// The name Helm gives it in the depending chart, where the dependency
    /// says one: what Helm names its templates by.
    pub alias: Option<String>,
    /// Its directory, relative to the repository.
    pub directory: String,
    /// Where the chart says it depends on it.
    pub origin: Origin,
    /// The version the lock resolved it to, or none where there is no lock
    /// or it names none.
    pub version: String,
}

pub(crate) struct Chart {
    pub name: String,
    /// Its directory, relative to the repository.
    pub directory: String,
    pub manifest: String,
    pub local: Vec<Local>,
    /// What Helm fetches for it from its lock, where it depends on a
    /// chart fetched from outside and holds a lock.
    pub fetched: Option<Fetched>,
    /// Each values file of its `ci/` it is checked with, by the piece
    /// of the name of its checks (`lint/<piece>`) and its path from the
    /// chart's directory, in the order of their paths.
    pub ci: Vec<CiValues>,
}

/// A values file of a chart's `ci/`: the piece of its checks' names, and
/// its path from the chart's directory.
#[derive(Clone, Debug, PartialEq)]
pub(crate) struct CiValues {
    pub piece: String,
    pub file: String,
}

/// What chart-testing names a chart's values files for CI by
/// (`filepath.Glob(<chart>/ci/*-values.yaml)`, helm/chart-testing
/// `pkg/chart/chart.go`), and what is left of a file's name once its end
/// is taken off.
const CI_VALUES: &str = "ci/*-values.yaml";
const CI_SUFFIX: &str = "-values.yaml";

/// The values files of a chart's `ci/`, as chart-testing finds them, each
/// with the piece its lint and template are named by (`piece`).
fn ci(repo: &Repository, root: &str) -> Result<Vec<CiValues>, Error> {
    let mut files = repo.glob(root, &[CI_VALUES])?;
    files.sort();
    Ok(files
        .into_iter()
        .map(|file| {
            let base = file.rsplit('/').next().unwrap_or_default();
            CiValues {
                piece: piece(base.strip_suffix(CI_SUFFIX).unwrap_or_default()),
                file: format!("ci/{base}"),
            }
        })
        .collect())
}

/// The piece of a check's name a values file's name before `-values.yaml`
/// gives: the name itself where it is letters, digits and `. _ + @ -`, and
/// neither `.` nor `..`; otherwise each other byte, `.` of those two and
/// `~` written `~` and its two hex digits, and an empty name `~`. So every
/// file chart-testing takes names checks of its own, and no two alike.
pub(crate) fn piece(name: &str) -> String {
    if name.is_empty() {
        return "~".into();
    }
    let dots = name == "." || name == "..";
    name.bytes()
        .map(|b| {
            if (b.is_ascii_alphanumeric() || b"_+@-".contains(&b)) || (b == b'.' && !dots) {
                (b as char).to_string()
            } else {
                format!("~{b:02x}")
            }
        })
        .collect()
}

/// What a chart's fetch is told: the chart repositories, over HTTP, its
/// lock fetches from, each once, in the order the chart names them.
/// Helm fetches from one only where its own file of repositories names
/// it; an OCI registry it is told nothing of.
pub(crate) struct Fetched {
    pub repositories: Vec<String>,
    /// Whether the chart holds a lock, which Helm fetches from (`helm
    /// dependency build`); where it holds none, Helm resolves each
    /// dependency, every one of a version that is one version, and writes
    /// the lock (`helm dependency update`).
    pub locked: bool,
}

/// Where a dependency's chart is, as its repository says.
enum Place<'a> {
    /// In the chart's own `charts/` directory, placed there by hand: no
    /// repository.
    Vendored,
    /// A directory, relative to the chart (`file://../common`).
    File(&'a str),
    /// Anything else: a chart repository over HTTP, an OCI registry, or
    /// a repository's alias (`@stable`, `alias:stable`).
    Remote,
}

fn place(repository: Option<&str>) -> Place<'_> {
    let repository = repository.unwrap_or_default();
    if repository.is_empty() {
        Place::Vendored
    } else if let Some(path) = repository.strip_prefix("file://") {
        Place::File(path)
    } else {
        Place::Remote
    }
}

fn invalid(path: &str, line: i32, message: impl Into<String>, help: &str) -> Error {
    Error::invalid("invalid-manifest", path, message, help).at_line(path, line)
}

/// Whether a chart's `charts/` holds any chart Helm loads: a directory
/// or a `.tgz` archive whose name begins with neither "_" nor ".". Helm
/// knows each by the name inside it, which is Helm's to read: where one
/// is there, whether it is a dependency is said by Helm's lint and
/// template, which fail where it is not. Where none is, no dependency is.
fn holds_charts(repo: &Repository, root: &str) -> Result<bool, Error> {
    holds(repo, root, &["charts/*/Chart.yaml", "charts/*.tgz"])
}

/// Whether a chart's `charts/` holds what one of the patterns selects,
/// of a name Helm loads: one that begins with neither "_" nor ".".
fn holds(repo: &Repository, root: &str, patterns: &[&str]) -> Result<bool, Error> {
    let found = repo.glob(root, patterns)?;
    Ok(found.iter().any(|path| {
        beneath(root, path)
            .and_then(|within| within.strip_prefix("charts/"))
            .is_some_and(|name| !name.starts_with(['_', '.']))
    }))
}

/// Whether a chart holds a lock, which `helm dependency build` fetches
/// from: Chart.lock, or requirements.lock.
fn has_lock(repo: &Repository, root: &str) -> Result<bool, Error> {
    for file in ["requirements.lock", "Chart.lock"] {
        if repo.read(&join(root, file))?.is_some() {
            return Ok(true);
        }
    }
    Ok(false)
}

/// A dependency on a chart fetched from outside, where the chart names
/// it.
struct Remote {
    name: String,
    repository: String,
    version: String,
    line: i32,
}

/// Whether a version constraint of a dependency is one version, as Helm
/// reads it (Masterminds' semver v3.5.0, which Helm 4.3.1 builds with,
/// `NewConstraint`): one constraint, of no operator or `=`
/// (`constraintTildeOrEqual`), around which `\s` may stand, of a version
/// with all three numbers, none `x`, `X` or `*`, so that it is no tilde
/// range, written with a `v` or without, that `NewVersion` reads
/// (`semVerRegex`: SemVer 2.0.0's grammar, which the semver crate
/// parses, of at most 256 bytes). Any other floats, or Helm cannot read
/// it: an empty one is any version.
fn one_version(constraint: &str) -> bool {
    // Go's `\s`: space, tab, line feed, form feed and carriage return.
    let spaces: &[char] = &[' ', '\t', '\n', '\x0c', '\r'];
    if constraint.len() > 512 {
        return false;
    }
    let trimmed = constraint.trim_matches(spaces);
    let version = trimmed
        .strip_prefix('=')
        .map_or(trimmed, |rest| rest.trim_start_matches(spaces));
    let version = version.strip_prefix('v').unwrap_or(version);
    version.len() < 256 && semver::Version::parse(version).is_ok()
}

/// What Helm fetches for a chart that depends on charts fetched from
/// outside, by `helm dependency build`: from its lock alone, which Helm
/// holds to the dependencies the chart says. With no lock, a chart the
/// checkout holds in `charts/` is left to Helm (`holds_charts`), and
/// otherwise Helm resolves and fetches each, by `helm dependency update`,
/// where each is of one version (`one_version`). Beside what it fetches, a fetch
/// does not serve a chart repository named by an alias of a machine's own
/// Helm, a dependency on a chart of this repository, which Helm archives
/// from where it is, and a chart the checkout holds in `charts/` as a
/// directory, which Helm reads beside what it fetched.
fn fetched(
    repo: &Repository,
    root: &str,
    file: &str,
    remote: &[Remote],
    local: &[Local],
) -> Result<Option<Fetched>, Error> {
    let Some(first) = remote.first() else {
        return Ok(None);
    };
    let refused = |what: &str, line: i32, message: String, help: &str| {
        Err(Error::not_served(what, message)
            .at_line(file, line)
            .help(help))
    };
    let locked = has_lock(repo, root)?;
    // With no lock, a chart the checkout holds in charts/ is Helm's to
    // find there, and nothing is fetched.
    if !locked && holds_charts(repo, root)? {
        return Ok(None);
    }
    if let Some(aliased) = remote
        .iter()
        .find(|each| each.repository.starts_with('@') || each.repository.starts_with("alias:"))
    {
        return refused(
            "repository-aliases",
            aliased.line,
            format!(
                "the dependency {} names its chart repository by an alias of a machine's own Helm, which no fetch knows",
                aliased.name
            ),
            "Name the chart repository by its address.",
        );
    }
    if let Some(local) = local.first() {
        return refused(
            "fetched-beside-local",
            local.origin.line,
            format!(
                "the dependency {} is a chart of this repository beside charts fetched from outside, and a fetch of them is not given it yet",
                local.name
            ),
            "Depend on charts of this repository from a chart that fetches nothing, or fetch this one too.",
        );
    }
    if holds(repo, root, &["charts/*/Chart.yaml"])? {
        return refused(
            "fetched-beside-held",
            first.line,
            "the chart holds a chart in charts/ as a directory beside charts fetched from outside, which Helm would read beside them".into(),
            "Fetch every chart the chart depends on, or hold each in charts/ by hand.",
        );
    }
    let mut repositories: Vec<String> = Vec::new();
    for each in remote {
        let over_http =
            each.repository.starts_with("https://") || each.repository.starts_with("http://");
        if over_http && !repositories.contains(&each.repository) {
            repositories.push(each.repository.clone());
        }
    }
    if !locked {
        if let Some(floating) = remote.iter().find(|each| !one_version(&each.version)) {
            return Err(Error::invalid(
                "floating-version",
                file,
                format!(
                    "the dependency {} names a version that is not one version, and the chart holds no lock that holds it to one",
                    floating.name
                ),
                "Name one version (1.2.3), or write the chart's lock with `helm dependency update` and commit it.",
            )
            .at_line(file, floating.line));
        }
    }
    Ok(Some(Fetched {
        repositories,
        locked,
    }))
}

/// The dependencies a chart's directory says, each with its line, and the
/// file they were read from: requirements.yaml where it says some, as
/// Helm's loader reads it over Chart.yaml, and Chart.yaml otherwise.
fn dependencies(
    repo: &Repository,
    root: &str,
    metadata: Metadata,
    manifest: &str,
) -> Result<(String, Vec<Spanned<Dependency>>), Error> {
    let requirements = join(root, "requirements.yaml");
    if let Some(Some(read)) = first::<Requirements>(repo, &requirements)? {
        if let Some(listed) = read.dependencies {
            return Ok((requirements, listed.unwrap_or_default()));
        }
    }
    Ok((manifest.into(), metadata.dependencies.unwrap_or_default()))
}

/// The lock Helm reads: requirements.lock where it is there, which Helm's
/// loader reads after Chart.lock and over it, and Chart.lock otherwise.
fn lock(repo: &Repository, root: &str) -> Result<Vec<Locked>, Error> {
    for file in ["requirements.lock", "Chart.lock"] {
        if let Some(read) = first::<Lock>(repo, &join(root, file))? {
            return Ok(read.and_then(|lock| lock.dependencies).unwrap_or_default());
        }
    }
    Ok(Vec::new())
}

/// The chart whose Chart.yaml is in the directory, or none where there is
/// none.
pub(crate) fn read(repo: &Repository, root: &str) -> Result<Option<Chart>, Error> {
    let manifest = join(root, "Chart.yaml");
    let Some(metadata) = repo.yaml::<Metadata>(&manifest)?.map(|read| read.value) else {
        return Ok(None);
    };
    let Some(name) = metadata.name.clone().filter(|name| !name.is_empty()) else {
        return Err(invalid(
            &manifest,
            0,
            "the chart has no name",
            "Name the chart in Chart.yaml, as Helm requires.",
        ));
    };
    let (file, listed) = dependencies(repo, root, metadata, &manifest)?;
    let locked = lock(repo, root)?;
    let mut local = Vec::new();
    let mut remote = Vec::new();
    for dependency in listed {
        let line = i32::try_from(dependency.referenced.line()).unwrap_or(0);
        let dependency = dependency.value;
        let Some(named) = dependency.name.filter(|name| !name.is_empty()) else {
            return Err(invalid(
                &file,
                line,
                "a dependency has no name",
                "Name each dependency by the name of its chart.",
            ));
        };
        let repository = dependency.repository.unwrap_or_default();
        let path = match place(Some(&repository)) {
            Place::Vendored => continue,
            Place::Remote => {
                remote.push(Remote {
                    name: named,
                    repository,
                    version: dependency.version.clone().unwrap_or_default(),
                    line,
                });
                continue;
            }
            Place::File(path) => path,
        };
        let Some(directory) = resolve(root, path) else {
            return Err(invalid(
                &file,
                line,
                format!("the dependency {named} is outside the repository"),
                "Name a chart of this repository, relative to this chart.",
            ));
        };
        // A chart in this one's own charts/ is in its files already, where
        // Helm looks; anywhere else within it, Helm does not look.
        if directory == root || beneath(root, &directory).is_some() {
            if beneath(root, &directory).is_some_and(|within| within.starts_with("charts/")) {
                continue;
            }
            return Err(invalid(
                &file,
                line,
                format!("the dependency {named} is within this chart and not in its charts/, where Helm looks for it"),
                "Name a chart of charts/, or a chart outside this one.",
            ));
        }
        depended(repo, &directory, &named, &file, line)?;
        local.push(Local {
            version: locked
                .iter()
                .find(|entry| entry.name.as_deref() == Some(&named))
                .and_then(|entry| entry.version.clone())
                .unwrap_or_default(),
            alias: dependency.alias.filter(|alias| !alias.is_empty()),
            name: named,
            directory,
            origin: Origin {
                path: file.clone(),
                line,
            },
        });
    }
    let fetched = fetched(repo, root, &file, &remote, &local)?;
    Ok(Some(Chart {
        name,
        directory: root.into(),
        manifest,
        local,
        fetched,
        ci: ci(repo, root)?,
    }))
}

/// Holds a chart depended on by file:// to what it is handed as: the chart
/// of the directory named, of the name the dependency says, depending on
/// nothing outside itself. What it depends on would be handed beside it,
/// where Helm does not look: in the depending chart's `charts/`, and not
/// in its own; and what it fetches from outside is fetched by its own
/// fetch, from its lock, or by nothing, and Helm renders it without
/// saying it is missing.
fn depended(
    repo: &Repository,
    directory: &str,
    name: &str,
    file: &str,
    line: i32,
) -> Result<(), Error> {
    let manifest = join(directory, "Chart.yaml");
    let Some(metadata) = repo.yaml::<Metadata>(&manifest)?.map(|read| read.value) else {
        return Err(invalid(
            file,
            line,
            format!("the dependency {name} names {directory}, which holds no chart"),
            "Name the directory of a chart, one that holds a Chart.yaml.",
        ));
    };
    if metadata.name.as_deref() != Some(name) {
        return Err(invalid(
            file,
            line,
            format!(
                "the dependency {name} names {directory}, whose chart is {}",
                metadata.name.as_deref().unwrap_or_default()
            ),
            "Name a dependency by the name its chart's Chart.yaml gives it.",
        ));
    }
    let (_, listed) = dependencies(repo, directory, metadata, &manifest)?;
    let mut beyond = false;
    for dependency in &listed {
        let dependency = &dependency.value;
        beyond |= match place(dependency.repository.as_deref()) {
            Place::Vendored => false,
            // Helm renders a dependency without its own dependency that is
            // missing, and says nothing (`processDependencyEnabled`), so one
            // fetched from outside is served only where the dependency's
            // own fetch fetches it, and is handed with it: from its lock,
            // or, with none, where its charts/ holds no chart.
            Place::Remote => !has_lock(repo, directory)? && holds_charts(repo, directory)?,
            Place::File(path) => resolve(directory, path)
                .is_none_or(|at| at != directory && beneath(directory, &at).is_none()),
        };
    }
    if beyond {
        return Err(Error::not_served(
            "transitive-dependencies",
            format!("the dependency {name} depends on a chart outside it, or fetched from outside beside a chart its charts/ holds with no lock, and what a dependency depends on is not handed, nor fetched there"),
        )
        .at_line(file, line)
        .help("Depend on a chart that depends on nothing outside its own directory."));
    }
    Ok(())
}
