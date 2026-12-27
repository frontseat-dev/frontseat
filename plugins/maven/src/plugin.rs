use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{beneath, join};
use frontseat_plugin::{Evaluation, Plan};

use crate::actions::{self, JAVA, MAVEN};
use crate::reactor::{self, POM};

pub(crate) struct MavenPlugin;

/// The option that names the variable holding a repository's user.
pub(crate) const PUBLISH_USERNAME: &str = "publish-username";
/// The option that names the variable holding a repository's password.
pub(crate) const PUBLISH_PASSWORD: &str = "publish-password";
/// The option that names the variable holding a mirror of Maven Central
/// a publish fetches Maven's plugins through, where it is set.
pub(crate) const PUBLISH_MIRROR: &str = "publish-mirror";

/// The actions a project is handed what the projects it needs left.
const HANDED: [&str; 5] = [
    "compile",
    "compile/package",
    "compile/verify",
    "package",
    "test",
];

impl Plugin for MavenPlugin {
    fn describe(&self) -> Description {
        Description {
            name: "maven".into(),
            // Eclipse's classpath of a bundle, which is read only where it
            // is there (reactor::no_junit_container).
            interests: vec![format!("**/{POM}"), "**/.classpath".into()],
            options: vec![
                // The variables of where a release runs that hold the
                // user and the password of the repository a project's
                // distributionManagement deploys to, which Maven reads
                // from the environment as it publishes.
                PluginOption::new(PUBLISH_USERNAME, Value::String("MAVEN_USERNAME".into()))
                    .entity_settable(),
                PluginOption::new(PUBLISH_PASSWORD, Value::String("MAVEN_PASSWORD".into()))
                    .entity_settable(),
                // The variable of where a release runs that holds the
                // address of a mirror of Maven Central, through which a
                // publish fetches Maven's deploy plugin where it is set:
                // where a release runs may reach Central through nothing
                // else.
                PluginOption::new(PUBLISH_MIRROR, Value::String("MAVEN_MIRROR".into()))
                    .entity_settable(),
            ],
            ..Default::default()
        }
    }

    /// A directory that holds a pom.xml is a Maven project, named by the
    /// artifactId its POM writes plainly, else as its directory is. What it
    /// is made of only Maven says, of its whole
    /// reactor: the root of a reactor (a POM no POM above lists as a
    /// module) declares the fetch of what the reactor's build reads, by
    /// Maven over the reactor's POMs, and the reactor's evaluation, given
    /// the whole repository and what the fetch left, which covers every
    /// module its POMs list as they are written. Every project declares
    /// the shared fetch of mojo-io, which its actions run Maven with.
    fn analyze(&self, repo: &Repository, root: &str) -> Result<Analysis, Error> {
        let manifest = join(root, POM);
        if !repo.matched(&manifest) {
            return Ok(Analysis::default());
        }
        repo.pinned(JAVA, &manifest)?;
        repo.pinned(MAVEN, &manifest)?;
        reactor::no_junit_container(repo, root)?;
        let (reactor, _) = reactor::reactor_of(repo, root)?;
        let mut actions = vec![actions::fetch_mojo_io()];
        let mut workspace_files = Vec::new();
        if reactor == root {
            let reactor = reactor::reactor(repo, root)?;
            reactor::no_extension_built_in(repo, root, &reactor)?;
            let mut projects = vec![(String::new(), reactor::packaging(repo, &manifest)?)];
            for module in &reactor.modules {
                if let Some(within) = beneath(root, &module.directory) {
                    let packaging = reactor::packaging(repo, &join(&module.directory, POM))?;
                    projects.push((within.to_string(), packaging));
                }
            }
            // A parent no module of the reactor is: beneath its root, the
            // fetch reads it; elsewhere, every action is given it.
            workspace_files = reactor::above(repo, root)?;
            let mut parents = Vec::new();
            let mut fetch_files = reactor.parents;
            if projects.iter().any(|(_, kind)| {
                kind.starts_with("eclipse-") || kind.starts_with("p2-") || kind.contains("${")
            }) {
                fetch_files.extend(repo.glob("", &["**/*.target", "!**/testdata/**"])?);
            }
            fetch_files.sort();
            fetch_files.dedup();
            for file in fetch_files {
                match beneath(root, &file) {
                    Some(within) => parents.push(within.to_string()),
                    None if !workspace_files.contains(&file) => workspace_files.push(file),
                    None => {}
                }
            }
            actions.push(actions::fetch(root, &projects, &parents));
            let covered: Vec<String> = reactor
                .modules
                .iter()
                .map(|m| m.directory.clone())
                .collect();
            actions.push(actions::evaluate(
                &actions::top(repo, root)?,
                root,
                &covered,
            ));
        }
        let name = reactor::artifact_id(repo, &manifest)?
            .or_else(|| {
                root.rsplit('/')
                    .next()
                    .filter(|n| !n.is_empty())
                    .map(String::from)
            })
            .unwrap_or_else(|| "pom".into());
        Ok(Analysis {
            projects: vec![Project {
                root: root.into(),
                kind: "maven-project".into(),
                name,
                manifest,
                actions,
                workspace_files,
                ..Default::default()
            }],
            ..Default::default()
        })
    }

    /// What a project's compile and test are handed is placed where its
    /// projects are, each at its own directory: Maven finds the projects of
    /// its reactor there, and is told of nothing more. An action the plugin
    /// declares no handoff for is refused.
    fn arrange(
        &self,
        _repo: &Repository,
        root: &str,
        actions: &[String],
        _handed: &[Handoff],
    ) -> Result<Vec<File>, Error> {
        if let Some(other) = actions.iter().find(|a| !HANDED.contains(&a.as_str())) {
            return Err(Error::invalid(
                "unsupported-arrangement",
                &join(root, POM),
                format!("the Maven plugin hands nothing to an action {other}"),
                "Arrange only a project's compile, its package, its verify, what a release ships of it and its test.",
            ));
        }
        Ok(Vec::new())
    }

    fn test_result(&self, report: &ToolReport, _exit_code: i32) -> Result<TestResult, Error> {
        crate::report::result(report.content)
    }

    /// A project of a reactor, from what the reactor's evaluation left.
    fn plan(&self, repo: &Repository, root: &str, left: &[Evaluation]) -> Result<Plan, Error> {
        crate::plan::plan(repo, root, left)
    }
}
