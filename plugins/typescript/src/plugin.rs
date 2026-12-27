use frontseat_plugin::javascript::{self, Package, Runner};
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{beneath, join, resolve, up_from};
use serde::Deserialize;
use std::collections::{BTreeMap, BTreeSet};

/// Compile or type-check the TypeScript projects owned by this package.
pub(crate) const TYPESCRIPT: Runner = Runner {
    name: "typescript",
    tool: "TypeScript",
    kind: "typescript-project",
    uses: &["typescript"],
    actions,
    test_report: None,
    plan: Some(plan),
    options,
};

/// The option that names the configuration files `tsc --build` builds,
/// each relative to the package, as `tsc --build` takes its projects.
const PROJECTS: &str = "projects";

/// The plugin's options: which projects the compile builds,
/// `tsconfig.json` where nothing sets it, as `tsc --build` builds where
/// it is given none.
fn options() -> Vec<PluginOption> {
    vec![
        PluginOption::new(PROJECTS, Value::StringList(vec!["tsconfig.json".into()]))
            .entity_settable(),
    ]
}

/// The resolved TypeScript projects and the configurations other tools own.
const EVALUATED: &str = ".frontseat-typescript.json";

/// The installed tools resolve which configurations they own and which
/// files TypeScript sees in the remaining projects.
const SHOW: &str = include_str!("plugin/evaluate.mjs");

/// Run specific projects without recursively compiling their references.
const RUN_PROJECTS: &str = include_str!("plugin/run-projects.mjs");

/// The evaluation identifies configurations by their absolute paths.
#[derive(Deserialize)]
struct Evaluated {
    configs: BTreeMap<String, Shown>,
    #[serde(default)]
    claimed: BTreeSet<String>,
}

/// One configuration, as `tsc --showConfig` resolved it.
#[derive(Deserialize)]
struct Shown {
    #[serde(rename = "compilerOptions")]
    options: Options,
    /// The files it compiles, absolute.
    files: Vec<String>,
    #[serde(default)]
    references: Vec<String>,
}

/// The options that say what tsc writes and where, each path absolute.
#[derive(Deserialize, Default)]
#[serde(rename_all = "camelCase", default)]
struct Options {
    out_dir: Option<String>,
    declaration_dir: Option<String>,
    out_file: Option<String>,
    root_dir: Option<String>,
    ts_build_info_file: Option<String>,
    no_emit: bool,
    emit_declaration_only: bool,
    declaration: bool,
    composite: bool,
    incremental: bool,
    source_map: bool,
    declaration_map: bool,
}

/// A path an option names: `None` where the option is not set, and
/// `Some(None)` where it names a place out of the repository.
type Place = Option<Option<String>>;

/// The paths a configuration's options name, each the repository's.
struct Paths {
    out_dir: Place,
    declaration_dir: Place,
    out_file: Place,
    root_dir: Place,
    ts_build_info_file: Place,
}

impl Paths {
    /// The paths `options` name, beneath the root every action runs at
    /// (`top`).
    fn of(top: &str, options: &Options) -> Self {
        let place = |option: &Option<String>| {
            option
                .as_deref()
                .map(|place| javascript::of_root(top, place).map(str::to_string))
        };
        Self {
            out_dir: place(&options.out_dir),
            declaration_dir: place(&options.declaration_dir),
            out_file: place(&options.out_file),
            root_dir: place(&options.root_dir),
            ts_build_info_file: place(&options.ts_build_info_file),
        }
    }
}

/// Whether tsc writes nothing of `file`, a declaration, as TypeScript's
/// `isDeclarationFileName` tells one: `.d.ts`, `.d.mts`, `.d.cts`, or a
/// `.ts` file whose name holds `.d.`, the declaration of a file of
/// another kind (`styles.d.css.ts`, under `allowArbitraryExtensions`).
fn declaration(file: &str) -> bool {
    let name = file.rsplit('/').next().unwrap_or(file);
    [".d.ts", ".d.mts", ".d.cts"]
        .iter()
        .any(|extension| name.ends_with(extension))
        || (name.ends_with(".ts") && name.contains(".d."))
}

const HELP: &str = "Say in the configuration where tsc writes: outDir, or outFile, and declarationDir where declarations go elsewhere, each beneath the package and outside node_modules.";

/// A path without its extension, as TypeScript's `removeFileExtension`
/// leaves a configuration or an `outFile`: only an extension TypeScript
/// knows is left out, and a path with none is as it is
/// (`out/app.bundle` stays so).
fn extensionless(path: &str) -> &str {
    const EXTENSIONS: [&str; 12] = [
        ".d.ts", ".d.mts", ".d.cts", ".mjs", ".mts", ".cjs", ".cts", ".ts", ".js", ".tsx", ".jsx",
        ".json",
    ];
    EXTENSIONS
        .iter()
        .find_map(|extension| path.strip_suffix(extension))
        .unwrap_or(path)
}

