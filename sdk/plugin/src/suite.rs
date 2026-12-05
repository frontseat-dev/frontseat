//! A test suite run over an install another plugin provides, as a
//! framework's plugin declares one: Jest over what npm, Yarn or pnpm
//! installs, pytest over what uv installs.

use crate::{Action, Analysis, Coordinate, Handoff, Origin, Project, Requirement};

/// What a framework's plugin finds at `root`: one project of its `kind`,
/// named `name`, whose manifest is `manifest`, requiring `installation`,
/// which no lock gives a version, and whose one action Analyze declares
/// is `test` (or the evaluation its test is planned from), always
/// arranged so that the plugin holds what it is handed to the install.
/// The host requires a requirement to say the line it is said on; no
/// line of the manifest says it, and it is said of the file, from 1.
pub fn over(
    root: &str,
    name: String,
    kind: &str,
    manifest: String,
    installation: Coordinate,
    test: Action,
) -> Analysis {
    let requirement = Requirement {
        outside: false,
        coordinate: Some(installation),
        origin: Some(Origin {
            path: manifest.clone(),
            line: 1,
        }),
        version: String::new(),
    };
    Analysis {
        projects: vec![Project {
            root: root.into(),
            name,
            kind: kind.into(),
            manifest,
            requires: vec![requirement],
            always_arranged: true,
            actions: vec![test],
            ..Default::default()
        }],
        ..Default::default()
    }
}

/// Whether a suite whose actions to arrange are `actions` is handed
/// `installation` alone, at its own root (`.`): one of another project,
/// or placed elsewhere, is another environment than its own.
pub fn handed_its_own(actions: &[String], handed: &[Handoff], installation: &Coordinate) -> bool {
    actions == [crate::kinds::TEST]
        && handed.len() == 1
        && handed[0].coordinate.as_ref() == Some(installation)
        && handed[0].into == "."
}
