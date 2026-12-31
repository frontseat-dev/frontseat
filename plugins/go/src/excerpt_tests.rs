//! What of a Go file the go command reads where it lists packages
//! (`crate::excerpt`): held to where go/build stops, and, as the
//! differential spec, to the go command the test is given, which says
//! the same of a module given its files whole and given their excerpts.

use crate::excerpt::excerpt;
use crate::go_command_tests::named;
use frontseat_plugin::prelude::*;
use frontseat_plugin::Host;
use frontseat_plugin_test::{Files, TestHost, Written};
use std::collections::BTreeMap;

fn cut(content: &str) -> String {
    String::from_utf8(excerpt(content.as_bytes())).unwrap()
}

#[test]
fn a_file_is_read_as_far_as_its_imports_and_what_comments_follow_them() {
    let file = "// Package a.\npackage a\n\nimport (\n\t\"fmt\"\n\tx \"os\"\n\t. \"strings\"\n\t_ `io`\n)\n\nimport \"bytes\"\n\n// F is.\nfunc F() { fmt.Println(x.Args, Join, bytes.Buffer{}) }\n";
    assert_eq!(
        cut(file),
        "// Package a.\npackage a\n\nimport (\n\t\"fmt\"\n\tx \"os\"\n\t. \"strings\"\n\t_ `io`\n)\n\nimport \"bytes\"\n\n// F is.\n"
    );
    // One with no imports, as far as its package clause and what follows.
    assert_eq!(cut("package a\n\nvar V = 1\n"), "package a\n\n");
    // One that says go:generate otherwise than whole is cut where it was.
    assert_eq!(
        cut("package a\n\nimport \"fmt\"\n\n// go:generate is no directive\nvar _ = fmt.Sprint\n"),
        "package a\n\nimport \"fmt\"\n\n// go:generate is no directive\n"
    );
    // One that is no more than its imports is read whole.
    assert_eq!(
        cut("package a\n\nimport \"fmt\"\n"),
        "package a\n\nimport \"fmt\"\n"
    );
}

#[test]
fn what_says_whether_a_file_is_built_is_kept() {
    let file = "//go:build linux && !cgo\n// +build linux,!cgo\n\n// Package a.\npackage a // import \"example.com/a\"\n\n/*\n#cgo LDFLAGS: -lm\n#include <math.h>\n*/\nimport \"C\"\n\nfunc F() {}\n";
    assert_eq!(cut(file), &file[..file.find("func").unwrap()]);
}

#[test]
fn a_file_the_go_command_reads_more_of_is_read_whole() {
    for file in [
        // It imports embed, and its patterns are read beneath.
        "package a\n\nimport _ \"embed\"\n\n//go:embed x.txt\nvar x string\n",
        "package a\n\nimport (\n\t\"fmt\"\n\te `embed`\n)\n\nvar _ = fmt.Sprint\nvar _ e.FS\n",
        // An import written with an escape, which may be embed.
        "package a\n\nimport \"\\x65mbed\"\n\nvar x int\n",
        // One written raw with a carriage return, which Go drops: embed.
        "package a\n\nimport _ `em\rbed`\n\n//go:embed x.txt\nvar x string\n",
        // It says //go:debug, which the evaluation looks for anywhere.
        "//go:debug panicnil=1\npackage main\n\nfunc main() {}\n",
        "package a\n\nfunc F() string { return \"//go:debug\" }\n",
        // It holds //go:generate, which the listing looks for on every line
        // (`crate::generate`).
        "package a\n\nimport \"fmt\"\n\n//go:generate echo a\nvar _ = fmt.Sprint\n",
        "package a\n\nfunc F() string { return \"//go:generate\" }\n",
        // The reader fails, and the go command parses the whole file.
        "package a\n\nimport (\n\t\"fmt\"\n\nfunc F() {}\n",
        "package a\n\nimport \"fmt\nfunc F() {}\n",
        "package a\n\n/* unended\nfunc F() {}\n",
        "package a\n\nimportant()\n",
        "a stray word\npackage a\n",
        "package a\x00\n\nfunc F() {}\n",
    ] {
        assert_eq!(cut(file), file, "{file:?}");
    }
}

#[test]
fn a_byte_order_mark_is_kept_and_passed_over() {
    let file = "\u{feff}package a\n\nimport \"fmt\"\n\nvar _ = fmt.Sprint\n";
    assert_eq!(cut(file), "\u{feff}package a\n\nimport \"fmt\"\n\n");
}

