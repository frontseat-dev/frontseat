//! Where `tsc --build` writes beneath a package, as the TypeScript
//! configuration files of the repository say: `outDir` and
//! `declarationDir` of `tsconfig.json` and of each configuration it
//! references, each as the nearest file of its `extends` chain that sets
//! it says, relative to that file, or to the referencing one where it
//! begins `${configDir}`, as TypeScript resolves them.
//!
//! What is read here decides only what is kept of what `tsc` wrote, never
//! what it reads: the compile is observed, and kept by what TypeScript
//! read. A configuration a package extends from its installation
//! (`@tsconfig/node22`) is not in the repository: what it sets is
//! TypeScript's to know, and a directory it alone names is not kept.
use frontseat_plugin::javascript::{self, jsonc};
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{beneath, join, resolve};
use serde::Deserialize;
use std::collections::{BTreeMap, BTreeSet};
use std::rc::Rc;

/// The most configuration files one package's compile is read through,
/// each read once: a solution of many references among them.
const MOST: usize = 256;

/// The longest chain of `extends` followed: a bound on one that extends
/// itself round about.
const DEEPEST: usize = 64;

/// The settings a directory of output is named by.
const OUTPUTS: [&str; 2] = ["outDir", "declarationDir"];

/// A configuration file, as far as where it writes goes.
#[derive(Deserialize, Default)]
#[serde(rename_all = "camelCase")]
struct Config {
    #[serde(default)]
    extends: Option<Extends>,
    #[serde(default)]
    compiler_options: CompilerOptions,
    #[serde(default)]
    references: Vec<Reference>,
}

/// What a configuration extends: one file, or several, each later one
/// over those before it.
#[derive(Deserialize)]
#[serde(untagged)]
enum Extends {
    One(String),
    Several(Vec<String>),
}

#[derive(Deserialize, Default)]
#[serde(rename_all = "camelCase")]
struct CompilerOptions {
    out_dir: Option<String>,
    declaration_dir: Option<String>,
}

impl CompilerOptions {
    fn get(&self, setting: &str) -> Option<&str> {
        match setting {
            "outDir" => self.out_dir.as_deref(),
            _ => self.declaration_dir.as_deref(),
        }
    }
}

/// A project a configuration references, by its directory or its file.
#[derive(Deserialize)]
struct Reference {
    path: String,
}

/// The directory a file is in, relative to the repository.
fn directory(path: &str) -> &str {
    path.rsplit_once('/').map_or("", |(directory, _)| directory)
}

/// Reads the configurations of the repository, each once.
struct Reader<'a> {
    repo: &'a Repository<'a>,
    read: BTreeMap<String, Option<Rc<Config>>>,
}

/// A compile read through more configuration than is served.
fn too_many(path: &str, message: String) -> Error {
    Error::not_served("configurations", message)
        .at(path)
        .help("Reference and extend fewer TypeScript configuration files from one package, and none from itself.")
}

