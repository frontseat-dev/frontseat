use frontseat_plugin::prelude::*;
use frontseat_plugin::AnalyzeResponse;
use frontseat_plugin_test::{Answer, Files, TestContext, TestHost, TestPlugin};

const BUSYBOX: &str = "docker.io/library/busybox@sha256:a7dbc319b1438115a207e11930dc4bb3e643dcb3ec0bdd694bb36cd8fad289ec";

fn fixture() -> Files {
    Files::from_dir(concat!(env!("CARGO_MANIFEST_DIR"), "/testdata/valid")).unwrap()
}

fn plugin() -> (TestPlugin<impl Plugin>, TestContext) {
    let plugin = TestPlugin::new(crate::served());
    let context = plugin
        .context(Profile::Development)
        .tool("gib", "0.5.0")
        .tool("crane", "0.22.1")
        .root("/slot/build/action/root");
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

/// What the plugin answers of the image `app`, of the fixture with this
/// build file.
fn analyzed(content: &str) -> Answer<AnalyzeResponse> {
    let (plugin, context) = plugin();
    plugin.analyze(&TestHost::new(with_build_file(content)), &context, &["app"])
}

/// The line each requirement of the image `app` is said at, of the
/// fixture with this build file.
fn required_at(content: &str) -> Vec<i32> {
    projects(with_build_file(content), &["app"])[0]
        .requires
        .iter()
        .map(|required| required.origin.as_ref().unwrap().line)
        .collect()
}

fn with_build_file(content: &str) -> Files {
    fixture().with("app/jib.yaml", content)
}

fn layer(src: &str) -> String {
    format!("layers:\n  entries:\n    - name: all\n      files:\n        - src: {src}\n          dest: /app\n")
}

fn file(path: &str) -> Coordinate {
    Coordinate {
        ecosystem: "file".into(),
        name: path.into(),
    }
}

/// A directory that holds jib.yaml is an image, built by gib into a
/// tarball named for the directory, which is what its project ships, and
/// which another image may read by its path; it reads the build file and
/// what each layer copies, and nothing else.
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
    assert_eq!(
        project.provides,
        [Provision {
            coordinate: Some(file("app/app.tar")),
            sources: String::new(),
            artifacts: vec![OutputRef {
                action: "package".into(),
                output: "app.tar".into()
            }],
            ..Default::default()
        }]
    );
    assert!(project.requires.is_empty());
}

/// An image's tarball is named for its directory from the repository's
/// root, so that two images of one release are two artifacts; one at the
/// repository's root is named image, and so is its tarball. A layer of
/// the repository's root, or of .frontseat, where an action's root holds
/// what frontseat places there, is refused by name; the same layer of a
/// directory beneath is built.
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
    assert_eq!(
        found[0].actions[0].inputs,
        sources(&["jib.yaml", "**", "!svc-image.tar"])
    );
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
    analyzed("from:\n  image: tar://base.tar\n").answered();
    analyzed("from:\n  image: tar://app.tar\n").refused("read-tarball-not-served");
    analyzed(&layer("./app.tar")).refused("read-tarball-not-served");
}

