//! esbuild: a package bundled as its build script runs esbuild, with the
//! esbuild its own installation holds.
mod plugin;

frontseat_plugin::serve!(plugin::ESBUILD);

#[cfg(test)]
frontseat_plugin_test::readme_says_the_options!();
