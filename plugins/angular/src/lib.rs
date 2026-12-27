//! Angular: each project of an Angular workspace built and tested as the
//! Angular CLI builds and tests it, with the CLI its own installation
//! holds.
mod assets;
mod plugin;

frontseat_plugin::serve!(plugin::ANGULAR.with_plan(plugin::plan));

#[cfg(test)]
frontseat_plugin_test::readme_says_the_options!();
