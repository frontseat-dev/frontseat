use frontseat_plugin::javascript::{self, Package, WorkspaceRunner};
use frontseat_plugin::kinds;
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::join;

pub(crate) const STORYBOOK: WorkspaceRunner = WorkspaceRunner {
    configured,
    actions,
    allow_unlisted: false,
    name: "storybook",
    tool: "Storybook",
    kind: "storybook-site",
    dependency: "storybook",
    test_report: None,
};

// Storybook resolves its main module with any of these extensions. The
// installed CLI chooses which to load when several files are present.
const MAIN: [&str; 8] = [
    ".storybook/main.js",
    ".storybook/main.mjs",
    ".storybook/main.cjs",
    ".storybook/main.jsx",
    ".storybook/main.ts",
    ".storybook/main.mts",
    ".storybook/main.cts",
    ".storybook/main.tsx",
];

const SITE: &str = "storybook-static";

fn configured(repo: &Repository, root: &str) -> Result<bool, Error> {
    Ok(!repo.glob(root, &MAIN)?.is_empty())
}

fn actions(
    repo: &Repository,
    root: &str,
    package: &Package,
    installation: &Package,
    up: &str,
) -> Result<Vec<Action>, Error> {
    if (package.depends_on("@storybook/angular") || installation.depends_on("@storybook/angular"))
        && repo.read(&join(root, "angular.json"))?.is_some()
    {
        return Ok(Vec::new());
    }

    // The CLI loads executable configuration. It alone knows the stories,
    // addons and static directories. The whole repository omits hidden
    // directories, so include the main module and its siblings explicitly.
    let command = javascript::workspace_entry(
        "storybook",
        ["build", "--output-dir", SITE, "--disable-telemetry"],
        up,
        package.depends_on("storybook"),
    );
    let site = javascript::observed(kinds::COMPILE, command, installation)
        .inputs([
            Input::source(".storybook/**"),
            Input::source("!.storybook/**/node_modules/**"),
        ])
        .output(Output::required(format!("{SITE}/")));
    let mut actions = vec![site];
    if repo.profile()? == Profile::Production {
        actions.push(actions[0].archive(kinds::PACKAGE, "storybook-static.tar", &[SITE]));
    }
    Ok(actions)
}

#[cfg(test)]
mod tests;
