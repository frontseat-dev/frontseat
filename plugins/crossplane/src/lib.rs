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

/// What the plugin answers of the files' root, analysed with the
/// crossplane the fixtures pin: the tests' one way to analyse.
#[cfg(test)]
fn analyzed(
    files: frontseat_plugin_test::Files,
    root: &str,
) -> frontseat_plugin_test::Answer<frontseat_plugin::AnalyzeResponse> {
    use frontseat_plugin::prelude::Profile;
    let plugin = frontseat_plugin_test::TestPlugin::new(served());
    let context = plugin
        .context(Profile::Development)
        .tool("crossplane", "2.5.0");
    plugin.analyze(
        &frontseat_plugin_test::TestHost::new(files),
        &context,
        &[root],
    )
}
