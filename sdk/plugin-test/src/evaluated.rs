//! A project planned as the host plans it, for a test: written to disk,
//! analyzed, each evaluation run by the tool the test is given
//! (`spec.frontseat.test.tools`) over what its inputs select, as a
//! worker is given them, and planned from what they printed, round after
//! round, until Plan asks for nothing more.

use crate::{Answer, Files, TestContext, TestHost, TestPlugin};
use frontseat_plugin::repository::Evaluation;
use frontseat_plugin::{wire, Action, Plugin, Project};
use std::path::{Path, PathBuf};

/// How a program an action names is started: given where the tool keeps
/// what it keeps and the program's name.
type Starting = fn(&Path, &str) -> std::process::Command;

/// A repository written to disk for a test, with where its tool keeps
/// what it keeps and where an action is staged, all removed with it.
pub struct Written {
    /// What holds the rest.
    place: PathBuf,
    /// The repository.
    pub repository: PathBuf,
    /// Where every action is staged: the one root an action runs at.
    pub root: PathBuf,
    /// What the tool keeps: its caches, beneath what the test removes.
    pub kept: PathBuf,
    /// How a program an action names is started.
    starting: Starting,
}

impl Drop for Written {
    fn drop(&mut self) {
        let _ = std::fs::remove_dir_all(&self.place);
    }
}

impl Written {
    /// Writes each file, by its path in the repository, in a place
    /// named for the test and this process.
    ///
    /// # Panics
    ///
    /// Where the files cannot be written.
    #[must_use]
    pub fn new(name: &str, files: &[(&str, &str)]) -> Self {
        Self::of(
            name,
            &files.iter().fold(Files::new(), |held, (path, content)| {
                held.with(path, *content)
            }),
        )
    }

    /// Writes a repository held in memory, as `new` writes its files.
    ///
    /// # Panics
    ///
    /// Where the files cannot be written.
    #[must_use]
    pub fn of(name: &str, files: &Files) -> Self {
        let place =
            std::env::temp_dir().join(format!("frontseat-plugin-{name}-{}", std::process::id()));
        let _ = std::fs::remove_dir_all(&place);
        let repository = place.join("repository");
        for (path, content) in &files.0 {
            let at = repository.join(path);
            std::fs::create_dir_all(at.parent().unwrap()).unwrap();
            std::fs::write(at, content).unwrap();
        }
        let root = place.join("root");
        std::fs::create_dir_all(&root).unwrap();
        // The root as a tool run there names it: wherever the temporary
        // directory is, with every link followed.
        let root = std::fs::canonicalize(root).unwrap();
        let kept = place.join("kept");
        Self {
            place: std::fs::canonicalize(&place).unwrap(),
            repository,
            root,
            kept,
            starting: |_, program| std::process::Command::new(program),
        }
    }

    /// The same, each program an action names started as `starting`
    /// starts it: with what the tool keeps, as the test keeps it.
    #[must_use]
    pub fn starting(mut self, starting: Starting) -> Self {
        self.starting = starting;
        self
    }

    /// The repository as the host reads it.
    ///
    /// # Panics
    ///
    /// Where the repository cannot be read.
    #[must_use]
    pub fn host(&self) -> TestHost {
        TestHost::new(Files::from_dir(&self.repository).unwrap())
    }

    /// A context that tells the plugin the root actions run at.
    ///
    /// # Panics
    ///
    /// Where the root is not UTF-8.
    #[must_use]
    pub fn context(&self, context: TestContext) -> TestContext {
        context.root(self.root.to_str().unwrap())
    }

    /// The files an action's inputs select of the repository, as the
    /// host selects them (`Files::selected`).
    ///
    /// # Panics
    ///
    /// Where the repository cannot be read.
    #[must_use]
    pub fn selected(&self, project: &Project, action: &Action) -> Vec<String> {
        Files::from_dir(&self.repository)
            .unwrap()
            .selected(project, action)
    }

