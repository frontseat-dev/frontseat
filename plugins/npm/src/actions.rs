use frontseat_plugin::prelude::*;

/// The action that fills npm's cache, which the install reads.
const FETCH: &str = frontseat_plugin::kinds::FETCH;
/// The action that installs a package, and the directory it leaves:
/// what the package provides.
pub(super) const INSTALL: &str = "install";
pub(super) const INSTALLED: &str = "node_modules/";

pub(super) fn of() -> Vec<Action> {
    // npm ci checks the native lock's SRI. `npm cache add URL` cannot be
    // told that SRI, so fetching one URL that way would lose the check.
    // Only the cache survives; no dependency code runs with a network.
    let fetch = Action::new(
        FETCH,
        Command::new(["npm", "ci", "--ignore-scripts", "--no-audit", "--no-fund"]),
    )
    .tool("node")
    .inputs(["package.json", "package-lock.json"].map(Input::source))
    .output(Output::optional("~/.npm/_cacache/"))
    .fetch();
    // npm owns layout, optional/platform dependencies and dependency install
    // hooks. They run without a network and leave only node_modules. npm
    // is started by the pinned Node, so that node-gyp builds a native
    // module offline against that Node's own headers; each package's own
    // install script chooses whether to build, as it does for a developer:
    // told to build from source, sharp 0.34 builds with what only its own
    // development installs, and fails.
    let mut offline = frontseat_plugin::javascript::with_node_headers(Command::new([
        "npm",
        "ci",
        "--offline",
        "--no-audit",
        "--no-fund",
    ]));
    offline.environment.remove("npm_config_build_from_source");
    let install = Action::new(INSTALL, offline)
        .tool("node")
        .inputs([
            Input::source("package.json"),
            Input::source("package-lock.json"),
            Input::output(FETCH),
        ])
        .output(Output::optional(INSTALLED));
    // npm may omit every dependency for this platform, or have none to
    // install. It owns that decision; absent optional outputs stay absent.
    vec![fetch, install]
}
