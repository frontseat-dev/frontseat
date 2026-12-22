use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::join;

use crate::{actions, config, lock};

pub(crate) struct ApkoPlugin;

impl Plugin for ApkoPlugin {
    fn describe(&self) -> Description {
        Description {
            name: "apko".into(),
            // An image is found by its lock: a configuration with no lock
            // is a fragment, or an image nobody has locked, and neither
            // can be built without asking a package index what is newest.
            interests: vec![format!("**/{}", lock::FILE)],
            ..Default::default()
        }
    }

    fn analyze(&self, repo: &Repository, root: &str) -> Result<Analysis, Error> {
        let Some(lock) = lock::read(repo, root)? else {
            return Ok(Analysis::default());
        };
        config::check(repo, &join(root, &lock.config))?;
        Ok(Analysis {
            projects: vec![Project {
                root: root.into(),
                kind: "apko-image".into(),
                name: if root.is_empty() {
                    "image".into()
                } else {
                    root.into()
                },
                manifest: join(root, lock::FILE),
                actions: actions::of(&lock, root, repo.profile()?),
                ..Default::default()
            }],
            ..Default::default()
        })
    }
}

#[cfg(test)]
#[test]
fn production_ships_each_oci_layout_apart() {
    use frontseat_plugin_test::{Files, TestHost, TestPlugin};
    let plugin = TestPlugin::new(crate::served());
    let host = TestHost::new(
        Files::new()
            .with(
                "app/apko.yaml",
                include_str!("../testdata/valid/app/apko.yaml"),
            )
            .with(
                "app/apko.lock.json",
                include_str!("../testdata/valid/app/apko.lock.json"),
            ),
    );
    let context = plugin.context(Profile::Production).tool("apko", "1");
    let result = plugin.analyze(&host, &context, &["app"]).answered();
    let actions = &result.analyses[0].projects[0].actions;
    let images: Vec<_> = actions
        .iter()
        .filter(|a| a.name.starts_with("image/"))
        .collect();
    assert!(!images.is_empty());
    for image in images {
        assert!(actions
            .iter()
            .any(|a| a.is_package() && a.inputs == [Input::output(&image.name)]));
    }
}
