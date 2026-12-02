//! A uv workspace, fetched with uv's own sync and installed offline.
mod actions;
mod lock;
mod manifest;
mod plugin;

frontseat_plugin::serve!(plugin::UvPlugin);

#[cfg(test)]
frontseat_plugin_test::readme_says_the_options!();