    /// Stages what an action's inputs select at the root, and nothing
    /// else, as a worker is given them.
    ///
    /// # Panics
    ///
    /// Where a file cannot be staged.
    pub fn stage(&self, files: &[String]) {
        let _ = std::fs::remove_dir_all(&self.root);
        std::fs::create_dir_all(&self.root).unwrap();
        for file in files {
            let at = self.root.join(file);
            std::fs::create_dir_all(at.parent().unwrap()).unwrap();
            std::fs::copy(self.repository.join(file), at).unwrap();
        }
    }

    /// Runs an action's command where it runs, at the root, its program
    /// started as `starting` says: the directory of each output beneath
    /// its project made first, as a worker makes it, and each file it is
    /// told (`Action.files`) written where it is told it, relative to its
    /// project as the host writes it, whatever the command's directory.
    ///
    /// # Panics
    ///
    /// Where the action has no command, it cannot be started, or it is
    /// told a file in its home, which this does not stage.
    #[must_use]
    pub fn run(
        &self,
        project: &Project,
        action: &Action,
        with: &[(&str, &str)],
    ) -> std::process::Output {
        let command = action.command.as_ref().unwrap();
        let (program, arguments) = command.arguments.split_first().unwrap();
        let mut run = (self.starting)(&self.kept, program);
        let at = self.root.join(&project.root).join(&command.directory);
        std::fs::create_dir_all(&at).unwrap();
        for output in action.outputs.iter().filter(|o| !o.path.starts_with("~/")) {
            let place = self.root.join(&project.root).join(&output.path);
            if let Some(parent) = place.parent() {
                std::fs::create_dir_all(parent).unwrap();
            }
        }
        for file in &action.files {
            assert!(
                !file.path.starts_with("~/"),
                "{} is told {}, in its home, which a test does not stage",
                action.name,
                file.path
            );
            let place = self.root.join(&project.root).join(&file.path);
            std::fs::create_dir_all(place.parent().unwrap()).unwrap();
            std::fs::write(&place, &file.content).unwrap();
            #[cfg(unix)]
            if file.executable {
                use std::os::unix::fs::PermissionsExt;
                std::fs::set_permissions(&place, std::fs::Permissions::from_mode(0o755)).unwrap();
            }
        }
        run.args(arguments)
            .envs(&command.environment)
            .envs(with.iter().copied())
            .current_dir(at)
            .output()
            .unwrap()
    }

    /// Analyzes a project and plans it from what its evaluations print,
    /// each run over what it selects: the project, and what Plan answered
    /// last.
    #[must_use]
    pub fn planned<P: Plugin>(
        &self,
        plugin: &TestPlugin<P>,
        context: &TestContext,
        root: &str,
    ) -> (Project, Vec<Action>) {
        self.planned_with(plugin, context, root, &[])
    }

    /// planned, with each evaluation run in an environment that holds
    /// these besides what its command says.
    #[must_use]
    pub fn planned_with<P: Plugin>(
        &self,
        plugin: &TestPlugin<P>,
        context: &TestContext,
        root: &str,
        with: &[(&str, &str)],
    ) -> (Project, Vec<Action>) {
        let (project, answered) = self.answered_with(plugin, context, root, with);
        (project, answered.actions)
    }

    /// The analysis of a project, and the Plan it ends with, as
    /// planned_with makes them.
    ///
    /// # Panics
    ///
    /// Where an evaluation fails, the plugin refuses, or Plan asks for
    /// more rounds than the host gives.
    #[must_use]
    pub fn answered_with<P: Plugin>(
        &self,
        plugin: &TestPlugin<P>,
        context: &TestContext,
        root: &str,
        with: &[(&str, &str)],
    ) -> (Project, wire::PlanResponse) {
        match self.asked(plugin, context, root, with) {
            Ok((project, answer)) => (project, answer.answered()),
            Err(failed) => panic!("{failed}"),
        }
    }

