//! Readers of the reports test runners write of a run, each a library's
//! parse of the runner's own format: what a plugin's
//! [`crate::Plugin::test_result`] translates, never counts of its own.

use quick_xml::events::Event;
use quick_xml::Reader;

use crate::{Code, Error, TestResult};

/// What a JUnit XML report says of a run, as pytest's `--junitxml`,
/// jest-junit, Vitest's `junit` reporter and Maven Surefire write it: how
/// many test cases ran to an outcome, passed or failed (a `<testcase>`
/// that holds `<skipped>` did not run), and whether the report is whole
/// and says the run finished: closed to its end, every test case closed,
/// and no error outside a test case (an `<error>` directly in a
/// `<testsuite>`, as pytest writes for a file it could not collect). A
/// report that is no XML, or no JUnit report, is refused, saying so.
pub fn junit(content: &[u8]) -> Result<TestResult, Error> {
    let mut reader = Reader::from_reader(content);
    let mut executed = 0u64;
    let mut complete = true;
    // Where the reader is: inside a test case, and whether that one was
    // skipped; and how deep the open elements are.
    let mut case: Option<bool> = None;
    let mut depth = 0usize;
    let mut case_depth = 0usize;
    let mut buf = Vec::new();
    let mut seen_root = false;
    loop {
        // A report cut short where an element is half written is one the
        // runner did not finish writing, once it is known to be one.
        let event = match reader.read_event_into(&mut buf) {
            Ok(event) => event,
            Err(_) if seen_root => {
                complete = false;
                break;
            }
            Err(_) => return Err(not_junit("it is no well-formed XML")),
        };
        match event {
            Event::Start(element) => {
                depth += 1;
                let name = element.local_name().into_inner();
                match name {
                    "testsuites" | "testsuite" => seen_root = true,
                    "testcase" => {
                        case = Some(false);
                        case_depth = depth;
                    }
                    "skipped" if case.is_some() => case = Some(true),
                    "error" if case.is_none() => complete = false,
                    _ => {}
                }
            }
            Event::Empty(element) => match element.local_name().into_inner() {
                "testsuites" | "testsuite" => seen_root = true,
                "testcase" => executed += 1,
                "skipped" if case.is_some() => case = Some(true),
                "error" if case.is_none() => complete = false,
                _ => {}
            },
            Event::End(element) => {
                if element.local_name().into_inner() == "testcase" && depth == case_depth {
                    if case == Some(false) {
                        executed += 1;
                    }
                    case = None;
                }
                depth = depth.saturating_sub(1);
            }
            Event::Eof => break,
            _ => {}
        }
        buf.clear();
    }
    if !seen_root {
        return Err(not_junit("it holds no <testsuites> or <testsuite>"));
    }
    // A report cut short leaves elements open: the run did not finish
    // writing it.
    if depth != 0 {
        complete = false;
    }
    Ok(TestResult { executed, complete })
}

/// What a Jest report says of a run, as `jest --json` writes it and
/// Vitest's `json` reporter writes it in the same form: how many tests
/// ran to an outcome, by the runner's own counts of those that passed
/// and failed (one skipped or todo did not run), and whether the report
/// is whole and says the run finished: read to its end, not interrupted
/// (Jest's `wasInterrupted`), and no file that could not be run, which
/// Jest counts (`numRuntimeErrorTestSuites`) and Vitest says by a file
/// that failed where none of its tests did (one it could not parse, or
/// whose setup threw). A report cut short is one the runner did not
/// finish writing; one that is no JSON, or no Jest report, is refused,
/// saying so.
pub fn jest(content: &[u8]) -> Result<TestResult, Error> {
    #[derive(serde::Deserialize)]
    #[serde(rename_all = "camelCase")]
    struct Report {
        num_passed_tests: u64,
        num_failed_tests: u64,
        #[serde(default)]
        num_runtime_error_test_suites: u64,
        #[serde(default)]
        was_interrupted: bool,
        test_results: Vec<File>,
    }
    #[derive(serde::Deserialize)]
    #[serde(rename_all = "camelCase")]
    struct File {
        status: String,
        assertion_results: Vec<Case>,
    }
    #[derive(serde::Deserialize)]
    struct Case {
        status: String,
    }
    let report: Report = match serde_json::from_slice(content) {
        Ok(report) => report,
        // An object begun and cut short is a report the runner did not
        // finish writing.
        Err(error) if error.is_eof() && content.trim_ascii_start().starts_with(b"{") => {
            return Ok(TestResult {
                executed: 0,
                complete: false,
            })
        }
        Err(error) => return Err(not_report("Jest JSON", "as Jest's --json writes it", error)),
    };
    let unrun = report.test_results.iter().any(|file| {
        file.status == "failed"
            && !file
                .assertion_results
                .iter()
                .any(|case| case.status == "failed")
    });
    Ok(TestResult {
        executed: report.num_passed_tests + report.num_failed_tests,
        complete: !report.was_interrupted && report.num_runtime_error_test_suites == 0 && !unrun,
    })
}

