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
            Err(error) => return Err(not_junit(error)),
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

fn not_junit(why: impl std::fmt::Display) -> Error {
    Error::new(
        Code::InvalidArgument,
        "report-not-read",
        format!("the test's report is no JUnit XML report: {why}"),
    )
    .help("Have the runner write its report as JUnit XML where the test says it does.")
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
}
