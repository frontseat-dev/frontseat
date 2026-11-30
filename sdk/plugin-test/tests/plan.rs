//! A plugin that plans a project from what its evaluation left, asked as
//! the host asks it: what it is given to read, in runs, and only then.
use frontseat_plugin::prelude::*;
use frontseat_plugin::{kinds, Evaluation, Plan};
use frontseat_plugin_test::{TestHost, TestPlugin};

/// Plans a compile of what its evaluation printed, read in runs of
/// `run` bytes; and, analyzed, reads what an evaluation left where no
/// Plan is asked.
struct Planning {
    run: u32,
}

impl Plugin for Planning {
    fn describe(&self) -> Description {
        Description {
            name: "planning".into(),
            interests: vec!["**/plan.txt".into()],
            plan_provides: vec!["planning".into()],
            ..Default::default()
        }
    }

    fn analyze(&self, repo: &Repository, root: &str) -> Result<Analysis, Error> {
        let stray = Evaluation {
            sha256: "a".repeat(64),
            size: 1,
            ..Default::default()
        };
        repo.evaluation_run(&stray, 0, 1)?;
        Ok(Analysis {
            root: root.into(),
            ..Default::default()
        })
    }

    fn plan(
        &self,
        repo: &Repository,
        _root: &str,
        evaluations: &[Evaluation],
    ) -> Result<Plan, Error> {
        let evaluation = &evaluations[0];
        let mut read = Vec::new();
        while (read.len() as u64) < evaluation.size {
            let run = repo.evaluation_run(evaluation, read.len() as u64, self.run)?;
            assert!(
                run.len() as u32 <= self.run,
                "a run is at most what was asked"
            );
            read.extend(run);
        }
        let whole = repo.evaluation(evaluation)?;
        assert_eq!(read, whole, "read in runs and whole, it is the same");
        let said = String::from_utf8(whole).unwrap_or_default();
        Ok(Plan {
            actions: vec![
                Action::new(kinds::COMPILE, Command::new(["cp", said.trim(), "out/"]))
                    .output(Output::required("out/")),
            ],
            ..Default::default()
        })
    }
}

/// What an evaluation printed, and how a Plan request names it.
fn evaluated(content: &str) -> Evaluation {
    Evaluation {
        root: "app".into(),
        action: kinds::EVALUATE.into(),
        sha256: "b".repeat(64),
        size: content.len() as u64,
    }
}

#[test]
fn a_plugin_plans_from_what_its_evaluation_left_read_in_runs() {
    let said = "src/main.c\n";
    let evaluation = evaluated(said);
    let host = TestHost::empty().evaluated(&evaluation, said);
    let plugin = TestPlugin::new(Planning { run: 3 });
    let context = plugin.context(Profile::Development);
    let planned = plugin
        .plan(&host, &context, "app", std::slice::from_ref(&evaluation))
        .answered();
    assert_eq!(planned.actions.len(), 1);
    let arguments = &planned.actions[0].command.as_ref().unwrap().arguments;
    assert_eq!(arguments, &["cp", "src/main.c", "out/"]);
    assert_eq!(plugin.describe().plan_provides, ["planning"]);
}

#[test]
fn what_an_evaluation_left_is_read_only_while_a_plugin_plans() {
    let plugin = TestPlugin::new(Planning { run: 3 });
    let context = plugin.context(Profile::Development);
    let host = TestHost::new(frontseat_plugin_test::Files::new().with("app/plan.txt", "x"));
    // Analyzing, it reads what an evaluation left: the host refuses it.
    let refused = plugin
        .analyze(&host, &context, &["app"])
        .result
        .unwrap_err();
    assert_eq!(refused.reason, "evaluation-outside-plan");
    // The control: planning, the same plugin reads what it is given.
    let said = "a.c";
    let evaluation = evaluated(said);
    let host = TestHost::empty().evaluated(&evaluation, said);
    plugin
        .plan(&host, &context, "app", &[evaluation])
        .answered();
}

#[test]
fn a_plugin_that_declares_no_evaluation_serves_no_plan() {
    struct Plain;
    impl Plugin for Plain {
        fn describe(&self) -> Description {
            Description {
                name: "plain".into(),
                ..Default::default()
            }
        }
    }
    let plugin = TestPlugin::new(Plain);
    let context = plugin.context(Profile::Development);
    plugin
        .plan(&TestHost::empty(), &context, "app", &[])
        .unsupported();
}

#[test]
fn an_evaluation_is_observed_given_the_whole_repository_and_leaves_what_it_prints() {
    let evaluate = Action::new(kinds::EVALUATE, Command::new(["dotnet", "msbuild"]))
        .evaluate()
        .printed()
        .inputs([Input::whole_repository(["app/bin", "app/obj"])]);
    assert!(evaluate.observed);
    assert!(evaluate.as_evaluation().is_some_and(|e| e.stdout));
    let reactor = Action::new(kinds::EVALUATE, Command::new(["mvn", "-o"]))
        .output(Output::required("target/evaluation.json"))
        .covers("lib", "target/lib.json");
    let covered = &reactor.as_evaluation().unwrap().covers;
    assert_eq!(
        (covered[0].root.as_str(), covered[0].output.as_str()),
        ("lib", "target/lib.json")
    );
    assert!(reactor.outputs.iter().any(|o| o.path == "target/lib.json"));
    let compile = Action::new(kinds::COMPILE, Command::new(["make"])).observed();
    assert!(compile.observed && compile.as_evaluation().is_none());
}
