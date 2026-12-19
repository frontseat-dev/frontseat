use frontseat_plugin::prelude::*;

fn on(branch: &str) -> BranchRequest {
    BranchRequest {
        strategy: "release-flow".into(),
        branch: branch.into(),
        default_branch: "main".into(),
        ..Default::default()
    }
}

fn after(last: &str, messages: &[&str]) -> VersionRequest {
    VersionRequest {
        strategy: "conventional-commits".into(),
        last_version: last.into(),
        commits: messages
            .iter()
            .enumerate()
            .map(|(i, message)| ReleaseCommit {
                id: format!("c{i}"),
                message: (*message).into(),
                ..Default::default()
            })
            .collect(),
        ..Default::default()
    }
}

// Branch answers by the branching strategy it is asked of, and Version
// by the one versioning strategy the plugin claims: a second claimed is
// served by a match on the strategy, and this test is changed with it.
#[test]
fn it_says_the_strategies_it_serves() {
    let described = crate::served().describe();
    assert_eq!(described.name, "release");
    assert_eq!(described.branchings, ["release-flow", "trunk"]);
    assert_eq!(described.versionings, ["conventional-commits"]);
}

#[test]
fn under_release_flow_a_release_branch_releases_its_line_and_one_written_wrongly_nothing() {
    let plugin = crate::served();
    for (branch, line) in [
        ("release/1.26", "1.26"),
        ("release/0.77", "0.77"),
        ("release/10.0", "10.0"),
    ] {
        let answered = plugin.branch(&on(branch)).unwrap();
        assert!(answered.releases, "{branch}");
        assert_eq!(answered.line, line, "{branch}");
        assert_eq!(answered.channel, line, "{branch}");
    }
    for branch in [
        "release/1",
        "release/1.26.0",
        "release/01.2",
        "release/1.02",
        "release/1.x",
        "release/-1.2",
        "release/1.2/x",
        "release/",
        "release/next",
        "",
        "///",
    ] {
        let answered = plugin.branch(&on(branch)).unwrap();
        assert!(!answered.releases, "{branch:?} releases");
        assert!(!answered.reason.is_empty(), "{branch:?} says no reason");
        assert!(answered.line.is_empty(), "{branch:?}");
        assert!(!answered.prerelease, "{branch:?} releases a prerelease");
    }
}

/// Every branch that is no release branch releases a prerelease, of a
/// channel its name gives, held to no line; the default branch is
/// heading for the next minor at least, and any other for whatever its
/// commits call for. The control is a release branch, which releases no
/// prerelease.
#[test]
fn under_release_flow_a_branch_that_is_no_release_branch_releases_a_prerelease() {
    let plugin = crate::served();
    for (branch, channel, at_least) in [
        ("main", "main", Bump::Minor),
        ("feat/greet", "feat-greet", Bump::Unspecified),
        (
            "feat/greet_by.name",
            "feat-greet-by-name",
            Bump::Unspecified,
        ),
        ("-fix", "fix", Bump::Unspecified),
        ("releases/1.2", "releases-1-2", Bump::Unspecified),
    ] {
        let answered = plugin.branch(&on(branch)).unwrap();
        assert!(answered.releases && answered.prerelease, "{branch}");
        assert!(
            answered.reason.is_empty() && answered.line.is_empty(),
            "{branch}"
        );
        assert_eq!(answered.channel, channel, "{branch}");
        assert_eq!(answered.at_least, i32::from(at_least), "{branch}");
    }
    let long = "x".repeat(300);
    assert_eq!(plugin.branch(&on(&long)).unwrap().channel.len(), 128);
    // Where the default branch is not known, where a branch is heading
    // is not, and it releases nothing; a release branch still releases.
    for branch in ["main", "feat/greet"] {
        let mut unknown = on(branch);
        unknown.default_branch = String::new();
        let answered = plugin.branch(&unknown).unwrap();
        assert!(!answered.releases && !answered.prerelease, "{branch}");
        assert!(
            answered.reason.contains("is not known here"),
            "{}",
            answered.reason
        );
    }
    let mut cut = on("release/1.26");
    cut.default_branch = String::new();
    assert!(plugin.branch(&cut).unwrap().releases);
    let control = plugin.branch(&on("release/1.26")).unwrap();
    assert!(control.releases && !control.prerelease);
    assert_eq!(control.at_least, i32::from(Bump::Unspecified));
}

