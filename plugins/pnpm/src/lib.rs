//! A pnpm workspace, fetched into pnpm's store and installed offline.
mod actions;
mod lock;
mod manifest;
mod plugin;

frontseat_plugin::serve!(plugin::PnpmPlugin);

#[cfg(test)]
frontseat_plugin_test::readme_says_the_options!();