impl Reader<'_> {
    fn config(&mut self, path: &str) -> Result<Option<Rc<Config>>, Error> {
        if let Some(read) = self.read.get(path) {
            return Ok(read.clone());
        }
        if self.read.len() >= MOST {
            return Err(too_many(
                path,
                format!("the compile is read through more than {MOST} configuration files"),
            ));
        }
        let config = jsonc::<Config>(self.repo, path)?.map(Rc::new);
        self.read.insert(path.into(), config.clone());
        Ok(config)
    }

    /// The file a relative `extends` names, as TypeScript finds it: the
    /// path as written, else with `.json` after it. A package's name, and
    /// a path out of the repository, are nothing of the repository's.
    fn extended(
        &mut self,
        from: &str,
        written: &str,
    ) -> Result<Option<(String, Rc<Config>)>, Error> {
        let relative = written.starts_with("./") || written.starts_with("../");
        let Some(path) = relative
            .then(|| resolve(directory(from), written))
            .flatten()
        else {
            return Ok(None);
        };
        if let Some(config) = self.config(&path)? {
            return Ok(Some((path, config)));
        }
        if path.ends_with(".json") {
            return Ok(None);
        }
        let path = format!("{path}.json");
        Ok(self.config(&path)?.map(|config| (path, config)))
    }

    /// What the nearest configuration of the chain from `path` that sets
    /// `setting` names, relative to the repository: `Some(None)` where it
    /// names a place out of the repository, and `None` where none of the
    /// repository's sets it.
    fn setting(
        &mut self,
        (path, config): (&str, &Config),
        (leaf, setting): (&str, &str),
        depth: usize,
    ) -> Result<Option<Option<String>>, Error> {
        if depth > DEEPEST {
            return Err(too_many(
                path,
                format!("the configuration extends a chain longer than {DEEPEST}"),
            ));
        }
        if let Some(written) = config.compiler_options.get(setting) {
            let place = match written.strip_prefix("${configDir}") {
                Some(rest) => resolve(leaf, rest.trim_start_matches('/')),
                None => resolve(directory(path), written),
            };
            return Ok(Some(place));
        }
        let extended: Vec<&str> = match &config.extends {
            None => Vec::new(),
            Some(Extends::One(one)) => vec![one],
            Some(Extends::Several(several)) => several.iter().map(String::as_str).collect(),
        };
        for written in extended.into_iter().rev() {
            if let Some((base, config)) = self.extended(path, written)? {
                if let Some(place) = self.setting((&base, &config), (leaf, setting), depth + 1)? {
                    return Ok(Some(place));
                }
            }
        }
        Ok(None)
    }
}

/// The directories beneath the package at `root` that the compile writes
/// into, as the configuration file `first` (a path of the repository) and
/// the projects it references say, each ending in a slash, none beneath
/// another; the command line's own `outDir` and `declarationDir`
/// (`given`, relative to the package) over what `first` sets; or `None`
/// where there is no `first`. A configuration of the package's own that
/// writes out of it, at its own directory or into its installation is
/// refused by name, since nothing written there is kept; a project it
/// references out of the package is that package's.
pub(crate) fn emitted(
    repo: &Repository,
    root: &str,
    first: &str,
    given: &[(&str, &str)],
) -> Result<Option<Vec<String>>, Error> {
    let mut reader = Reader {
        repo,
        read: BTreeMap::new(),
    };
    let Some(config) = reader.config(first)? else {
        return Ok(None);
    };
    let mut seen = BTreeSet::from([first.to_string()]);
    let mut built = vec![(first.to_string(), config)];
    let mut places = BTreeSet::new();
    while let Some((path, config)) = built.pop() {
        let leaf = directory(&path).to_string();
        let own = root.is_empty() || beneath(root, &path).is_some();
        for setting in OUTPUTS {
            let given = given
                .iter()
                .find(|(name, _)| path == first && *name == setting)
                .map(|(_, place)| resolve(root, place));
            let place = match given {
                Some(place) => place,
                None => match reader.setting((&path, &config), (&leaf, setting), 0)? {
                    Some(place) => place,
                    None => continue,
                },
            };
            match place.as_deref().and_then(|place| beneath(root, place)) {
                Some(within)
                    if within != "node_modules" && !within.starts_with("node_modules/") =>
                {
                    places.insert(format!("{within}/"));
                }
                _ if own => return Err(javascript::written_outside("TypeScript", &path)),
                _ => {}
            }
        }
        for reference in &config.references {
            let Some(place) = resolve(&leaf, &reference.path) else {
                continue;
            };
            let file = if place.ends_with(".json") {
                place
            } else {
                join(&place, "tsconfig.json")
            };
            if seen.insert(file.clone()) {
                if let Some(config) = reader.config(&file)? {
                    built.push((file, config));
                }
            }
        }
    }
    let outermost: Vec<String> = places
        .iter()
        .filter(|place| {
            !places
                .iter()
                .any(|other| other != *place && place.starts_with(other.as_str()))
        })
        .cloned()
        .collect();
    Ok(Some(outermost))
}
