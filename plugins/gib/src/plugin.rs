use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::join;

use crate::{actions, build_file};

pub(crate) struct GibPlugin;

impl Plugin for GibPlugin {
    fn describe(&self) -> Description {
        Description {
            name: "gib".into(),
            // An image is found by its build file, where gib looks for it
            // in the directory it builds.
            interests: vec![format!("**/{}", build_file::FILE)],
            ..Default::default()
        }
    }

    fn analyze(&self, repo: &Repository, root: &str) -> Result<Analysis, Error> {
        let Some(read) = build_file::read(repo, root)? else {
            return Ok(Analysis::default());
        };
        let manifest = join(root, build_file::FILE);
        // Its tool is pinned, or the image is refused here, before
        // anything is built.
        repo.pinned(actions::TOOL, &manifest)?;
        let package = actions::package(root, &read, &manifest)?;
        Ok(Analysis {
            projects: vec![Project {
                root: root.into(),
                kind: "jib-image".into(),
                name: if root.is_empty() {
                    "image".into()
                } else {
                    root.into()
                },
                manifest,
                actions: vec![package],
                ..Default::default()
            }],
            ..Default::default()
        })
    }
}

#[cfg(test)]
mod tests {
    use frontseat_plugin::prelude::*;
    use frontseat_plugin_test::{Files, TestContext, TestHost, TestPlugin};

    fn fixture() -> Files {
        Files::from_dir(concat!(env!("CARGO_MANIFEST_DIR"), "/testdata/valid")).unwrap()
    }