fn not_junit(why: impl std::fmt::Display) -> Error {
    not_report("JUnit XML", "as JUnit XML", why)
}

/// The refusal of a report that is not of the `format` its plugin reads,
/// and how a runner is to write it (`written`).
fn not_report(format: &str, written: &str, why: impl std::fmt::Display) -> Error {
    Error::new(
        Code::InvalidArgument,
        "report-not-read",
        format!("the test's report is no {format} report: {why}"),
    )
    .help(format!(
        "Have the runner write its report {written} where the test says it does."
    ))
}

#[cfg(test)]
mod tests {
    use super::junit;
    use crate::TestResult;

    #[test]
    fn a_junit_report_says_how_many_tests_ran_and_whether_it_finished() {
        let whole = br#"<?xml version="1.0"?><testsuites><testsuite name="s" tests="3">
            <testcase name="a"/><testcase name="b"><failure>no</failure></testcase>
            <testcase name="c"><skipped/></testcase></testsuite></testsuites>"#;
        assert_eq!(
            junit(whole).unwrap(),
            TestResult {
                executed: 2,
                complete: true
            }
        );
        let none = br#"<testsuites><testsuite name="s" tests="0"/></testsuites>"#;
        assert_eq!(
            junit(none).unwrap(),
            TestResult {
                executed: 0,
                complete: true
            }
        );
        let skipped = br#"<testsuite><testcase name="a"><skipped/></testcase></testsuite>"#;
        assert_eq!(
            junit(skipped).unwrap(),
            TestResult {
                executed: 0,
                complete: true
            }
        );
        let cut = br#"<testsuites><testsuite name="s"><testcase name="a"/>"#;
        assert_eq!(
            junit(cut).unwrap(),
            TestResult {
                executed: 1,
                complete: false
            }
        );
        let uncollected =
            br#"<testsuite><error message="collection failure"/><testcase name="a"/></testsuite>"#;
        assert_eq!(
            junit(uncollected).unwrap(),
            TestResult {
                executed: 1,
                complete: false
            }
        );
        let half = br#"<testsuites><testsuite name="s"><testcase name="a"/><testcase na"#;
        assert!(!junit(half).unwrap().complete);
        assert!(junit(b"<html><body/></html>").is_err());
        assert!(junit(b"").is_err());
    }

