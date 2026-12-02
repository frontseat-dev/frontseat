//! A uv workspace's tests, run by pytest over the workspace's install.
mod collection;
mod plugin;

frontseat_plugin::serve!(plugin::PytestPlugin);

#[cfg(test)]
frontseat_plugin_test::readme_says_the_options!();
