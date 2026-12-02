//! A uv workspace's install as the uv plugin provides it and a test
//! framework's plugin over it requires it: its name and its coordinate,
//! and the files each is interested in.

use crate::Coordinate;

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

/// The interests of a plugin of uv workspaces: `file` anywhere, beneath
/// no virtual environment and no node_modules, whose files are no
/// workspace's own.
#[must_use]
pub fn interests(file: &str) -> Vec<String> {
    vec![
        format!("**/{file}"),
        "!**/.venv/**".into(),
        "!**/node_modules/**".into(),
    ]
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
