//! A package's metadata, `crossplane.yaml`, as the plugin reads it: what
//! the package is and what it is named.
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::join;
use serde::Deserialize;

/// The file a package's metadata is in, at the package's root, as
/// `crossplane xpkg build` reads it.
pub(crate) const FILE: &str = "crossplane.yaml";

/// The group every package's metadata is of, at any of its versions.
const GROUP: &str = "meta.pkg.crossplane.io";

/// A Configuration: the one kind of package built. Its name is what
/// its package file is named for.
#[derive(Debug, Clone, PartialEq, Eq)]
pub(crate) struct Configuration {
    pub(crate) name: String,
}

#[derive(Deserialize)]
#[serde(rename_all = "camelCase")]
struct Metadata {
    #[serde(default)]
    api_version: String,
    #[serde(default)]
    kind: String,
    #[serde(default)]
    metadata: Named,
}

#[derive(Default, Deserialize)]
struct Named {
    #[serde(default)]
    name: String,
}

const HELP: &str = "Write the package's metadata as `crossplane xpkg init` does: apiVersion meta.pkg.crossplane.io/v1, kind Configuration, and metadata.name.";

/// The Configuration whose metadata is at the root, or none where there
/// is no metadata there. Metadata that is not a package's, or that names
/// no package, is refused; a Function's and a Provider's are valid and
/// not built yet.
pub(crate) fn read(repo: &Repository, root: &str) -> Result<Option<Configuration>, Error> {
    let path = join(root, FILE);
    let Some(document) = repo.yaml::<Metadata>(&path)? else {
        return Ok(None);
    };
    let metadata = document.value;
    let invalid = |message: String| Error::invalid("invalid-manifest", &path, message, HELP);
    // A file of this name that is no package's metadata is some other
    // tool's, and no project: Crossplane takes metadata by its group.
    if metadata.api_version.split_once('/').map(|(group, _)| group) != Some(GROUP) {
        return Ok(None);
    }
    match metadata.kind.as_str() {
        "Configuration" => {}
        // A Function and a Provider each embed the image they run, which
        // their metadata does not name and no action of the build makes.
        "Function" => return Err(Error::not_served(
            "functions",
            "a Function's package embeds the image it runs, which nothing of the build makes yet",
        )
        .at(&path)),
        "Provider" => return Err(Error::not_served(
            "providers",
            "a Provider's package embeds the image it runs, which nothing of the build makes yet",
        )
        .at(&path)),
        _ => {
            return Err(invalid(
                "its kind is none of a package's: a package is a Configuration, a Function or a Provider".into(),
            ))
        }
    }
    let name = metadata.metadata.name;
    if name.is_empty() {
        return Err(invalid(
            "the Configuration names no package: its metadata.name is missing".into(),
        ));
    }
    if !is_name(&name) {
        return Err(invalid(
            "the Configuration's metadata.name is not a name its package file can be named for and shipped as: letters, digits and \"._+-\", of at most 250, beginning with neither '-' nor '.'".into(),
        ));
    }
    Ok(Some(Configuration { name }))
}

/// Whether a name is one its package file, `<name>.xpkg`, can be named
/// for and shipped as, by the host's rule for what a release ships
/// (`publish.Named`): letters, digits and "._+-", beginning as no option
/// and no hidden file does, and of at most 250 bytes so that the file's
/// name is one every file system takes. Crossplane holds the name to
/// nothing more when it builds the package.
pub(crate) fn is_name(name: &str) -> bool {
    !name.is_empty()
        && name.len() <= 250
        && !name.starts_with(['-', '.'])
        && name
            .bytes()
            .all(|b| b.is_ascii_alphanumeric() || b"._+-".contains(&b))
}

#[cfg(test)]
mod tests {
    use frontseat_plugin::prelude::*;
    use frontseat_plugin_test::{Files, TestHost, TestPlugin};

    fn analyzed(metadata: &str) -> TestHost {
        TestHost::new(
            Files::from_dir(concat!(env!("CARGO_MANIFEST_DIR"), "/testdata/valid"))
                .unwrap()
                .with("app/crossplane.yaml", metadata),
        )
    }

