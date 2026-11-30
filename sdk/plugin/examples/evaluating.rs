//! Contract fixture: a project planned from what its own tool says of
//! it. Wherever `evaluating.txt` is, a project is found whose evaluation
//! prints that file, given the whole repository; its Plan reads what was
//! printed, in runs, and declares a compile of each file the first line
//! names after `build`, printing them and leaving them in `out/built.txt`. A line `lines` is
//! answered by a compile that says how many lines were read, so that a
//! test sees a file of many runs read whole.
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::join;
use frontseat_plugin::{kinds, Evaluation, Plan};

struct Evaluating;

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
        let evaluate = Action::new(kinds::EVALUATE, Command::new(["cat", "evaluating.txt"]))
            .evaluate()
            .printed()
            .inputs([Input::whole_repository([join(root, "out")])]);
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
        _root: &str,
        evaluations: &[Evaluation],
    ) -> Result<Plan, Error> {
        let Some(evaluation) = evaluations.first() else {
            return Ok(Plan::default());
        };
        let printed = repo.evaluation(evaluation)?;
        let text = String::from_utf8_lossy(&printed);
        let mut lines = text.lines();
        let first = lines.next().unwrap_or_default();
        let mut sources: Vec<String> = Vec::new();
        let mut arguments: Vec<String> = vec!["cat".into()];
        match first.split_whitespace().collect::<Vec<_>>().as_slice() {
            ["build", named @ ..] => {
                sources = named.iter().map(|s| s.to_string()).collect();
                arguments.extend(sources.iter().cloned());
            }
            ["lines"] => arguments = vec!["echo".into(), format!("{}", 1 + lines.count())],
            _ => return Ok(Plan::default()),
        }
        let script = [
            "sh",
            "-c",
            "mkdir -p out && \"$@\" | tee out/built.txt",
            "compile",
        ];
        let command = Command::new(script.iter().map(|s| s.to_string()).chain(arguments));
        let compile = Action::new(kinds::COMPILE, command)
            .inputs(sources.iter().map(Input::source))
            .output(Output::required("out/built.txt"));
        Ok(Plan {
            actions: vec![compile],
            ..Default::default()
        })
    }
}

frontseat_plugin::serve!(Evaluating);
