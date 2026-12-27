//! Static Storybook sites built by the CLI in a standalone or shared pnpm installation.
mod plugin;

frontseat_plugin::serve!(plugin::STORYBOOK);

#[cfg(test)]
frontseat_plugin_test::readme_says_the_options!();