/// A module whose files say what the go command lists in every way a
/// file can: imports, aliased, dotted and blank, a package clause's
/// import comment, build constraints by a line and by a name, cgo, an
/// embed, a `//go:debug` in a program's header and one in a body, a file
/// the reader cannot read and one whose body does not parse, a byte
/// order mark, tests and tests of the package from outside, and a
/// fixture.
const LISTED: &[(&str, &str)] = &[
    ("app/go.mod", "module example.com/listed\n\ngo 1.24\n"),
    (
        "app/main.go",
        "//go:debug panicnil=1\n\n// The program.\npackage main\n\nimport (\n\t\"fmt\"\n\n\t\"example.com/listed/a\"\n)\n\nfunc main() { fmt.Println(a.F()) }\n",
    ),
    (
        "app/a/a.go",
        "// Package a.\npackage a // import \"example.com/listed/a\"\n\nimport (\n\tstr \"strings\"\n\t. \"bytes\"\n\t_ \"os\"\n)\n\n// F is.\nfunc F() string { return str.ToUpper(NewBufferString(\"a\").String()) }\n",
    ),
    (
        "app/a/a_linux.go",
        "package a\n\nimport \"syscall\"\n\nvar _ = syscall.Getpid\n",
    ),
    (
        "app/a/a_windows.go",
        "package a\n\nimport \"unicode\"\n\nvar _ = unicode.IsSpace\n",
    ),
    (
        "app/a/tagged.go",
        "//go:build !windows && go1.21\n// +build !windows,go1.21\n\npackage a\n\nimport \"sort\"\n\nvar _ = sort.Ints\n",
    ),
    (
        "app/a/cgo.go",
        "package a\n\n/*\n#cgo CFLAGS: -DA=1\n#include <stdlib.h>\n*/\nimport \"C\"\n\nimport \"net\"\n\nvar _ = net.IPv4len\n",
    ),
    (
        "app/a/embed.go",
        "package a\n\nimport \"embed\"\n\n//go:embed static/*.md\nvar Static embed.FS\n",
    ),
    ("app/a/static/s.md", "s\n"),
    (
        "app/a/debug.go",
        "package a\n\nfunc debugged() string { return \"//go:debug\" }\n",
    ),
    (
        "app/a/body.go",
        "\u{feff}package a\n\nimport \"errors\"\n\nfunc broken() { this is no Go }\n",
    ),
    (
        "app/a/a_test.go",
        "package a\n\nimport \"testing\"\n\nfunc TestF(t *testing.T) { _ = F() }\n\nfunc ExampleF() {\n\t// Output:\n}\n",
    ),
    (
        "app/a/x_test.go",
        "package a_test\n\nimport (\n\t\"testing\"\n\n\t\"example.com/listed/a\"\n)\n\nfunc BenchmarkF(b *testing.B) { _ = a.F() }\n",
    ),
    (
        "app/bad/bad.go",
        "package bad\n\nimport (\n\t\"fmt\"\n\nfunc F() {}\n",
    ),
    ("app/testdata/fixture.go", "package fixture\n\nthis is no Go\n"),
];

/// What the graph's evaluation printed, and the test mains it left, of
/// the module staged as the host stages it: given whole, or its Go files
/// given as import and test discovery excerpts.
fn listed(
    written: &Written,
    project: &Project,
    action: &Action,
    excerpted: bool,
) -> (Vec<u8>, BTreeMap<String, Vec<u8>>) {
    written.stage(&written.selected(project, action));
    if excerpted {
        let files = written.selected(project, action);
        let host = TestHost::new(
            files
                .iter()
                .fold(Files::new(), |files, path| files.with(path, "")),
        );
        let listed = project
            .input_sets
            .iter()
            .find(|s| s.name == "listed")
            .unwrap();
        let select = |patterns: &[String]| {
            host.glob(
                &project.root,
                &patterns.iter().map(String::as_str).collect::<Vec<_>>(),
            )
            .unwrap()
        };
        let empty = select(&listed.placeholders);
        let imports = select(&listed.excerpted);
        assert!(empty.iter().any(|p| p == "app/a/static/s.md"));
        let mut reduced = Vec::new();
        for file in files {
            if empty.contains(&file) {
                std::fs::write(written.root.join(&file), []).unwrap();
            } else if imports.contains(&file) {
                let at = written.root.join(&file);
                let content = std::fs::read(&at).unwrap();
                let cut = match crate::plugin::GoPlugin.excerpt(&file, &content).unwrap() {
                    frontseat_plugin::Excerpt::Content(bytes) => bytes,
                    frontseat_plugin::Excerpt::Embedded(name) => {
                        assert_eq!(name, "modfile");
                        crate::run_provider(&content, &["--excerpt"])
                    }
                };
                if cut.len() < content.len() {
                    reduced.push(file);
                }
                std::fs::write(&at, cut).unwrap();
            }
        }
        assert!(reduced.len() >= 5, "files cut: {reduced:?}");
        assert!(reduced.iter().any(|p| p == "app/a/x_test.go"));
        assert!(!reduced.iter().any(|p| p == "app/a/a_test.go"));
    }
    let printed = written.run(project, action, &[]);
    assert!(
        printed.status.success(),
        "{}",
        String::from_utf8_lossy(&printed.stderr)
    );
    let mut left = crate::go_command_tests::left(&written.root.join("app/_evaluated"));
    left.retain(|file, _| file.ends_with("-d"));
    (printed.stdout, left)
}

/// The differential spec: what the go command lists of a module given
/// its Go files as their excerpts is, byte for byte, what it lists of
/// the module given them whole, for each platform the module is listed
/// for; and the control, that the excerpts were excerpts.
#[test]
fn the_go_command_lists_the_same_of_a_module_given_its_excerpts() {
    let written = crate::programs::written("excerpt-listed", LISTED);
    let (project, _) = crate::vet_tests::planned(&written, &[]);
    for platform in [
        "linux-amd64",
        "linux-arm64",
        "windows-amd64",
        "darwin-arm64",
    ] {
        let mut graph = named(
            &project.actions,
            &format!("evaluate/graph/{}", "linux-amd64"),
        )
        .clone();
        let (os, arch) = platform.split_once('-').unwrap();
        let command = graph.command.as_mut().unwrap();
        command.environment.insert("GOOS".into(), os.into());
        command.environment.insert("GOARCH".into(), arch.into());
        let whole = listed(&written, &project, &graph, false);
        let cut = listed(&written, &project, &graph, true);
        assert!(!whole.1.is_empty(), "no test main was left");
        assert_eq!(
            String::from_utf8_lossy(&whole.0),
            String::from_utf8_lossy(&cut.0),
            "{platform}"
        );
        assert_eq!(whole.1, cut.1, "{platform}");
    }
}
