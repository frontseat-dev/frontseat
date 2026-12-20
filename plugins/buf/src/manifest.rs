use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{beneath, join, resolve};
use serde::de::IgnoredAny;
use serde::Deserialize;
use std::collections::BTreeMap;
use std::path::{Component, Path};

#[derive(Deserialize)]
struct Workspace {
    version: String,
    #[serde(default)]
    deps: Vec<String>,
    #[serde(default)]
    modules: Vec<Module>,
    #[serde(default)]
    plugins: Vec<IgnoredAny>,
}

#[derive(Deserialize)]
struct Module {
    path: String,
}

#[derive(Deserialize)]
struct Generation {
    version: String,
    #[serde(default)]
    plugins: Vec<Generator>,
    #[serde(default)]
    inputs: Vec<GenerationInput>,
    /// Buf deletes every file beneath each `out` it did not write (v2).
    #[serde(default)]
    clean: bool,
}

/// What a template generates from: a directory of the workspace, or, in
/// a template no Buf workspace holds, whatever Buf takes, which Buf
/// resolves.
#[derive(Deserialize)]
struct GenerationInput {
    directory: Option<String>,
    #[serde(flatten)]
    options: BTreeMap<String, IgnoredAny>,
}

/// One generator of a template, as v2 or v1 writes it.
#[derive(Deserialize)]
struct Generator {
    /// v2: a program on PATH, or the program and its arguments.
    local: Option<Program>,
    /// v2: one of protoc's own generators.
    protoc_builtin: Option<String>,
    /// v1: the generator's name, protoc-gen-<name>.
    name: Option<String>,
    /// v1: the generator's name, or a remote one's (owner/name).
    plugin: Option<String>,
    /// v1: the program, where it is not protoc-gen-<name>.
    path: Option<Program>,
    out: String,
    opt: Option<Options>,
    #[serde(flatten)]
    options: BTreeMap<String, IgnoredAny>,
}

/// A program as a template names it: a word, or the word and its
/// arguments.
#[derive(Deserialize)]
#[serde(untagged)]
enum Program {
    Word(String),
    Words(Vec<String>),
}

impl Program {
    fn word(&self) -> Option<&str> {
        match self {
            // Buf takes a word whole, as the program it runs.
            Program::Word(word) => Some(word.as_str()),
            Program::Words(words) => words.first().map(String::as_str),
        }
    }
}

impl Generator {
    /// Whether it is a generator of the Buf Schema Registry's, which Buf
    /// runs there and not here.
    fn remote(&self) -> bool {
        self.options.contains_key("remote")
            || self
                .plugin
                .as_deref()
                .is_some_and(|name| name.contains('/'))
    }

    /// The program Buf runs for it, as Buf finds it on PATH; none for one
    /// of protoc's own generators, which Buf finds itself.
    fn program(&self) -> Option<String> {
        if let Some(program) = self.local.as_ref().or(self.path.as_ref()) {
            return program.word().map(String::from);
        }
        // A v1 name with protoc_path is one of protoc's own.
        if self.options.contains_key("protoc_path") {
            return None;
        }
        self.name
            .as_deref()
            .or(self.plugin.as_deref())
            .map(|name| format!("protoc-gen-{name}"))
    }
}

/// Buf accepts plugin options as a single string or a list of strings.
#[derive(Deserialize)]
#[serde(untagged)]
enum Options {
    One(String),
    Many(Vec<String>),
}

fn es_patterns(options: Option<&Options>, path: &str) -> Result<Vec<&'static str>, Error> {
    let options = match options {
        Some(Options::One(value)) => std::slice::from_ref(value),
        Some(Options::Many(values)) => values.as_slice(),
        None => &[],
    };
    let mut targets = "js+dts";
    for option in options.iter().flat_map(|value| value.split(',')) {
        if let Some(value) = option.strip_prefix("target=") {
            targets = value;
        }
    }
    let mut patterns = Vec::new();
    for target in targets.split('+') {
        let pattern = match target {
            "js" => "**/*_pb.js",
            "dts" => "**/*_pb.d.ts",
            "ts" => "**/*_pb.ts",
            _ => {
                return Err(invalid(
                    path,
                    format!("unknown protoc-gen-es target {target}"),
                ))
            }
        };
        if !patterns.contains(&pattern) {
            patterns.push(pattern);
        }
    }
    Ok(patterns)
}

/// Where one output of a template goes in the source.
pub(super) enum Place {
    /// Beneath the Buf workspace, relative to it.
    Directory(String),
    /// Outside the Buf workspace, relative to the repository.
    Destination(String),
}

pub(super) struct Output {
    /// Where the action leaves it, relative to the Buf workspace.
    pub path: String,
    pub place: Place,
    /// The generator's files there; none where they are not known, which
    /// the place's owner says (`generated`, `files`).
    pub patterns: Vec<String>,
}

/// One generation template, `buf.gen.yaml` or `buf.gen.<name>.yaml`, and
/// the action that generates from it, run in the directory that holds it.
pub(super) struct Template {
    /// The file, relative to the directory buf is run in: what
    /// `--template` names, unless it is that directory's `buf.gen.yaml`.
    pub file: String,
    /// The file, relative to the repository.
    pub configuration: String,
    /// The action's name: `generate`, `generate/buf.gen.yaml` or
    /// `generate/<name>`.
    pub action: String,
    /// What it is, or why it cannot be served: refused at its action.
    pub served: Result<Generating, Error>,
}

