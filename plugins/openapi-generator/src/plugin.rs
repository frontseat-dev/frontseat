use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::join;

use crate::config::{self, Generation, Place};

pub(crate) struct GeneratorPlugin;

const PATTERNS: [&str; 2] = ["openapi-generator.yaml", "openapi-generator.*.yaml"];

/// What the generator leaves of Go, by the names it gives what it
/// writes: a model's `model_<name>.go`, an operation's `api_<tag>.go`,
/// the client's own four files, and the two files of its own it always
/// writes beside them, which name what it wrote and its version. Each is
/// committed and held to what the worker generated; a file beside them
/// written by hand (`extensions.go`, `client_test.go`) is no one's but
/// its author's.
const GENERATED: [&str; 8] = [
    "model_*.go",
    "api_*.go",
    "client.go",
    "configuration.go",
    "response.go",
    "utils.go",
    ".openapi-generator/FILES",
    ".openapi-generator/VERSION",
];

/// What the generator is told beside the configuration: to write the
/// package alone, of models, operations and the client's own files, and
/// no tests, documents, manifests or scripts; to name no time; and to
/// format each file it writes, with the go command's gofmt
/// (`GO_POST_PROCESS_FILE`, which `--enable-post-process-file` runs).
const GLOBAL: &str = "models=,apis=,supportingFiles=client.go:configuration.go:response.go:utils.go,apiTests=false,modelTests=false,apiDocs=false,modelDocs=false";
const ADDITIONAL: &str = "withGoMod=false,hideGenerationTimestamp=true";

/// The tools a generation runs: Java, the generator, which its pin's
/// postinstall makes a program that runs the jar with that Java, and Go
/// for its gofmt.
const TOOLS: [&str; 3] = ["java", "openapi-generator", "go"];

fn coordinate(spec: &str) -> Coordinate {
    Coordinate {
        ecosystem: "openapi".into(),
        name: spec.into(),
    }
}

fn generations(repo: &Repository, root: &str) -> Result<Vec<Generation>, Error> {
    let mut out = Vec::new();
    for path in repo.glob(root, &PATTERNS)? {
        if let Some(generation) = config::read(repo, root, &path)? {
            out.push(generation);
        }
    }
    Ok(out)
}

/// The generator's pin, which must make it a program: the release is
/// the jar alone, which has none, and the repository's mise.toml says
/// how it is run in its `postinstall` (README.md). Without it the jar is
/// run as a program, and fails far from here.
fn launched(repo: &Repository) -> Result<(), Error> {
    let said = repo.toml_table("mise.toml")?.is_some_and(|pins| {
        pins.get("tools")
            .and_then(|tools| tools.as_table()?.get("openapi-generator")?.as_table())
            .is_some_and(|pin| pin.contains_key("postinstall"))
    });
    if said {
        return Ok(());
    }
    Err(Error::invalid(
        "unlaunched-generator",
        "mise.toml",
        "the repository's pin of openapi-generator makes no program of its jar",
        "Pin it as [tools.openapi-generator] with the postinstall the openapi-generator plugin's README says.",
    ))
}

/// The action of a generation, and where what it leaves goes in the
/// source. An output outside the configuration's directory is written
/// beneath a directory of the project's own, at where it is in the
/// repository, and placed by the host, as Buf's is: told `-o
/// .gen-client/lib/gen`, the generator writes `../lib/gen` there.
fn generate(generation: &Generation) -> (Action, GeneratedSource) {
    let mut arguments: Vec<String> = ["openapi-generator", "generate", "-c", &generation.file]
        .map(String::from)
        .to_vec();
    let (left, directory, destination) = match &generation.place {
        Place::Directory(directory) => (directory.clone(), directory.clone(), String::new()),
        Place::Destination(destination) => {
            let apart = match generation.action.strip_prefix("generate/") {
                Some(name) => format!(".gen-{name}"),
                None => ".gen".into(),
            };
            let left = join(&apart, destination);
            arguments.extend(["-o".into(), left.clone()]);
            (left, String::new(), destination.clone())
        }
    };
    arguments.extend(
        [
            "--enable-post-process-file",
            "--global-property",
            GLOBAL,
            "--additional-properties",
            ADDITIONAL,
        ]
        .map(String::from),
    );
    let output = format!("{}/", left.trim_end_matches('/'));
    let action = Action::new(
        generation.action.clone(),
        Command::new(arguments).env("GO_POST_PROCESS_FILE", "gofmt -w"),
    )
    .inputs([
        Input::source(frontseat_plugin::repository::literal(&generation.file)),
        Input::dependency(coordinate(&generation.spec), "{root}"),
    ])
    .output(Output::required(output.clone()));
    let action = TOOLS.iter().fold(action, |action, tool| action.tool(*tool));
    let source = GeneratedSource {
        action: generation.action.clone(),
        output,
        directory,
        destination,
        patterns: GENERATED.map(String::from).to_vec(),
        configuration: String::new(),
    };
    (action, source)
}

