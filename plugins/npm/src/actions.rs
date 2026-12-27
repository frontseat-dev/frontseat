use frontseat_plugin::prelude::*;

/// The action that fills npm's cache, which the install reads.
const FETCH: &str = frontseat_plugin::kinds::FETCH;
/// The action that installs a package, and the directory it leaves:
/// what the package provides.
pub(super) const INSTALL: &str = "install";
pub(super) const INSTALLED: &str = "node_modules/";

pub(super) fn of(
    repo: &Repository,
    archives: &frontseat_plugin::javascript::Archives,
) -> Vec<Action> {
    // npm ci checks the native lock's SRI. `npm cache add URL` cannot be
    // told that SRI, so fetching one URL that way would lose the check.
    // Only the cache survives; no dependency code runs with a network.
    // npm skips an optional dependency it could not bring and succeeds;
    // the fetch fails then, so that no cache short of what this platform
    // installs is kept.
    let fetch = Action::new(
        FETCH,
        Command::new([
            "node",
            "--input-type=commonjs",
            "-e",
            include_str!("fetch.cjs"),
            "ci",
            "--ignore-scripts",
            "--no-audit",
            "--no-fund",
        ]),
    )
    .tool("node")
    .inputs(["package.json", "package-lock.json"].map(Input::source))
    .output(Output::optional("~/.npm/_cacache/"))
    .fetch();
    // npm owns layout, optional/platform dependencies and dependency install
    // hooks. They run without a network and leave only node_modules.
    let command = Command::new(["npm", "ci", "--offline", "--no-audit", "--no-fund"]);
    let install = Action::new(INSTALL, command)
        .tool("node")
        .inputs([
            Input::source("package.json"),
            Input::source("package-lock.json"),
            Input::output(FETCH),
        ])
        .output(Output::optional(INSTALLED));
    // npm may omit every dependency for this platform, or have none to
    // install. It owns that decision; absent optional outputs stay absent.
    archives.actions(
        fetch,
        frontseat_plugin::javascript::native_install(repo, install),
    )
}
