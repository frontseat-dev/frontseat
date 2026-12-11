//! A plugin that plans a project from what its evaluation left, asked as
//! the host asks it: given what was left whole, in the request.
use frontseat_plugin::prelude::*;
use frontseat_plugin::{kinds, Evaluation, Plan};
use frontseat_plugin_test::{TestHost, TestPlugin};

/// Plans a compile of what its evaluation wrote, and says the project
/// provides itself and requires nothing.
struct Planning;

impl Plugin for Planning {
    fn describe(&self) -> Description {
        Description {
            name: "planning".into(),
            interests: vec!["**/plan.txt".into()],
            ..Default::default()
        }
    }

    fn plan(
        &self,
        _repo: &Repository,
        _root: &str,
        evaluations: &[Evaluation],
    ) -> Result<Plan, Error> {
        let said = String::from_utf8_lossy(&evaluations[0].content);
        Ok(Plan::replace(
            vec![
                Action::new(kinds::COMPILE, Command::new(["cp", said.trim(), "out/"]))
                    .output(Output::required("out/")),
            ],
            Vec::new(),
            vec![Provision {
                coordinate: Some(Coordinate {
                    ecosystem: "planning".into(),
                    name: "app".into(),
                }),
                ..Default::default()
            }],
        ))
    }
}

/// What an evaluation wrote, as a Plan request gives it.
fn evaluated(content: &str) -> Evaluation {
    Evaluation {
        root: "app".into(),
        action: kinds::EVALUATE.into(),
        sha256: "b".repeat(64),
        size: content.len() as u64,
        content: content.into(),
        path: String::new(),
    }
}

#[test]
fn a_plugin_plans_from_what_its_evaluation_left_given_in_its_request() {
    let host = TestHost::empty();
    let plugin = TestPlugin::new(Planning);
    let context = plugin.context(Profile::Development);
    let planned = plugin
        .plan(&host, &context, "app", &[evaluated("src/main.c\n")])
        .answered();
    assert_eq!(planned.actions.len(), 1);
    let arguments = &planned.actions[0].command.as_ref().unwrap().arguments;
    assert_eq!(arguments, &["cp", "src/main.c", "out/"]);
    assert!(host.reads().is_empty(), "it read {:?}", host.reads());
    let replaced = planned.replaced().unwrap();
    let provided: Vec<_> = replaced
        .provides
        .iter()
        .map(|p| p.coordinate.as_ref().unwrap().name.as_str())
        .collect();
    assert_eq!(provided, ["app"]);
    assert!(replaced.requires.is_empty());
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
fn an_evaluation_is_given_the_whole_repository_and_says_where_its_result_is() {
    let evaluate = Action::new(kinds::EVALUATE, Command::new(["dotnet", "msbuild"]))
        .evaluate(ResultSource::file("obj/evaluation.txt"))
        .inputs([Input::whole_repository()]);
    assert!(evaluate.outputs.is_empty());
    assert!(evaluate.as_evaluation().is_some_and(
        |e| e.covers.is_empty() && e.result == Some(ResultSource::file("obj/evaluation.txt"))
    ));
    let reactor = Action::new(kinds::EVALUATE, Command::new(["mvn", "-o"]))
        .evaluate(ResultSource::stdout())
        .covers("lib", "target/lib.json");
    let covered = &reactor.as_evaluation().unwrap().covers;
    assert_eq!(
        (covered[0].root.as_str(), covered[0].output.as_str()),
        ("lib", "target/lib.json")
    );
    assert!(reactor.outputs.iter().any(|o| o.path == "target/lib.json"));
    let compile = Action::new(kinds::COMPILE, Command::new(["make"]));
    assert!(compile.as_evaluation().is_none());
}

/// Declares an evaluation whose tool fills `_evaluated` for its Plan
/// with a file it makes and a record beside it, the files it gives its
/// Plan being those its patterns select, and plans nothing but what it
/// was given, which it says in the name of its one action.
struct Filling(&'static [&'static str]);

impl Plugin for Filling {
    fn describe(&self) -> Description {
        Description {
            name: "filling".into(),
            interests: vec!["**/plan.txt".into()],
            ..Default::default()
        }
    }