impl Plugin for GeneratorPlugin {
    fn describe(&self) -> Description {
        Description {
            name: "openapi-generator".into(),
            interests: PATTERNS
                .iter()
                .map(|pattern| format!("**/{pattern}"))
                .chain(["!**/node_modules/**".to_string()])
                .collect(),
            generates_sources: true,
            ..Default::default()
        }
    }

    fn analyze(&self, repo: &Repository, root: &str) -> Result<Analysis, Error> {
        let generations = generations(repo, root)?;
        let Some(first) = generations.first() else {
            return Ok(Analysis::default());
        };
        for tool in TOOLS {
            repo.pinned(tool, &first.origin.path)?;
        }
        launched(repo)?;
        let mut project = Project {
            root: root.into(),
            kind: "openapi-generator".into(),
            name: if root.is_empty() {
                "openapi-generator".into()
            } else {
                root.into()
            },
            manifest: first.origin.path.clone(),
            always_arranged: true,
            ..Default::default()
        };
        for generation in &generations {
            let (action, source) = generate(generation);
            project.actions.push(action);
            project.generated_sources.push(source);
            if !project
                .requires
                .iter()
                .any(|r| r.coordinate == Some(coordinate(&generation.spec)))
            {
                project.requires.push(Requirement {
                    coordinate: Some(coordinate(&generation.spec)),
                    origin: Some(generation.origin.clone()),
                    ..Default::default()
                });
            }
        }
        Ok(Analysis {
            projects: vec![project],
            ..Default::default()
        })
    }

    /// Nothing is written for the generator, which reads its spec by its
    /// path; a spec the OpenAPI plugin did not hand over is refused by
    /// name, before the generator runs without it.
    fn arrange(
        &self,
        repo: &Repository,
        root: &str,
        actions: &[String],
        handed: &[Handoff],
    ) -> Result<Vec<File>, Error> {
        let generations = generations(repo, root)?;
        for name in actions {
            let Some(generation) = generations.iter().find(|g| &g.action == name) else {
                return Err(Error::invalid(
                    "invalid-manifest",
                    &join(root, PATTERNS[0]),
                    format!("{name} is no generation of this directory"),
                    "Arrange only the generations the directory's configurations declare.",
                ));
            };
            let spec = coordinate(&generation.spec);
            if !handed.iter().any(|h| h.coordinate.as_ref() == Some(&spec)) {
                return Err(Error::invalid(
                    "missing-spec",
                    &generation.origin.path,
                    "the configuration's spec was not handed over",
                    "List the openapi plugin beside openapi-generator, and keep the spec where it finds one.",
                )
                .at_line(&generation.origin.path, generation.origin.line));
            }
        }
        Ok(Vec::new())
    }
}

#[cfg(test)]
mod tests {
    use frontseat_plugin::prelude::*;
    use frontseat_plugin::AnalyzeResponse;
    use frontseat_plugin_test::{Answer, Files, TestContext, TestHost, TestPlugin};

    const PINS: &str = "[tools]\njava = \"temurin-21.0.12+8.0.LTS\"\ngo = \"1.27.3\"\n\n[tools.openapi-generator]\nversion = \"7.26.0\"\npostinstall = \"x\"\n";

    fn context(plugin: &TestPlugin<impl Plugin>) -> TestContext {
        plugin
            .context(Profile::Development)
            .tool("java", "temurin-21.0.12+8.0.LTS")
            .tool("openapi-generator", "7.26.0")
            .tool("go", "1.27.3")
    }

    fn analyzed(files: Files) -> Answer<AnalyzeResponse> {
        let plugin = TestPlugin::new(crate::served());
        plugin.analyze(
            &TestHost::new(files.with("mise.toml", PINS)),
            &context(&plugin),
            &["client"],
        )
    }

    fn config(output: &str) -> String {
        format!("generatorName: go\ninputSpec: ../orders/openapi.yaml\noutputDir: {output}\nadditionalProperties:\n  packageName: orders\n")
    }

    fn spec(name: &str) -> Coordinate {
        Coordinate {
            ecosystem: "openapi".into(),
            name: name.into(),
        }
    }