/// What a template the plugin serves generates.
pub(super) struct Generating {
    /// The directory buf is told to write beneath (`-o`), relative to the
    /// directory it is run in; none where it writes where its outputs go,
    /// whose files no one knows, all of them beneath it.
    pub base: Option<String>,
    pub tools: Vec<String>,
    pub outputs: Vec<Output>,
    /// Whether it is run over the whole repository, which Buf resolves its
    /// workspace and inputs in: one no Buf workspace holds, or one of a
    /// generator the plugin does not know.
    pub whole: bool,
}

/// What the plugin finds at a directory: a Buf workspace (`buf.yaml`),
/// the templates beside it, or templates no Buf workspace holds, each run
/// in that directory.
pub(super) struct Manifest {
    /// The file it is found from: `buf.yaml`, or the first template,
    /// relative to the repository.
    pub manifest: String,
    /// Whether it is a Buf workspace, which is linted and formatted.
    pub workspace: bool,
    pub templates: Vec<Template>,
}

/// What a workspace says that is valid and not built yet.
fn not_served(what: &str, path: &str, message: &str) -> Error {
    Error::not_served(what, message)
        .at(path)
        .help("Use repository-local modules and pinned local generators.")
}

fn invalid(path: &str, message: impl Into<String>) -> Error {
    Error::invalid(
        "invalid-manifest",
        path,
        message,
        "Use a Buf v2 workspace and pinned local generators.",
    )
}

/// The action a template's file is generated by: `buf.gen.yaml` by
/// `generate`, `buf.gen.<name>.yaml` by `generate/<name>`, its name being
/// lower-case letters, digits and dashes. Beside a named template,
/// `generate` is renamed `generate/buf.gen.yaml` in `read`.
fn action_of(file: &str) -> Option<String> {
    if file == "buf.gen.yaml" {
        return Some("generate".into());
    }
    let name = file.strip_prefix("buf.gen.")?.strip_suffix(".yaml")?;
    let named = name
        .bytes()
        .all(|b| b.is_ascii_lowercase() || b.is_ascii_digit() || b == b'-')
        && name
            .bytes()
            .next()
            .is_some_and(|b| b.is_ascii_lowercase() || b.is_ascii_digit());
    named.then(|| format!("{}/{name}", frontseat_plugin::kinds::GENERATE))
}

/// The action that refuses a template whose name gives no action's
/// (action_of): `generate/<name>`, each byte of its name that no action's
/// name holds a dash, made apart from every other template's of the
/// directory by a number.
fn unnamed(file: &str, named: &[Option<String>], refused: &[Template]) -> String {
    let name = file
        .strip_prefix("buf.gen.")
        .and_then(|rest| rest.strip_suffix(".yaml"))
        .unwrap_or(file);
    let written: String = name
        .bytes()
        .map(|b| match b.to_ascii_lowercase() {
            b @ (b'a'..=b'z' | b'0'..=b'9') => b as char,
            _ => '-',
        })
        .collect();
    let base = format!(
        "{}/t-{}",
        frontseat_plugin::kinds::GENERATE,
        written.trim_matches('-')
    );
    let taken = |candidate: &str| {
        named.iter().flatten().any(|action| action == candidate)
            || refused.iter().any(|template| template.action == candidate)
    };
    let mut action = base.clone();
    let mut n = 2;
    while taken(&action) {
        action = format!("{base}-{n}");
        n += 1;
    }
    action
}

pub(super) fn read(repo: &Repository, root: &str) -> Result<Option<Manifest>, Error> {
    let path = join(root, "buf.yaml");
    let workspace = repo
        .yaml::<Workspace>(&path)
        .map(|read| read.map(|document| document.value))?;
    if let Some(workspace) = &workspace {
        if workspace.version != "v2" {
            return Err(invalid(&path, "this Buf workspace must use v2"));
        }
        if !workspace.deps.is_empty() {
            return Err(not_served(
                "dependencies",
                &path,
                "a Buf workspace that depends on a module of the Buf Schema Registry is not built yet",
            ));
        }
        if !workspace.plugins.is_empty() {
            return Err(not_served(
                "check-plugins",
                &path,
                "a Buf workspace's check plugins are not run yet",
            ));
        }
        if workspace
            .modules
            .iter()
            .any(|module| !local_directory(&module.path))
        {
            return Err(invalid(
                &path,
                "module paths must stay inside this Buf workspace",
            ));
        }
    }
    // Every template takes part, run where it is, as buf generate is run
    // in the directory that holds it: beside a buf.yaml, as that
    // workspace's.
    let found = repo.glob(root, &["buf.gen.yaml", "buf.gen.*.yaml"])?;
    if workspace.is_none() && found.is_empty() {
        return Ok(None);
    }
    let mut templates: Vec<Template> = Vec::with_capacity(found.len());
    let named: Vec<Option<String>> = found
        .iter()
        .map(|path| action_of(path.rsplit('/').next().unwrap_or(path)))
        .collect();
    for (path, action) in found.iter().zip(&named) {
        let name = path.rsplit('/').next().unwrap_or(path).to_string();
        // What the plugin cannot serve of a template is refused at its
        // action, which fails what reaches it and nothing else: one whose
        // name gives no action's is refused at one of a name like it.
        let (action, served) = match action {
            Some(action) => match generating(repo, root, path, workspace.is_none()).transpose() {
                Some(served) => (action.clone(), served),
                None => continue,
            },
            None => (
                unnamed(&name, &named, &templates),
                Err(invalid(
                    path,
                    "a generation template is named buf.gen.yaml or buf.gen.<name>.yaml, its name lower-case letters, digits and dashes, for the action that generates it (generate/<name>)",
                )),
            ),
        };
        templates.push(Template {
            file: name,
            configuration: path.clone(),
            action,
            served,
        });
    }
    // Beside a named template, the one of no name is a piece of generate
    // too: the label of the kind points at every template, and each is
    // pointed at alone by its own.
    if templates.len() > 1 {
        for each in &mut templates {
            if each.action == frontseat_plugin::kinds::GENERATE {
                each.action = format!("{}/buf.gen.yaml", frontseat_plugin::kinds::GENERATE);
            }
        }
    }
    let manifest = if workspace.is_some() {
        path
    } else {
        found[0].clone()
    };
    Ok(Some(Manifest {
        manifest,
        workspace: workspace.is_some(),
        templates,
    }))
}

