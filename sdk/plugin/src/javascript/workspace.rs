use super::{found, install_with_lock, runs_installed, Manager, Package, TestReader, PNPM_LOCK};
use crate::repository::{beneath, join, up_from};
use crate::{
    Action, Analysis, Description, Error, File, Handoff, Plugin, Repository, TestResult, ToolReport,
};

/// A package listed by the nearest pnpm lock, and the root that installs it.
struct Member {
    /// The manifest that supplies the installation.
    installation: Package,
    /// Relative path to the installation, ending in a slash.
    up: String,
}

enum Location {
    Own,
    Unlisted,
    Workspace(Box<Member>),
}

// Only a locked importer receives links from pnpm. Read just the keys in
// pnpm's two-space layout, as the pnpm plugin does for large locks.
fn location(repo: &Repository, root: &str) -> Result<Location, Error> {
    let Some((install, bytes)) = install_with_lock(repo, root)? else {
        return Ok(Location::Own);
    };
    let Some(relative) = beneath(&install.root, root) else {
        return Ok(Location::Own);
    };
    if install.manager != Manager::Pnpm {
        return Ok(Location::Unlisted);
    }
    let lock = std::str::from_utf8(&bytes).map_err(|_| {
        Error::invalid(
            "invalid-text",
            &join(&install.root, PNPM_LOCK),
            "the file is not valid UTF-8",
            "Save this file as UTF-8.",
        )
    })?;
    let listed = super::lock_lines(lock).any(|line| line.importer().as_deref() == Some(relative));
    if !listed {
        return Ok(Location::Unlisted);
    }
    let Some(package) = repo.json::<Package>(&join(&install.root, "package.json"))? else {
        return Ok(Location::Unlisted);
    };
    Ok(Location::Workspace(Box::new(Member {
        installation: package.value.at(&install.root),
        up: up_from(relative)?,
    })))
}

type WorkspaceActions =
    fn(&Repository, &str, &Package, &Package, &str) -> Result<Vec<Action>, Error>;

/// A configured tool that runs in a standalone package or pnpm member.
pub struct WorkspaceRunner {
    /// Name listed in frontseat.yaml.
    pub name: &'static str,
    /// Human-readable name for diagnostics.
    pub tool: &'static str,
    /// Project kind.
    pub kind: &'static str,
    /// Dependency that supplies the CLI.
    pub dependency: &'static str,
    /// Optional test report parser.
    pub test_report: Option<TestReader>,
    /// An unlisted package may still require its own installation.
    pub allow_unlisted: bool,
    /// Check for a tool configuration before reading the workspace lock.
    pub configured: fn(&Repository, &str) -> Result<bool, Error>,
    /// Receives the package, the installation owner and the path to the owner.
    pub actions: WorkspaceActions,
}

impl Plugin for WorkspaceRunner {
    fn describe(&self) -> Description {
        super::description(self.name)
    }

    fn analyze(&self, repo: &Repository, root: &str) -> Result<Analysis, Error> {
        let Some((package, location)) = self.selected(repo, root)? else {
            return Ok(Analysis::default());
        };
        let (installation, up) = location.owner(&package);
        let actions = (self.actions)(repo, root, &package, installation, up)?;
        if actions.is_empty() {
            return Ok(Analysis::default());
        }
        let name = package.name.clone().unwrap_or_default();
        let owner = match location {
            Location::Workspace(member) => member.installation,
            _ => package,
        };
        let mut analysis = runs_installed(root, owner, self.kind, actions);
        analysis.projects[0].name = name;
        Ok(analysis)
    }

    fn arrange(
        &self,
        repo: &Repository,
        root: &str,
        _actions: &[String],
        handed: &[Handoff],
    ) -> Result<Vec<File>, Error> {
        let Location::Workspace(member) = location(repo, root)? else {
            return super::arranged(repo, root, handed, (self.tool, self.name));
        };
        let manifest = join(root, "package.json");
        let expected = member.installation.requires_installation(&manifest);
        if matches!(handed, [one] if one.coordinate == expected.coordinate && one.into == member.up.trim_end_matches('/'))
        {
            return Ok(Vec::new());
        }
        Err(Error::invalid(
            "missing-installation",
            &manifest,
            format!(
                "{} requires the pnpm installation at the workspace root",
                self.tool
            ),
            format!(
                "List pnpm beside {} and install the workspace from its lock.",
                self.name
            ),
        ))
    }