    /// A configuration is generated by the action its name gives, from
    /// the spec the OpenAPI plugin provides, required at the line that
    /// names it, into the directory it names, telling the generator to
    /// name no time and format with gofmt; what it writes, by the names
    /// it gives them, is generated source held to what it writes, and a
    /// file beside them written by hand is not; one into another
    /// directory is written apart and placed, as Buf's is.
    #[test]
    fn a_configuration_generates_go_from_the_spec_it_names() {
        let files = Files::new()
            .with("client/openapi-generator.yaml", config("gen"))
            .with("client/openapi-generator.lib.yaml", config("../lib/gen"));
        let answer = analyzed(files).answered();
        let project = &answer.analyses[0].projects[0];
        let orders = spec("orders/openapi.yaml");
        assert_eq!(
            project.requires,
            [Requirement {
                coordinate: Some(orders.clone()),
                origin: Some(Origin {
                    path: "client/openapi-generator.lib.yaml".into(),
                    line: 2
                }),
                ..Default::default()
            }]
        );
        let names: Vec<&str> = project.actions.iter().map(|a| a.name.as_str()).collect();
        assert_eq!(names, ["generate/lib", "generate"]);
        let generate = &project.actions[1];
        let command = generate.command.as_ref().unwrap();
        assert_eq!(
            command.arguments,
            [
                "openapi-generator",
                "generate",
                "-c",
                "openapi-generator.yaml",
                "--enable-post-process-file",
                "--global-property",
                "models=,apis=,supportingFiles=client.go:configuration.go:response.go:utils.go,apiTests=false,modelTests=false,apiDocs=false,modelDocs=false",
                "--additional-properties",
                "withGoMod=false,hideGenerationTimestamp=true",
            ]
        );
        assert_eq!(
            command
                .environment
                .get("GO_POST_PROCESS_FILE")
                .map(String::as_str),
            Some("gofmt -w")
        );
        assert_eq!(command.environment.len(), 1);
        assert_eq!(generate.tools, ["java", "openapi-generator", "go"]);
        assert_eq!(
            generate.inputs,
            [
                Input::source("openapi-generator.yaml"),
                Input::dependency(orders, "{root}")
            ]
        );
        assert_eq!(generate.outputs, [Output::required("gen/")]);
        assert!(generate.as_check().is_none());
        let patterns = [
            "model_*.go",
            "api_*.go",
            "client.go",
            "configuration.go",
            "response.go",
            "utils.go",
            ".openapi-generator/FILES",
            ".openapi-generator/VERSION",
        ]
        .map(String::from)
        .to_vec();
        assert_eq!(
            project.generated_sources,
            [
                GeneratedSource {
                    action: "generate/lib".into(),
                    output: ".gen-lib/lib/gen/".into(),
                    directory: String::new(),
                    destination: "lib/gen".into(),
                    patterns: patterns.clone(),
                    configuration: String::new(),
                },
                GeneratedSource {
                    action: "generate".into(),
                    output: "gen/".into(),
                    directory: "gen".into(),
                    destination: String::new(),
                    patterns: patterns.clone(),
                    configuration: String::new(),
                },
            ]
        );
        // What the generator writes is claimed, and a file written by
        // hand beside it is not: each pattern is a literal name or a
        // prefix and a suffix of one, matched at the directory's top.
        let claims = |file: &str| {
            patterns
                .iter()
                .any(|pattern| match pattern.split_once('*') {
                    Some((prefix, suffix)) => {
                        !file.contains('/') && file.starts_with(prefix) && file.ends_with(suffix)
                    }
                    None => pattern == file,
                })
        };
        for written in [
            "model_pet.go",
            "api_default.go",
            "client.go",
            ".openapi-generator/FILES",
        ] {
            assert!(claims(written), "{written}");
        }
        for by_hand in ["extensions.go", "client_test.go", "models/pet.go", "doc.go"] {
            assert!(!claims(by_hand), "{by_hand}");
        }
        let lib = project.actions[0].command.as_ref().unwrap();
        assert_eq!(lib.arguments[4..6], ["-o", ".gen-lib/lib/gen"]);
    }

