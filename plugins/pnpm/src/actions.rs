use crate::manifest::Install;
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::join;

/// The action that fills pnpm's store, which the install reads.
const FETCH: &str = frontseat_plugin::kinds::FETCH;
/// The directory the install leaves at the workspace's root: what the
/// install provides.
pub(super) const INSTALLED: &str = "node_modules/";
/// pnpm's store and its cache of what the registry says, beside the
/// install rather than the user's.
const STORE: &str = ".pnpm-store";
const CACHE: &str = ".pnpm-cache";

/// pnpm, as every action runs it: its store and cache beside the install.
fn pnpm(arguments: &[&str]) -> Command {
    Command::new(
        ["pnpm"]
            .into_iter()
            .chain(arguments.iter().copied())
            .chain(["--store-dir", STORE, "--cache-dir", CACHE]),
    )
}

/// What the install leaves: the root's `node_modules` and each
/// package's, where pnpm links what it depends on, each optional.
pub(super) fn installed(install: &Install) -> Vec<String> {
    [INSTALLED.to_string()]
        .into_iter()
        .chain(
            install
                .importers
                .iter()
                .map(|importer| join(importer, INSTALLED)),
        )
        .collect()
}

pub(super) fn of(install: &Install) -> Vec<Action> {
    // What pnpm reads to install: the manifests, the lock, the workspace's
    // settings and the patches its patchedDependencies apply.
    let read: Vec<Input> = ["package.json", "pnpm-lock.yaml", "patches/**"]
        .into_iter()
        .map(String::from)
        .chain(
            install
                .configured
                .then(|| "pnpm-workspace.yaml".to_string()),
        )
        .chain(
            install
                .importers
                .iter()
                .map(|importer| join(importer, "package.json")),
        )
        .map(Input::source)
        .collect();
    // pnpm fetches every package the lock names into its store, checking
    // each against the lock's integrity, and runs nothing: no dependency's
    // code runs with a network. Only the store and the cache are kept.
    let fetch = Action::new(FETCH, pnpm(&["fetch"]))
        .tool("node")
        .tool("pnpm")
        .inputs(read.clone())
        .output(Output::optional(format!("{STORE}/")))
        .output(Output::optional(format!("{CACHE}/")))
        .fetch();
    // The install runs offline from that store, refusing a lock that no
    // longer matches the manifests. pnpm owns the layout and what it
    // builds, started by the pinned Node, so that a native module is
    // built offline against that Node's own headers.
    let offline = frontseat_plugin::javascript::with_node_headers(pnpm(&[
        "install",
        "--offline",
        "--frozen-lockfile",
    ]));
    let install = frontseat_plugin::javascript::install_action(
        offline,
        &["node", "pnpm"],
        read,
        installed(install),
    );
    vec![fetch, install]
}
