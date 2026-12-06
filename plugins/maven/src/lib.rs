//! Maven projects: each directory that holds a pom.xml, planned from what
//! Maven says of its reactor, built and tested by Maven.
mod actions;
mod plan;
mod plugin;
mod reactor;
mod report;
#[cfg(test)]
mod tests;

frontseat_plugin::serve!(plugin::MavenPlugin);

#[cfg(test)]
frontseat_plugin_test::readme_says_the_options!();
