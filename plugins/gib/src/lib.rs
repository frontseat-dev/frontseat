//! Container images built by gib from a Jib build file.
mod actions;
mod build_file;
mod plugin;
mod reference;
mod template;
#[cfg(test)]
mod tests;

frontseat_plugin::serve!(plugin::GibPlugin);

#[cfg(test)]
frontseat_plugin_test::readme_says_the_options!();
