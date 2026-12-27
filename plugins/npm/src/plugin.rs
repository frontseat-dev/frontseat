use frontseat_plugin::javascript::{self, Package};
use frontseat_plugin::prelude::*;

fn install_manifests(package: &Package) -> Vec<String> {
    javascript::has_install_hooks(package, "npm")
        .then(|| "package.json".into())
        .into_iter()
        .collect()
}

pub(crate) struct NpmPlugin;

impl Plugin for NpmPlugin {
    fn describe(&self) -> Description {
        frontseat_plugin::javascript::description("npm")
    }

    fn analyze(&self, repo: &Repository, root: &str) -> Result<Analysis, Error> {
        let Some((package, archives)) = crate::manifest::read(repo, root)? else {
            return Ok(Analysis::default());
        };
        let manifests = install_manifests(&package);
        let analysis = javascript::installs(
            root,
            &package.install_name(root),
            "npm-package",
            (crate::actions::INSTALL, &[crate::actions::INSTALLED.into()]),
            crate::actions::of(repo, &archives),
        );
        Ok(javascript::with_install_manifests(analysis, &manifests))
    }

    frontseat_plugin::arrange_javascript_install!("npm", |repo, root| {
        Ok(crate::manifest::read(repo, root)?
            .as_ref()
            .map_or_else(Vec::new, |(package, _)| install_manifests(package)))
    });
}