fn of(branch: &str, scheme: VersionScheme) -> BranchRequest {
    BranchRequest {
        unit: Some(ReleaseUnitFacts {
            scheme: scheme as i32,
            ..Default::default()
        }),
        ..on(branch)
    }
}

/// A release branch's line is of as many numbers as the unit's scheme
/// takes, and a branch of another shape is no release branch, and says
/// what one is.
#[test]
fn under_release_flow_a_line_is_as_many_numbers_as_the_units_scheme_takes() {
    let plugin = crate::served();
    for (scheme, releasing, not, says) in [
        (
            VersionScheme::Semver,
            &["release/1.26"][..],
            &["release/2", "release/2.541.1"][..],
            "release/<major>.<minor>",
        ),
        (
            VersionScheme::Calendar,
            &["release/2026.1"][..],
            &["release/2026", "release/2026.1.0"][..],
            "release/<major>.<minor>",
        ),
        (
            VersionScheme::MajorMinor,
            &["release/2", "release/2.541"][..],
            &["release/2.541.1", "release/02"][..],
            "release/<major> or release/<major>.<minor>",
        ),
        (
            VersionScheme::Number,
            &["release/109"][..],
            &["release/1.26", "release/0109"][..],
            "release/<number>",
        ),
    ] {
        for branch in releasing {
            let answered = plugin.branch(&of(branch, scheme)).unwrap();
            let line = branch.strip_prefix("release/").unwrap();
            assert!(answered.releases, "{scheme:?} {branch}");
            assert_eq!(answered.line, line, "{scheme:?} {branch}");
        }
        for branch in not {
            let answered = plugin.branch(&of(branch, scheme)).unwrap();
            assert!(!answered.releases, "{scheme:?} {branch} releases");
            assert!(
                answered.reason.ends_with(says),
                "{scheme:?} {branch}: {}",
                answered.reason
            );
        }
    }
}

#[test]
fn a_release_branch_that_is_the_default_branch_still_releases() {
    let mut request = on("release/1.2");
    request.default_branch = "release/1.2".into();
    assert!(crate::served().branch(&request).unwrap().releases);
}

fn under(strategy: &str, branch: &str, default_branch: &str) -> BranchRequest {
    BranchRequest {
        strategy: strategy.into(),
        default_branch: default_branch.into(),
        ..on(branch)
    }
}

/// Under trunk the rules are Release Flow's, the first that fits, but
/// the fourth: a release branch releases its line; a branch beneath
/// release/ that names none releases nothing; where the default branch
/// is not known nothing else releases; the default branch releases,
/// stable and held to no line; any other branch a prerelease of what its
/// commits call for. The control is Release Flow, asked the same, which
/// differs in the default branch's answer alone.
#[test]
fn under_trunk_the_default_branch_releases_and_every_other_rule_is_release_flows() {
    let plugin = crate::served();
    let cases = [
        ("release/1.26", "main"),
        ("release/next", "main"),
        ("feat/greet", ""),
        ("main", "main"),
        ("feat/greet", "main"),
    ];
    let trunk: Vec<_> = cases
        .iter()
        .map(|(branch, default)| plugin.branch(&under("trunk", branch, default)).unwrap())
        .collect();
    let flow: Vec<_> = cases
        .iter()
        .map(|(branch, default)| {
            plugin
                .branch(&under("release-flow", branch, default))
                .unwrap()
        })
        .collect();
    // 1: a line.
    assert!(trunk[0].releases && !trunk[0].prerelease, "{:?}", trunk[0]);
    assert_eq!(
        (trunk[0].line.as_str(), trunk[0].channel.as_str()),
        ("1.26", "1.26")
    );
    // 2: beneath release/, no line: nothing, saying what a release branch is.
    assert!(!trunk[1].releases, "{:?}", trunk[1]);
    assert_eq!(
        trunk[1].reason,
        r#""release/next" is no release branch; under trunk a release is made from the default branch or from a branch release/<major>.<minor>"#
    );
    // 3: the default branch not known: nothing, saying so.
    assert!(!trunk[2].releases, "{:?}", trunk[2]);
    assert!(
        trunk[2].reason.contains("is not known here"),
        "{}",
        trunk[2].reason
    );
    // 4: the default branch: stable, held to no line, at no least.
    assert_eq!(
        trunk[3],
        BranchResponse {
            releases: true,
            channel: "latest".into(),
            ..Default::default()
        }
    );
    // 5: any other: a prerelease of what its commits call for.
    assert!(trunk[4].releases && trunk[4].prerelease, "{:?}", trunk[4]);
    assert_eq!(trunk[4].channel, "feat-greet");
    assert!(trunk[4].line.is_empty());
    assert_eq!(trunk[4].at_least, i32::from(Bump::Unspecified));
    // The control: Release Flow answers each alike, but the default
    // branch, which is a prerelease heading for the next minor.
    for (i, (t, f)) in trunk.iter().zip(&flow).enumerate() {
        if i == 3 {
            assert!(f.releases && f.prerelease && f.line.is_empty(), "{f:?}");
            assert_eq!(f.channel, "main");
            assert_eq!(f.at_least, i32::from(Bump::Minor));
            continue;
        }
        assert_eq!(
            (t.releases, &t.line, &t.channel, t.prerelease, t.at_least),
            (f.releases, &f.line, &f.channel, f.prerelease, f.at_least),
            "{:?}",
            cases[i]
        );
    }
}

