use super::Package;
use crate::repository::{join, literal};
use crate::{Analysis, Code, Error, File, Handoff, Input, Repository};

fn lifecycle(manager: &str) -> &[&str] {
    match manager {
        "npm" => &[
            "preinstall",
            "install",
            "postinstall",
            "prepublish",
            "preprepare",
            "prepare",
            "postprepare",
            "predependencies",
            "dependencies",
            "postdependencies",
        ],
        "pnpm" => &[
            "pnpm:devPreinstall",
            "preinstall",
            "install",
            "postinstall",
            "preprepare",
            "prepare",
            "postprepare",
        ],
        "yarn" => &["preinstall", "install", "postinstall"],
        _ => &[],
    }
}

/// Whether this package needs an install manifest without lifecycle hooks.
#[must_use]
pub fn has_install_hooks(package: &Package, manager: &str) -> bool {
    lifecycle(manager)
        .iter()
        .any(|hook| package.scripts.contains_key(*hook))
}

/// Arrange the install when it needs a filtered manifest. Exclude the
/// checkout's copy at each place the arrangement will fill.
#[must_use]
pub fn with_install_manifests(mut analysis: Analysis, manifests: &[String]) -> Analysis {
    if manifests.is_empty() {
        return analysis;
    }
    for project in &mut analysis.projects {
        if let Some(install) = project
            .actions
            .iter_mut()
            .find(|action| action.name == "install")
        {
            project.always_arranged = true;
            install.inputs.extend(
                manifests
                    .iter()
                    .map(|manifest| Input::source(format!("!{}", literal(manifest))))
                    .chain([Input::dependencies("{root}")]),
            );
        }
    }
    analysis
}

/// The files an install reads in place of workspace manifests that would
/// run lifecycle scripts. Preserve every other manifest field and script.
pub fn arrange_install_manifests(
    repo: &Repository,
    root: &str,
    actions: &[String],
    handed: &[Handoff],
    manager: &str,
    manifests: impl FnOnce() -> Result<Vec<String>, Error>,
) -> Result<Vec<File>, Error> {
    if actions.iter().any(|action| action != "install") || !handed.is_empty() {
        return Err(Error::new(
            Code::InvalidArgument,
            "unsupported-arrangement",
            "only the install arranges manifests and it is handed nothing",
        )
        .help("Arrange the install action with no handoffs."));
    }
    if actions.is_empty() {
        return Ok(Vec::new());
    }
    manifests()?
        .iter()
        .map(|manifest| {
            let path = join(root, manifest);
            let mut document = repo
                .json::<serde_json::Value>(&path)?
                .ok_or_else(|| {
                    Error::invalid(
                        "missing-manifest",
                        &path,
                        "the install manifest no longer exists",
                        "Restore the package manifest.",
                    )
                })?
                .value;
            if let Some(scripts) = document
                .get_mut("scripts")
                .and_then(serde_json::Value::as_object_mut)
            {
                scripts.retain(|name, _| !lifecycle(manager).contains(&name.as_str()));
            }
            let content = serde_json::to_vec(&document).map_err(|error| {
                Error::invalid(
                    "invalid-manifest",
                    &path,
                    format!("cannot write the install manifest: {error}"),
                    "Use a valid package.json file.",
                )
            })?;
            Ok(File {
                path,
                content,
                executable: false,
            })
        })
        .collect()
}

/// Give a package-manager plugin the shared install arrangement method.
#[macro_export]
macro_rules! arrange_javascript_install {
    ($manager:literal, $manifests:expr) => {
        fn arrange(
            &self,
            repo: &$crate::Repository,
            root: &str,
            actions: &[String],
            handed: &[$crate::Handoff],
        ) -> Result<Vec<$crate::File>, $crate::Error> {
            $crate::javascript::arrange_install_manifests(
                repo,
                root,
                actions,
                handed,
                $manager,
                || ($manifests)(repo, root),
            )
        }
    };
}
