//! Run Playwright Test from a standalone or shared pnpm installation.
mod plugin;

frontseat_plugin::serve!(plugin::PLAYWRIGHT.with_plan(plugin::plan));

#[cfg(test)]
frontseat_plugin_test::readme_says_the_options!();
