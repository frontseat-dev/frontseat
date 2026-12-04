//! Executable contract fixture for a generator: where a directory holds a
//! `generating.toml`, its one action copies what `_template/` holds (a directory the go command passes over) into
//! what it leaves, and that is generated source, of every `.go` file, in
//! the directory the manifest names (`into`, beneath the project). It
//! knows no ecosystem: what it generates is read by the plugin of the
//! project it is generated into, as any producer's is.
#[path = "fixture/mod.rs"]
mod fixture;

use frontseat_plugin::prelude::*;

struct Generating;

impl Plugin for Generating {
    fn describe(&self) -> Description {
        Description {
            generates_sources: true,
            ..fixture::describe("generating")
        }
    }

    fn analyze(&self, repo: &Repository, root: &str) -> Result<Analysis, Error> {
        let (manifest, document) = fixture::manifest(repo, root, "generating")?;
        let Some(into) = document.get("into").and_then(|value| value.as_str()) else {
            return Ok(Analysis::default());
        };
        let generate = Action::new(
            "generate",
            Command::new(["cp", "-R", "_template/.", "out/"]),
        )
        .inputs([Input::source("_template/**")])
        .output(Output::required("out/"));
        Ok(Analysis {
            projects: vec![Project {
                root: root.into(),
                manifest,
                kind: "generating".into(),
                name: "generating".into(),
                actions: vec![generate],
                generated_sources: vec![GeneratedSource {
                    action: "generate".into(),
                    output: "out/".into(),
                    directory: into.into(),
                    patterns: vec!["**/*.go".into()],
                    ..Default::default()
                }],
                ..Default::default()
            }],
            ..Default::default()
        })
    }
}

frontseat_plugin::serve!(Generating);
