use frontseat_plugin::prelude::*;

use crate::{actions, manifest};

pub(crate) struct BufPlugin;

impl Plugin for BufPlugin {
    fn describe(&self) -> Description {
        Description {
            name: "buf".into(),
            interests: vec![
                "**/buf.yaml".into(),
                "**/buf.gen.yaml".into(),
                "**/buf.gen.*.yaml".into(),
            ],
            generates_sources: true,
            generator_configurations: vec!["**/buf.gen.yaml".into(), "**/buf.gen.*.yaml".into()],
            ..Default::default()
        }
    }

    fn report(
        &self,
        _repo: &Repository,
        root: &str,
        action: &str,
        printed: &Printed,
    ) -> Result<Vec<Diagnostic>, Error> {
        Ok(match action {
            actions::LINT => actions::linted(root, printed),
            actions::FORMAT => actions::unformatted(root, printed),
            _ => Vec::new(),
        })
    }

    fn analyze(&self, repo: &Repository, root: &str) -> Result<Analysis, Error> {
        let Some(workspace) = manifest::read(repo, root)? else {
            return Ok(Analysis::default());
        };
        let (actions, generated_sources) = actions::of(&workspace);
        Ok(Analysis {
            projects: vec![Project {
                root: root.into(),
                // A directory of templates no Buf workspace holds is no
                // workspace: Buf finds that where it runs.
                kind: if workspace.workspace {
                    "buf-workspace"
                } else {
                    "buf-template"
                }
                .into(),
                name: if root.is_empty() {
                    "protobuf".into()
                } else {
                    root.into()
                },
                manifest: workspace.manifest.clone(),
                actions,
                generated_sources,
                ..Default::default()
            }],
            ..Default::default()
        })
    }
}
