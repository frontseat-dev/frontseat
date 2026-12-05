use crate::manifest::Install;
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::join;

/// The action that fills Yarn's cache, which the install reads.
const FETCH: &str = frontseat_plugin::kinds::FETCH;
/// The directory the install leaves at the workspace's root: what the
/// install provides.
pub(super) const INSTALLED: &str = "node_modules/";
/// Yarn's cache, in the install's own directory rather than the user's.
const CACHE: &str = ".yarn/cache/";

/// Yarn, as every action runs it: the Yarn mise.toml pins, never a
/// release `.yarnrc.yml` vendors (`yarnPath`); its cache beside the
/// install; the registry the worker names, as it names its mirror, since
/// an action's own variable would be set over the worker's (else what
/// `.yarnrc.yml` names, which is npm's registry or Yarn's name for it);
/// every archive checked against the lock's checksum and every
/// certificate verified, whatever `.yarnrc.yml` or `.env.yarn` say, a
/// variable of Yarn's own taking the place of both; and nothing sent
/// anywhere else.
fn yarn(arguments: &[&str]) -> Command {
    [
        ("YARN_IGNORE_PATH", "1"),
        ("YARN_ENABLE_GLOBAL_CACHE", "false"),
        ("YARN_CACHE_FOLDER", CACHE.trim_end_matches('/')),
        ("YARN_ENABLE_TELEMETRY", "false"),
        ("YARN_CHECKSUM_BEHAVIOR", "throw"),
        ("YARN_ENABLE_STRICT_SSL", "true"),
    ]
    .into_iter()
    .fold(
        Command::new(["yarn"].into_iter().chain(arguments.iter().copied())),
        |command, (name, value)| command.env(name, value),
    )
}

/// Yarn can normalize each manifest even during an immutable install
/// with its build step skipped. Replace the read-only CAS entries with
/// writable files in this action's directory, without changing the
/// package paths that Yarn and its dependencies see.
fn writable_manifests(mut command: Command, manifests: &[String]) -> Command {
    command.arguments = ["node", "-e", include_str!("writable-manifests.cjs")]
        .into_iter()
        .map(String::from)
        .chain([manifests.len().to_string()])
        .chain(manifests.iter().cloned())
        .chain(command.arguments)
        .collect();
    command
}

/// What the install leaves: the root's `node_modules` and each
/// workspace's, where Yarn keeps what it could not hoist, each optional.
pub(super) fn installed(install: &Install) -> Vec<String> {
    [INSTALLED.to_string()]
        .into_iter()
        .chain(
            install
                .workspaces
                .iter()
                .map(|workspace| join(workspace, INSTALLED)),
        )
        .collect()
}

pub(super) fn of(install: &Install) -> Vec<Action> {
    // What Yarn reads to install: the manifests, the lock, its settings
    // and the patches a patch: resolution applies.
    let read: Vec<Input> = ["package.json", "yarn.lock", ".yarn/patches/**"]
        .into_iter()
        .map(String::from)
        .chain(install.configured.then(|| ".yarnrc.yml".to_string()))
        .chain(install.manifests.iter().cloned())
        .map(Input::source)
        .collect();
    let manifests: Vec<String> = std::iter::once("package.json".into())
        .chain(
            install
                .workspaces
                .iter()
                .map(|workspace| join(workspace, "package.json")),
        )
        .collect();
    // Yarn fetches every package the lock names into its cache, checking
    // each against the lock's checksum, and builds nothing: no
    // dependency's code runs with a network. Only the cache is kept.
    let fetch = Action::new(
        FETCH,
        writable_manifests(
            yarn(&["install", "--immutable", "--mode=skip-build"]),
            &manifests,
        ),
    )
    .tool("node")
    .tool("yarn")
    .inputs(read.clone())
    .output(Output::optional(CACHE))
    .fetch();
    // The install runs offline from that cache, refusing a lock that no
    // longer matches the manifests and a cache that would change. Yarn
    // owns the layout and what it builds; a workspace keeps the packages
    // Yarn could not hoist in a node_modules of its own.
    // Yarn is started by the pinned Node, so that node-gyp builds a
    // native module offline against that Node's own headers.
    let offline = frontseat_plugin::javascript::with_node_headers(
        yarn(&["install", "--immutable", "--immutable-cache"]).env("YARN_ENABLE_NETWORK", "false"),
    );
    let install = frontseat_plugin::javascript::install_action(
        writable_manifests(offline, &manifests),
        &["node", "yarn"],
        read,
        installed(install),
    );
    vec![fetch, install]
}