    fn plugin() -> (TestPlugin<impl Plugin>, TestContext) {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development).tool("gib", "0.4.0");
        (plugin, context)
    }

    fn projects(files: Files, roots: &[&str]) -> Vec<Project> {
        let (plugin, context) = plugin();
        plugin
            .analyze(&TestHost::new(files), &context, roots)
            .answered()
            .analyses
            .into_iter()
            .flat_map(|analysis| analysis.projects)
            .collect()
    }

    /// The inputs of source patterns, in order.
    fn sources(patterns: &[&str]) -> Vec<Input> {
        patterns
            .iter()
            .map(|pattern| Input::source(*pattern))
            .collect()
    }

    fn with_build_file(content: &str) -> Files {
        fixture().with("app/jib.yaml", content)
    }

    /// A directory that holds jib.yaml is an image, built by gib into a
    /// tarball named for the directory, which is what its project ships;
    /// it reads the build file and what each layer copies, and nothing
    /// else.
    #[test]
    fn a_build_file_is_an_image_built_into_a_tarball_named_for_its_directory() {
        let found = projects(fixture(), &["app"]);
        assert_eq!(found.len(), 1);
        let project = &found[0];
        assert_eq!(
            (
                project.kind.as_str(),
                project.name.as_str(),
                project.manifest.as_str()
            ),
            ("jib-image", "app", "app/jib.yaml")
        );
        assert_eq!(
            project.actions,
            [Action::new(
                "package",
                Command::new([
                    "gib",
                    "build",
                    "--build-file",
                    "jib.yaml",
                    "--target",
                    "tar://app.tar",
                    "--name",
                    "image"
                ])
            )
            .tool("gib")
            .inputs(sources(&["jib.yaml", "static/**"]))
            .output(Output::required("app.tar"))
            .package()]
        );
    }

    fn layer(src: &str) -> String {
        format!("layers:\n  entries:\n    - name: all\n      files:\n        - src: {src}\n          dest: /app\n")
    }

    /// An image's tarball is named for its directory from the
    /// repository's root, so that two images of one release are two
    /// artifacts; one at the repository's root is named image, and so is
    /// its tarball. A layer of the repository's root, or of .frontseat,
    /// where an action's root holds what frontseat places there, is
    /// refused by name; the same layer of a directory beneath is built.
    #[test]
    fn an_image_is_written_to_a_tarball_named_for_its_directory_from_the_root() {
        let found = projects(
            Files::new().with("svc/image/jib.yaml", layer(".")),
            &["svc/image"],
        );
        assert_eq!(
            found[0].actions[0].outputs,
            [Output::required("svc-image.tar")]
        );
        assert_eq!(found[0].actions[0].inputs, sources(&["jib.yaml", "**"]));
        let found = projects(Files::new().with("jib.yaml", layer("static")), &[""]);
        assert_eq!(found[0].name, "image");
        assert_eq!(found[0].actions[0].outputs, [Output::required("image.tar")]);
        let (plugin, context) = plugin();
        for src in [".", "./", ".frontseat/home"] {
            let refused = plugin
                .analyze(
                    &TestHost::new(Files::new().with("jib.yaml", layer(src))),
                    &context,
                    &[""],
                )
                .refused("repository-root-layer-not-served");
            assert_eq!(
                (refused.code, refused.path.as_str()),
                (Code::Unimplemented, "jib.yaml"),
                "{src}"
            );
        }
    }

    /// The tarball is written where the build reads nothing: a build file
    /// that reads it, as its base or a layer, is refused by name, and one
    /// that reads a tarball of another name is built.
    #[test]
    fn a_build_file_that_reads_the_tarball_it_is_written_to_is_refused() {
        let (plugin, context) = plugin();
        let analyzed = |content: &str| {
            plugin.analyze(&TestHost::new(with_build_file(content)), &context, &["app"])
        };
        analyzed("from:\n  image: tar://base.tar\n").answered();
        analyzed("from:\n  image: tar://app.tar\n").refused("read-tarball-not-served");
        analyzed(&layer("./app.tar")).refused("read-tarball-not-served");
    }

    /// What a build file names is read beneath its directory, written
    /// plainly and as a pattern of itself alone: a tarball it starts from,
    /// a path with "." and empty parts, a name that holds what a pattern
    /// reads, and one path named twice, read once.
    #[test]
    fn what_a_build_file_names_is_read_as_the_path_it_is() {
        let found = projects(
            with_build_file(
                "from:\n  image: tar://base/base.tar\nlayers:\n  entries:\n    - name: a\n      files:\n        - src: ./static//\n          dest: /static\n        - src: static\n          dest: /again\n        - src: '[odd]*.txt'\n          dest: /odd\n",
            ),
            &["app"],
        );
        assert_eq!(
            found[0].actions[0].inputs,
            sources(&[
                "jib.yaml",
                "base/base.tar",
                "static/**",
                "\\[odd\\]\\*.txt/**"
            ])
        );
    }

    /// A directory with no build file is no image.
    #[test]
    fn a_directory_with_no_build_file_is_no_image() {
        assert!(projects(fixture(), &["app/static"]).is_empty());
    }

    /// What a build file names that no action is given is refused by
    /// name, each beside a control that is built: a base from a registry,
    /// by tag or by digest, or from a Docker daemon; a parameter; a path
    /// that is absolute or climbs out of the directory.
    #[test]
    fn what_no_action_is_given_is_refused_by_name_beside_what_is_built() {
        let (plugin, context) = plugin();
        let analyzed = |content: &str| {
            plugin.analyze(&TestHost::new(with_build_file(content)), &context, &["app"])
        };
        for control in [
            "from:\n  image: scratch\n",
            "from:\n  image: registry://scratch\n",
            "from:\n  image: tar://base.tar\n",
            "layers:\n  entries:\n    - name: a\n      files:\n        - src: static\n          dest: /a\n",
            "from:\n  image: scratch\n# $version\n",
            "layers:\n  entries:\n    - name: a\n      files:\n        - src: a..b\n          dest: /a\n",
        ] {
            analyzed(control).answered();
        }
        for (content, reason) in [
            ("from:\n  image: alpine:3.20\n", "registry-base-not-served"),
            (
                "from:\n  image: alpine@sha256:0000000000000000000000000000000000000000000000000000000000000000\n",
                "registry-base-not-served",
            ),
            ("from:\n  image: docker://alpine\n", "docker-base-not-served"),
            ("from:\n  image: scratch\n# ${version}\n", "parameters-not-served"),
            // gib reads both without a parameter given; refused alike.
            ("from:\n  image: scratch\n# ${version:-1}\n", "parameters-not-served"),
            ("from:\n  image: scratch\n# $${version}\n", "parameters-not-served"),
            ("from:\n  image: tar://../base.tar\n", "path-outside-project-not-served"),
            (
                "layers:\n  entries:\n    - name: a\n      files:\n        - src: /etc/passwd\n          dest: /a\n",
                "path-outside-project-not-served",
            ),
            (
                "layers:\n  entries:\n    - name: a\n      files:\n        - src: static/../static\n          dest: /a\n",
                "path-outside-project-not-served",
            ),
        ] {
            let refused = analyzed(content).refused(reason);
            assert_eq!(
                (refused.code, refused.path.as_str()),
                (Code::Unimplemented, "app/jib.yaml"),
                "{content}"
            );
        }
    }

    /// A repository that pins no gib is refused before anything is built.
    #[test]
    fn a_repository_that_pins_no_gib_is_refused() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        plugin
            .analyze(&TestHost::new(fixture()), &context, &["app"])
            .refused("unpinned-tool");
    }
}