/// The generators the plugin knows the files and the tools of: what each
/// writes, and what it runs on. Any other's files are not known, and it is
/// given every tool the repository pins.
/// A generator the plugin knows: the tools it runs on, and the files it
/// writes.
type Known = (&'static [&'static str], Vec<&'static str>);

fn known(program: &str, opt: Option<&Options>, path: &str) -> Result<Option<Known>, Error> {
    Ok(Some(match program {
        "protoc-gen-go" => (&["protoc-gen-go"], vec!["**/*.pb.go", "**/*.pb.go.meta"]),
        "protoc-gen-go-grpc" => (
            &["protoc-gen-go-grpc"],
            vec!["**/*_grpc.pb.go", "**/*_grpc.pb.go.meta"],
        ),
        "protoc-gen-connect-go" => (&["protoc-gen-connect-go"], vec!["**/*.connect.go"]),
        "protoc-gen-es" => (&["node", "protoc-gen-es"], es_patterns(opt, path)?),
        _ => return Ok(None),
    }))
}

/// The line of a template a remote generator is named on: the first that
/// names one.
fn remote_line(text: &str) -> i32 {
    text.lines()
        .position(|line| {
            let line = line.trim_start().trim_start_matches("- ");
            line.starts_with("remote:") || line.starts_with("plugin:") && line.contains('/')
        })
        .map_or(0, |at| i32::try_from(at + 1).unwrap_or(0))
}

