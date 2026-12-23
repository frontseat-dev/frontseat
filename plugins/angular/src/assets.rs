//! A direct ng build skips the package's build and prebuild scripts.
//! Look for local asset copiers without running repository code.
use frontseat_plugin::javascript::Package;
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{join, plain};
use std::collections::BTreeSet;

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
    if let Ok(Some(text)) = repo.text(&join(root, "catalog-info.yaml")) {
        files.retain(|file| !staged(&text, file));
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

// Recognize the documented block form only. A script and a destination
// in different actions are not evidence of a declared copy.
fn staged(text: &str, file: &str) -> bool {
    let mut command = None;
    let mut generates = None;
    for line in text.lines() {
        let line = line.split('#').next().unwrap_or_default().trim_end();
        if line.is_empty() {
            continue;
        }
        let field = line.trim_start();
        let indent = line.len() - field.len();
        if command.is_some_and(|level| indent < level) {
            command = None;
        }
        if generates.is_some_and(|level| indent <= level) {
            generates = None;
        }
        if let Some(args) = field.strip_prefix("command:") {
            command = args
                .split(|c: char| c.is_whitespace() || "[],\"'".contains(c))
                .any(|arg| arg == file)
                .then_some(indent);
        } else if field == "generates:" && command == Some(indent) {
            generates = Some(indent);
        } else if generates.is_some() {
            if let Some(path) = field.strip_prefix("into:") {
                let path = path.trim().trim_matches(['\'', '"']);
                if path == "src/assets" || path.starts_with("src/assets/") {
                    return true;
                }
            }
        }
    }
    false
}
