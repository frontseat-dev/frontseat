//! What an action's command writes for the host to fill: each stands
//! for one thing of the release the action is built for, in its
//! arguments or in a value of its environment. A versioned action
//! ([`crate::Action::versioned`]) can name its own version, tag, commit
//! and unit, and a project's version. A publisher receives the four
//! values of its unit and the publication inputs documented below.
//!
//! ```
//! use frontseat_plugin::{placeholders, Action, Command};
//!
//! let pack = Action::new(
//!     "pack",
//!     Command::new(["tool", "pack"]).env("PACKAGE_VERSION", placeholders::VERSION),
//! )
//! .versioned();
//! assert!(pack.versioned);
//! ```
//!
//! Only the build a release makes for production is given what was
//! planned, or, for a unit the release holds, its last release; every
//! other build is given "0.0.0-dev" for the version and
//! nothing for the rest, the same each time, so that the action is
//! built once. A tool that reads its version from a file is given it by
//! the action's command, which writes that file from one of these.
//!
//! What is filled in is data: a tag is whatever the repository's catalog
//! says a tag is. Give each to the tool as an argument or an environment
//! value of its own, as above, and never inside text a shell reads as a
//! program.

/// The version released: "1.4.0".
pub const VERSION: &str = "{frontseat.version}";
/// The release version of a declared workspace requirement's provider.
pub fn project_version(dependency: &crate::Coordinate) -> Option<String> {
    let ecosystem = &dependency.ecosystem;
    let name = &dependency.name;
    if ecosystem.contains(':')
        || [ecosystem, name]
            .iter()
            .any(|s| s.is_empty() || s.contains(['{', '}']) || s.chars().any(char::is_control))
    {
        return None;
    }
    Some(format!("{{frontseat.version:{ecosystem}:{name}}}"))
}

/// The tag the release is given: "greet/v1.4.0".
pub const TAG: &str = "{frontseat.tag}";
/// The commit the release is planned at.
pub const COMMIT: &str = "{frontseat.commit}";
/// The unit released, as an entity: "component:lab/greet".
pub const UNIT: &str = "{frontseat.unit}";
/// What publishes is given, as an argument by itself: each file the
/// unit's packages left, at `<namespace>/<name>/<its name>` of its
/// Component, and `checksums.txt`, which names each by its base name,
/// an argument each, in the order of their paths. A release whose unit would give two of one base name,
/// which a forge's release could not both hold, is refused before it
/// tags.
pub const ARTIFACTS: &str = "{frontseat.artifacts}";
/// What publishes is given: a file that holds the unit's release notes.
pub const NOTES: &str = "{frontseat.notes}";
/// What publishes is given: where the unit's repository was brought
/// from, as its version control system names it.
pub const REMOTE: &str = "{frontseat.remote}";
/// What publishes is given: "true" where the release is a prerelease,
/// "false" where it is not.
pub const PRERELEASE: &str = "{frontseat.prerelease}";
/// What publishes is given where it is given files of its own
/// ([`crate::Action::file`]): the directory they are written in, beside
/// the directory of the artifacts and never among them, as
/// `{frontseat.files}/settings.xml`.
pub const FILES: &str = "{frontseat.files}";

#[test]
fn shipping_requires_a_coordinate_that_fits_one_placeholder() {
    let dependency = |name: &str| crate::Coordinate {
        ecosystem: "maven".into(),
        name: name.into(),
    };
    for name in ["", "foo}", "{bar", "foo\nbar"] {
        assert!(project_version(&dependency(name)).is_none());
    }
    assert_eq!(
        project_version(&dependency("example:lib")).as_deref(),
        Some("{frontseat.version:maven:example:lib}")
    );
}