/// What a template generates, run in `root`; `apart` where no Buf
/// workspace holds it. What the plugin cannot serve of it is an error.
fn generating(
    repo: &Repository,
    root: &str,
    path: &str,
    apart: bool,
) -> Result<Option<Generating>, Error> {
    let Some(document) = repo.yaml::<Generation>(path)? else {
        return Ok(None);
    };
    let generation = document.value;
    if !["v1", "v2"].contains(&generation.version.as_str()) || generation.plugins.is_empty() {
        return Err(invalid(
            path,
            "generation must use v1 or v2 and declare at least one plugin",
        ));
    }
    // Where no workspace holds it, Buf resolves what it generates from;
    // where the workspace holds it, it is held to the workspace.
    if !apart {
        for input in &generation.inputs {
            if !input.directory.as_deref().is_some_and(local_directory)
                || input.options.keys().any(|key| {
                    !["types", "exclude_types", "paths", "exclude_paths"].contains(&key.as_str())
                })
            {
                return Err(invalid(
                    path,
                    "generation inputs must be directories inside this Buf workspace",
                ));
            }
        }
    }
    let mut result = Generating {
        base: None,
        tools: vec!["buf".into()],
        outputs: vec![],
        whole: apart,
    };
    // Each output where the repository has it, and what is known of the
    // files its generator writes there.
    let mut placed: Vec<(String, Option<Vec<&'static str>>)> =
        Vec::with_capacity(generation.plugins.len());
    let mut unknown = false;
    for generator in &generation.plugins {
        if generator.remote() {
            return Err(Error::not_served(
                "remote-generators",
                "a generator of the Buf Schema Registry is run there, and not here: name the generator's program, pinned, as a local one",
            )
            .at_line(path, remote_line(&document.text))
            .help("Pin the generator's program in mise.toml and name it `local:` in the template."));
        }
        if generator.options.keys().any(|key| {
            ![
                "opt",
                "include_imports",
                "include_wkt",
                "strategy",
                "types",
                "exclude_types",
                "protoc_path",
                "revision",
            ]
            .contains(&key.as_str())
        }) {
            return Err(invalid(
                path,
                "only generators and their native options are supported",
            ));
        }
        let archive = matches!(
            Path::new(&generator.out)
                .extension()
                .and_then(|s| s.to_str()),
            Some("zip" | "jar")
        );
        if archive || generator.out.is_empty() || generator.out.contains(['\\', '\0']) {
            return Err(invalid(
                path,
                "generator outputs must be directories, not archives",
            ));
        }
        // The directory as the host names an output: plainly, so that
        // "./gen/go" and "gen/go" are one place. Neither the directory
        // buf runs in nor the repository is an output.
        let Some(at) = resolve(root, &generator.out) else {
            return Err(invalid(
                path,
                format!(
                    "generator output {} is outside the repository",
                    generator.out
                ),
            ));
        };
        // An out that is, or holds, the directory buf runs in would hold
        // the template and what is written by hand beside it.
        if at.is_empty() || at == root || beneath(&at, root).is_some() {
            return Err(invalid(
                path,
                format!(
                    "generator output {} is the whole of a directory that holds more than it",
                    generator.out
                ),
            ));
        }
        // A generator is one program: named by local, by protoc_builtin,
        // or by v1's name, plugin or path, and by no two.
        let named = [
            generator.local.is_some() || generator.path.is_some(),
            generator.protoc_builtin.is_some(),
            generator.name.is_some() || generator.plugin.is_some(),
        ];
        if named.iter().filter(|said| **said).count() > 1 {
            return Err(invalid(
                path,
                "a generator names one program: local, protoc_builtin, or a v1 name",
            ));
        }
        let program = generator.program();
        let what = match (&program, generator.protoc_builtin.is_some()) {
            (Some(program), false) => known(program, generator.opt.as_ref(), path)?,
            _ => None,
        };
        match what {
            Some((tools, patterns)) => {
                for &tool in tools {
                    if !result.tools.iter().any(|name| name == tool) {
                        result.tools.push(tool.into());
                    }
                }
                placed.push((at, Some(patterns)));
            }
            None if program.is_none() && generator.protoc_builtin.is_none() => {
                return Err(invalid(
                    path,
                    "a generator names its program: local, protoc_builtin, or a v1 name",
                ));
            }
            None => {
                unknown = true;
                placed.push((at, None));
            }
        }
    }
    // A generator the plugin does not know runs what the repository pins,
    // found as Buf finds it: every tool it pins is there, and the whole
    // repository, where a program of its own may be.
    if unknown {
        result.whole = true;
        for tool in repo.tools() {
            if !result.tools.iter().any(|name| name == tool) {
                result.tools.push(tool.into());
            }
        }
    }
    // Outputs of one template that are one directory or within one
    // another are written by Buf together, and are one region, at the
    // outer directory: each generator's files beneath its own out. A
    // generator the plugin does not know claims all of its out where the
    // template says Buf deletes all else there (clean); otherwise none
    // of the region's files is known, and its owner says them.
    placed.sort_by(|a, b| a.0.len().cmp(&b.0.len()).then(a.0.cmp(&b.0)));
    let mut regions: Vec<(String, Option<Vec<String>>)> = Vec::new();
    for (at, patterns) in placed {
        // What a generator the plugin knows writes is said by its own
        // patterns, clean or not, so that a region it claims today is
        // claimed alike; one it does not know claims all of its out where
        // the template says Buf deletes all else there (clean).
        let patterns = match patterns {
            Some(known) => Some(known.into_iter().map(String::from).collect::<Vec<_>>()),
            None if generation.clean => Some(vec!["**".to_string()]),
            None => None,
        };
        if let Some((outer, owned)) = regions
            .iter_mut()
            .find(|(outer, _)| *outer == at || beneath(outer, &at).is_some())
        {
            let within = beneath(outer, &at).map(String::from);
            *owned = match (owned.take(), patterns) {
                (Some(mut owned), Some(more)) => {
                    for pattern in more {
                        let pattern = match &within {
                            Some(within) => join(within, &pattern),
                            None => pattern,
                        };
                        if !owned.contains(&pattern) {
                            owned.push(pattern);
                        }
                    }
                    Some(owned)
                }
                _ => None,
            };
        } else {
            regions.push((at, patterns));
        }
    }
    // An output is written by buf beneath a directory of the action's
    // own, at where it is in the repository, and the host places it where
    // the template says, wherever one is outside the directory buf runs
    // in, so that the action writes nothing outside its project, and
    // wherever the plugin knows a region's files, so that the action
    // leaves no place where a region is, which a reader of the region
    // beside it would be denied. Told `-o .gen-sdk/api`, buf writes
    // `../sdk/go/api` at `.gen-sdk/sdk/go/api` and `gen` at
    // `.gen-sdk/api/gen`. A template whose files no one knows, all of them
    // beneath it, writes where they go, and runs in place (the host's
    // Action.changes).
    let apart = regions
        .iter()
        .any(|(at, patterns)| patterns.is_some() || beneath(root, at).is_none())
        .then(|| {
            let name = path.rsplit('/').next().unwrap_or(path);
            match action_of(name)
                .as_deref()
                .and_then(|action| action.strip_prefix("generate/"))
            {
                Some(name) => format!(".gen-{name}"),
                None => ".gen".into(),
            }
        });
    result.base = apart.as_deref().map(|apart| join(apart, root));
    for (at, patterns) in regions {
        let place = match beneath(root, &at) {
            Some(directory) => Place::Directory(directory.into()),
            None => Place::Destination(at.clone()),
        };
        // Written apart, each is where it is in the repository there;
        // otherwise each is a directory of the one buf runs in.
        let left = match (&apart, &place) {
            (Some(apart), _) => join(apart, &at),
            (None, Place::Directory(directory) | Place::Destination(directory)) => {
                directory.clone()
            }
        };
        result.outputs.push(Output {
            path: left,
            place,
            patterns: patterns.unwrap_or_default(),
        });
    }
    Ok(Some(result))
}

// Buf's directory input is literal, not a glob. The standard path library
// rejects absolute paths and traversal; the host validates declared outputs
// again and confines every source read and action on the worker.
fn local_directory(value: &str) -> bool {
    !value.is_empty()
        && !value.contains(['\\', '\0'])
        && Path::new(value)
            .components()
            .all(|part| matches!(part, Component::Normal(_) | Component::CurDir))
}

#[cfg(test)]
mod place_tests {
    use super::action_of;
    use frontseat_plugin::repository::resolve;

    #[test]
    fn an_output_is_where_the_repository_has_it_whatever_its_spelling() {
        for spelled in ["gen/go", "./gen/go", "gen//go/", "gen/./go", "x/../gen/go"] {
            assert_eq!(
                resolve("api", spelled).as_deref(),
                Some("api/gen/go"),
                "{spelled}"
            );
        }
        assert_eq!(resolve("api", "../lib/gen").as_deref(), Some("lib/gen"));
        assert_eq!(
            resolve("proto/api", "../../lib/gen").as_deref(),
            Some("lib/gen")
        );
        for outside in ["../../outside", "/abs/gen", "../x/../../y"] {
            assert_eq!(resolve("api", outside), None, "{outside}");
        }
        assert_eq!(resolve("", "../gen"), None);
    }

    #[test]
    fn a_template_is_generated_by_the_action_its_name_gives() {
        assert_eq!(action_of("buf.gen.yaml").as_deref(), Some("generate"));
        assert_eq!(
            action_of("buf.gen.sdk.yaml").as_deref(),
            Some("generate/sdk")
        );
        assert_eq!(
            action_of("buf.gen.daemon-2.yaml").as_deref(),
            Some("generate/daemon-2")
        );
        for refused in [
            "buf.gen..yaml",
            "buf.gen.Sdk.yaml",
            "buf.gen.a.b.yaml",
            "buf.gen.-x.yaml",
            "buf.gen.x_y.yaml",
        ] {
            assert_eq!(action_of(refused), None, "{refused}");
        }
    }
}

#[cfg(test)]
mod served_tests {
    use frontseat_plugin::prelude::*;
    use frontseat_plugin_test::{Files, TestHost, TestPlugin};

    /// What a Buf workspace says that is valid and not built yet is
    /// refused as not served, each by its own reason, and a file that is
    /// wrong is refused as invalid; the control is a workspace of local
    /// modules and local generators, which is built.
    #[test]
    fn what_a_workspace_says_that_is_not_built_yet_is_refused_as_not_served() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        let analyze = |files: Files| plugin.analyze(&TestHost::new(files), &context, &["proto"]);
        let workspace = |buf: &str| Files::new().with("proto/buf.yaml", buf);
        let generating = |generator: &str| {
            workspace("version: v2\n").with(
                "proto/buf.gen.yaml",
                format!("version: v2\nplugins:\n  - {generator}\n"),
            )
        };
        analyze(generating("local: protoc-gen-go\n    out: gen")).answered();
        for (files, reason) in [
            (
                workspace("version: v2\ndeps: [buf.build/x/y]\n"),
                "dependencies-not-served",
            ),
            (
                workspace("version: v2\nplugins: [{plugin: buf-plugin-x}]\n"),
                "check-plugins-not-served",
            ),
        ] {
            assert_eq!(analyze(files).refused(reason).code, Code::Unimplemented);
        }
        // A template's own refusal is its action's: the workspace is
        // linted and formatted all the same.
        let remote = analyze(generating(
            "remote: buf.build/protocolbuffers/go\n    out: gen",
        ))
        .answered();
        let generate = remote.analyses[0].projects[0]
            .actions
            .iter()
            .find(|a| a.name == "generate")
            .unwrap();
        assert!(generate
            .refusal
            .as_ref()
            .unwrap()
            .message
            .contains("a generator of the Buf Schema Registry"));
        analyze(workspace("version: v1\n")).refused("invalid-manifest");
    }

    #[test]
    fn es_patterns_follow_the_native_target_parameter() {
        use super::{es_patterns, Options};
        assert_eq!(
            es_patterns(None, "buf.gen.yaml").unwrap(),
            ["**/*_pb.js", "**/*_pb.d.ts"]
        );
        let options = Options::One("target=js+dts,target=ts+js+ts".into());
        assert_eq!(
            es_patterns(Some(&options), "buf.gen.yaml").unwrap(),
            ["**/*_pb.ts", "**/*_pb.js"]
        );
        let unsupported = Options::Many(vec!["target=wasm".into()]);
        assert!(es_patterns(Some(&unsupported), "buf.gen.yaml").is_err());
    }

    /// The tools of the generate action and the generated patterns of a
    /// module whose one template is the one given.
    fn generating(template: &str) -> (Vec<String>, Vec<String>) {
        let plugin = TestPlugin::new(crate::served());
        let files = Files::new()
            .with("proto/buf.yaml", "version: v2\n")
            .with("proto/buf.gen.yaml", template);
        let analysis = plugin
            .analyze(
                &TestHost::new(files),
                &plugin.context(Profile::Development),
                &["proto"],
            )
            .answered();
        let project = &analysis.analyses[0].projects[0];
        let generate = project
            .actions
            .iter()
            .find(|a| a.name == "generate")
            .unwrap();
        (
            generate.tools.clone(),
            project.generated_sources[0].patterns.clone(),
        )
    }

    #[test]
    fn an_es_template_declares_node_and_only_its_typescript_outputs() {
        let (tools, patterns) = generating(
            "version: v2\nplugins:\n  - local: protoc-gen-es\n    out: gen\n    opt: [target=ts]\n",
        );
        assert_eq!(tools, ["buf", "node", "protoc-gen-es"]);
        assert_eq!(patterns, ["**/*_pb.ts"]);
    }

    #[test]
    fn a_grpc_go_template_declares_its_pinned_generator_and_service_stubs() {
        let (tools, patterns) =
            generating("version: v2\nplugins:\n  - local: protoc-gen-go-grpc\n    out: gen\n");
        assert_eq!(tools, ["buf", "protoc-gen-go-grpc"]);
        assert_eq!(patterns, ["**/*_grpc.pb.go", "**/*_grpc.pb.go.meta"]);
    }

    /// The template of no name is generated by `generate` alone; beside a
    /// named one it is a piece too, `generate/buf.gen.yaml`, so that the
    /// label of the kind is every template and each is pointed at alone.
    #[test]
    fn the_template_of_no_name_is_a_piece_of_generate_beside_a_named_one() {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin.context(Profile::Development);
        let template = "version: v2\nplugins:\n  - local: protoc-gen-go\n    out: gen\n";
        let alone = Files::new()
            .with("proto/buf.yaml", "version: v2\n")
            .with("proto/buf.gen.yaml", template);
        let generates = |files: Files| -> Vec<String> {
            plugin
                .analyze(&TestHost::new(files), &context, &["proto"])
                .answered()
                .analyses[0]
                .projects[0]
                .actions
                .iter()
                .map(|action| action.name.clone())
                .filter(|name| name.starts_with("generate"))
                .collect()
        };
        // The control: alone, it is the kind whole.
        assert_eq!(generates(alone.clone()), ["generate"]);
        let mut both = generates(alone.with("proto/buf.gen.sdk.yaml", template));
        both.sort();
        assert_eq!(both, ["generate/buf.gen.yaml", "generate/sdk"]);
        // The controls of named templates: one alone stays its piece, and
        // two with none of no name stay theirs.
        let named = Files::new()
            .with("proto/buf.yaml", "version: v2\n")
            .with("proto/buf.gen.sdk.yaml", template);
        assert_eq!(generates(named.clone()), ["generate/sdk"]);
        let mut two = generates(named.with("proto/buf.gen.lib.yaml", template));
        two.sort();
        assert_eq!(two, ["generate/lib", "generate/sdk"]);
    }
}

