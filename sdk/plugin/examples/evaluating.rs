//! Contract fixture: a project planned from what its own tool says of
//! it. Wherever `evaluating.txt` is, a project is found whose evaluation
//! writes that file to `out/evaluation.txt`, beneath its project, given
//! the whole repository, and reads the file of each project a line
//! `requires <directory>` names, as a tool reads the projects its project
//! names; its Plan reads what the evaluation wrote, given whole in its
//! request, and declares a compile of each file the first line names
//! after `build`, printing them and leaving them in `out/built.txt`. A
//! line `lines` is answered by a compile that says how many lines were
//! read, so that a test sees a file of many lines read whole; a line
//! `root` by one that prints the root the host said every action runs
//! at; a line `where` by one that prints where the evaluation ran, which
//! it writes after the file; and a line `run <script>` by a compile,
//! observed and given the whole repository, that runs the script with
//! `sh -c` and prints and leaves what it printed; and a line
//! `test <script>` by a test, observed and given the whole repository,
//! that runs the script with `sh -c` and passes where it exits 0.
//!
//! Its Plan says each project provides itself, `evaluating:<directory>`,
//! and requires the project of each line `requires <directory>`, whose
//! file its evaluation read, and of each line `requires-unread
//! <directory>`, whose file it did not.
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::join;
use frontseat_plugin::{kinds, Evaluation, Plan};

struct Evaluating;

/// The ecosystem of what a project of this plugin provides.
const ECOSYSTEM: &str = "evaluating";

/// The coordinate of the project at a directory.
fn coordinate(directory: &str) -> Coordinate {
    Coordinate {
        ecosystem: ECOSYSTEM.into(),
        name: directory.into(),
    }
}

impl Plugin for Evaluating {
    fn describe(&self) -> Description {
        Description {
            name: "evaluating".into(),
            interests: vec!["**/evaluating.txt".into()],
            ..Default::default()
        }
    }

    fn analyze(&self, repo: &Repository, root: &str) -> Result<Analysis, Error> {
        let manifest = join(root, "evaluating.txt");
        if repo.read(&manifest)?.is_none() {
            return Ok(Analysis::default());
        }
        // The repository's top, from the project's directory.
        let top = if root.is_empty() {
            String::new()
        } else {
            "../".repeat(root.split('/').count())
        };
        let script = format!(
            "mkdir -p out && {{ cat evaluating.txt && echo \"evaluated-at $PWD\"; }} > out/evaluation.txt && sed -n 's/^requires //p' evaluating.txt | while read -r d; do cat \"{top}$d/evaluating.txt\" >/dev/null; done"
        );
        let evaluate = Action::new(kinds::EVALUATE, Command::new(["sh", "-c", script.as_str()]))
            .evaluate()
            .inputs([Input::whole_repository()])
            .output(Output::required("out/evaluation.txt"));
        Ok(Analysis {
            projects: vec![Project {
                root: root.into(),
                name: if root.is_empty() {
                    "root".into()
                } else {
                    root.into()
                },
                kind: "evaluating-project".into(),
                manifest,
                actions: vec![evaluate],
                ..Default::default()
            }],
            ..Default::default()
        })
    }

    fn plan(
        &self,
        repo: &Repository,
        root: &str,
        evaluations: &[Evaluation],
    ) -> Result<Plan, Error> {
        let Some(evaluation) = evaluations.first() else {
            return Ok(Plan::default());
        };
        let text = String::from_utf8_lossy(&evaluation.content);
        let mut lines = text.lines();
        let first = lines.next().unwrap_or_default();
        let manifest = join(root, "evaluating.txt");
        let requires: Vec<Requirement> = text
            .lines()
            .filter_map(|line| {
                line.strip_prefix("requires ")
                    .or_else(|| line.strip_prefix("requires-unread "))
            })
            .map(|directory| Requirement {
                coordinate: Some(coordinate(directory.trim())),
                origin: Some(Origin {
                    path: manifest.clone(),
                    line: 1,
                }),
                ..Default::default()
            })
            .collect();
        let provides = vec![Provision {
            coordinate: Some(coordinate(root)),
            ..Default::default()
        }];
        let mut sources: Vec<String> = Vec::new();
        let mut arguments: Vec<String> = vec!["cat".into()];
        let mut observed = false;
        match first.split_whitespace().collect::<Vec<_>>().as_slice() {
            ["build", named @ ..] => {
                sources = named.iter().map(|s| s.to_string()).collect();
                arguments.extend(sources.iter().cloned());
            }
            ["lines"] => arguments = vec!["echo".into(), format!("{}", 1 + lines.count())],
            ["root"] => arguments = vec!["echo".into(), repo.root().into()],
            ["where"] => {
                let at = text
                    .lines()
                    .find_map(|line| line.strip_prefix("evaluated-at "))
                    .unwrap_or_default();
                arguments = vec!["echo".into(), at.into()];
            }
            ["run", ..] => {
                let script = first
                    .trim_start()
                    .strip_prefix("run")
                    .unwrap_or_default()
                    .trim();
                arguments = vec!["sh".into(), "-c".into(), script.into()];
                observed = true;
            }
            ["test", ..] => {
                let script = first
                    .trim_start()
                    .strip_prefix("test")
                    .unwrap_or_default()
                    .trim();
                let test = Action::new(kinds::TEST, Command::new(["sh", "-c", script]))
                    .test()
                    .inputs([Input::whole_repository()])
                    .observed();
                return Ok(Plan {
                    actions: vec![test],
                    requires,
                    provides,
                });
            }
            _ => {
                return Ok(Plan {
                    requires,
                    provides,
                    ..Default::default()
                })
            }
        }
        let script = [
            "sh",
            "-c",
            "mkdir -p out && \"$@\" | tee out/built.txt",
            "compile",
        ];
        let command = Command::new(script.iter().map(|s| s.to_string()).chain(arguments));
        let mut compile = Action::new(kinds::COMPILE, command)
            .inputs(sources.iter().map(Input::source))
            .output(Output::required("out/built.txt"));
        if observed {
            compile = compile.inputs([Input::whole_repository()]).observed();
        }
        Ok(Plan {
            actions: vec![compile],
            requires,
            provides,
        })
    }
}

frontseat_plugin::serve!(Evaluating);
