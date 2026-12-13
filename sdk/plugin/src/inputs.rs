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

    /// Select the whole of the repository, as [`Input::whole_repository`]
    /// does, with the files `excerpted` selects, patterns relative to the
    /// repository, given as what [`crate::Plugin::excerpt`] says its tool
    /// reads of each, and not whole.
    pub fn whole_repository_excerpted<I, S>(excerpted: I) -> Self
    where
        I: IntoIterator<Item = S>,
        S: Into<String>,
    {
        Self {
            kind: Some(wire::input::Kind::Repository(WholeRepository {
                excerpted: excerpted.into_iter().map(Into::into).collect(),
                ..Default::default()
            })),
        }
    }

    /// Select the whole of the repository, as [`Input::whole_repository`]
    /// does, saying which files of it the action reads as its own
    /// source where no pattern of its project can name them: `reads`,
    /// patterns relative to the repository ("shared/**"). A file of the
    /// checkout one selects, where another action leaves what it makes
    /// or a generated region not bound into the action covers it, is
    /// refused by name before the action runs, as one its own source
    /// selects there is. They select nothing more.
    pub fn whole_repository_reading<I, S>(reads: I) -> Self
    where
        I: IntoIterator<Item = S>,
        S: Into<String>,
    {
        Self {
            kind: Some(wire::input::Kind::Repository(WholeRepository {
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