#[cfg(test)]
mod apart_tests {
    use frontseat_plugin::prelude::*;
    use frontseat_plugin_test::{Files, TestHost, TestPlugin};

    const GO: &str = "version: v2\nplugins:\n  - local: protoc-gen-go\n    out: gen\n    opt: paths=source_relative\ninputs:\n  - directory: ../protos\n";

    /// What the plugin declares at the roots asked of.
    fn declared(files: Files, roots: &[&str]) -> Vec<Project> {
        let plugin = TestPlugin::new(crate::served());
        let context = plugin
            .context(Profile::Development)
            .tool("buf", "1.75.0")
            .tool("node", "24")
            .tool("protoc-gen-go", "1.36.12")
            .tool("protoc-gen-nothing-known", "1.0.0");
        plugin
            .analyze(&TestHost::new(files), &context, roots)
            .answered()
            .analyses
            .into_iter()
            .flat_map(|analysis| analysis.projects)
            .collect()
    }

    /// A template's directory is a root of the plugin's interests,
    /// whether or not a buf.yaml is beside it.
    #[test]
    fn a_template_is_one_of_the_plugins_interests() {
        let interests = TestPlugin::new(crate::served()).describe().interests;
        for pattern in ["**/buf.yaml", "**/buf.gen.yaml", "**/buf.gen.*.yaml"] {
            assert!(interests.iter().any(|i| i == pattern), "{pattern}");
        }
    }

