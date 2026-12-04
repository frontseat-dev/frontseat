//! A module planned as the host plans it, for a test: written to disk,
//! analyzed, each evaluation run by the go command the test is given
//! (`spec.frontseat.test.tools`) over what its inputs select, as a
//! worker is given them, and planned from what they printed, round after
//! round, until Plan asks for nothing more.

use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::Evaluation;
use frontseat_plugin_test::{Files, TestContext, TestHost, TestPlugin};
use std::path::PathBuf;

/// A module written to disk for a test, with where the go command keeps
/// what it keeps and where an action is staged, all removed with it.
pub(super) struct Written {
    /// What holds the rest.
    place: PathBuf,
    /// The repository.
    pub(super) repository: PathBuf,
    /// Where every action is staged: the one root an action runs at.
    pub(super) root: PathBuf,
    /// What the go command keeps: its cache and its GOPATH.
    pub(super) kept: PathBuf,
}

impl Drop for Written {
    fn drop(&mut self) {
        let _ = std::fs::remove_dir_all(&self.place);
    }
}

impl Written {
    /// Writes each file, by its path in the repository.
    pub(super) fn new(name: &str, files: &[(&str, &str)]) -> Self {
        let place = std::env::temp_dir().join(format!("go-plugin-{name}-{}", std::process::id()));
        let _ = std::fs::remove_dir_all(&place);
        let repository = place.join("repository");
        for (path, content) in files {
            let at = repository.join(path);
            std::fs::create_dir_all(at.parent().unwrap()).unwrap();
            std::fs::write(at, content).unwrap();
        }
        let root = place.join("root");
        std::fs::create_dir_all(&root).unwrap();
        // The root as the go command names it: wherever the temporary
        // directory is, through any link.
        let root = std::fs::canonicalize(root).unwrap();
        let kept = place.join("kept");
        Self {
            place: std::fs::canonicalize(&place).unwrap(),
            repository,
            root,
            kept,
        }
    }

    /// The repository as the host reads it.
    pub(super) fn host(&self) -> TestHost {
        TestHost::new(Files::from_dir(&self.repository).unwrap())
    }

    /// A context that tells the plugin the root actions run at.
    pub(super) fn context(&self, context: TestContext) -> TestContext {
        context.root(self.root.to_str().unwrap())
    }

    /// The files an action's inputs select of the repository, as the
    /// host selects them (`Files::selected`).
    pub(super) fn selected(&self, project: &Project, action: &Action) -> Vec<String> {
        Files::from_dir(&self.repository)
            .unwrap()
            .selected(project, action)
    }

    /// Stages what an action's inputs select at the root, and nothing
    /// else, as a worker is given them.
    pub(super) fn stage(&self, files: &[String]) {
        let _ = std::fs::remove_dir_all(&self.root);
        std::fs::create_dir_all(&self.root).unwrap();
        for file in files {
            let at = self.root.join(file);
            std::fs::create_dir_all(at.parent().unwrap()).unwrap();
            std::fs::copy(self.repository.join(file), at).unwrap();
        }
    }

    /// Runs an action's command where it runs, at the root, as the go
    /// command the test is given.
    pub(super) fn run(
        &self,
        project: &Project,
        action: &Action,
        with: &[(&str, &str)],
    ) -> std::process::Output {
        let command = action.command.as_ref().unwrap();
        let (program, arguments) = command.arguments.split_first().unwrap();
        let mut run = if program == "go" {
            crate::programs::go_command(&self.kept)
        } else {
            std::process::Command::new(program)
        };
        let at = self.root.join(&project.root).join(&command.directory);
        std::fs::create_dir_all(&at).unwrap();
        run.args(arguments)
            .envs(&command.environment)
            .envs(with.iter().copied())
            .current_dir(at)
            .output()
            .unwrap()
    }

    /// Analyzes a module and plans it from what its evaluations print,
    /// each run over what it selects: the project, and what Plan answered
    /// last.
    pub(super) fn planned<P: Plugin>(
        &self,
        plugin: &TestPlugin<P>,
        context: &TestContext,
        root: &str,
    ) -> (Project, Vec<Action>) {
        self.planned_with(plugin, context, root, &[])
    }

    /// planned, with each evaluation run in an environment that holds
    /// these besides what its command says.
    pub(super) fn planned_with<P: Plugin>(
        &self,
        plugin: &TestPlugin<P>,
        context: &TestContext,
        root: &str,
        with: &[(&str, &str)],
    ) -> (Project, Vec<Action>) {
        let (project, answered) = self.answered_with(plugin, context, root, with);
        (project, answered.actions)
    }

    /// The analysis of a module, and the Plan it ends with, as planned_with
    /// makes them.
    pub(super) fn answered_with<P: Plugin>(
        &self,
        plugin: &TestPlugin<P>,
        context: &TestContext,
        root: &str,
        with: &[(&str, &str)],
    ) -> (Project, frontseat_plugin::wire::PlanResponse) {
        let host = self.host();
        let context = self.context(context.clone());
        let project =
            plugin.analyze(&host, &context, &[root]).answered().analyses[0].projects[0].clone();
        let mut evaluations: Vec<Evaluation> = Vec::new();
        let mut asked: Vec<Action> = project.actions.clone();
        for _round in 0..4 {
            for action in asked
                .iter()
                .filter(|action| action.as_evaluation().is_some())
            {
                if evaluations
                    .iter()
                    .any(|evaluation| evaluation.action == action.name)
                {
                    continue;
                }
                self.stage(&self.selected(&project, action));
                let printed = self.run(&project, action, with);
                assert!(
                    printed.status.success(),
                    "{} failed: {}",
                    action.name,
                    String::from_utf8_lossy(&printed.stderr)
                );
                evaluations.push(Evaluation {
                    root: root.into(),
                    action: action.name.clone(),
                    sha256: "0".repeat(64),
                    size: printed.stdout.len() as u64,
                    content: printed.stdout,
                });
            }
            evaluations.sort_by(|a, b| a.action.cmp(&b.action));
            let answered = plugin.plan(&host, &context, root, &evaluations).answered();
            let further = answered.actions.iter().any(|action| {
                action.as_evaluation().is_some()
                    && !evaluations
                        .iter()
                        .any(|evaluation| evaluation.action == action.name)
            });
            if !further {
                return (project, answered);
            }
            asked = answered.actions;
        }
        panic!("Plan asked for evaluations past the rounds there are");
    }
}
