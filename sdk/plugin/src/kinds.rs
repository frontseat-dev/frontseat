//! The kinds plugins name their actions by, so that a run asked for one
//! (`--only lint`) is given every action of it, whichever plugin declared
//! it. An action is named a kind, or a kind, a slash and what piece of
//! it it is: `generate/sdk`, `package/greet-linux-amd64`.
//!
//! ```
//! use frontseat_plugin::{kinds, Action, Command};
//!
//! let lint = Action::new(kinds::LINT, Command::new(["tool", "lint"])).check();
//! let sdk = Action::new(format!("{}/sdk", kinds::GENERATE), Command::new(["tool", "generate"]));
//! assert_eq!((lint.name.as_str(), sdk.name.as_str()), ("lint", "generate/sdk"));
//! ```

/// What fetches what a project's lock names from outside.
pub const FETCH: &str = "fetch";
/// What asks a project's own tool what the project is made of, for
/// [`crate::Plugin::plan`] to read: no step of a build.
pub const EVALUATE: &str = "evaluate";
/// What checks the source for what its tool finds.
pub const LINT: &str = "lint";
/// What checks the source is formatted as its tool formats it.
pub const FORMAT: &str = "format";
/// What compiles the source.
pub const COMPILE: &str = "compile";
/// What runs tests.
pub const TEST: &str = "test";
/// What makes what a project ships.
pub const PACKAGE: &str = "package";
/// A program to run.
pub const RUN: &str = "run";
/// What publishes what a release shipped.
pub const PUBLISH: &str = "publish";
/// What generates source from a description of it.
pub const GENERATE: &str = "generate";

/// What a plugin answers to arrange actions handed what other projects
/// leave, where its tool finds it as it was left: nothing written beside
/// the actions of the kind given, named it or it and a piece of it, and
/// any other refused by name, said as no action of `whose` that is handed
/// what it reads.
///
/// ```
/// use frontseat_plugin::kinds;
///
/// let package = kinds::handed_as_left(&["package/linux-amd64".into()], kinds::PACKAGE, "an image");
/// assert!(package.unwrap().is_empty());
/// let lint = kinds::handed_as_left(&["lint".into()], kinds::PACKAGE, "an image");
/// assert_eq!(lint.unwrap_err().reason, "unsupported-arrangement");
/// ```
pub fn handed_as_left(
    actions: &[String],
    kind: &str,
    whose: &str,
) -> Result<Vec<crate::File>, crate::Error> {
    let piece = format!("{kind}/");
    match actions
        .iter()
        .find(|action| action.as_str() != kind && !action.starts_with(&piece))
    {
        None => Ok(Vec::new()),
        Some(other) => Err(crate::Error::new(
            crate::Code::InvalidArgument,
            "unsupported-arrangement",
            format!("{other} is no action of {whose} that is handed what it reads"),
        )
        .help(format!("Arrange only the {kind} of {whose}."))),
    }
}
