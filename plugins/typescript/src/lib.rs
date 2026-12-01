//! TypeScript: a package's TypeScript built as `tsc --build` builds it,
//! with the TypeScript its own installation holds.
mod config;
mod plugin;

frontseat_plugin::serve!(plugin::TYPESCRIPT);

#[cfg(test)]
frontseat_plugin_test::readme_says_the_options!();