    /// A template no Buf workspace holds takes part with nothing said of
    /// it: it is run as buf generate is run in its directory, over the
    /// whole repository, which Buf finds its workspace and inputs in, a
    /// project of its own that names it, lints and formats nothing, and
    /// keeps the tools of a generator the plugin knows. The control: the
    /// same file beside a buf.yaml is the workspace's, as it was, and
    /// reads what it did.
    #[test]
    fn a_template_no_workspace_holds_is_run_in_its_directory_over_the_whole_repository() {
        let files = Files::new().with("apis/go/buf.gen.yaml", GO);
        let projects = declared(files, &["apis/go"]);
        assert_eq!(projects.len(), 1);
        let project = &projects[0];
        assert_eq!(
            (project.kind.as_str(), project.manifest.as_str()),
            ("buf-template", "apis/go/buf.gen.yaml")
        );
        let names: Vec<&str> = project.actions.iter().map(|a| a.name.as_str()).collect();
        assert_eq!(names, ["generate"]);
        let generate = &project.actions[0];
        assert_eq!(
            generate.command.as_ref().unwrap().arguments,
            ["buf", "generate", "-o", ".gen/apis/go"]
        );
        assert_eq!(generate.inputs, [Input::whole_repository()]);
        assert_eq!(generate.tools, ["buf", "protoc-gen-go"]);
        assert_eq!(
            project.generated_sources[0].configuration,
            "apis/go/buf.gen.yaml"
        );
        assert_eq!(project.generated_sources[0].directory, "gen");

        let workspace = Files::new().with("apis/go/buf.yaml", "version: v2\n").with(
            "apis/go/buf.gen.yaml",
            "version: v2\nplugins:\n  - local: protoc-gen-go\n    out: gen\n",
        );
        let projects = declared(workspace, &["apis/go"]);
        assert_eq!(projects[0].kind, "buf-workspace");
        let generate = projects[0]
            .actions
            .iter()
            .find(|a| a.name == "generate")
            .unwrap();
        assert_ne!(generate.inputs, [Input::whole_repository()]);
    }