/// The way from the directory `from` to `to`, each the repository's, as
/// TypeScript's `getRelativePathFromDirectory` writes it for build
/// information: up from what is not shared, whatever the case of its
/// letters, then down.
fn relative(from: &str, to: &str) -> String {
    let from: Vec<&str> = from.split('/').filter(|part| !part.is_empty()).collect();
    let to: Vec<&str> = to.split('/').filter(|part| !part.is_empty()).collect();
    let shared = from
        .iter()
        .zip(&to)
        .take_while(|(from, to)| from.to_uppercase() == to.to_uppercase())
        .count();
    let up = std::iter::repeat_n("..", from.len() - shared);
    up.chain(to[shared..].iter().copied())
        .collect::<Vec<_>>()
        .join("/")
}

/// Where `tsc --build` writes the build information of the configuration
/// at `config`, as TypeScript's `getTsBuildInfoEmitOutputFilePath` places
/// it (`src/compiler/emitter.ts`, TypeScript 5.9.3; `--build` sets
/// `tscBuild`, under which every configuration has some): its
/// `tsBuildInfoFile`; else beside its `outFile`; else beneath `outDir`,
/// where the configuration is relative to `rootDir`, or by the
/// configuration's name where there is no `rootDir`; else beside the
/// configuration. `None` where that is out of the repository.
fn build_information(config: &str, paths: &Paths) -> Option<String> {
    if let Some(file) = &paths.ts_build_info_file {
        return file.clone();
    }
    let extensionless = match (&paths.out_file, &paths.out_dir) {
        (Some(file), _) => extensionless(file.as_deref()?).to_string(),
        (None, Some(out_dir)) => {
            let out_dir = out_dir.as_deref()?;
            let config = extensionless(config);
            match &paths.root_dir {
                Some(root_dir) => resolve(out_dir, &relative(root_dir.as_deref()?, config))?,
                None => join(out_dir, config.rsplit('/').next().unwrap_or(config)),
            }
        }
        (None, None) => extensionless(config).to_string(),
    };
    Some(format!("{extensionless}.tsbuildinfo"))
}

/// What tsc writes from one configuration of the package at
/// `root` (`config`, the repository's path): the directory or file its
/// JavaScript goes to and the one its declarations go to, required where
/// it compiles a file that is no declaration and no JSON (JSON alone is
/// written to `outDir`, where there is one, and has no declarations), as
/// TypeScript resolved its options (`shown`), and the build information
/// of a configuration that has files, optional, since it is
/// no product and a TypeScript before 5.6 writes it only where the
/// configuration is incremental. A place out of the package, at its own
/// directory or in its installation is refused by name
/// ([`javascript::written_outside`]), but build information, which is
/// not kept there (Vite's template keeps it in `node_modules/.tmp`);
/// Products written beside each source are refused by name too
/// (`output-at-package-not-served`); and build information a build
/// elsewhere left, which tsc would write over, as
/// `build-information-not-served`.
fn written(
    repo: &Repository,
    (root, config): (&str, &str),
    shown: &Shown,
    paths: &Paths,
    build: bool,
) -> Result<Vec<Output>, Error> {
    let options = &shown.options;
    let json = |file: &String| file.ends_with(".json");
    let compiles = shown
        .files
        .iter()
        .any(|file| !declaration(file) && !json(file));
    let emits = !options.no_emit;
    // JSON a configuration compiles is written to `outDir` alone: with
    // none, tsc would write it over itself and writes nothing; it has
    // no declarations.
    let copies = !compiles && paths.out_file.is_none() && shown.files.iter().any(json);
    let declarations = emits
        && compiles
        && (options.declaration || options.composite || options.emit_declaration_only);
    let kept = |place: &Option<String>| -> Result<String, Error> {
        place
            .as_deref()
            .and_then(|place| javascript::inside(root, place))
            .ok_or_else(|| javascript::written_outside("TypeScript", config))
    };
    let beside = || {
        javascript::not_served(
            "output-at-package",
            config,
            "tsc writes what this configuration compiles beside each source, where what it writes cannot be told from the source",
            HELP,
        )
    };
    let mut outputs = Vec::new();
    if emits && !options.emit_declaration_only && compiles {
        match (&paths.out_file, &paths.out_dir) {
            (Some(file), _) => {
                let file = kept(file)?;
                if options.source_map {
                    outputs.push(Output::required(format!("{file}.map")));
                }
                outputs.push(Output::required(file));
            }
            (None, Some(out_dir)) => outputs.push(Output::required(format!("{}/", kept(out_dir)?))),
            (None, None) => return Err(beside()),
        }
    } else if emits && !options.emit_declaration_only && copies {
        if let Some(out_dir) = &paths.out_dir {
            outputs.push(Output::required(format!("{}/", kept(out_dir)?)));
        }
    }
    if declarations {
        match (&paths.declaration_dir, &paths.out_file, &paths.out_dir) {
            (Some(directory), _, _) | (None, None, Some(directory)) => {
                outputs.push(Output::required(format!("{}/", kept(directory)?)));
            }
            (None, Some(file), _) => {
                let file = format!("{}.d.ts", extensionless(&kept(file)?));
                if options.declaration_map {
                    outputs.push(Output::required(format!("{file}.map")));
                }
                outputs.push(Output::required(file));
            }
            (None, None, None) => return Err(beside()),
        }
    }
    if build || options.incremental || options.composite {
        if let Some(information) = build_information(config, paths) {
            if repo.read(&information)?.is_some() {
                return Err(Error::not_served(
                    "build-information",
                    "the package holds build information tsc would write over",
                )
                .at(&information)
                .help("Remove the .tsbuildinfo file, or name it in .frontseatignore: it is a build's, never the source's."));
            }
            if let Some(within) = javascript::inside(root, &information) {
                outputs.push(Output::optional(within));
            }
        }
    }
    Ok(outputs)
}

