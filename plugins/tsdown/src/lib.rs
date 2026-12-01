//! tsdown: a package bundled as tsdown bundles it, with the tsdown its
//! own installation holds.
mod plugin;

frontseat_plugin::serve!(plugin::TSDOWN);

#[cfg(test)]
frontseat_plugin_test::readme_says_the_options!();