/// A release branch is a line by its name alone, under both strategies,
/// whether the default branch is known or not, and whether it is that
/// branch or not: a commit is planned one way wherever it is planned.
/// The control is another branch, which releases nothing where the
/// default branch is not known, and a default branch named main, which
/// is no line.
#[test]
fn a_release_branch_is_a_line_whatever_is_known_of_the_default_branch() {
    let plugin = crate::served();
    for strategy in ["trunk", "release-flow"] {
        for default in ["", "main", "release/1.26"] {
            let answered = plugin
                .branch(&under(strategy, "release/1.26", default))
                .unwrap();
            assert!(
                answered.releases && !answered.prerelease,
                "{strategy} {default:?}: {answered:?}"
            );
            assert_eq!(answered.line, "1.26", "{strategy} {default:?}");
            assert_eq!(answered.channel, "1.26", "{strategy} {default:?}");
        }
        let unknown = plugin.branch(&under(strategy, "feat/x", "")).unwrap();
        assert!(
            !unknown.releases && !unknown.reason.is_empty(),
            "{strategy}: {unknown:?}"
        );
        let main = plugin.branch(&under(strategy, "main", "main")).unwrap();
        assert!(
            main.releases && main.line.is_empty(),
            "{strategy}: {main:?}"
        );
    }
}

/// Conventional commits say how far a unit moves, by its heaviest
/// commit, and never to what: the host moves the version, by the unit's
/// scheme.
#[test]
fn conventional_commits_say_how_far_by_the_heaviest_commit() {
    let plugin = crate::served();
    for (last, messages, bump) in [
        ("1.2.3", vec!["fix: trim"], Bump::Patch),
        ("1.2.3", vec!["perf: faster"], Bump::Patch),
        (
            "1.2.3",
            vec!["fix: trim", "feat: greet by name"],
            Bump::Minor,
        ),
        (
            "1.2.3",
            vec!["feat(greet): by name", "fix: trim"],
            Bump::Minor,
        ),
        ("1.2.3", vec!["feat!: drop the old greeting"], Bump::Major),
        (
            "1.2.3",
            vec!["fix: trim\n\nBREAKING CHANGE: the greeting is shorter"],
            Bump::Major,
        ),
        // Below 1.0 a breaking change is a minor: 0.x never becomes 1.0 by a commit.
        ("0.76.1", vec!["feat!: drop the old greeting"], Bump::Minor),
        ("0.76.1", vec!["feat: greet by name"], Bump::Minor),
        ("0.76.1", vec!["fix: trim"], Bump::Patch),
        // A unit of another scheme is told its value as three numbers.
        ("108.0.0", vec!["feat!: drop the old greeting"], Bump::Major),
    ] {
        let answered = plugin.version(&after(last, &messages)).unwrap();
        assert_eq!(answered.bump, bump as i32, "{last} {messages:?}");
        assert!(!answered.reasons.is_empty(), "{last} {messages:?}");
        assert_eq!(
            answered.reasons[0].bump, bump as i32,
            "heaviest first: {messages:?}"
        );
    }
}