/// Whether the configuration at `config` is the package at `root`'s own:
/// beneath its directory, and in no package nested there, a directory
/// between them that holds a `package.json`.
fn owns(repo: &Repository, root: &str, config: &str) -> Result<bool, Error> {
    let Some(within) = (if root.is_empty() {
        Some(config)
    } else {
        beneath(root, config)
    }) else {
        return Ok(false);
    };
    let mut directory = within.rsplit_once('/').map(|(directory, _)| directory);
    while let Some(nested) = directory {
        if repo
            .read(&join(&join(root, nested), "package.json"))?
            .is_some()
        {
            return Ok(false);
        }
        directory = nested.rsplit_once('/').map(|(directory, _)| directory);
    }
    Ok(true)
}

/// A configuration with TypeScript inputs and explicit products emits.
fn emits(shown: &Shown) -> bool {
    let options = &shown.options;
    !options.no_emit
        && (options.out_dir.is_some()
            || options.out_file.is_some()
            || (options.emit_declaration_only && options.declaration_dir.is_some()))
}

/// TypeScript's source extensions, including declarations and JSX.
fn has_typescript(shown: &Shown) -> bool {
    shown.files.iter().any(|path| {
        [".ts", ".tsx", ".mts", ".cts"]
            .iter()
            .any(|extension| path.ends_with(extension))
    })
}

/// Order explicitly compiled projects so they can see their references'
/// outputs. TypeScript checks whether references outside this set provide
/// the declarations the project imports.
fn in_reference_order<'a>(
    manifest: &str,
    projects: &BTreeMap<&'a str, (String, &'a Shown)>,
) -> Result<Vec<&'a str>, Error> {
    let mut ordered = Vec::new();
    let mut seen = BTreeSet::new();
    let mut active = BTreeSet::new();
    for &root in projects.keys() {
        let mut pending = vec![(root, false)];
        while let Some((path, done)) = pending.pop() {
            if done {
                active.remove(path);
                seen.insert(path);
                ordered.push(path);
            } else if !seen.contains(path) {
                if !active.insert(path) {
                    return Err(Error::invalid(
                        "circular-project-reference",
                        manifest,
                        "TypeScript project references form a cycle",
                        "Remove a reference in the cycle.",
                    ));
                }
                pending.push((path, true));
                pending.extend(
                    projects[path]
                        .1
                        .references
                        .iter()
                        .map(String::as_str)
                        .filter(|reference| projects.contains_key(reference))
                        .map(|reference| (reference, false)),
                );
            }
        }
    }
    Ok(ordered)
}

fn run_projects(mode: &str, projects: impl IntoIterator<Item = String>) -> Command {
    Command::new(
        [
            "node",
            "--input-type=module",
            "-e",
            RUN_PROJECTS,
            "--",
            mode,
        ]
        .into_iter()
        .map(String::from)
        .chain(projects),
    )
}

