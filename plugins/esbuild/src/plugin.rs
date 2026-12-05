use frontseat_plugin::javascript::{self, Package, Runner};
use frontseat_plugin::kinds;
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::join;

/// The plugin: a package of esbuild, whose build no configuration of
/// esbuild's describes.
pub(crate) const ESBUILD: Runner = Runner {
    name: "esbuild",
    tool: "esbuild",
    kind: "esbuild-package",
    uses: &["esbuild"],
    actions,
    test_report: None,
    plan: None,
    options: Vec::new,
};

const HELP: &str = "Write the build as an action of the package's Component (spec.frontseat.actions in its catalog-info.yaml), with its command and the outputs esbuild leaves, and list the esbuild plugin no longer.";

/// A package that depends on esbuild itself is a project whose compile
/// is refused by name (`build-not-described-not-served`): esbuild has no
/// configuration of its own, and is told what to bundle and where by its
/// command line or by a program of its API, neither of which a plugin
/// reads, so what it builds and where it writes is said by a person, as
/// an action of the Component. Only the compile is refused: a build that
/// asks for nothing of it runs.
fn actions(_repo: &Repository, root: &str, _package: &Package) -> Result<Vec<Action>, Error> {
    Ok(vec![Action::refused(
        kinds::COMPILE,
        ActionKind::Build(Default::default()),
        ESBUILD.name,
        javascript::not_served(
            "build-not-described",
            &join(root, "package.json"),
            "esbuild has no configuration that says what it bundles and where it writes: its build is said by an action of the Component",
            HELP,
        ),
    )])
}

#[cfg(test)]
mod tests {
    use frontseat_plugin::prelude::*;
    use frontseat_plugin_test::{Files, TestHost, TestPlugin};

    fn analyzed(manifest: &str) -> Vec<Project> {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        let files = Files::new().with("app/package.json", manifest);
        plugin
            .analyze(&TestHost::new(files), &context, &["app"])
            .projects()
    }

    /// A package that depends on esbuild has its compile refused by name,
    /// whatever its scripts say, even one that runs esbuild with every
    /// option that says where it writes: no configuration of esbuild's
    /// describes its build. The control: a package with no esbuild of its
    /// own is no project.
    #[test]
    fn a_build_of_esbuild_is_refused_by_name_whatever_its_scripts_say() {
        for manifest in [
            r#"{"name":"web","devDependencies":{"esbuild":"0.28.2"}}"#,
            r#"{"name":"web","scripts":{"build":"esbuild src/a.ts --bundle --outdir=dist"},"devDependencies":{"esbuild":"0.28.2"}}"#,
        ] {
            let projects = analyzed(manifest);
            assert_eq!(projects.len(), 1, "{manifest}");
            let compile = &projects[0].actions[0];
            assert_eq!(compile.name, "compile");
            let refused = Error::from_status(compile.refusal.clone().expect("refused"));
            assert_eq!(refused.reason, "build-not-described-not-served");
        }
        assert!(
            analyzed(r#"{"name":"web","scripts":{"build":"esbuild a.ts --outdir=dist"}}"#)
                .is_empty()
        );
    }
}