#[test]
fn commits_that_release_nothing_hold_a_version() {
    let plugin = crate::served();
    for messages in [
        vec![],
        vec!["docs: say more"],
        vec!["chore: tidy", "test: more", "ci: faster"],
        vec!["not a conventional commit"],
        vec!["Merge branch 'main' into release/1.2"],
        vec![""],
    ] {
        let answered = plugin.version(&after("1.2.3", &messages)).unwrap();
        assert_eq!(answered.bump, Bump::None as i32, "{messages:?}");
        assert!(answered.reasons.is_empty(), "{messages:?}");
    }
}

/// A unit never released is weighed as one below 1.0: its first version
/// is the host's to say, whatever its commits move it by.
#[test]
fn a_unit_never_released_is_weighed_as_below_one() {
    let plugin = crate::served();
    for (messages, bump) in [
        (vec![], Bump::None),
        (vec!["docs: say more"], Bump::None),
        (vec!["feat!: everything"], Bump::Minor),
    ] {
        let answered = plugin.version(&after("", &messages)).unwrap();
        assert_eq!(answered.bump, bump as i32, "{messages:?}");
    }
}

#[test]
fn reasons_name_their_commits_and_notes_say_what_changed() {
    let answered = crate::served()
        .version(&after(
            "1.2.3",
            &[
                "docs: say more",
                "fix: trim the greeting\n\nbody",
                "feat: greet by name",
            ],
        ))
        .unwrap();
    let said: Vec<_> = answered
        .reasons
        .iter()
        .map(|r| (r.commit.as_str(), r.summary.as_str()))
        .collect();
    assert_eq!(
        said,
        [
            ("c2", "feat: greet by name"),
            ("c1", "fix: trim the greeting")
        ]
    );
    assert!(
        answered.notes.contains("greet by name"),
        "{}",
        answered.notes
    );
    assert!(
        answered.notes.contains("trim the greeting"),
        "{}",
        answered.notes
    );
    assert!(!answered.notes.contains("say more"), "{}", answered.notes);
}

#[test]
fn what_it_is_asked_wrongly_is_refused() {
    // A strategy it does not serve is refused as the host asks it,
    // through the SDK's dispatch.
    let asked = frontseat_plugin_test::TestPlugin::new(crate::served());
    let mut branch = on("release/1.2");
    branch.strategy = "github-flow".into();
    let refused = asked.branch(branch).refused("unclaimed-strategy");
    assert_eq!(refused.code, Code::InvalidArgument);
    let mut version = after("1.2.3", &["fix: trim"]);
    version.strategy = "manual".into();
    let refused = asked.version(version).refused("unclaimed-strategy");
    assert_eq!(refused.code, Code::InvalidArgument);
    let plugin = crate::served();
    for last in ["1.2", "v1.2.3", "108", "4.2.23.Final"] {
        let error = plugin.version(&after(last, &["fix: trim"])).unwrap_err();
        assert_eq!(error.code, Code::InvalidArgument, "{last:?}");
    }
    assert!(
        plugin.version(&after("1.2.3", &["fix: trim"])).is_ok(),
        "the control was refused"
    );
}

#[test]
fn a_breaking_change_is_said_as_one_whatever_it_moves_the_version_by() {
    for last in ["0.76.1", "1.2.3"] {
        let answered = crate::served()
            .version(&after(
                last,
                &["feat!: drop the old greeting", "feat: greet by name"],
            ))
            .unwrap();
        assert!(
            answered
                .notes
                .starts_with("### Breaking changes\n\n- drop the old greeting"),
            "{last}: {}",
            answered.notes
        );
        assert!(
            answered.notes.contains("### Features\n\n- greet by name"),
            "{last}: {}",
            answered.notes
        );
    }
}
