//! Reference Go plugin: discovers modules and declares Go tool actions.
mod actions;
mod duration;
mod excerpt;
#[macro_use]
mod generate;
mod graph;
mod inputs;
mod link;
mod listed;
mod manifest;
mod plugin;
mod programs;
mod vet;
mod work;

frontseat_plugin::serve!(plugin::GoPlugin);

#[cfg(test)]
mod composition_tests;
#[cfg(test)]
mod excerpt_tests;
#[cfg(test)]
mod generate_tests;
#[cfg(test)]
mod go_command_tests;
#[cfg(test)]
mod link_tests;
#[cfg(test)]
mod listed_tests;
#[cfg(test)]
mod vet_tests;
#[cfg(test)]
mod work_tests;

#[cfg(test)]
frontseat_plugin_test::readme_says_the_options!();