    /// What a configuration says that a build cannot do is refused by
    /// name, at the line that says it, and no refusal repeats what it
    /// refused, which may hold a credential; the control is the
    /// configuration above.
    #[test]
    fn what_a_configuration_says_that_is_not_built_is_refused_by_name() {
        let with = |text: String| Files::new().with("client/openapi-generator.yaml", text);
        let spec_at = |at: &str| config("gen").replace("../orders/openapi.yaml", at);
        for (files, reason, line) in [
            (
                with(config("gen").replace("generatorName: go", "generatorName: s3cr3t")),
                "generators-not-served",
                1,
            ),
            (
                with(config("gen").replace("generatorName: go", "generatorName: go-server")),
                "generators-not-served",
                1,
            ),
            (
                with(config("gen") + "templateDir: s3cr3t\n"),
                "templates-not-served",
                6,
            ),
            (
                with(config("gen") + "files: {model.mustache: {templateType: Model, folder: nested, destinationFilename: .odd.go}}\n"),
                "templates-not-served",
                6,
            ),
            (
                with(config("gen")).with("client/gen/.openapi-generator-ignore", "model_pet.go\n"),
                "ignored-outputs-not-served",
                3,
            ),
            (
                with(config("gen") + "useDocker: true\n"),
                "invalid-manifest",
                6,
            ),
            (
                with(config("gen") + "gitHost: s3cr3t.example.com\n"),
                "invalid-manifest",
                6,
            ),
            (
                with(config("gen") + "ignoreFileOverride: s3cr3t\n"),
                "invalid-manifest",
                6,
            ),
            (
                with(spec_at("https://user:s3cr3t@example.com/openapi.yaml")),
                "remote-references-not-served",
                2,
            ),
            (
                with(spec_at("s3cr3t:openapi.yaml")),
                "remote-references-not-served",
                2,
            ),
            (
                with(spec_at("../../s3cr3t.yaml")),
                "reference-outside-repository",
                2,
            ),
            (
                with(spec_at("s3cr3t.yaml")),
                "spec-beside-configuration-not-served",
                2,
            ),
            (with(config("../../s3cr3t")), "invalid-manifest", 3),
            (with(config("'gen\\\\s3cr3t'")), "invalid-manifest", 3),
            (with(config("\"gen\\0s3cr3t\"")), "invalid-manifest", 3),
            (with(config("''")), "invalid-manifest", 3),
            (with(config(".")), "invalid-manifest", 3),
            (with(config("..")), "invalid-manifest", 3),
            (
                with("inputSpec: ../orders/openapi.yaml\noutputDir: gen\n".into()),
                "invalid-manifest",
                0,
            ),
            (
                with(config("gen").replace("inputSpec: ../orders/openapi.yaml\n", "")),
                "invalid-manifest",
                0,
            ),
            (
                with(config("gen").replace("outputDir: gen\n", "")),
                "invalid-manifest",
                0,
            ),
            (
                Files::new().with("client/openapi-generator.Client.yaml", config("gen")),
                "invalid-manifest",
                0,
            ),
        ] {
            let refused = analyzed(files).refused(reason);
            assert_eq!(refused.line, line, "{refused}");
            assert!(!refused.to_string().contains("s3cr3t"), "{refused}");
        }
        let plugin = TestPlugin::new(crate::served());
        let files = Files::new().with("client/openapi-generator.yaml", config("gen"));
        for pins in ["[tools]\n", "[tools]\nopenapi-generator = \"7.26.0\"\n"] {
            plugin
                .analyze(
                    &TestHost::new(files.clone().with("mise.toml", pins)),
                    &context(&plugin),
                    &["client"],
                )
                .refused("unlaunched-generator");
        }
        let unpinned = plugin.context(Profile::Development).tool("java", "21");
        plugin
            .analyze(
                &TestHost::new(files.with("mise.toml", PINS)),
                &unpinned,
                &["client"],
            )
            .refused("unpinned-tool");
    }

    /// A spec the OpenAPI plugin did not hand over is refused by name
    /// before the generator runs, and so is one where another spec was
    /// handed in its place; the control is the action handed it.
    #[test]
    fn a_spec_that_was_not_handed_over_is_refused_by_name() {
        let plugin = TestPlugin::new(crate::served());
        let host = TestHost::new(Files::new().with("client/openapi-generator.yaml", config("gen")));
        let handed = |name: &str| {
            [Handoff {
                coordinate: Some(spec(name)),
                into: "../orders".into(),
            }]
        };
        let cases = [
            (handed("orders/openapi.yaml").to_vec(), true),
            (Vec::new(), false),
            (handed("pets/openapi.yaml").to_vec(), false),
        ];
        for (given, served) in cases {
            let answer = plugin.arrange(&host, &context(&plugin), "client", &["generate"], &given);
            if served {
                assert!(answer.answered().files.is_empty());
                continue;
            }
            let refused = answer.refused("missing-spec");
            assert_eq!(
                (refused.path.as_str(), refused.line),
                ("client/openapi-generator.yaml", 2)
            );
        }
    }
}
