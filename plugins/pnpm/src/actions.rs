use crate::manifest::Install;
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::{join, literal};

/// The action that fills pnpm's store, which the install reads.
const FETCH: &str = frontseat_plugin::kinds::FETCH;
/// The directory the install leaves at the workspace's root: what the
/// install provides.
pub(super) const INSTALLED: &str = "node_modules/";
/// pnpm's store and its cache of what the registry says, beside the
/// install rather than the user's.
const STORE: &str = ".pnpm-store";
const CACHE: &str = ".pnpm-cache";

/// Pin the same worker registry on both pnpm commands.
fn pnpm(arguments: &[&str]) -> Command {
    Command::new(
        [
            "node",
            "--input-type=commonjs",
            "-e",
            include_str!("registry.cjs"),
        ]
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

pub(super) fn of(repo: &Repository, install: &Install) -> Vec<Action> {
    // What pnpm reads to install: the manifests, the lock, the workspace's
    // settings, its .npmrc, the patches its patchedDependencies apply and
    // the tarballs of the workspace a package depends on by `file:`,
    // which the fetch checks by their integrity and the install reads.
    let mut read: Vec<Input> = ["package.json", "pnpm-lock.yaml"]
        .into_iter()
        .map(String::from)
        .chain(
            install
                .configured
                .then(|| "pnpm-workspace.yaml".to_string()),
        )
        .chain(install.npmrc.then(|| ".npmrc".to_string()))
        .chain(install.patches.iter().map(String::as_str).map(literal))
        .chain(install.tarballs.iter().map(String::as_str).map(literal))
        .map(Input::source)
        .collect();
    // pnpm fetch ignores member manifests, but takes configuration from
    // the root manifest. Frozen installs validate all importers.
    let common = read.len();
    read.extend(
        install
            .importers
            .iter()
            .map(|importer| Input::source(join(&literal(importer), "package.json"))),
    );
    let fetch_inputs = if install.verify_workspace {
        &read[..]
    } else {
        &read[..common]
    };
    // pnpm fetches every package the lock names into its store, checking
    // each against the lock's integrity, and runs nothing: no dependency's
    // code, and no pnpmfile of the workspace's (`--ignore-pnpmfile`), runs
    // with a network. Only the store and the cache are kept.
    // pnpm 11 keys its verification cache by the workspace manifests.
    // Plain fetch checks an empty project, so an offline install can
    // demand registry metadata that fetch never saved. Check the real
    // workspace when the fetch has all inputs for a frozen install.
    let fetch_command = if install.verify_workspace {
        pnpm(&[
            "install",
            "--frozen-lockfile",
            "--ignore-pnpmfile",
            "--ignore-scripts",
        ])
    } else {
        pnpm(&["fetch", "--ignore-pnpmfile", "--ignore-scripts"])
    };
    let fetch = Action::new(FETCH, fetch_command)
        .tool("node")
        .tool("pnpm")
        .inputs(fetch_inputs.iter().cloned())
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
    // It loads the workspace's pnpmfile, whose checksum the lock holds,
    // and what that requires beside it: the files of its directory, or,
    // for one at the root, the root's own, and not the whole workspace,
    // which every edit would install again.
    let mut beside: Vec<String> = Vec::new();
    for pnpmfile in &install.pnpmfiles {
        let directory = pnpmfile
            .rsplit_once('/')
            .map_or("", |(directory, _)| directory);
        for pattern in [
            literal(pnpmfile),
            if directory.is_empty() {
                "*".to_string()
            } else {
                join(&literal(directory), "**")
            },
        ] {
            if !beside.contains(&pattern) {
                beside.push(pattern);
            }
        }
    }
    // It copies into the install every file of a directory a package
    // depends on by `file:`, and of a workspace package another injects,
    // and copies what is there in silence, so each is given whole; the
    // fetch is given none, since pnpm fetches nothing for one.
    for directory in &install.copied {
        let pattern = join(&literal(directory), "**");
        if !beside.contains(&pattern) {
            beside.push(pattern);
        }
    }
    if !beside.is_empty() {
        // A binding.gyp can make pnpm start node-gyp even with no script
        // in the workspace manifest. Copied dependency packages keep
        // their own binding.gyp and native build policy.
        beside.push("!binding.gyp".into());
        beside.extend(
            install
                .importers
                .iter()
                .map(|importer| format!("!{}", join(&literal(importer), "binding.gyp"))),
        );
    }
    let read = read
        .into_iter()
        .chain(beside.into_iter().map(Input::source))
        .collect();
    let offline_install = frontseat_plugin::javascript::install_action(
        offline,
        &["node", "pnpm"],
        read,
        installed(install),
    );
    install.archives.actions(
        fetch,
        frontseat_plugin::javascript::native_install(repo, offline_install),
    )
}