    /// A named template is named to buf by its file.
    #[test]
    fn a_named_template_is_named_to_buf_by_its_file() {
        let files = Files::new().with("web/buf.gen.ts.yaml", "version: v2\nplugins:\n  - local: protoc-gen-es\n    out: src/gen\n    opt: [target=ts]\n");
        let projects = declared(files, &["web"]);
        let generate = &projects[0].actions[0];
        assert_eq!(generate.name, "generate/ts");
        assert_eq!(
            generate.command.as_ref().unwrap().arguments,
            [
                "buf",
                "generate",
                "--template",
                "buf.gen.ts.yaml",
                "-o",
                ".gen-ts/web"
            ]
        );
        assert_eq!(projects[0].generated_sources[0].directory, "src/gen");
        assert_eq!(projects[0].generated_sources[0].patterns, ["**/*_pb.ts"]);
    }

    /// A generator the plugin does not know is run as Buf runs it, given
    /// every tool the repository pins, and which files it writes is not
    /// claimed: its place's owner says them. Where the template says Buf
    /// deletes all else beneath its out (clean), the region is all of it.
    /// One of protoc's own is run so too, and a v1 template's are read as
    /// v2's.
    #[test]
    fn a_generator_the_plugin_does_not_know_is_given_every_pin_and_claims_no_file() {
        for (template, patterns) in [
            ("version: v2\nplugins:\n  - local: protoc-gen-nothing-known\n    out: gen\n", vec![]),
            ("version: v2\nclean: true\nplugins:\n  - local: [protoc-gen-nothing-known, --flag]\n    out: gen\n", vec!["**".to_string()]),
            ("version: v2\nplugins:\n  - protoc_builtin: java\n    out: gen\n", vec![]),
            ("version: v1\nplugins:\n  - name: nothing-known\n    out: gen\n", vec![]),
        ] {
            let projects = declared(Files::new().with("apis/buf.gen.yaml", template), &["apis"]);
            assert_eq!(projects[0].actions[0].tools, ["buf", "node", "protoc-gen-go", "protoc-gen-nothing-known"], "{template}");
            assert_eq!(projects[0].generated_sources[0].patterns, patterns, "{template}");
        }
        // The control: v1's name of a generator the plugin knows keeps its
        // tools and its files.
        let projects = declared(
            Files::new().with(
                "apis/buf.gen.yaml",
                "version: v1\nplugins:\n  - name: go\n    out: gen\n",
            ),
            &["apis"],
        );
        assert_eq!(projects[0].actions[0].tools, ["buf", "protoc-gen-go"]);
        assert_eq!(
            projects[0].generated_sources[0].patterns,
            ["**/*.pb.go", "**/*.pb.go.meta"]
        );
    }

    /// Outputs of one template that are one directory, or one within
    /// another, are one region at the outer one, each generator's files
    /// beneath its own out; outputs apart are regions apart.
    #[test]
    fn outputs_one_within_another_are_one_region() {
        let template = "version: v2\nplugins:\n  - local: protoc-gen-go\n    out: gen\n  - local: protoc-gen-es\n    out: gen/ts\n  - local: protoc-gen-go\n    out: other\n";
        let projects = declared(Files::new().with("apis/buf.gen.yaml", template), &["apis"]);
        let regions: Vec<(&str, Vec<&str>)> = projects[0]
            .generated_sources
            .iter()
            .map(|g| {
                (
                    g.directory.as_str(),
                    g.patterns.iter().map(String::as_str).collect(),
                )
            })
            .collect();
        assert_eq!(
            regions,
            [
                (
                    "gen",
                    vec![
                        "**/*.pb.go",
                        "**/*.pb.go.meta",
                        "ts/**/*_pb.js",
                        "ts/**/*_pb.d.ts"
                    ]
                ),
                ("other", vec!["**/*.pb.go", "**/*.pb.go.meta"]),
            ]
        );
    }

