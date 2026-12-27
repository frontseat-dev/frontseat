//! A uv workspace's install as the uv plugin provides it and a test
//! framework's plugin over it requires it: its name and its coordinate.

use crate::tool_version::Release;
use crate::{Coordinate, Error, Repository};

/// What a uv workspace at `root` is named: its root's `[project]` name,
/// where it says one that is more than white space, or, where the root is
/// no project, its directory (`.` at the repository's root), as Nx names
/// a project with no name.
#[must_use]
pub fn workspace(root: &str, project: Option<&str>) -> String {
    crate::repository::named(root, project.filter(|name| !name.trim().is_empty()))
}

/// The install of the uv workspace named `name`: the environment its
/// install leaves, which a framework's suite requires.
#[must_use]
pub fn installation(name: &str) -> Coordinate {
    Coordinate {
        ecosystem: "python-install".into(),
        name: name.into(),
    }
}

/// What of a uv workspace its install syncs, and with which Python,
/// after `uv sync` and whether it holds the sync to the lock: every
/// project, each with its default dependency groups, by the first
/// `python` on the path, which is the one the repository pins, never one
/// uv would find or download. The uv plugin's install syncs so, and a
/// framework's plugin asks uv what that sync installs with the same.
pub const SYNC: [&str; 4] = [
    "--all-packages",
    "--python",
    "python",
    "--no-python-downloads",
];

/// Holds the uv a repository pins, whose manifest is `manifest`, to the
/// first release that has what a workspace needs (`needs`, said as what
/// uv has: its option, and what it does), `least`: a uv before it, a
/// pre-release of it among them, is refused as `unsupported-uv`, and a
/// pin that says no one release, in mise.toml or in mise.lock, which may
/// be one before it, as `inexact-uv`. Each refusal names the release,
/// and none repeats the pin.
pub fn uv_from(
    repo: &Repository,
    manifest: &str,
    least: (u64, u64, u64),
    needs: &str,
) -> Result<(), Error> {
    let (major, minor, patch) = least;
    // What is said is written only where a refusal says it.
    let release = || format!("{major}.{minor}.{patch}");
    let help = || {
        format!(
            "Pin uv at an exact version, {} or later, in mise.toml, or lock it with `mise lock`.",
            release()
        )
    };
    match repo.exact_version("uv").and_then(Release::exact) {
        None => Err(Error::invalid(
            "inexact-uv",
            manifest,
            format!("the workspace needs {needs}, and the repository pins uv by no exact version, in mise.toml or in mise.lock, which may be one before {} that does not have it", release()),
            help(),
        )),
        Some(pinned) if !pinned.at_least(major, minor, patch) => Err(Error::invalid(
            "unsupported-uv",
            manifest,
            format!("the workspace needs {needs}, which a uv before {} does not have", release()),
            help(),
        )),
        Some(_) => Ok(()),
    }
}

#[cfg(test)]
mod tests {
    /// A workspace is named by its root's project, and where that says no
    /// name, or one of white space alone, by its directory.
    #[test]
    fn a_workspace_is_named_by_its_project_or_its_directory() {
        assert_eq!(super::workspace("py", Some("app")), "app");
        assert_eq!(super::workspace("py", Some("  ")), "py");
        assert_eq!(super::workspace("py", None), "py");
        assert_eq!(super::workspace("", None), ".");
        assert_eq!(super::installation("app").ecosystem, "python-install");
    }
}

/// The mutually exclusive sources in uv's SourceWire. The install and
/// pytest's dry run both need local inputs before uv can report its plan.
#[derive(Default, serde::Deserialize)]
pub struct LockedSource {
    /// Index recorded by uv.
    pub registry: Option<String>,
    /// Git source.
    pub git: Option<String>,
    /// Direct archive URL.
    pub url: Option<String>,
    /// Local distribution file.
    pub path: Option<String>,
    directory: Option<String>,
    editable: Option<String>,
    #[serde(rename = "virtual")]
    virtual_project: Option<String>,
}

impl LockedSource {
    /// A source with multiple keys could be checked as one kind but
    /// installed as another. Never print the source values.
    pub fn validate(&self, lock: &str, package: &str) -> Result<(), Error> {
        let choices = [
            &self.registry,
            &self.git,
            &self.url,
            &self.path,
            &self.directory,
            &self.editable,
            &self.virtual_project,
        ];
        if choices.into_iter().flatten().nth(1).is_some() {
            return Err(Error::invalid(
                "invalid-lock",
                lock,
                format!("{package} says more than one source, which uv does not write"),
                "Regenerate the workspace lock with uv lock.",
            ));
        }
        Ok(())
    }

    /// The local project directory and whether uv builds it.
    #[must_use]
    pub fn project(&self) -> Option<(&str, bool)> {
        self.directory
            .as_deref()
            .or(self.editable.as_deref())
            .map(|path| (path, true))
            .or_else(|| self.virtual_project.as_deref().map(|path| (path, false)))
    }
}
