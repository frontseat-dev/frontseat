//! .NET projects: each directory that holds a C# or F# project file,
//! planned from what MSBuild says of it, built and tested by
//! the .NET SDK.
mod actions;
mod plan;
mod plugin;
mod project;
#[cfg(test)]
mod tests;

frontseat_plugin::serve!(plugin::DotnetPlugin);

#[cfg(test)]
frontseat_plugin_test::readme_says_the_options!();
