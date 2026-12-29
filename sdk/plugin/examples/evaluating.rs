//! Contract fixture: a project planned from what its own tool says of
//! it. Wherever `evaluating.txt` is, a project is found whose evaluation
//! writes that file to `out/evaluation.txt`, beneath its project, its
//! result, or, where a line of it is `stdout`, prints it, its standard
//! output its result, that line left out either way; given the whole repository, it reads the file of
//! each project a line `requires <directory>` names, as a tool reads the
//! projects its project names. Its Plan reads what the evaluation said,
//! given whole in its request, and declares a compile of each file the
//! first line names
//! after `build`, printing them and leaving them in `out/built.txt`. A
//! line `lines` is answered by a compile that says how many lines were
//! read, so that a test sees a file of many lines read whole; a line
//! `root` by one that prints the root the host said every action runs
//! at; a line `where` by one that prints where the evaluation ran, which
//! it writes after the file; and a line `run <script>` by a compile,
//! observed and given the whole repository, that runs the script with
//! `sh -c` and prints and leaves what it printed; and a line
//! `test <script>` by a test, observed and given the whole repository,
//! that runs the script with `sh -c` and passes where it exits 0; a line
//! `digest` by a compile that prints the sha256 of what the Plan was
//! given; and a line `read <file> <given>...` by a compile given each
//! file named, which prints the first alone.
//!
//! A line `report-test <code> <script>` is answered by a test that runs
//! the script, held to the JUnit XML report it writes to
//! `.frontseat-report.xml` (read by the SDK's JUnit reader), its runner
//! ending a run of no tests with `<code>`, 0 for none. A line
//! `export <directory> <script>` is answered by a compile that runs the
//! script and exports `<directory>` as `dist`, and `reported <directory>
//! <script>` by one that runs the script and exports, as `dist`, the
//! files beneath `<directory>` that the lines `made <path>` it prints
//! name, each relative to the project; each beside a build,
//! `compile/consume`,
//! given that export and the project's input set `site`, `site/**`, that
//! prints the path and content of each file it was given beneath the
//! directory. A project of such a line provides that export with
//! itself. A line `show <directory> [<provider>]` is answered by a
//! compile given what the project's `<directory>/**` selects, and, where
//! a provider is named, what the project at that directory provides,
//! placed at its root, that prints each file beneath the directory as
//! `compile/consume` does.
//!
//! A line `many <count> <stem>` is answered by a compile given the whole
//! repository and its project's `evaluating.txt`, that leaves `<count>`
//! files, `out/many/<stem>-<n>`, as a tool that gathers what a module is
//! built with leaves thousands; and the evaluation of a project of such a
//! line is given its `evaluating.txt` by its own pattern too, besides the
//! whole repository, as a tool's evaluation is given its manifest.
//!
//! Its Plan says each project provides itself, `evaluating:<directory>`,
//! and requires the project of each line `requires <directory>`, whose
//! file its evaluation and Plan read, and of each line `requires-unread
//! <directory>`, whose file it did not.
use frontseat_plugin::prelude::*;
use frontseat_plugin::repository::join;
use frontseat_plugin::{kinds, Evaluation, Plan, ToolReport};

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
            interests: vec![
                "**/evaluating.txt".into(),
                "**/metadata.mod".into(),
                "go.work".into(),
            ],
            metadata: [("metadata.mod", "mod"), ("go.work", "work")]
                .into_iter()
                .map(|(filename, subcommand)| MetadataProvider {
                    environment: [
                        ("GOTOOLCHAIN".into(), "local".into()),
                        ("GOWORK".into(), "off".into()),
                    ]
                    .into_iter()
                    .collect(),
                    ..MetadataProvider::command(filename, "go", &[subcommand, "edit", "-json"])
                })
                .collect(),
            ..Default::default()
        }
    }

    fn analyze(&self, repo: &Repository, root: &str) -> Result<Analysis, Error> {
        let manifest = join(root, "evaluating.txt");
        let Some(said) = repo.read(&manifest)? else {
            return Ok(Analysis::default());
        };
        // The repository's top, from the project's directory.
        let top = if root.is_empty() {
            String::new()
        } else {
            "../".repeat(root.split('/').count())
        };
        let printed = String::from_utf8_lossy(&said)
            .lines()
            .any(|line| line.trim() == "stdout");
        let (into, result) = if printed {
            ("", ResultSource::stdout())
        } else {
            (
                "mkdir -p out && exec > out/evaluation.txt && ",
                ResultSource::file("out/evaluation.txt"),
            )
        };
        let script = format!(
            "sed -n 's/^requires //p' evaluating.txt | while read -r d; do cat \"{top}$d/evaluating.txt\" >/dev/null; done && {into}sed '/^stdout$/d' evaluating.txt && echo \"evaluated-at $PWD\""
        );
        let many = String::from_utf8_lossy(&said)
            .lines()
            .any(|line| line.trim_start().starts_with("many "));
        let command = match repo.metadata(&join(root, "metadata.mod"))? {
            Some(json) => {
                Command::new(["printf", "metadata\\n%s", &String::from_utf8_lossy(&json)])
            }
            None => Command::new(["sh", "-c", script.as_str()]),
        };
        let evaluate = Action::new(kinds::EVALUATE, command)
            .evaluate(result)
            .inputs([Input::whole_repository()])
            .inputs(many.then(|| Input::source("evaluating.txt")));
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
                input_sets: vec![InputSet {
                    name: "site".into(),
                    inputs: vec![Input::source("site/**")],
                    ..Default::default()
                }],
                actions: vec![evaluate],
                ..Default::default()
            }],
            ..Default::default()
        })
    }

    fn shared(&self, repo: &Repository, key: &str) -> Result<Vec<u8>, Error> {
        Ok(repo.metadata(key)?.unwrap_or_default())
    }

    fn plan(
        &self,
        repo: &Repository,
        root: &str,
        evaluations: &[Evaluation],
    ) -> Result<Plan, Error> {
        let Some(evaluation) = evaluations.first() else {
            return Ok(Plan::replace(Vec::new(), Vec::new(), Vec::new()));
        };
        let text = String::from_utf8_lossy(&evaluation.content);
        let mut lines = text.lines();
        let first = lines.next().unwrap_or_default();
        let manifest = join(root, "evaluating.txt");
        // A plain REAPI worker reports no file reads. Confirm only the
        // manifests named by requires, leaving requires-unread as a control.
        for directory in text
            .lines()
            .filter_map(|line| line.strip_prefix("requires "))
        {
            let _ = repo.read(&join(directory.trim(), "evaluating.txt"))?;
        }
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
        let mut whole = false;
        match first.split_whitespace().collect::<Vec<_>>().as_slice() {
            ["build", named @ ..] => {
                sources = named.iter().map(|s| s.to_string()).collect();
                arguments.extend(sources.iter().cloned());
            }
            ["read", named @ ..] => {
                sources = named.iter().map(|s| s.to_string()).collect();
                arguments.extend(sources.first().cloned());
            }
            ["lines"] => arguments = vec!["echo".into(), format!("{}", 1 + lines.count())],
            ["root"] => arguments = vec!["echo".into(), repo.root().into()],
            ["digest"] => arguments = vec!["echo".into(), evaluation.sha256.clone()],
            ["native", file] => {
                let data = repo.compute(file)?;
                arguments = vec!["echo".into(), String::from_utf8_lossy(&data).into_owned()];
            }
            ["metadata"] => arguments = vec!["echo".into(), text.to_string()],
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
                whole = true;
            }
            ["test", ..] => {
                let script = first
                    .trim_start()
                    .strip_prefix("test")
                    .unwrap_or_default()
                    .trim();
                let test = Action::new(kinds::TEST, Command::new(["sh", "-c", script]))
                    .test()
                    .inputs([Input::whole_repository()]);
                return Ok(Plan::replace(vec![test], requires, provides));
            }
            ["report-test", code, ..] => {
                let script = rest(first, 2);
                let mut test = Action::new(kinds::TEST, Command::new(["sh", "-c", script]))
                    .inputs([Input::whole_repository()])
                    .test_report(ResultSource::file(".frontseat-report.xml"));
                let code: i32 = code.parse().unwrap_or_default();
                if code != 0 {
                    test = test.no_tests_exit_code(code);
                }
                return Ok(Plan::replace(vec![test], requires, provides));
            }
            ["show", directory, provider @ ..] => {
                let mut show = Action::new(
                    kinds::COMPILE,
                    Command::new(["sh", "-c", LISTED, directory]),
                )
                .inputs([Input::source(format!("{directory}/**"))]);
                if let Some(provider) = provider.first() {
                    show = show.inputs([Input::dependency(coordinate(provider), "{root}")]);
                }
                return Ok(Plan::replace(vec![show], requires, provides));
            }
            ["many", count, stem] => {
                let count: usize = count.parse().unwrap_or_default();
                let script = "mkdir -p out/many && n=0 && while [ \"$n\" -lt \"$1\" ]; do : > \"out/many/$2-$n\"; n=$((n + 1)); done";
                let mut compile = Action::new(
                    kinds::COMPILE,
                    Command::new(["sh", "-c", script, "compile", &count.to_string(), stem]),
                )
                .inputs([Input::whole_repository(), Input::source("evaluating.txt")]);
                for n in 0..count {
                    compile = compile.output(Output::required(format!("out/many/{stem}-{n}")));
                }
                return Ok(Plan::replace(vec![compile], requires, provides));
            }
            ["export" | "reported", directory, ..] => {
                let script = rest(first, 2);
                let compile = Action::new(kinds::COMPILE, Command::new(["sh", "-c", script]))
                    .inputs([Input::whole_repository()]);
                let compile = if first.starts_with("export ") {
                    compile.export("dist", format!("{directory}/"))
                } else {
                    compile.export_reported("dist", ResultSource::stdout(), *directory)
                };
                let consume = Action::new(
                    format!("{}/consume", kinds::COMPILE),
                    Command::new(["sh", "-c", LISTED, directory]),
                )
                .inputs([Input::export(kinds::COMPILE, "dist"), Input::set("site")]);
                let provides = vec![Provision {
                    coordinate: Some(coordinate(root)),
                    exports: vec![ExportRef::new(kinds::COMPILE, "dist")],
                    ..Default::default()
                }];
                return Ok(Plan::replace(vec![compile, consume], requires, provides));
            }
            _ => return Ok(Plan::replace(Vec::new(), requires, provides)),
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
        if whole {
            compile = compile.inputs([Input::whole_repository()]);
        }
        Ok(Plan::replace(vec![compile], requires, provides))
    }

    /// A handed project can read the workspace membership during arrangement.
    fn arrange(
        &self,
        repo: &Repository,
        root: &str,
        _actions: &[String],
        _handed: &[Handoff],
    ) -> Result<Vec<File>, Error> {
        Ok(repo
            .metadata("go.work")?
            .map(|content| File {
                path: join(root, "arranged/work.json"),
                content,
                ..Default::default()
            })
            .into_iter()
            .collect())
    }

    fn test_result(&self, report: &ToolReport, _exit_code: i32) -> Result<TestResult, Error> {
        frontseat_plugin::reports::junit(report.content)
    }

    fn exported(&self, report: &ToolReport, _export: &str) -> Result<Vec<String>, Error> {
        Ok(String::from_utf8_lossy(report.content)
            .lines()
            .filter_map(|line| line.strip_prefix("made "))
            .map(|path| path.trim().to_string())
            .collect())
    }
}

/// A script that prints the path and content of each file beneath the
/// directory it is given, and then `consumed`.
const LISTED: &str = "if [ -d \"$0\" ]; then cd \"$0\" && find . -type f | sort | while read -r f; do echo \"$f: $(cat \"$f\")\"; done; fi; echo consumed";

/// What follows the first `words` words of a line.
fn rest(line: &str, words: usize) -> &str {
    let mut rest = line.trim_start();
    for _ in 0..words {
        rest = rest
            .split_once(char::is_whitespace)
            .map_or("", |(_, after)| after)
            .trim_start();
    }
    rest
}

frontseat_plugin::serve!(Evaluating);