    /// Metadata that is no package's, or names no package, is refused as
    /// a manifest that is wrong, saying where; a Function's and a
    /// Provider's are valid, and refused as not built yet, each by its
    /// own reason. The control is the fixture's Configuration, which is
    /// a project.
    #[test]
    fn metadata_that_is_no_configurations_is_refused_by_name() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin
            .context(Profile::Development)
            .tool("crossplane", "2.5.0");
        let control = "apiVersion: meta.pkg.crossplane.io/v1\nkind: Configuration\nmetadata:\n  name: network\n";
        let analysis = plugin
            .analyze(&analyzed(control), &context, &["app"])
            .answered();
        assert_eq!(analysis.analyses[0].projects[0].name, "network");
        for (metadata, reason) in [
            ("apiVersion: meta.pkg.crossplane.io/v1\nkind: Configuration\nspec: {}\n", "invalid-manifest"),
            ("apiVersion: meta.pkg.crossplane.io/v1\nkind: Configuration\nmetadata:\n  name: a/b\n", "invalid-manifest"),
            ("apiVersion: meta.pkg.crossplane.io/v1\nkind: Configuration\nmetadata:\n  name: ..\n", "invalid-manifest"),
            ("apiVersion: meta.pkg.crossplane.io/v1\nkind: Configuration\nmetadata:\n  name: -x\n", "invalid-manifest"),
            ("apiVersion: meta.pkg.crossplane.io/v1\nkind: Package\nmetadata:\n  name: network\n", "invalid-manifest"),
            ("apiVersion: meta.pkg.crossplane.io/v1\nkind: Configuration\nmetadata: {name: [network\n", "invalid-yaml"),
            ("apiVersion: meta.pkg.crossplane.io/v1beta1\nkind: Function\nmetadata:\n  name: function-x\n", "functions-not-served"),
            ("apiVersion: meta.pkg.crossplane.io/v1\nkind: Provider\nmetadata:\n  name: provider-x\n", "providers-not-served"),
        ] {
            let refused = plugin
                .analyze(&analyzed(metadata), &context, &["app"])
                .refused(reason);
            assert_eq!(refused.path, "app/crossplane.yaml", "{metadata}");
            assert!(!refused.help.is_empty(), "{metadata}");
            // What it refused is not said again: a value may hold a token.
            assert!(!refused.message.contains("Network") && !refused.message.contains("a/b"), "{refused:?}");
        }
    }

    /// A Configuration is named as `crossplane xpkg build` takes it, which
    /// holds the name to nothing: the plugin refuses only a name its
    /// package file cannot be named for, one of more than one part of a
    /// path, one that begins as an option or a hidden file does, or past
    /// what a file system takes (`a/b`, `..`, `-x` and a name of
    /// 251 characters, above, and here), and one a release could not
    /// ship it as. The controls are names xpkg builds and a release ships
    /// that are no name Kubernetes takes for an object.
    #[test]
    fn a_configuration_is_named_as_xpkg_takes_it() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin
            .context(Profile::Development)
            .tool("crossplane", "2.5.0");
        let metadata = |name: &str| {
            format!("apiVersion: meta.pkg.crossplane.io/v1\nkind: Configuration\nmetadata:\n  name: {name}\n")
        };
        for name in [
            "Network",
            "a..b",
            "net_work",
            &"a".repeat(64),
            &"a".repeat(250),
        ] {
            let analysis = plugin
                .analyze(&analyzed(&metadata(name)), &context, &["app"])
                .answered();
            assert_eq!(analysis.analyses[0].projects[0].name, name);
        }
        // What a release could not ship it as (`publish.Named`): a name of
        // anything but letters, digits and "._+-", each quoted as YAML
        // reads it, and one past what a file system takes.
        for name in [
            "\"net work\"",
            "\"net\\\\work\"",
            "\"net:work\"",
            "\"nét\"",
            "\"net\\twork\"",
            &"a".repeat(251),
        ] {
            plugin
                .analyze(&analyzed(&metadata(name)), &context, &["app"])
                .refused("invalid-manifest");
        }
    }

    /// A file of the name that is no package's metadata, another tool's,
    /// is no project, and refuses nothing; the control is the
    /// Configuration, which is one.
    #[test]
    fn a_file_of_the_name_that_is_no_packages_metadata_is_no_project() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin
            .context(Profile::Development)
            .tool("crossplane", "2.5.0");
        for metadata in [
            "apiVersion: argoproj.io/v1alpha1\nkind: Application\nmetadata:\n  name: crossplane\n",
            "apiVersion: pkg.crossplane.io/v1\nkind: Configuration\nmetadata:\n  name: network\n",
            "replicas: 2\n",
        ] {
            let analysis = plugin
                .analyze(&analyzed(metadata), &context, &["app"])
                .answered();
            assert!(
                analysis.analyses.iter().all(|a| a.projects.is_empty()),
                "{metadata}"
            );
        }
    }
}
