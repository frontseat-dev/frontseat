//! Vite: a package built as `vite build` builds it and tested as Vitest
//! tests it, with the Vite and Vitest its own installation holds.
mod cli;
mod plugin;

frontseat_plugin::serve!(plugin::VITE);

#[cfg(test)]
frontseat_plugin_test::readme_says_the_options!();
