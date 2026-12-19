use frontseat_plugin::prelude::*;

pub(super) const RELEASE_FLOW: &str = "release-flow";
pub(super) const TRUNK: &str = "trunk";

/// What a branch releases, by the rules of a strategy, the first that
/// fits:
///
/// 1. A release branch, `release/<line>`, releases, held to the line its
///    name gives. A line is as many numbers as the unit's scheme takes:
///    `release/1.26` under semver and calendar; `release/2` or
///    `release/2.541` under major-minor; `release/109` under number. A
///    line is known by the branch's name alone, so a release branch
///    releases whatever is known of the default branch, and a default
///    branch so named is a line too.
/// 2. A branch beneath `release/` that names no line releases nothing:
///    it is a release branch written wrongly, and says so.
/// 3. Where the default branch is not known, a branch releases nothing,
///    and says so: what it is heading for is not known either.
/// 4. The default branch: under trunk, it releases, held to no line,
///    channel `latest`; under Release Flow, where work lands, it is
///    heading for a line not cut yet, and releases a prerelease of the
///    next minor at least above everything released.
/// 5. Any other branch releases a prerelease of whatever its commits
///    call for, of a channel its name gives.
///
/// The two strategies differ in rule 4 alone.
pub(super) fn answer(request: &BranchRequest) -> BranchResponse {
    let trunk = request.strategy == TRUNK;
    let scheme = request
        .unit
        .as_ref()
        .and_then(|unit| VersionScheme::try_from(unit.scheme).ok())
        .unwrap_or(VersionScheme::Semver);
    if let Some(line) = line_of(&request.branch, scheme) {
        return BranchResponse {
            releases: true,
            line: line.into(),
            channel: line.into(),
            ..Default::default()
        };
    }
    // Where a release is made from, as a branch that releases none is told.
    let from = format!(
        "under {} a release is made from {}release/{}",
        if trunk { "trunk" } else { "Release Flow" },
        if trunk {
            "the default branch or from a branch "
        } else {
            "a branch "
        },
        shape(scheme)
    );
    let channel = channel_of(&request.branch);
    if request.branch.starts_with("release/") || channel.is_empty() {
        return BranchResponse {
            reason: format!("{:?} is no release branch; {from}", request.branch),
            ..Default::default()
        };
    }
    // Which branch is the default is a fact of where the repository was
    // brought from, and a clone made otherwise does not know it: where a
    // branch is heading, and under trunk whether it is the one that
    // releases, is then not known either, and it is said so, not
    // guessed, so that one commit is not planned two ways.
    if request.default_branch.is_empty() {
        return BranchResponse {
            reason: format!(
                "the default branch of this repository is not known here, so what {:?} is heading for is not; {from}",
                request.branch
            ),
            ..Default::default()
        };
    }
    let default = request.branch == request.default_branch;
    if default && trunk {
        return BranchResponse {
            releases: true,
            channel: "latest".into(),
            ..Default::default()
        };
    }
    let at_least = if default {
        Bump::Minor
    } else {
        Bump::Unspecified
    };
    BranchResponse {
        releases: true,
        prerelease: true,
        channel,
        at_least: at_least.into(),
        ..Default::default()
    }
}

/// The channel a branch's prereleases are of: its name, as a channel is
/// named, every character but a letter, a digit and a dash made a dash,
/// from its first letter or digit, as far as a channel's name goes. It
/// is empty for a branch whose name holds neither.
fn channel_of(branch: &str) -> String {
    branch
        .chars()
        .skip_while(|c| !c.is_ascii_alphanumeric())
        .map(|c| if c.is_ascii_alphanumeric() { c } else { '-' })
        .take(128)
        .collect()
}

/// The line a release branch's name gives, of as many numbers as the
/// unit's scheme takes: "1.26" of "release/1.26". Each number is written
/// as a version writes it, with no sign and no leading zero, so that one
/// line has one branch.
fn line_of(branch: &str, scheme: VersionScheme) -> Option<&str> {
    let line = branch.strip_prefix("release/")?;
    let parts: Vec<&str> = line.split('.').collect();
    let widths: &[usize] = match scheme {
        VersionScheme::MajorMinor => &[1, 2],
        VersionScheme::Number => &[1],
        _ => &[2],
    };
    (widths.contains(&parts.len()) && parts.iter().all(|part| number(part))).then_some(line)
}

/// How a release branch of a scheme is named.
fn shape(scheme: VersionScheme) -> &'static str {
    match scheme {
        VersionScheme::MajorMinor => "<major> or release/<major>.<minor>",
        VersionScheme::Number => "<number>",
        _ => "<major>.<minor>",
    }
}

fn number(text: &str) -> bool {
    !text.is_empty()
        && text.bytes().all(|b| b.is_ascii_digit())
        && (text == "0" || !text.starts_with('0'))
        && text.parse::<u64>().is_ok()
}
