use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::beneath;

use crate::actions::{self, DOTNET};
use crate::project;

pub(crate) struct DotnetPlugin;

/// The project files the plugin finds a project by: C#'s and F#'s.
const PROJECT_FILES: [&str; 2] = ["*.csproj", "*.fsproj"];

impl Plugin for DotnetPlugin {
    fn describe(&self) -> Description {
        Description {
            name: "dotnet".into(),
            interests: PROJECT_FILES.iter().map(|p| format!("**/{p}")).collect(),
            ..Default::default()
        }
    }

    /// A directory that holds a project file is a .NET project, named as
    /// its file is. What it is made of only MSBuild says: Analyze declares
    /// the evaluation of its restore graph, given the whole repository and
    /// the MSBuild SDKs it names, which a fetch brings first, read from the
    /// project file and those it references as they stand. A directory of
    /// two project files is refused by name.
    fn analyze(&self, repo: &Repository, root: &str) -> Result<Analysis, Error> {
        let files = repo.glob(root, &PROJECT_FILES)?;
        let manifest = match files.as_slice() {
            [] => return Ok(Analysis::default()),
            [one] => one.clone(),
            [first, ..] => return Err(Error::not_served(
                "several-projects",
                format!("the directory holds {} project files", files.len()),
            )
            .at(first)
            .help(
                "Keep one project file in a directory: MSBuild builds a directory's one project.",
            )),
        };
        repo.pinned(DOTNET, &manifest)?;
        let mut looked = project::Above::default();
        let global = project::global_json(repo, root, &mut looked)?;
        let sdks = project::sdks_of(
            repo,
            std::slice::from_ref(&manifest),
            global.as_ref(),
            &mut looked,
        )?;
        // What the .NET SDK and NuGet read above the project, from where it
        // runs: staged for each of its actions where it is. What is beside
        // the project is an input of its fetch.
        let mut above = looked.nuget_configs(repo, root)?;
        above.extend(global.as_ref().map(|(path, _)| path.clone()));
        let (own, above): (Vec<String>, Vec<String>) = above
            .into_iter()
            .partition(|path| beneath(root, path).is_some());
        let own: Vec<String> = own
            .iter()
            .filter_map(|path| beneath(root, path).map(String::from))
            .collect();
        let mut actions = Vec::new();
        let fetched = !sdks.is_empty();
        if fetched {
            actions.push(actions::fetch_sdks(&sdks, &own));
        }
        actions.push(actions::evaluate_restore(repo, root, &manifest, fetched)?);
        let name = actions::file_name(&manifest);
        let name = name.rsplit_once('.').map_or(name, |(stem, _)| stem);
        Ok(Analysis {
            projects: vec![Project {
                root: root.into(),
                kind: "dotnet-project".into(),
                name: name.into(),
                manifest,
                actions,
                workspace_files: above,
                ..Default::default()
            }],
            ..Default::default()
        })
    }

    fn plan(
        &self,
        repo: &Repository,
        root: &str,
        evaluations: &[frontseat_plugin::Evaluation],
    ) -> Result<frontseat_plugin::Plan, Error> {
        let files = repo.glob(root, &PROJECT_FILES)?;
        let Some(manifest) = files.first() else {
            return Err(Error::new(
                Code::FailedPrecondition,
                "no-project",
                format!("no project file is at {root:?} to plan"),
            )
            .help("Plan only a project the plugin found."));
        };
        crate::plan::plan(repo, root, manifest, evaluations)
    }
}