    fn test_result(&self, report: &ToolReport, _exit_code: i32) -> Result<TestResult, Error> {
        super::read_report(self.test_report, report)
    }
}

/// Run a member's local launcher when present. Hoisted installations
/// put the executable at the root. Keep all paths and arguments as data.
pub fn workspace_entry<A: Into<String>>(
    program: &str,
    arguments: impl IntoIterator<Item = A>,
    up: &str,
    local: bool,
) -> crate::Command {
    let mut command = super::entry(program, arguments);
    command.arguments[0].insert_str(0, up);
    if local && !up.is_empty() {
        const SELECT: &str = r#"local_bin=${0##*/}; if [ -x "node_modules/.bin/$local_bin" ]; then exec "node_modules/.bin/$local_bin" "$@"; fi; exec "$0" "$@""#;
        command
            .arguments
            .splice(0..0, ["sh", "-c", SELECT].map(String::from));
    }
    command
}

impl Location {
    fn owner<'a>(&'a self, package: &'a Package) -> (&'a Package, &'a str) {
        match self {
            Self::Workspace(member) => (&member.installation, member.up.as_str()),
            _ => (package, ""),
        }
    }
}

type Planner = fn(
    &Repository,
    &str,
    &Package,
    &Package,
    &str,
    &crate::Evaluation,
) -> Result<Vec<Action>, Error>;

struct Evaluated {
    runner: WorkspaceRunner,
    build: Planner,
}

impl WorkspaceRunner {
    fn selected(
        &self,
        repo: &Repository,
        root: &str,
    ) -> Result<Option<(Package, Location)>, Error> {
        let Some(package) = found(repo, root)? else {
            return Ok(None);
        };
        if !(self.configured)(repo, root)? {
            return Ok(None);
        }
        let location = location(repo, root)?;
        let installation = match &location {
            Location::Workspace(member) => &member.installation,
            Location::Unlisted if !self.allow_unlisted => return Ok(None),
            _ => &package,
        };
        if !package.depends_on(self.dependency) && !installation.depends_on(self.dependency) {
            return Ok(None);
        }
        Ok(Some((package, location)))
    }

    /// Plan actions from one installed tool evaluation using the same
    /// package and installation lookup as analysis.
    pub fn with_plan(self, build: Planner) -> impl Plugin {
        Evaluated {
            runner: self,
            build,
        }
    }
}

impl Plugin for Evaluated {
    fn describe(&self) -> Description {
        self.runner.describe()
    }
    fn analyze(&self, repo: &Repository, root: &str) -> Result<Analysis, Error> {
        self.runner.analyze(repo, root)
    }
    fn plan(
        &self,
        repo: &Repository,
        root: &str,
        evaluations: &[crate::Evaluation],
    ) -> Result<crate::Plan, Error> {
        let (Some((package, location)), [evaluation]) =
            (self.runner.selected(repo, root)?, evaluations)
        else {
            return Err(Error::invalid(
                "invalid-evaluation",
                &join(root, "package.json"),
                format!(
                    "{} requires one evaluation of its project",
                    self.runner.tool
                ),
                "Use the installed tool's evaluation for this package.",
            ));
        };
        let (installation, up) = location.owner(&package);
        (self.build)(repo, root, &package, installation, up, evaluation).map(crate::Plan::keep)
    }
    fn arrange(
        &self,
        repo: &Repository,
        root: &str,
        actions: &[String],
        handed: &[Handoff],
    ) -> Result<Vec<File>, Error> {
        self.runner.arrange(repo, root, actions, handed)
    }
    fn test_result(&self, report: &ToolReport, exit_code: i32) -> Result<TestResult, Error> {
        self.runner.test_result(report, exit_code)
    }
}
