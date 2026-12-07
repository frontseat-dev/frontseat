//! Go generated from an OpenAPI spec by openapi-generator, committed
//! and held to what the generator writes.
mod config;
mod plugin;

frontseat_plugin::serve!(plugin::GeneratorPlugin);

#[cfg(test)]
frontseat_plugin_test::readme_says_the_options!();
