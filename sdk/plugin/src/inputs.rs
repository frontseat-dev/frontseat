//! Explicit constructors for the protobuf input variants.
use crate::{wire, Coordinate, DependencyInput, ExportRef, Input, WholeRepository};

impl Coordinate {
    /// A produced file named by its path from the repository root.
    pub fn file(path: impl Into<String>) -> Self {
        Self {
            ecosystem: "file".into(),
            name: path.into(),
        }
    }
}

impl Input {
    /// Select source files by pattern, without interpreting reference prefixes.
    pub fn source(pattern: impl Into<String>) -> Self {
        Self {
            kind: Some(wire::input::Kind::Source(pattern.into())),
        }
    }

    /// Select source files by pattern, as `source` does, and beneath
    /// every directory whose name begins with a dot within what it
    /// selects too, as the go command's `//go:embed all:` takes them
    /// (`Input.source_all`).
    pub fn source_all(pattern: impl Into<String>) -> Self {
        Self {
            kind: Some(wire::input::Kind::SourceAll(pattern.into())),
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

    /// Read all project requirements' workspace handoffs at this placement.
    pub fn dependencies(into: impl Into<String>) -> Self {
        Self {
            kind: Some(wire::input::Kind::Dependency(DependencyInput {
                selection: Some(wire::dependency_input::Selection::All(
                    wire::AllRequirements {},
                )),
                into: into.into(),
                excerpted: Vec::new(),
            })),
        }
    }

    /// Read one declared requirement's workspace handoffs at this placement.
    pub fn dependency(coordinate: Coordinate, into: impl Into<String>) -> Self {
        Self {
            kind: Some(wire::input::Kind::Dependency(DependencyInput {
                selection: Some(wire::dependency_input::Selection::Coordinate(coordinate)),
                into: into.into(),
                excerpted: Vec::new(),
            })),
        }
    }

    /// Select the whole of the repository, every file with its content,
    /// as every other action sees it: an action that reaches no network
    /// is kept by what its tool is seen to read of it, so stage it for a
    /// tool that reads what only it knows, as an evaluation is. A fetch is
    /// never given it. Nothing of its version control is given.
    pub fn whole_repository() -> Self {
        Self {
            kind: Some(wire::input::Kind::Repository(WholeRepository::default())),
        }
    }

    /// Give discovery the repository layout, keeping full contents unless
    /// a pattern selects a plugin excerpt or an empty placeholder.
    pub fn repository_discovery(excerpted: Vec<String>, placeholders: Vec<String>) -> Self {
        Self {
            kind: Some(wire::input::Kind::Repository(WholeRepository {
                excerpted,
                placeholders,
                ..Default::default()
            })),
        }
    }

    /// Select source patterns relative to the repository root. At least
    /// one must be positive. The host checks for conflicting outputs and
    /// generated regions just as it does for project sources.
    pub fn repository_sources<I, S>(reads: I) -> Self
    where
        I: IntoIterator<Item = S>,
        S: Into<String>,
    {
        Self {
            kind: Some(wire::input::Kind::Repository(WholeRepository {
                only_reads: true,
                reads: reads.into_iter().map(Into::into).collect(),
                ..Default::default()
            })),
        }
    }

    /// Select what an export of an action of this project holds
    /// ([`crate::Action::export`]), each file at its path.
    pub fn export(action: impl Into<String>, export: impl Into<String>) -> Self {
        Self {
            kind: Some(wire::input::Kind::Export(ExportRef::new(action, export))),
        }
    }
}
