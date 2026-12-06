//! The run as mojo-io read it from the test goals' own reports.
use frontseat_plugin::{Code, Error, TestResult};
use serde::Deserialize;

pub(crate) fn result(content: &[u8]) -> Result<TestResult, Error> {
    #[derive(Deserialize)]
    struct Summary {
        executed: u64,
        complete: bool,
    }
    let Summary { executed, complete } = serde_json::from_slice(content).map_err(|err| {
        Error::new(
            Code::InvalidArgument,
            "report-not-read",
            format!("cannot read mojo-io's test report: {err}"),
        )
    })?;
    Ok(TestResult { executed, complete })
}
