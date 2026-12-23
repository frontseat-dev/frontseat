//! Run Playwright Test from a package's own installation.
mod plugin;

frontseat_plugin::serve!(plugin::PLAYWRIGHT);

#[cfg(test)]
frontseat_plugin_test::readme_says_the_options!();
