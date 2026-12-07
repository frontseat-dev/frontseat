//! OpenAPI specs as projects: a spec, and every file its references
//! reach, handed to whatever requires it.
#[cfg(test)]
mod differential;
mod plugin;
mod refs;
mod spec;
mod tree;

frontseat_plugin::serve!(plugin::OpenApiPlugin);

#[cfg(test)]
frontseat_plugin_test::readme_says_the_options!();
