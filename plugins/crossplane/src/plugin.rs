use frontseat_plugin::kinds;
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::join;

use crate::{actions, manifest, project, validated};

pub(crate) struct CrossplanePlugin;

impl Plugin for CrossplanePlugin {
    fn describe(&self) -> Description {
        Description {
            name: "crossplane".into(),
            // A package is found by its metadata, as `crossplane xpkg
            // build` finds it at its package root.
            interests: vec![
                format!("**/{}", manifest::FILE),
                format!("**/{}", project::FILE),
            ],
            ..Default::default()
        }
    }

    fn analyze(&self, repo: &Repository, root: &str) -> Result<Analysis, Error> {
        if let Some(found) = project::read(repo, root)? {
            let manifest = join(root, project::FILE);
            repo.pinned(actions::TOOL, &manifest)?;
            let (actions, requires) = project::actions(repo, root, &found)?;
            return Ok(Analysis {
                projects: vec![Project {
                    root: root.into(),
                    kind: "crossplane-project".into(),
                    name: found.name.clone(),
                    manifest,
                    actions,
                    requires,
                    ..Default::default()
                }],
                ..Default::default()
            });
        }
        let Some(configuration) = manifest::read(repo, root)? else {
            return Ok(Analysis::default());
        };
        let manifest = join(root, manifest::FILE);
        // Its tool is pinned, or the Configuration is refused here,
        // before anything is built.
        repo.pinned(actions::TOOL, &manifest)?;
        Ok(Analysis {
            projects: vec![Project {
                root: root.into(),
                kind: "crossplane-configuration".into(),
                name: configuration.name.clone(),
                manifest,
                actions: actions::of(repo, root, &configuration)?,
                ..Default::default()
            }],
            ..Default::default()
        })
    }

    /// A project's package is handed the runtime images other projects
    /// leave, where they leave them, which its pathPrefix finds: nothing
    /// is written beside it. No other action is handed anything.
    fn arrange(
        &self,
        _repo: &Repository,
        _root: &str,
        actions: &[String],
        _handed: &[Handoff],
    ) -> Result<Vec<File>, Error> {
        match actions.iter().find(|action| *action != kinds::PACKAGE) {
            None => Ok(Vec::new()),
            Some(other) => Err(Error::new(
                Code::InvalidArgument,
                "unsupported-arrangement",
                format!(
                    "{other} is no action of a Crossplane project that is handed what it reads"
                ),
            )
            .help("Arrange only a Crossplane project's package.")),
        }
    }

    fn report(
        &self,
        repo: &Repository,
        root: &str,
        action: &str,
        printed: &Printed,
    ) -> Result<Vec<Diagnostic>, Error> {
        match action {
            actions::VALIDATE => validated::findings(repo, root, printed),
            _ => Ok(Vec::new()),
        }
    }
}

#[cfg(test)]
mod tests {
    use frontseat_plugin::prelude::*;
    use frontseat_plugin_test::{Files, TestHost, TestPlugin};

    fn fixture() -> TestHost {
        TestHost::new(
            Files::from_dir(concat!(env!("CARGO_MANIFEST_DIR"), "/testdata/valid")).unwrap(),
        )
    }

    /// A directory that holds a Configuration's metadata is a project,
    /// named as the Configuration is; one that holds none is no project.
    #[test]
    fn a_configuration_is_a_project_named_as_it_is() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin
            .context(Profile::Development)
            .tool("crossplane", "2.5.0");
        let analysis = plugin.analyze(&fixture(), &context, &["app"]).answered();
        let project = &analysis.analyses[0].projects[0];
        assert_eq!(
            (
                project.root.as_str(),
                project.kind.as_str(),
                project.name.as_str(),
                project.manifest.as_str()
            ),
            (
                "app",
                "crossplane-configuration",
                "network",
                "app/crossplane.yaml"
            )
        );
        let none = plugin
            .analyze(
                &TestHost::new(Files::new().with("app/x.yaml", "a: 1\n")),
                &context,
                &["app"],
            )
            .answered();
        assert!(none
            .analyses
            .iter()
            .all(|analysis| analysis.projects.is_empty()));
    }

    /// A repository that pins no crossplane is refused when it is
    /// analysed, saying what to pin.
    #[test]
    fn a_repository_that_pins_no_crossplane_is_refused() {
        let plugin = TestPlugin::new(crate::served());
        let refused = plugin
            .analyze(&fixture(), &plugin.context(Profile::Development), &["app"])
            .refused("unpinned-tool");
        assert_eq!(refused.path, "app/crossplane.yaml");
    }

    /// A package is arranged, handed its runtime images where they are
    /// left, writing nothing; any other action is refused.
    #[test]
    fn only_a_package_is_arranged() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin
            .context(Profile::Development)
            .tool("crossplane", "2.5.0");
        let arranged = plugin
            .arrange(&fixture(), &context, "app", &["package"], &[])
            .answered();
        assert!(arranged.files.is_empty());
        plugin
            .arrange(&fixture(), &context, "app", &["validate"], &[])
            .refused("unsupported-arrangement");
    }

    #[test]
    fn it_takes_no_options_and_is_interested_in_package_metadata() {
        let described = crate::served().describe();
        assert_eq!(described.name, "crossplane");
        assert!(described.options.is_empty());
        assert_eq!(
            described.interests,
            ["**/crossplane.yaml", "**/crossplane-project.yaml"]
        );
    }
}