/// What a build file names is read beneath its directory, written plainly
/// and as a pattern of itself alone: a tarball it starts from, a path
/// with "." and empty parts, a name that holds what a pattern reads, and
/// one path named twice, read once.
#[test]
fn what_a_build_file_names_is_read_as_the_path_it_is() {
    let found = projects(
        with_build_file(
            "from:\n  image: tar://base/base.tar\nlayers:\n  entries:\n    - name: a\n      files:\n        - src: ./static//\n          dest: /static\n        - src: static\n          dest: /again\n        - src: '[odd]*.txt'\n          dest: /odd\n",
        ).with("app/base/base.tar", "base").with("app/[odd]*.txt", "contents"),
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

/// A path written through "..", back into the image's directory, is read
/// as the path of the directory it is, from the checkout.
#[test]
fn a_path_back_into_the_directory_is_read_from_the_checkout() {
    let found = projects(with_build_file(&layer("../app/static")), &["app"]);
    assert_eq!(
        found[0].actions[0].inputs,
        sources(&["jib.yaml", "static/**"])
    );
    assert!(found[0].requires.is_empty());
}

/// A build file is read as gib reads it, its parameters filled first with
/// none given: a default is the path read, and an escape is the text it
/// escapes, a name of the directory like any other.
#[test]
fn a_build_file_is_read_with_its_parameters_filled() {
    let found = projects(
        with_build_file(&format!(
            "{}        - src: $${{odd}}\n          dest: /odd\n",
            layer("${dir:-static}")
        ))
        .with("app/${odd}", "contents"),
        &["app"],
    );
    assert_eq!(
        found[0].actions[0].inputs,
        sources(&["jib.yaml", "static/**", "$\\{odd\\}/**"])
    );
}

/// A directory with no build file is no image.
#[test]
fn a_directory_with_no_build_file_is_no_image() {
    assert!(projects(fixture(), &["app/static"]).is_empty());
}

/// A base of a registry, named by its digest, is pulled by crane in a
/// fetch, for the platform gib builds for, the first the build file names
/// or Jib's linux/amd64, into the fetch's home; the build reads that
/// tarball in its place, through its home, and reaches
/// nothing. A repository that pins no crane is refused before anything
/// runs.
#[test]
fn a_base_of_a_registry_is_pulled_by_its_digest_and_built_from_offline() {
    let arm = format!(
        "from:\n  image: registry://{BUSYBOX}\n  platforms:\n    - os: linux\n      architecture: arm64\n"
    );
    for (from, platform) in [
        (format!("from:\n  image: {BUSYBOX}\n"), "linux/amd64"),
        (arm, "linux/arm64"),
    ] {
        let found = projects(with_build_file(&from), &["app"]);
        let fetch = Action::new(
            "fetch/base",
            Command::new([
                "crane",
                "pull",
                "--platform",
                platform,
                "--",
                BUSYBOX,
                "../.frontseat/home/gib-base.tar",
            ]),
        )
        .tool("crane")
        .output(Output::required("~/gib-base.tar"))
        .fetch();
        assert_eq!(found[0].actions[0], fetch);
        let package = &found[0].actions[1];
        let arguments = &package.command.as_ref().unwrap().arguments;
        assert_eq!(
            arguments[arguments.len() - 2..],
            ["--from", "tar://../.frontseat/home/gib-base.tar"]
        );
        assert_eq!(
            package.inputs,
            [Input::source("jib.yaml"), Input::output("fetch/base")]
        );
    }
    let plugin = TestPlugin::new(crate::served());
    let context = plugin.context(Profile::Development).tool("gib", "0.5.0");
    plugin
        .analyze(
            &TestHost::new(with_build_file(&format!("from:\n  image: {BUSYBOX}\n"))),
            &context,
            &["app"],
        )
        .refused("unpinned-tool");
}

/// A gib that pulls a base itself (`gib pull`, 0.7.0 on) pulls it in the
/// fetch in crane's place, by the same command, into the same tarball, and
/// through the mirrors the worker's registries.conf names: the repository
/// need pin no crane, nor one that reads a digest of sha384 or sha512. The
/// controls: an older gib pulls with crane, is refused without one, and
/// is refused a digest of sha384 with an older crane.
#[test]
fn a_gib_that_pulls_pulls_the_base_in_cranes_place() {
    let sha384 = format!("foo/bar@sha384:{}", "ab".repeat(48));
    let run = |gib: &str, crane: Option<&str>, base: &str| {
        let plugin = TestPlugin::new(crate::served());
        let mut context = plugin.context(Profile::Development).tool("gib", gib);
        if let Some(crane) = crane {
            context = context.tool("crane", crane);
        }
        plugin.analyze(
            &TestHost::new(with_build_file(&format!("from:\n  image: {base}\n"))),
            &context,
            &["app"],
        )
    };
    let fetch = |tool: &str| {
        Action::new(
            "fetch/base",
            Command::new([
                tool,
                "pull",
                "--platform",
                "linux/amd64",
                "--",
                BUSYBOX,
                "../.frontseat/home/gib-base.tar",
            ]),
        )
        .tool(tool)
        .output(Output::required("~/gib-base.tar"))
        .fetch()
    };
    for crane in [None, Some("0.22.1")] {
        let pulled = run("0.7.0", crane, BUSYBOX).projects();
        assert_eq!(pulled[0].actions[0], fetch("gib"), "{crane:?}");
        assert_eq!(
            pulled[0].actions[1].inputs,
            [Input::source("jib.yaml"), Input::output("fetch/base")]
        );
    }
    run("0.7.0", None, &sha384).answered();
    run("0.7.0", Some("0.20.7"), &sha384).answered();

    let older = run("0.6.1", Some("0.22.1"), BUSYBOX).projects();
    assert_eq!(older[0].actions[0], fetch("crane"));
    run("0.6.1", None, BUSYBOX).refused("unpinned-tool");
    run("0.6.1", Some("0.20.7"), &sha384).refused("old-crane");
    run("0.7.0-rc.1", None, BUSYBOX).refused("unpinned-tool");
}

/// A path beside the image's directory that the checkout does not hold is
/// what another project's action leaves there: the image requires it by
/// its path, at the line it is written on, and is handed it where it is.
/// One the checkout holds is selected by its repository path, and is required of no project; the control, an image
/// that reads nothing beside, is given no more than its directory.
#[test]
fn what_another_action_leaves_beside_the_image_is_required_by_its_path() {
    let content = "from:\n  image: tar://../base/base.tar\nlayers:\n  entries:\n    - name: a\n      files:\n        - src: ../program/greeter\n          dest: /greeter\n";
    let found = projects(with_build_file(content), &["app"]);
    let required = |path: &str, line: i32| Requirement {
        coordinate: Some(file(path)),
        origin: Some(Origin {
            path: "app/jib.yaml".into(),
            line,
        }),
        version: String::new(),
        outside: false,
    };
    assert_eq!(
        found[0].requires,
        [required("base/base.tar", 2), required("program/greeter", 7)]
    );
    assert_eq!(
        found[0].actions[0].inputs,
        [
            Input::source("jib.yaml"),
            Input::dependency(file("base/base.tar"), "{root}"),
            Input::dependency(file("program/greeter"), "{root}")
        ]
    );
    let checkout = with_build_file(content)
        .with("program/greeter", "#!/bin/sh\n")
        .with("program/unrelated", "ignored");
    let held = projects(checkout.clone(), &["app"]);
    assert_eq!(
        checkout.selected(&held[0], &held[0].actions[0]),
        ["app/jib.yaml", "program/greeter"]
    );
    assert_eq!(held[0].requires, [required("base/base.tar", 2)]);
    assert_eq!(
        held[0].actions[0].inputs,
        [
            Input::source("jib.yaml"),
            Input::dependency(file("base/base.tar"), "{root}"),
            // The path beside the directory it reads of the repository
            // is said, so that a copy where an action leaves what it
            // makes is refused.
            Input::repository_sources(["program/greeter", "program/greeter/**"])
        ]
    );
    let within = projects(
        with_build_file("from:\n  image: scratch\nlayers:\n  entries:\n    - name: a\n      files:\n        - src: static\n          dest: /static\n")
            .with("app/static/a.txt", "a"),
        &["app"],
    );
    assert!(!within[0].actions[0].inputs.iter().any(|input| matches!(
        input.kind,
        Some(frontseat_plugin::wire::input::Kind::Repository(_))
    )));
}

/// What a build file names that no action is given is refused by name,
/// each beside a control that is built: a base from a registry by a tag,
/// or from a Docker daemon; a parameter; a path that is absolute, climbs
/// after it descends or leaves the repository.
#[test]
fn what_no_action_is_given_is_refused_by_name_beside_what_is_built() {
    for control in [
        "from:\n  image: scratch\n".to_string(),
        "from:\n  image: registry://scratch\n".into(),
        "from:\n  image: tar://base.tar\n".into(),
        format!("from:\n  image: {BUSYBOX}\n"),
        layer("static"),
        layer("a..b"),
        "from:\n  image: scratch\n  platforms:\n    - os: linux\n      architecture: arm64\n"
            .into(),
        "from:\n  image: scratch\n# $version\n".into(),
        "from:\n  image: scratch\n# ${version:-1}\n".into(),
        "from:\n  image: scratch\n# $${version}\n".into(),
        // A default ends at the first "}": gib fills this with no
        // parameter given, and no default can name its own parameter.
        "from:\n  image: scratch\n# ${version:-${version}}\n".into(),
    ] {
        analyzed(&control).answered();
    }
    let unserved = Code::Unimplemented;
    for (content, reason, code) in [
        (
            "from:\n  image: busybox:1.37\n".to_string(),
            "unpinned-base",
            Code::FailedPrecondition,
        ),
        (
            "from:\n  image: busybox@sha256:abc\n".into(),
            "invalid-base",
            Code::FailedPrecondition,
        ),
        (
            "from:\n  image: docker://alpine\n".into(),
            "docker-base-not-served",
            unserved,
        ),
        // gib cannot fill a parameter of no default, a build giving it
        // none, and fails as this says.
        (
            "from:\n  image: scratch\n# ${version}\n".into(),
            "unfilled-parameter",
            Code::FailedPrecondition,
        ),

        (
            "from:\n  image: tar://../../base.tar\n".into(),
            "path-outside-repository-not-served",
            unserved,
        ),
        (
            layer("/opt/outside"),
            "path-outside-repository-not-served",
            unserved,
        ),
        (
            layer("static/../static"),
            "path-outside-repository-not-served",
            unserved,
        ),
        // gib writes no tarball of an image for several platforms.
        (
            "from:\n  image: scratch\n  platforms:\n    - os: linux\n      architecture: amd64\n    - os: linux\n      architecture: arm64\n".into(),
            "platforms-not-served",
            unserved,
        ),
    ] {
        let refused = analyzed(&content).refused(reason);
        assert_eq!(
            (refused.code, refused.path.as_str()),
            (code, "app/jib.yaml"),
            "{content}"
        );
    }
}

/// A parameter gib cannot fill is refused without a word of the file:
/// neither its name nor the text around it, which may hold anything.
#[test]
fn an_unfilled_parameter_is_refused_without_the_files_words() {
    let (plugin, context) = plugin();
    let refused = plugin
        .analyze(
            &TestHost::new(with_build_file("from:\n  image: scratch\n# ${t0ken}\n")),
            &context,
            &["app"],
        )
        .refused("unfilled-parameter");
    assert!(!refused.message.contains("t0ken"), "{}", refused.message);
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

/// What a build file names is said at the line of the file it is written
/// on: not the first line that holds the same text, as a comment does,
/// and, where filling a parameter took a line out, the file's line and
/// not the filled text's; so is a YAML error after such a parameter.
#[test]
fn what_a_build_file_names_is_said_at_the_line_of_the_file_it_is_on() {
    let base = "from:\n  image: tar://../base/base.tar\n";
    // The control: the path on the second line, said there.
    assert_eq!(required_at(base), [2]);
    assert_eq!(required_at(&format!("# ../base/base.tar\n{base}")), [3]);
    // A parameter whose name holds a line break fills two lines as one.
    let joined = "# ${a\nb:-}\n";
    assert_eq!(required_at(&format!("{joined}{base}")), [4]);
    let (plugin, context) = plugin();
    let twice = "from:\n  image: scratch\nfrom:\n  image: scratch\n";
    for (content, line) in [(twice.to_string(), 3), (format!("{joined}{twice}"), 5)] {
        let refused = plugin
            .analyze(
                &TestHost::new(with_build_file(&content)),
                &context,
                &["app"],
            )
            .refused("invalid-yaml");
        assert_eq!(refused.line, line, "{content}");
    }
}

/// A refusal of what a build file names says which of its fields, and the
/// line it is written on, and never what is written there, which may hold
/// anything; beside each, a control that is built.
#[test]
fn a_refusal_names_the_field_and_line_and_not_what_is_written_there() {
    let (plugin, context) = plugin();
    let host = |content: &str| {
        TestHost::new(with_build_file(content).with("t0ken/greeter", "#!/bin/sh\n"))
    };
    let analyzed = |content: &str| plugin.analyze(&host(content), &context, &["app"]);
    analyzed(&layer("../t0ken-left/greeter")).answered();
    for (content, reason, field, line) in [
        (
            "from:\n  image: docker://t0ken\n".to_string(),
            "docker-base-not-served",
            "from.image",
            2,
        ),
        (
            "\nfrom:\n  image: busybox:t0ken\n".into(),
            "unpinned-base",
            "from.image",
            3,
        ),
        (
            "from:\n  image: tar:///t0ken.tar\n".into(),
            "path-outside-repository-not-served",
            "from.image",
            2,
        ),
        (
            layer("/t0ken"),
            "path-outside-repository-not-served",
            "src",
            5,
        ),
        (
            layer("../.frontseat/t0ken"),
            "repository-root-layer-not-served",
            "src",
            5,
        ),
    ] {
        let refused = analyzed(&content).refused(reason);
        assert!(!refused.message.contains("t0ken"), "{}", refused.message);
        assert!(refused.message.contains(field), "{}", refused.message);
        assert_eq!(
            (refused.path.as_str(), refused.line),
            ("app/jib.yaml", line),
            "{content}"
        );
    }
    let refused = analyzed(&format!("\n{}", layer("./app.tar"))).refused("read-tarball-not-served");
    assert!(!refused.message.contains("app.tar"), "{}", refused.message);
    assert!(refused.message.contains("src"), "{}", refused.message);
    assert_eq!(refused.line, 6);
}

/// What reaches crane's command line is of a known form: a platform's
/// os and architecture, each a word of lowercase letters and digits, and
/// a base's name as an image's name is written, each refused by name
/// otherwise, and without what was written; beside them, controls of
/// every form a registry's name takes.
#[test]
fn a_platform_and_a_base_reach_crane_only_in_a_known_form() {
    let digest = "@sha256:a7dbc319b1438115a207e11930dc4bb3e643dcb3ec0bdd694bb36cd8fad289ec";
    let image = |name: &str| format!("from:\n  image: {name}{digest}\n");
    let platform = |os: &str, architecture: &str| {
        format!(
            "{}  platforms:\n    - os: {os}\n      architecture: {architecture}\n",
            image("busybox")
        )
    };
    for control in [
        image("busybox"),
        image("busybox:1.37"),
        image("library/busy_box.a__b-c--d"),
        image("ghcr.io/owner/image"),
        image("localhost/image"),
        image("localhost:5000/a/b:v1.0-rc_1"),
        image("Registry.Example.com:443/a/b"),
        format!("from:\n  image: \"[::1]:5000/a{digest}\"\n"),
        image("registry://ghcr.io/owner/image"),
        platform("linux", "arm64"),
        platform("linux", "s390x"),
        platform("windows", "'386'"),
    ] {
        analyzed(&control).answered();
    }
    for (content, reason, line) in [
        (platform("Linux", "amd64"), "invalid-platform", 4),
        (platform("linux", "arm64/v8"), "invalid-platform", 5),
        (platform("linux", "--t0ken"), "invalid-platform", 5),
        (platform("linux", "''"), "invalid-platform", 5),
        (
            format!("{}  platforms:\n    - os: linux\n", image("busybox")),
            "invalid-platform",
            4,
        ),
        (image("Busybox"), "invalid-base", 2),
        (image("--t0ken"), "invalid-base", 2),
        (image("a//b"), "invalid-base", 2),
        (image("a/b_"), "invalid-base", 2),
        (image("a/b___c"), "invalid-base", 2),
        (image("busybox:"), "invalid-base", 2),
        (image("busybox:-t0ken"), "invalid-base", 2),
        (image("ghcr.io/"), "invalid-base", 2),
        (image("-ghcr.io/a"), "invalid-base", 2),
        (image("ghcr.io:t0ken/a"), "invalid-base", 2),
    ] {
        let refused = analyzed(&content).refused(reason);
        assert!(!refused.message.contains("t0ken"), "{}", refused.message);
        assert_eq!(
            (refused.code, refused.path.as_str(), refused.line),
            (Code::FailedPrecondition, "app/jib.yaml", line),
            "{content}"
        );
    }
}

/// A layer of the image's whole directory reads what the checkout holds
/// there and not the tarball the image is written to, which a build left
/// in the checkout may hold: the control, a file beside it, is read.
#[test]
fn a_layer_of_the_whole_directory_does_not_read_the_images_own_tarball() {
    let files = with_build_file(&layer("."))
        .with("app/app.tar", "left by a build")
        .with("app/static/index.html", "<p>");
    let found = projects(files.clone(), &["app"]);
    let patterns: Vec<String> = found[0].actions[0]
        .inputs
        .iter()
        .filter_map(|input| match &input.kind {
            Some(frontseat_plugin::wire::input::Kind::Source(pattern)) => Some(pattern.clone()),
            _ => None,
        })
        .collect();
    let patterns: Vec<&str> = patterns.iter().map(String::as_str).collect();
    let (_, context) = plugin();
    let host = TestHost::new(files);
    let read = context.repository(&host).glob("app", &patterns).unwrap();
    assert!(
        read.contains(&"app/static/index.html".to_string()),
        "{read:?}"
    );
    assert!(read.contains(&"app/jib.yaml".to_string()), "{read:?}");
    assert!(!read.contains(&"app/app.tar".to_string()), "{read:?}");
}

/// The checkout lists no hidden directory, so an action is given none: a
/// layer or a base beneath one, or that names one, is refused by name,
/// where gib would read it in the checkout; a hidden file the checkout
/// lists is read, and so is a directory of none.
#[test]
fn a_path_beneath_a_hidden_directory_is_refused_by_name() {
    let (plugin, context) = plugin();
    let files = with_build_file("")
        .with("app/.env", "A=1\n")
        .with("app/static/.well-known/x", "x");
    let analyzed = |content: &str| {
        plugin.analyze(
            &TestHost::new(files.clone().with("app/jib.yaml", content)),
            &context,
            &["app"],
        )
    };
    analyzed(&layer("static")).answered();
    analyzed(&layer(".env")).answered();
    analyzed(&layer("./static/../.env")).refused("path-outside-repository-not-served");
    for (content, line) in [
        (layer("static/.well-known"), 5),
        (layer("static/.well-known/x"), 5),
        (layer(".config"), 5),
        (layer(".t0ken/x"), 5),
        ("from:\n  image: tar://.cache/base.tar\n".to_string(), 2),
    ] {
        let refused = analyzed(&content).refused("hidden-path-not-served");
        assert!(!refused.message.contains("t0ken"), "{}", refused.message);
        assert_eq!(
            (refused.code, refused.path.as_str(), refused.line),
            (Code::Unimplemented, "app/jib.yaml", line),
            "{content}"
        );
    }
}

/// A base that is the image's own directory, or a directory the checkout
/// holds in it, is no tarball, and is refused by name at its line however
/// it is written; a tarball in the directory, and one beside a directory
/// of the checkout, are the controls.
#[test]
fn a_base_of_the_images_own_directory_is_refused_by_name() {
    analyzed("\nfrom:\n  image: tar://base.tar\n").answered();
    analyzed("\nfrom:\n  image: tar://static.tar\n").answered();
    for written in [
        "tar://",
        "tar://.",
        "tar://../app",
        "tar://./",
        "tar://static",
        "tar://static/",
        "tar://../app/static",
    ] {
        let refused =
            analyzed(&format!("\nfrom:\n  image: '{written}'\n")).refused("directory-base");
        assert_eq!(
            (refused.code, refused.path.as_str(), refused.line),
            (Code::FailedPrecondition, "app/jib.yaml", 3),
            "{written}"
        );
    }
}

/// A line of a default that spans lines is the file's own line, line for
/// line, as is what follows it on the line the default ends on; a
/// default on one line, and a line after one that spans lines, are the
/// controls.
#[test]
fn a_default_that_spans_lines_is_said_at_the_files_lines() {
    let base = "image: tar://../base/base.tar";
    assert_eq!(
        required_at(&format!("a: ${{x:-1}}\nfrom:\n  {base}\n")),
        [3]
    );
    assert_eq!(
        required_at(&format!("a: ${{x:-1\n  2}}\nfrom:\n  {base}\n")),
        [4]
    );
    assert_eq!(
        required_at(&format!("a: ${{x:-1\nfrom:\n  {base}}}\n")),
        [3]
    );
    assert_eq!(
        required_at(&format!("a: ${{x:-1}}\n${{y:-\n\n}}from: {{{base}}}\n")),
        [4]
    );
}

/// A build file that is not YAML gib reads is said in the plugin's words
/// at the file's line, never in the YAML reader's, which repeat what is
/// written and say a line of the filled text; a parameter gib cannot
/// fill and several platforms are said at their lines too.
#[test]
fn what_is_wrong_with_a_build_file_is_said_at_its_line_without_its_words() {
    analyzed("from:\n  image: scratch\n").answered();
    for (content, reason, line) in [
        ("from:\n  image: scratch\ns3cr3t: 1\ns3cr3t: 2\n", "invalid-yaml", 4),
        ("# ${a\nb:-}\nfrom: [s3cr3t\n", "invalid-yaml", 3),
        ("from:\n  image: scratch\n\n# ${s3cr3t}\n", "unfilled-parameter", 4),
        (
            "from:\n  image: scratch\n  platforms:\n    - os: linux\n      architecture: amd64\n    - os: s3cr3t\n      architecture: arm64\n",
            "platforms-not-served",
            4,
        ),
    ] {
        let refused = analyzed(content).refused(reason);
        assert!(!refused.message.contains("s3cr3t"), "{}", refused.message);
        assert!(!refused.message.contains("line"), "{}", refused.message);
        assert_eq!(
            (refused.path.as_str(), refused.line),
            ("app/jib.yaml", line),
            "{content}"
        );
    }
}

/// A hidden path beside the image's directory is refused as one within
/// it is: the checkout lists none, and nothing provides one.
#[test]
fn a_hidden_path_beside_the_images_directory_is_refused_by_name() {
    analyzed("from:\n  image: tar://../base/base.tar\n").answered();
    for content in [
        "from:\n  image: tar://../.cache/base.tar\n".to_string(),
        "from:\n  image: tar://../base/.base.tar\n".into(),
        layer("../.out/x"),
    ] {
        analyzed(&content).refused("hidden-path-not-served");
    }
}

/// crane reads a name whose first part has no dot or colon, and is not
/// localhost, as a path, which is lowercase, and one that begins "[" as
/// a path too, unless it holds a colon; it reads a digest of sha256,
/// sha384 or sha512, as go-digest does, and a digest of another, or of
/// too few digits, is refused as what it is.
#[test]
fn a_base_is_read_as_crane_reads_its_name_and_digest() {
    let sha256 = "@sha256:a7dbc319b1438115a207e11930dc4bb3e643dcb3ec0bdd694bb36cd8fad289ec";
    let sha384 = format!("@sha384:{}", "ab".repeat(48));
    let sha512 = format!("@sha512:{}", "ab".repeat(64));
    let image = |name: &str, digest: &str| format!("from:\n  image: {name}{digest}\n");
    analyzed(&image("Registry.Example.com/bar", sha256)).answered();
    analyzed(&image("foo/bar", &sha384)).answered();
    analyzed(&image("foo/bar", &sha512)).answered();
    analyzed(&format!("from:\n  image: \"[::1]:5000/foo{sha256}\"\n")).answered();
    analyzed(&image("Foo/bar", sha256)).refused("invalid-base");
    analyzed(&image("FOO", sha256)).refused("invalid-base");
    analyzed(&format!("from:\n  image: \"[ab]/foo{sha256}\"\n")).refused("invalid-base");
    for digest in [
        format!("@sha1:{}", "ab".repeat(20)),
        format!("@md5:{}", "ab".repeat(16)),
        "@sha256:abc".to_string(),
        format!("@sha384:{}", "ab".repeat(32)),
    ] {
        let refused = analyzed(&image("foo/bar", &digest)).refused("invalid-base");
        assert!(!refused.message.contains("tag"), "{}", refused.message);
    }
    analyzed(&image("foo/bar:1", "")).refused("unpinned-base");
}

/// crane reads a digest of sha384 or sha512 from 0.22.1 on, and sha256
/// in every version: a base of another digest than sha256 is refused by
/// name where the repository pins an older crane, saying the version it
/// needs; sha256 with an older crane, and sha384 with 0.22.1, are the
/// controls.
#[test]
fn a_digest_crane_reads_only_from_a_version_on_is_refused_with_an_older_crane() {
    let with_crane = |version: &str, digest: &str| {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin
            .context(Profile::Development)
            .tool("gib", "0.5.0")
            .tool("crane", version);
        plugin.analyze(
            &TestHost::new(with_build_file(&format!(
                "\nfrom:\n  image: foo/bar{digest}\n"
            ))),
            &context,
            &["app"],
        )
    };
    let sha256 = format!("@sha256:{}", "ab".repeat(32));
    let sha384 = format!("@sha384:{}", "ab".repeat(48));
    let sha512 = format!("@sha512:{}", "ab".repeat(64));
    with_crane("0.20.7", &sha256).answered();
    with_crane("0.22.1", &sha384).answered();
    with_crane("0.23.0", &sha512).answered();
    for (version, digest) in [
        ("0.22.0", &sha384),
        ("0.20.7", &sha512),
        ("0.9.10", &sha512),
    ] {
        let refused = with_crane(version, digest).refused("old-crane");
        assert!(refused.help.contains("0.22.1"), "{}", refused.help);
        assert!(!refused.message.contains(version), "{}", refused.message);
        assert_eq!(
            (refused.code, refused.path.as_str(), refused.line),
            (Code::FailedPrecondition, "app/jib.yaml", 3),
            "{version}"
        );
    }
}

fn publish_arguments(actions: &[Action]) -> &[String] {
    let publish = actions.iter().find(|a| a.as_publish().is_some()).unwrap();
    &publish.command.as_ref().unwrap().arguments
}

#[test]
fn an_image_publishes_its_own_packaged_tarball() {
    let (plugin, context) = plugin();
    let context = context.option("repository", "ghcr.io/example/app");
    let answer = plugin
        .analyze(&TestHost::new(fixture()), &context, &["app"])
        .answered();
    let actions = &answer.analyses[0].projects[0].actions;
    assert_eq!(
        publish_arguments(actions),
        [
            "gib",
            "push",
            "./app.tar",
            "ghcr.io/example/app:{frontseat.version}"
        ]
    );
}

#[test]
fn a_release_builds_each_platform_input_and_publishes_one_index() {
    let (plugin, context) = plugin();
    let context = context
        .option("repository", "ghcr.io/example/app")
        .platform("linux/amd64")
        .platform("linux/arm64");
    let build_file = format!("from:\n  image: {BUSYBOX}\n{}", layer("bin/${arch}/app"));
    let files = with_build_file(&build_file)
        .with("app/bin/amd64/app", "amd")
        .with("app/bin/arm64/app", "arm");
    let answer = plugin
        .analyze(&TestHost::new(files), &context, &["app"])
        .answered();
    let actions = &answer.analyses[0].projects[0].actions;
    for arch in ["amd64", "arm64"] {
        let fetch = actions
            .iter()
            .find(|a| a.name == format!("fetch/base/linux-{arch}"))
            .unwrap();
        assert!(fetch
            .command
            .as_ref()
            .unwrap()
            .arguments
            .contains(&format!("linux/{arch}")));
        let package = actions
            .iter()
            .find(|a| a.name == format!("package/linux-{arch}"))
            .unwrap();
        assert!(package
            .inputs
            .contains(&Input::source(format!("bin/{arch}/app/**"))));
        assert_eq!(package.outputs[0].path, format!("app-linux-{arch}.tar"));
    }
    assert_eq!(
        publish_arguments(actions),
        [
            "gib",
            "push",
            "./app-linux-amd64.tar",
            "./app-linux-arm64.tar",
            "ghcr.io/example/app:{frontseat.version}"
        ]
    );
}

#[test]
fn a_registry_publish_requires_a_gib_version_that_can_push() {
    let (plugin, _) = plugin();
    let run = |pin: &str, destination: &str| {
        let context = plugin
            .context(Profile::Development)
            .tool("gib", pin)
            .tool("crane", "0.22.1")
            .option("repository", destination);
        plugin.analyze(&TestHost::new(fixture()), &context, &["app"])
    };
    run("0.1.2", "ghcr.io/example/app").refused("unsupported-publish-version");
    run("0.1.2", "").answered();
    run("0.1.3", "ghcr.io/example/app").answered();
}

#[test]
fn an_image_requires_a_missing_layer_by_its_file_coordinate_within_the_project() {
    let written = with_build_file(&layer("_package/greeter"));
    let built = projects(written.clone(), &["app"]);
    let coordinate = file("app/_package/greeter");
    assert!(built[0].actions[0]
        .inputs
        .contains(&Input::dependency(coordinate.clone(), "{root}")));
    let held = projects(written.with("app/_package/greeter", "held"), &["app"]);
    assert!(!held[0].actions[0]
        .inputs
        .contains(&Input::dependency(coordinate, "{root}")));
}

/// A copy that says `extract` or `preserve`, which gib reads from 0.6.0
/// on and Jib not at all, is refused where the repository pins an older
/// gib, at the line that says it, whatever its value, false and null
/// too, since an older gib refuses the key itself. The controls: the same
/// build file with 0.6.0, and one that says neither with the older gib.
#[test]
fn a_copy_beyond_jib_requires_a_gib_that_reads_it() {
    let (plugin, _) = plugin();
    let run = |pin: &str, content: &str| {
        let context = plugin
            .context(Profile::Development)
            .tool("gib", pin)
            .tool("crane", "0.22.1");
        plugin.analyze(
            &TestHost::new(with_build_file(content).with("app/bundle.tar.gz", "held")),
            &context,
            &["app"],
        )
    };
    for key in ["extract", "preserve"] {
        let content = format!(
            "apiVersion: jib/v1alpha1\nkind: BuildFile\nlayers:\n  entries:\n    - name: all\n      files:\n        - src: bundle.tar.gz\n          dest: /app\n          {key}: true\n"
        );
        for value in ["true", "false", "null", "~"] {
            let written = content.replace("true", value);
            let refused = run("0.5.0", &written).refused("unsupported-copy-version");
            assert_eq!(refused.line, 9, "{key}: {value}");
            run("0.6.0", &written).answered();
        }
        let neither = content.replace(&format!("\n          {key}: true"), "");
        run("0.5.0", &neither).answered();
    }
}

/// What a copy unpacks, a tarball another action leaves, is required by
/// its file coordinate as anything a layer copies is; the control: a
/// tarball the checkout holds is read of it.
#[test]
fn an_archive_copy_requires_what_another_action_leaves() {
    let content = "apiVersion: jib/v1alpha1\nkind: BuildFile\nlayers:\n  entries:\n    - name: all\n      files:\n        - src: dist/bundle.tar.gz\n          dest: /app\n          extract: true\n";
    let (plugin, _) = plugin();
    let context = plugin
        .context(Profile::Development)
        .tool("gib", "0.6.0")
        .tool("crane", "0.22.1");
    let built = |files: Files| -> Project {
        plugin
            .analyze(&TestHost::new(files), &context, &["app"])
            .projects()
            .into_iter()
            .next()
            .expect("a project")
    };
    let coordinate = file("app/dist/bundle.tar.gz");
    let left = built(with_build_file(content));
    assert!(left.actions[0]
        .inputs
        .contains(&Input::dependency(coordinate.clone(), "{root}")));
    let held = built(with_build_file(content).with("app/dist/bundle.tar.gz", "held"));
    assert!(!held.actions[0]
        .inputs
        .contains(&Input::dependency(coordinate, "{root}")));
}
