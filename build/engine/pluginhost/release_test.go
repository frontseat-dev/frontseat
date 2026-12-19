package pluginhost_test

import (
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost/conformance"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

// releaseFixture is what the release plugin is asked and must answer,
// spelled out independently of the Rust: Release Flow, where a branch
// release/<line> releases its line, of as many numbers as the unit's
// scheme takes, and every other branch a prerelease; trunk, which
// differs only where the default branch releases, stable and held to no
// line; and conventional
// commits, where the heaviest commit says how far a version moves, and
// never to what.
func releaseFixture() conformance.Fixture {
	on := func(branch string) *pluginv1.BranchRequest {
		return &pluginv1.BranchRequest{Strategy: "release-flow", Branch: branch, DefaultBranch: "main"}
	}
	trunk := func(branch, defaultBranch string) *pluginv1.BranchRequest {
		return &pluginv1.BranchRequest{Strategy: "trunk", Branch: branch, DefaultBranch: defaultBranch}
	}
	of := func(branch string, scheme typev1.VersionScheme) *pluginv1.BranchRequest {
		request := on(branch)
		request.Unit = &pluginv1.ReleaseUnitFacts{Scheme: scheme}
		return request
	}
	commits := func(messages ...string) []*pluginv1.ReleaseCommit {
		var out []*pluginv1.ReleaseCommit
		for i, message := range messages {
			out = append(out, &pluginv1.ReleaseCommit{Id: string(rune('a' + i)), Message: message})
		}
		return out
	}
	after := func(last string, messages ...string) *pluginv1.VersionRequest {
		return &pluginv1.VersionRequest{Strategy: "conventional-commits", LastVersion: last, Commits: commits(messages...)}
	}
	patch, minor, major, none := int32(typev1.Bump_BUMP_PATCH), int32(typev1.Bump_BUMP_MINOR), int32(typev1.Bump_BUMP_MAJOR), typev1.Bump_BUMP_NONE
	reason := func(commit string, bump int32, summary string) *pluginv1.VersionReason {
		return &pluginv1.VersionReason{Commit: commit, Bump: typev1.Bump(bump), Summary: summary}
	}
	return conformance.Fixture{
		Name: "release",
		ABI:  46, Description: &pluginv1.DescribeResponse{Name: "release", Release: &pluginv1.ReleaseRoles{
			Branchings: []string{"release-flow", "trunk"}, Versionings: []string{"conventional-commits"},
		}},
		Branches: []conformance.BranchCase{
			{Request: on("release/0.77"), Want: &pluginv1.BranchResponse{Releases: true, Line: "0.77", Channel: "0.77"}},
			{Request: on("release/1.26"), Want: &pluginv1.BranchResponse{Releases: true, Line: "1.26", Channel: "1.26"}},
			{Request: on("main"), Want: &pluginv1.BranchResponse{Releases: true, Prerelease: true, Channel: "main", AtLeast: typev1.Bump_BUMP_MINOR}},
			{Request: on("feat/greet"), Want: &pluginv1.BranchResponse{Releases: true, Prerelease: true, Channel: "feat-greet"}},
			{Request: on("release/1.26.0"), Want: &pluginv1.BranchResponse{Reason: `"release/1.26.0" is no release branch; under Release Flow a release is made from a branch release/<major>.<minor>`}},
			{Request: on("release/01.2"), Want: &pluginv1.BranchResponse{Reason: `"release/01.2" is no release branch; under Release Flow a release is made from a branch release/<major>.<minor>`}},
			{Request: of("release/109", typev1.VersionScheme_VERSION_SCHEME_NUMBER), Want: &pluginv1.BranchResponse{Releases: true, Line: "109", Channel: "109"}},
			{Request: of("release/1.26", typev1.VersionScheme_VERSION_SCHEME_NUMBER), Want: &pluginv1.BranchResponse{Reason: `"release/1.26" is no release branch; under Release Flow a release is made from a branch release/<number>`}},
			{Request: of("release/2", typev1.VersionScheme_VERSION_SCHEME_MAJOR_MINOR), Want: &pluginv1.BranchResponse{Releases: true, Line: "2", Channel: "2"}},
			{Request: of("release/2.541", typev1.VersionScheme_VERSION_SCHEME_MAJOR_MINOR), Want: &pluginv1.BranchResponse{Releases: true, Line: "2.541", Channel: "2.541"}},
			{Request: of("release/2026.1", typev1.VersionScheme_VERSION_SCHEME_CALENDAR), Want: &pluginv1.BranchResponse{Releases: true, Line: "2026.1", Channel: "2026.1"}},
			// The rules in order, the first that fits: a line by its name,
			// whatever is known of the default branch and whether it is that
			// branch; a branch beneath release/ of no line releases nothing;
			// nothing else releases where the default branch is not known;
			// the default branch releases, stable under trunk; any other
			// branch a prerelease.
			{Request: trunk("release/1.26", "main"), Want: &pluginv1.BranchResponse{Releases: true, Line: "1.26", Channel: "1.26"}},
			{Request: trunk("release/1.26", ""), Want: &pluginv1.BranchResponse{Releases: true, Line: "1.26", Channel: "1.26"}},
			{Request: trunk("release/1.26", "release/1.26"), Want: &pluginv1.BranchResponse{Releases: true, Line: "1.26", Channel: "1.26"}},
			{Request: &pluginv1.BranchRequest{Strategy: "release-flow", Branch: "release/1.26", DefaultBranch: "release/1.26"}, Want: &pluginv1.BranchResponse{Releases: true, Line: "1.26", Channel: "1.26"}},
			{Request: &pluginv1.BranchRequest{Strategy: "release-flow", Branch: "release/1.26"}, Want: &pluginv1.BranchResponse{Releases: true, Line: "1.26", Channel: "1.26"}},
			{Request: trunk("release/next", "main"), Want: &pluginv1.BranchResponse{Reason: `"release/next" is no release branch; under trunk a release is made from the default branch or from a branch release/<major>.<minor>`}},
			{Request: trunk("feat/x", ""), Want: &pluginv1.BranchResponse{Reason: `the default branch of this repository is not known here, so what "feat/x" is heading for is not; under trunk a release is made from the default branch or from a branch release/<major>.<minor>`}},
			{Request: trunk("main", "main"), Want: &pluginv1.BranchResponse{Releases: true, Channel: "latest"}},
			{Request: trunk("feat/greet", "main"), Want: &pluginv1.BranchResponse{Releases: true, Prerelease: true, Channel: "feat-greet"}},
			{Request: &pluginv1.BranchRequest{Strategy: "github-flow", Branch: "main", DefaultBranch: "main"}, Refused: "UNCLAIMED_STRATEGY"},
		},
		Versions: []conformance.VersionCase{
			{Request: after("0.76.1", "fix: trim the greeting"), Want: &pluginv1.VersionResponse{
				Bump: typev1.Bump(patch), Reasons: []*pluginv1.VersionReason{reason("a", patch, "fix: trim the greeting")},
				Notes: "### Fixes\n\n- trim the greeting",
			}},
			{Request: after("0.76.1", "docs: say more", "fix: trim the greeting\n\nIt was long.", "feat: greet by name"), Want: &pluginv1.VersionResponse{
				Bump: typev1.Bump(minor), Reasons: []*pluginv1.VersionReason{reason("c", minor, "feat: greet by name"), reason("b", patch, "fix: trim the greeting")},
				Notes: "### Features\n\n- greet by name\n\n### Fixes\n\n- trim the greeting",
			}},
			// Below 1.0 a breaking change is a minor; from 1.0 on, a major.
			{Request: after("0.76.1", "feat!: drop the old greeting"), Want: &pluginv1.VersionResponse{
				Bump: typev1.Bump(minor), Reasons: []*pluginv1.VersionReason{reason("a", minor, "feat!: drop the old greeting")},
				Notes: "### Breaking changes\n\n- drop the old greeting",
			}},
			{Request: after("1.2.3", "feat!: drop the old greeting"), Want: &pluginv1.VersionResponse{
				Bump: typev1.Bump(major), Reasons: []*pluginv1.VersionReason{reason("a", major, "feat!: drop the old greeting")},
				Notes: "### Breaking changes\n\n- drop the old greeting",
			}},
			{Request: after("1.2.3", "docs: say more", "not a conventional commit"), Want: &pluginv1.VersionResponse{Bump: none}},
			{Request: after("1.2.3"), Want: &pluginv1.VersionResponse{Bump: none}},
			{Request: after("", "docs: say more"), Want: &pluginv1.VersionResponse{Bump: none}},
			// A unit of another scheme is told its value as three numbers.
			{Request: after("108.0.0", "fix: trim the greeting"), Want: &pluginv1.VersionResponse{
				Bump: typev1.Bump(patch), Reasons: []*pluginv1.VersionReason{reason("a", patch, "fix: trim the greeting")},
				Notes: "### Fixes\n\n- trim the greeting",
			}},
			{Request: after("108", "fix: trim the greeting"), Refused: "INVALID_VERSION"},
			{Request: after("1.2", "fix: trim the greeting"), Refused: "INVALID_VERSION"},
			{Request: &pluginv1.VersionRequest{Strategy: "manual", LastVersion: "1.2.3"}, Refused: "UNCLAIMED_STRATEGY"},
		},
	}
}
