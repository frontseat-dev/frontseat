//! A direct ng build skips the package's build and prebuild scripts.
//! Look for local asset copiers without running repository code.
use frontseat_plugin::javascript::Package;
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{join, plain};
use serde::Deserialize;
use std::collections::{BTreeMap, BTreeSet};

const CHECK: &str = "lint/assets";

fn candidate(file: &str) -> bool {
    let name = file.rsplit('/').next().unwrap_or_default();
    plain(file)
        && !file.split('/').any(|part| part == "." || part.is_empty())
        && file
            .bytes()
            .all(|c| c.is_ascii_alphanumeric() || b"._-/".contains(&c))
        && name.starts_with("copy")
        && name.to_ascii_lowercase().contains("asset")
        && matches!(name.rsplit_once('.'), Some((_, "js" | "cjs" | "mjs")))
}

fn copier(command: &str) -> Option<&str> {
    let mut words = command.split_whitespace();
    if words.next()? != "node" {
        return None;
    }
    let file = words.next()?.trim_matches(['\'', '"']);
    let file = file.strip_prefix("./").unwrap_or(file);
    candidate(file).then_some(file)
}

pub(super) fn check(repo: &Repository, root: &str, package: &Package) -> Option<Action> {
    let mut files = BTreeSet::new();
    for hook in ["prebuild", "build", "build:ci"] {
        let Some(script) = package.scripts.get(hook) else {
            continue;
        };
        for file in script
            .split("&&")
            .flat_map(|part| part.split(';'))
            .filter_map(copier)
        {
            if !files.contains(file) && matches!(repo.read(&join(root, file)), Ok(Some(_))) {
                files.insert(file);
            }
        }
    }
    if files.is_empty() {
        return None;
    }
    // The Backstage plugin owns catalog validation. This advisory check
    // only looks for evidence that the script already stages assets.
    if let Ok(Some(documents)) = repo.yaml_stream::<Component>(&join(root, "catalog-info.yaml")) {
        for component in documents.value {
            if component.kind == "Component" {
                for action in component.spec.frontseat.actions.values() {
                    files.retain(|file| !action.stages(file));
                }
            }
        }
    }
    if files.is_empty() {
        return None;
    }
    let command = Command::new(
        ["node", "-e", include_str!("assets.cjs"), "--"]
            .into_iter()
            .chain(files.iter().copied()),
    );
    Some(
        Action::new(CHECK, command)
            .tool("node")
            .inputs(files.into_iter().map(Input::source))
            .check(),
    )
}

// Read only the catalog fields needed by this advisory. An output and
// a script must belong to the same action regardless of YAML field order.
#[derive(Default, Deserialize)]
#[serde(default)]
struct Component {
    kind: String,
    spec: Spec,
}

#[derive(Default, Deserialize)]
#[serde(default)]
struct Spec {
    frontseat: Settings,
}

#[derive(Default, Deserialize)]
#[serde(default)]
struct Settings {
    actions: BTreeMap<String, Stage>,
}

#[derive(Default, Deserialize)]
#[serde(default)]
struct Stage {
    command: Vec<String>,
    generates: Vec<Destination>,
}

#[derive(Deserialize)]
struct Destination {
    into: String,
}

impl Stage {
    fn stages(&self, file: &str) -> bool {
        self.generates
            .iter()
            .any(|output| output.into == "src/assets" || output.into.starts_with("src/assets/"))
            && self
                .command
                .iter()
                .flat_map(|arg| arg.split_whitespace())
                .any(|word| {
                    let path = word.trim_matches(['\'', '"']);
                    path.strip_prefix("./").unwrap_or(path) == file
                })
    }
}