    fn analyze(&self, _repo: &Repository, root: &str) -> Result<Analysis, Error> {
        let evaluate = Action::new(
            kinds::EVALUATE,
            Command::new([
                "sh",
                "-c",
                "mkdir -p _evaluated/a && printf made > _evaluated/a/new && date > _evaluated/a/record && echo said",
            ]),
        )
        .evaluate(ResultSource::stdout())
        .plan_directory("_evaluated", self.0.iter().copied())
        .inputs([Input::whole_repository()]);
        Ok(Analysis {
            root: root.into(),
            projects: vec![Project {
                root: "app".into(),
                kind: "filling".into(),
                name: "app".into(),
                manifest: "app/plan.txt".into(),
                actions: vec![evaluate],
                ..Default::default()
            }],
        })
    }

    fn plan(
        &self,
        _repo: &Repository,
        _root: &str,
        evaluations: &[Evaluation],
    ) -> Result<Plan, Error> {
        let given: Vec<String> = evaluations
            .iter()
            .map(|each| {
                format!(
                    "{}={}",
                    each.path,
                    String::from_utf8_lossy(&each.content).trim()
                )
            })
            .collect();
        Ok(Plan::keep(vec![Action::new(
            format!("compile/{}", given.join(",")),
            Command::new(["true"]),
        )]))
    }
}

#[test]
fn what_an_evaluation_fills_for_its_plan_is_this_runs_alone_and_follows_its_result() {
    let written = frontseat_plugin_test::Written::new(
        "evaluation-directory",
        &[("app/plan.txt", ""), ("app/_evaluated/stale", "old")],
    );
    let plugin = TestPlugin::new(Filling(&["**/new"]));
    let context = plugin.context(Profile::Development);
    let (_, planned) = written.planned(&plugin, &context, "app");
    let names: Vec<&str> = planned.iter().map(|action| action.name.as_str()).collect();
    assert_eq!(names, ["compile/=said,_evaluated/a/new=made"]);
    // A file at its place is cleared as a directory is.
    let written = frontseat_plugin_test::Written::new(
        "evaluation-directory-file",
        &[("app/plan.txt", ""), ("app/_evaluated", "old")],
    );
    let (_, planned) = written.planned(&plugin, &context, "app");
    let names: Vec<&str> = planned.iter().map(|action| action.name.as_str()).collect();
    assert_eq!(names, ["compile/=said,_evaluated/a/new=made"]);
}

#[test]
fn only_what_an_evaluations_patterns_select_of_its_directory_is_given_to_its_plan() {
    let written = frontseat_plugin_test::Written::new(
        "evaluation-directory-selected",
        &[("app/plan.txt", "")],
    );
    // What the patterns leave out, the record, is not given.
    let plugin = TestPlugin::new(Filling(&["**", "!**/record"]));
    let context = plugin.context(Profile::Development);
    let (_, planned) = written.planned(&plugin, &context, "app");
    let names: Vec<&str> = planned.iter().map(|action| action.name.as_str()).collect();
    assert_eq!(names, ["compile/=said,_evaluated/a/new=made"]);
    // The control: selected, it is given.
    let plugin = TestPlugin::new(Filling(&["a/*"]));
    let (_, planned) = written.planned(&plugin, &context, "app");
    assert!(
        planned[0].name.contains("_evaluated/a/record="),
        "{}",
        planned[0].name
    );
}

#[test]
fn an_action_is_run_with_the_files_it_is_told_and_where_it_leaves_made() {
    let written = frontseat_plugin_test::Written::new("told-files", &[("app/plan.txt", "")]);
    let project = Project {
        root: "app".into(),
        ..Default::default()
    };
    // Run beneath its project, it finds what it is told relative to the
    // project, as the host writes it.
    let mut command = Command::new([
        "sh",
        "-c",
        "cat ../cfg/importcfg > ../out/left && ../run.sh >> ../out/left",
    ]);
    command.directory = "sub".into();
    let action = Action::new(kinds::COMPILE, command)
        .file(File {
            path: "cfg/importcfg".into(),
            content: b"packagefile a=a.a\n".to_vec(),
            ..Default::default()
        })
        .file(File {
            path: "run.sh".into(),
            content: b"#!/bin/sh\necho ran\n".to_vec(),
            executable: true,
        })
        .output(Output::required("out/left"));
    let printed = written.run(&project, &action, &[]);
    assert!(
        printed.status.success(),
        "{}",
        String::from_utf8_lossy(&printed.stderr)
    );
    assert_eq!(
        std::fs::read_to_string(written.root.join("app/out/left")).unwrap(),
        "packagefile a=a.a\nran\n"
    );
}
