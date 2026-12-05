//! The Cargo plugin: discovers Rust packages and declares cargo's actions.
mod actions;
mod inputs;
mod lock;
mod manifest;
mod metadata;
mod plugin;

frontseat_plugin::serve!(plugin::CargoPlugin);

#[cfg(test)]
mod composition_tests;

#[cfg(test)]
frontseat_plugin_test::readme_says_the_options!();
