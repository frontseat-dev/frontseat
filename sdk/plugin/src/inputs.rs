//! Explicit constructors for the protobuf input variants.
use crate::{wire, Coordinate, DependencyInput, Input};

impl Input {
    /// Select source files by pattern, without interpreting reference prefixes.
    pub fn source(pattern: impl Into<String>) -> Self {
        Self {
            kind: Some(wire::input::Kind::Source(pattern.into())),
        }
    }

    /// Select a source input set declared by this project.
    pub fn set(name: impl Into<String>) -> Self {
        Self {
            kind: Some(wire::input::Kind::InputSet(name.into())),
        }
    }

    /// Select a declared output, or an action for all its outputs, without a colon.
    pub fn output(name: impl Into<String>) -> Self {
        Self {
            kind: Some(wire::input::Kind::Output(name.into())),
        }
    }

    /// Give the action a file the plugin wrote, at a path relative to its
    /// project: what its tool reads that is no source, and that the plugin
    /// knows whole when it says the action. It is part of what the action
    /// is.
    pub fn file(path: impl Into<String>, content: impl Into<Vec<u8>>) -> Self {
        Self {
            kind: Some(wire::input::Kind::File(wire::File {
                path: path.into(),
                content: content.into(),
                executable: false,
            })),
        }
    }

    /// Read all project requirements' workspace handoffs at this placement.
    pub fn dependencies(into: impl Into<String>) -> Self {
        Self {
            kind: Some(wire::input::Kind::Dependency(DependencyInput {
                selection: Some(wire::dependency_input::Selection::All(
                    wire::AllRequirements {},
                )),
                into: into.into(),
            })),
        }
    }

    /// Read one declared requirement's workspace handoffs at this placement.
    pub fn dependency(coordinate: Coordinate, into: impl Into<String>) -> Self {
        Self {
            kind: Some(wire::input::Kind::Dependency(DependencyInput {
                selection: Some(wire::dependency_input::Selection::Coordinate(coordinate)),
                into: into.into(),
            })),
        }
    }
}