    /// What a Jest report says of a run, as Jest's `--json` and Vitest's
    /// `json` reporter each wrote it of the same cases: tests that ran to
    /// an outcome, by the runner's own counts (a skipped and a todo test
    /// did not run); a run of none, which is complete; a file that could
    /// not run (Jest's runtime error, Vitest's file that failed with no
    /// test failed), a run that was interrupted and a report cut short,
    /// none of them complete; and what is no Jest report, refused.
    #[test]
    fn a_jest_report_says_how_many_tests_ran_and_whether_it_finished() {
        let ran = |executed, complete| TestResult { executed, complete };
        // Jest 30.5.2: one test passed, one skipped, one todo.
        let jest = br#"{"numFailedTestSuites":0,"numFailedTests":0,"numPassedTestSuites":1,"numPassedTests":1,"numPendingTestSuites":0,"numPendingTests":1,"numRuntimeErrorTestSuites":0,"numTodoTests":1,"numTotalTestSuites":1,"numTotalTests":3,"openHandles":[],"snapshot":{},"startTime":1,"success":true,"testResults":[{"assertionResults":[{"status":"passed","title":"passes"},{"status":"pending","title":"skipped"},{"status":"todo","title":"todo"}],"endTime":2,"message":"","name":"/w/a.test.cjs","startTime":1,"status":"focused","summary":""}],"wasInterrupted":false}
"#;
        assert_eq!(jest_report(jest), ran(1, true));
        // Vitest 5.1.2, of the same file.
        let vitest = br#"{"numTotalTestSuites":1,"numPassedTestSuites":1,"numFailedTestSuites":0,"numPendingTestSuites":0,"numTotalTests":3,"numPassedTests":1,"numFailedTests":0,"numPendingTests":1,"numTodoTests":1,"snapshot":{},"startTime":1,"success":true,"testResults":[{"assertionResults":[{"status":"passed","title":"passes"},{"status":"skipped","title":"skipped"},{"status":"todo","title":"todo"}],"startTime":1,"endTime":2,"status":"passed","message":"","name":"/w/src/a.test.js"}]}"#;
        assert_eq!(jest_report(vitest), ran(1, true));
        // A run of none, each told to pass with no tests.
        let none = br#"{"numFailedTests":0,"numPassedTests":0,"numPendingTests":0,"numRuntimeErrorTestSuites":0,"numTotalTests":0,"success":true,"testResults":[],"wasInterrupted":false}"#;
        assert_eq!(jest_report(none), ran(0, true));
        let failed = br#"{"numFailedTests":1,"numPassedTests":1,"numRuntimeErrorTestSuites":0,"testResults":[{"assertionResults":[{"status":"failed"}],"status":"failed"},{"assertionResults":[{"status":"passed"}],"status":"passed"}],"wasInterrupted":false}"#;
        assert_eq!(jest_report(failed), ran(2, true));
        // Jest: a file that could not be run.
        let runtime = br#"{"numFailedTests":0,"numPassedTests":1,"numRuntimeErrorTestSuites":1,"testResults":[{"assertionResults":[],"status":"failed","message":"SyntaxError"},{"assertionResults":[{"status":"passed"}],"status":"focused"}],"wasInterrupted":false}"#;
        assert_eq!(jest_report(runtime), ran(1, false));
        // Vitest: a file that failed, none of its tests having failed: it
        // could not be parsed, or its setup threw.
        let unrun = br#"{"numFailedTests":0,"numPassedTests":1,"testResults":[{"assertionResults":[{"status":"passed"}],"status":"passed","message":""},{"assertionResults":[{"status":"skipped"}],"status":"failed","message":"setup broke"}]}"#;
        assert_eq!(jest_report(unrun), ran(1, false));
        let interrupted = br#"{"numFailedTests":0,"numPassedTests":1,"numRuntimeErrorTestSuites":0,"testResults":[],"wasInterrupted":true}"#;
        assert_eq!(jest_report(interrupted), ran(1, false));
        assert!(!jest_report(&jest[..200]).complete);
        for not in [
            &b""[..],
            b"<testsuites/>",
            b"[]",
            br#"{"numPassedTests":1}"#,
            br#"{"numPassedTests":-1,"numFailedTests":0,"testResults":[]}"#,
            br#"{"numPassedTests":1,"numFailedTests":0,"testResults":[]} {}"#,
        ] {
            let refused = super::jest(not).expect_err("no Jest report");
            assert_eq!(refused.reason, "report-not-read", "{not:?}");
        }
    }

    fn jest_report(content: &[u8]) -> TestResult {
        super::jest(content).expect("a Jest report")
    }
}
