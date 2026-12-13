//! Crossplane Configurations, each built into a package, and its examples
//! validated against its own definitions; and Crossplane projects, each
//! built into a package of its APIs and its functions, and pushed by a
//! release.
mod actions;
mod manifest;
mod plugin;
mod project;
mod validated;

frontseat_plugin::serve!(plugin::CrossplanePlugin);

#[cfg(test)]
frontseat_plugin_test::readme_says_the_options!();