fn plan(
    repo: &Repository,
    root: &str,
    package: &Package,
    evaluations: &[frontseat_plugin::Evaluation],
) -> Result<frontseat_plugin::Plan, Error> {
    let manifest = join(root, "package.json");
    let up = up_from(root)?;
    let mut emitting = BTreeMap::new();
    let mut checking = BTreeMap::new();
    let evaluated: Vec<Evaluated> = evaluations
        .iter()
        .map(|evaluation| javascript::left(evaluation, &manifest))
        .collect::<Result<_, _>>()?;
    for evaluation in &evaluated {
        for (absolute, shown) in &evaluation.configs {
            if evaluation.claimed.contains(absolute) || !has_typescript(shown) {
                continue;
            }
            let Some(config) = javascript::of_root(repo.root(), absolute) else {
                continue;
            };
            let relative =
                beneath(root, config).map_or_else(|| format!("{up}{config}"), str::to_string);
            let selected = if emits(shown) {
                &mut emitting
            } else {
                &mut checking
            };
            selected.insert(absolute.as_str(), (relative, shown));
        }
    }

    let mut actions = Vec::new();
    if !emitting.is_empty() {
        // --build is safe only if every reference is itself in the compile.
        let build = emitting.values().all(|(_, shown)| {
            shown
                .references
                .iter()
                .all(|reference| emitting.contains_key(reference.as_str()))
        });
        let mut outputs = Vec::new();
        for (absolute, (relative, shown)) in &emitting {
            let config = javascript::of_root(repo.root(), absolute).unwrap_or(relative);
            if owns(repo, root, config)? {
                let paths = Paths::of(repo.root(), &shown.options);
                outputs.extend(written(repo, (root, config), shown, &paths, build)?);
            }
        }
        let command = if build {
            javascript::entry(
                "tsc",
                ["--build"]
                    .into_iter()
                    .chain(emitting.values().map(|(path, _)| path.as_str())),
            )
        } else {
            run_projects(
                "--project",
                in_reference_order(&manifest, &emitting)?
                    .into_iter()
                    .map(|path| emitting[path].0.clone()),
            )
        };
        actions.push(javascript::compile(
            command,
            package,
            &javascript::outermost(outputs),
        ));
    }

    if !checking.is_empty() {
        let projects = checking.values().map(|(path, shown)| {
            if shown.options.incremental
                || shown.options.composite
                || shown.options.ts_build_info_file.is_some()
            {
                format!("1{path}")
            } else {
                format!("0{path}")
            }
        });
        let mut check =
            javascript::observed("check", run_projects("--noEmit", projects), package).check();
        if checking.values().any(|(_, shown)| {
            shown
                .references
                .iter()
                .any(|reference| emitting.contains_key(reference.as_str()))
        }) {
            check = check.inputs([Input::output(frontseat_plugin::kinds::COMPILE)]);
        }
        actions.push(check);
    }
    Ok(frontseat_plugin::Plan::keep(actions))
}

/// A package that depends on TypeScript itself and holds each project the
/// plugin's option names (`tsconfig.json` where nothing sets it; one
/// that is no `.json` file is the `tsconfig.json` in it, as tsc reads it)
/// is a project, which TypeScript evaluates, saying how it reads each
/// configuration (`SHOW`). The Plan chooses which projects to compile
/// and which to type-check. One that holds none of them, or
/// for which the option names none, is no project: no configuration of
/// TypeScript's says what to build. One that holds some and not others
/// is refused by name (`missing-project`), as tsc refuses it. No script
/// of the package is read: what tsc builds, and where it writes, is what
/// TypeScript says of its configuration.
fn actions(repo: &Repository, root: &str, package: &Package) -> Result<Vec<Action>, Error> {
    let projects = repo.option_list(PROJECTS)?;
    let mut missing = None;
    let mut found = false;
    for project in projects {
        let file = resolve(root, project).map(|place| {
            if place.ends_with(".json") {
                place
            } else {
                join(&place, "tsconfig.json")
            }
        });
        match file {
            Some(file) if repo.read(&file)?.is_some() => found = true,
            _ => missing = Some(project),
        }
    }
    match (found, missing) {
        (false, _) => Ok(Vec::new()),
        (true, Some(project)) => Err(Error::invalid(
            "missing-project",
            &join(root, "package.json"),
            format!("the project {project} that tsc --build is to build is not in the package"),
            "Name in the typescript plugin's projects option only configurations the package holds.",
        )),
        // What tsc --showConfig lists is what the configuration includes,
        // what is generated into the package among it: a configuration
        // whose source is all generated is compiled too.
        (true, None) => Ok(vec![javascript::path_evaluation(repo,root,
            EVALUATED,
            (&javascript::angular_program(SHOW), projects),
            package,
        )?
        .inputs([Input::set(javascript::SOURCE)])]),
    }
}

#[cfg(test)]
mod tests;