    /// The analysis of a project, and the last Plan it is asked, answered
    /// or refused, as planned_with asks it; or the evaluation that failed,
    /// with what its tool printed to standard error.
    ///
    /// # Panics
    ///
    /// Where the plugin refuses Analyze, or Plan asks for more rounds
    /// than the host gives.
    pub fn asked<P: Plugin>(
        &self,
        plugin: &TestPlugin<P>,
        context: &TestContext,
        root: &str,
        with: &[(&str, &str)],
    ) -> Result<(Project, Answer<wire::PlanResponse>), String> {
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
                // What its tool fills for its Plan is this run's alone, as
                // the host clears it before the command runs.
                let directory = &action.as_evaluation().unwrap().directory;
                if !directory.is_empty() {
                    clear(&self.root.join(&project.root).join(directory));
                }
                let printed = self.run(&project, action, with);
                if !printed.status.success() {
                    return Err(format!(
                        "{} failed: {}",
                        action.name,
                        String::from_utf8_lossy(&printed.stderr)
                    ));
                }
                // Its result is what it printed where it says: its
                // standard error, or its standard output.
                let said = matches!(
                    action
                        .as_evaluation()
                        .and_then(|evaluate| evaluate.result.as_ref())
                        .and_then(|result| result.source.as_ref()),
                    Some(frontseat_plugin::wire::result_source::Source::Stderr(_))
                );
                let content = if said { printed.stderr } else { printed.stdout };
                evaluations.push(Evaluation {
                    root: root.into(),
                    action: action.name.clone(),
                    sha256: "0".repeat(64),
                    size: content.len() as u64,
                    content,
                    path: String::new(),
                });
                // What its tool filled for its Plan follows its result,
                // each file by its path relative to the project, sorted.
                if !directory.is_empty() {
                    let project_root = self.root.join(&project.root);
                    let selecting: Vec<&str> = action
                        .as_evaluation()
                        .unwrap()
                        .files
                        .iter()
                        .map(String::as_str)
                        .collect();
                    for (path, content) in filled(&project_root, directory, &selecting) {
                        evaluations.push(Evaluation {
                            root: root.into(),
                            action: action.name.clone(),
                            sha256: "0".repeat(64),
                            size: content.len() as u64,
                            content,
                            path,
                        });
                    }
                }
            }
            evaluations.sort_by(|a, b| a.action.cmp(&b.action));
            let answer = plugin.plan(&host, &context, root, &evaluations);
            let Ok(answered) = &answer.result else {
                return Ok((project, answer));
            };
            let further = answered.actions.iter().any(|action| {
                action.as_evaluation().is_some()
                    && !evaluations
                        .iter()
                        .any(|evaluation| evaluation.action == action.name)
            });
            if !further {
                return Ok((project, answer));
            }
            asked = answered.actions.clone();
        }
        panic!("Plan asked for evaluations past the rounds there are");
    }
}

/// Each file beneath `directory` of the project at `project_root` that
/// `selecting` selects, by its path relative to the directory, given by
/// its path relative to the project, sorted, as the host hands what an
/// evaluation's tool filled for its Plan (`Evaluate.directory`,
/// `Evaluate.files`): none where it filled nothing, and no link.
fn filled(
    project_root: &std::path::Path,
    directory: &str,
    selecting: &[&str],
) -> Vec<(String, Vec<u8>)> {
    let mut out = Vec::new();
    let mut pending = vec![directory.to_string()];
    while let Some(at) = pending.pop() {
        let Ok(entries) = std::fs::read_dir(project_root.join(&at)) else {
            continue;
        };
        for entry in entries.flatten() {
            let name = format!("{at}/{}", entry.file_name().to_string_lossy());
            match entry.file_type() {
                Ok(kind) if kind.is_dir() => pending.push(name),
                Ok(kind) if kind.is_file() => {
                    let within = &name[directory.len() + 1..];
                    if crate::glob::select(selecting, within) {
                        out.push((name.clone(), std::fs::read(entry.path()).unwrap()));
                    }
                }
                _ => {}
            }
        }
    }
    out.sort();
    out
}

/// Removes what is at `at`, a file or a directory, as the host clears an
/// evaluation's directory before it runs; nothing where nothing is.
///
/// # Panics
///
/// Where what is there cannot be removed.
fn clear(at: &std::path::Path) {
    let removed = match std::fs::symlink_metadata(at) {
        Err(error) if error.kind() == std::io::ErrorKind::NotFound => return,
        Err(error) => Err(error),
        Ok(found) if found.is_dir() => std::fs::remove_dir_all(at),
        Ok(_) => std::fs::remove_file(at),
    };
    if let Err(error) = removed {
        panic!("{} could not be cleared: {error}", at.display());
    }
}