    /// The refusal of a template's action, and the configuration it names.
    fn refused(projects: &[Project], action: &str) -> (String, String, frontseat_plugin::Status) {
        let refused = projects
            .iter()
            .flat_map(|project| &project.actions)
            .find(|a| a.name == action)
            .unwrap_or_else(|| panic!("no action {action}"));
        (
            refused.name.clone(),
            refused
                .changes
                .as_ref()
                .map(|c| c.configuration.clone())
                .unwrap_or_default(),
            refused
                .refusal
                .clone()
                .unwrap_or_else(|| panic!("{action} is not refused")),
        )
    }

    /// A remote generator is refused by name at its template's action,
    /// which names the template and the line that names it: nothing is run
    /// in its place, and the analysis of the rest is answered.
    #[test]
    fn a_remote_generator_is_refused_at_its_action_naming_its_line() {
        for template in [
            "version: v2\nplugins:\n  - local: protoc-gen-go\n    out: gen\n  - remote: buf.build/connectrpc/go\n    out: gen\n",
            "version: v1\nplugins:\n  - name: go\n    out: gen\n  - plugin: buf.build/connectrpc/go\n    out: gen\n",
        ] {
            let projects = declared(Files::new().with("apis/buf.gen.yaml", template).with("apis/buf.gen.other.yaml", GO), &["apis"]);
            let (_, configuration, refusal) = refused(&projects, "generate/buf.gen.yaml");
            assert_eq!(configuration, "apis/buf.gen.yaml");
            assert_eq!(refusal.code, Code::Unimplemented as i32, "{template}");
            assert!(refusal.message.starts_with("apis/buf.gen.yaml: line 5: a generator of the Buf Schema Registry"), "{}", refusal.message);
            // The control: the other template is served.
            let other = projects[0].actions.iter().find(|a| a.name == "generate/other").unwrap();
            assert!(other.refusal.is_none());
        }
    }

    /// A template whose name gives no action's is refused at an action
    /// of a name like it, apart from every other, and the template
    /// beside it is served.
    #[test]
    fn a_template_whose_name_gives_no_action_is_refused_at_one_like_it() {
        let files = Files::new()
            .with("apis/buf.gen.python_grpc.yaml", GO)
            .with("apis/buf.gen.t-python-grpc.yaml", GO);
        let projects = declared(files, &["apis"]);
        let (_, configuration, refusal) = refused(&projects, "generate/t-python-grpc-2");
        assert_eq!(configuration, "apis/buf.gen.python_grpc.yaml");
        assert!(
            refusal
                .message
                .contains("lower-case letters, digits and dashes"),
            "{}",
            refusal.message
        );
        let served = projects[0]
            .actions
            .iter()
            .find(|a| a.name == "generate/t-python-grpc")
            .unwrap();
        assert!(served.refusal.is_none());
    }

    /// What a template is held to, each refused at its action: an out
    /// that is, or holds, the directory it runs in, and, beside a
    /// buf.yaml, an input that is no directory of the workspace. Where no
    /// workspace holds it, inputs Buf takes beyond directories are Buf's
    /// to resolve. The control: a workspace's own template keeps its
    /// action exactly as it was.
    #[test]
    fn a_template_is_held_to_what_is_its_own_at_its_action() {
        let up = Files::new().with(
            "client/go/buf.gen.yaml",
            "version: v2\nplugins:\n  - local: protoc-gen-go\n    out: ..\n",
        );
        let (name, configuration, _) = refused(&declared(up, &["client/go"]), "generate");
        assert_eq!(
            (name.as_str(), configuration.as_str()),
            ("generate", "client/go/buf.gen.yaml")
        );
        let held = Files::new().with("proto/buf.yaml", "version: v2\n").with(
            "proto/buf.gen.yaml",
            "version: v2\nplugins:\n  - local: protoc-gen-go\n    out: gen\ninputs:\n  - proto_file: a.proto\n",
        );
        let projects = declared(held, &["proto"]);
        refused(&projects, "generate");
        assert!(projects[0].actions.iter().any(|a| a.name == "lint"));
        let file = Files::new().with("apis/buf.gen.yaml", "version: v2\nplugins:\n  - local: protoc-gen-go\n    out: gen\ninputs:\n  - proto_file: ../protos/a.proto\n");
        let projects = declared(file, &["apis"]);
        assert_eq!(projects[0].actions[0].inputs, [Input::whole_repository()]);

        let workspace = Files::new().with("proto/buf.yaml", "version: v2\n").with(
            "proto/buf.gen.yaml",
            "version: v2\nplugins:\n  - local: protoc-gen-go\n    out: gen\n",
        );
        let projects = declared(workspace, &["proto"]);
        let generate = projects[0]
            .actions
            .iter()
            .find(|a| a.name == "generate")
            .unwrap();
        assert_eq!(
            generate.command.as_ref().unwrap().arguments,
            ["buf", "generate", "-o", ".gen/proto"]
        );
        assert_eq!(
            generate.inputs,
            ["buf.yaml", "buf.lock", "**/*.proto", "buf.gen.yaml"].map(Input::source)
        );
        assert_eq!(generate.tools, ["buf", "protoc-gen-go"]);
        assert_eq!(generate.outputs, [Output::required(".gen/proto/gen/")]);
    }
}
