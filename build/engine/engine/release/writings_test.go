package release_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/config"
	"github.com/frontseat-dev/frontseat/build/engine/engine/release"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/common/vcs"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
)

// historyOf is what an entity says, with the writings its releases were
// tagged in before.
func historyOf(said config.Release, writings ...config.Writing) config.Release {
	said.Settings[config.ReleaseHistory] = ""
	said.History = writings
	return said
}

// at is a tag at a commit, in the branch's history or not.
func at(name, revision string, inHistory bool) vcs.Tag {
	return vcs.Tag{Name: name, Revision: revision, Reachable: inHistory}
}

// lastOf holds greet's last release, as written, and the commit its
// commits are read since.
func lastOf(t *testing.T, name string, answering *strategies, branch string, tags []vcs.Tag, said []config.Release, last, since string) *buildv1.ReleaseUnit {
	t.Helper()
	history := on(branch, nil, "fix: trim")
	history["services"].tags = tags
	greet := greetOf(t, name, answering, history, said...)
	if greet == nil {
		return nil
	}
	if greet.GetLastVersion() != last || history["services"].since != since {
		t.Errorf("%s: last released as %q, commits read since %q; want %q since %q", name, greet.GetLastVersion(), history["services"].since, last, since)
	}
	return greet
}

// Two writings of one value are one version: a marker and a shorter
// writing name no other version than the full one, as build metadata
// does not. A line's release elsewhere so written is the line's own, and
// what the line releases next comes after it. The control is the line
// with no release elsewhere.
func TestAMarkerAndAShorterWritingNameNoOtherVersion(t *testing.T) {
	final := historyOf(says("greet", "marker", ".Final"), config.Writing{})
	if greet, err := planGreet(&strategies{}, "release/1.0", 0, []vcs.Tag{at("greet/v1.0.0.Final", "r0", true), at("greet/v1.0.1", "elsewhere", false)}, []string{"fix: trim"}, final); err != nil || greet.GetLastVersion() != "1.0.1" || greet.GetNextVersion() != "1.0.2.Final" {
		t.Errorf("a marked version tagged unmarked elsewhere: %v, %v", greet, err)
	}
	if greet, err := planGreet(&strategies{}, "release/1.0", 0, []vcs.Tag{at("greet/v1.0.0.Final", "r0", true)}, []string{"fix: trim"}, final); err != nil || greet.GetNextVersion() != "1.0.1.Final" {
		t.Errorf("control, nothing elsewhere: %v, %v", greet.GetNextVersion(), err)
	}
	shorter := historyOf(says("greet"), config.Writing{Scheme: "major-minor"})
	if greet, err := planGreet(&strategies{}, "release/1.1", 0, []vcs.Tag{at("greet/v1.0.0", "r0", true), at("greet/v1.1", "elsewhere", false)}, []string{"fix: trim"}, shorter); err != nil || greet.GetLastVersion() != "1.1" || greet.GetNextVersion() != "1.1.1" {
		t.Errorf("a version tagged shorter elsewhere: %v, %v", greet, err)
	}
	if greet, err := planGreet(&strategies{}, "release/1.1", 0, []vcs.Tag{at("greet/v1.0.0", "r0", true), at("greet/v1.2", "elsewhere", false)}, []string{"fix: trim"}, shorter); err != nil || greet.GetNextVersion() != "1.1.0" {
		t.Errorf("control, another value elsewhere: %v, %v", greet.GetNextVersion(), err)
	}
}

// A unit found released is said by the version and the tag that are
// there, never spelled again; only a new version is written, in the
// unit's own writing.
func TestAUnitFoundReleasedIsSaidByTheTextAndTagThatAreThere(t *testing.T) {
	commons := historyOf(says("greet", "tag", "rel/commons-text-{version}"), config.Writing{Scheme: "major-minor"})
	greet, err := planGreet(&strategies{}, "release/1.12", 0, []vcs.Tag{at("rel/commons-text-1.12", "head", true)}, nil, commons)
	if err != nil {
		t.Fatal(err)
	}
	if greet.GetReasons()[0].GetKind() != buildv1.ReleaseReason_KIND_RELEASED || greet.GetLastVersion() != "1.12" || greet.GetTag() != "rel/commons-text-1.12" {
		t.Errorf("it is found released as %q, tagged %q, for %v", greet.GetLastVersion(), greet.GetTag(), greet.GetReasons())
	}
	// The control: a new version is written by the unit's scheme.
	greet, err = planGreet(&strategies{}, "release/1.12", 0, []vcs.Tag{at("rel/commons-text-1.12", "r0", true)}, []string{"fix: trim"}, commons)
	if err != nil {
		t.Fatal(err)
	}
	if greet.GetLastVersion() != "1.12" || greet.GetNextVersion() != "1.12.1" || greet.GetTag() != "rel/commons-text-1.12.1" {
		t.Errorf("after 1.12 it is planned from %q to %q, tagged %q", greet.GetLastVersion(), greet.GetNextVersion(), greet.GetTag())
	}
}

// Floating tags, v1 and v1.4 beside v1.4.2, wherever they point, are no
// releases under semver, which plans exactly as before. The control:
// under number, where v1 is of the width the unit declares, it is one.
func TestFloatingTagsArePassedOverUnderSemverAndAreReleasesUnderNumber(t *testing.T) {
	floating := []vcs.Tag{at("greet/v1.4.2", "r0", true), at("greet/v1.4", "r0", true), at("greet/v1", "head", true)}
	lastOf(t, "semver", &strategies{}, "release/1.4", floating, nil, "1.4.2", "r0")
	floatingAtARelease := []vcs.Tag{at("greet/v1.4.2", "r0", true), at("greet/v1.4", "r0", true), at("greet/v1", "r0", true)}
	lastOf(t, "semver, floating at the release", &strategies{}, "release/1.4", floatingAtARelease, nil, "1.4.2", "r0")
	greet, err := planGreet(offLine(), "main", 0, floating, []string{"fix: trim"}, says("greet", "scheme", "number"))
	if err != nil {
		t.Fatal(err)
	}
	if greet.GetReasons()[0].GetKind() != buildv1.ReleaseReason_KIND_RELEASED || greet.GetLastVersion() != "1" || greet.GetTag() != "greet/v1" {
		t.Errorf("under number, the commit greet/v1 names is %q, %v", greet.GetLastVersion(), greet.GetReasons())
	}
}

// Shorter history counts only where it is declared: tags 1.8 and 1.9
// under semver are passed over, and the plan says how many were; with
// major-minor in its history, the unit is planned above them.
func TestShortHistoryCountsOnlyWhereDeclared(t *testing.T) {
	short := reachable("greet/v1.8", "greet/v1.9")
	greet, err := planGreet(&strategies{}, "release/2.0", 0, short, []string{"fix: trim"})
	if err != nil {
		t.Fatal(err)
	}
	if first := greet.GetReasons()[0]; first.GetKind() != buildv1.ReleaseReason_KIND_FIRST_RELEASE || first.GetSummary() != "2 tags spelled as its tag are read by none of its writings, and were passed over" || greet.GetLastVersion() != "" {
		t.Errorf("undeclared, it is planned after %q, for %v", greet.GetLastVersion(), greet.GetReasons())
	}
	greet, err = planGreet(&strategies{}, "release/2.0", 0, short, []string{"fix: trim"}, historyOf(says("greet"), config.Writing{Scheme: "major-minor"}))
	if err != nil {
		t.Fatal(err)
	}
	if greet.GetLastVersion() != "1.9" || greet.GetNextVersion() != "2.0.0" {
		t.Errorf("declared, it is planned from %q to %q", greet.GetLastVersion(), greet.GetNextVersion())
	}
	// Nothing passed over is said of nothing.
	if greet, err := planGreet(&strategies{}, "release/2.0", 0, nil, []string{"fix: trim"}); err != nil || greet.GetReasons()[0].GetSummary() != "" {
		t.Errorf("a first release with no tags: %v, %v", greet.GetReasons(), err)
	}
}

// A scheme's change reclassifies nothing: with the scheme it leaves in
// its history, every old release is kept; a floating v1, under a tag of
// the new writing's own, is still none. The control: the old scheme left
// out, its releases are passed over, and the plan says how many.
func TestASchemeChangeReclassifiesNothing(t *testing.T) {
	kept := historyOf(says("greet", "scheme", "number"), config.Writing{Scheme: "semver"})
	lastOf(t, "the old scheme in its history", offLine(), "main", reachable("greet/v1.12.6", "greet/v1.12.7"), []config.Release{kept}, "1.12.7", "tagged1")
	ownTag := historyOf(says("greet", "scheme", "number", "tag", "{unit}-{version}"), config.Writing{Tag: "{unit}/v{version}", Scheme: "semver"})
	greet := lastOf(t, "a floating v1 beside", offLine(), "main", []vcs.Tag{at("greet/v1.12.7", "r0", true), at("greet/v1", "r1", true)}, []config.Release{ownTag}, "1.12.7", "r0")
	if greet != nil && (greet.GetNextVersion() != "2" || greet.GetTag() != "greet-2") {
		t.Errorf("after 1.12.7 under number it is planned at %q, tagged %q", greet.GetNextVersion(), greet.GetTag())
	}
	left, err := planGreet(offLine(), "main", 0, reachable("greet/v1.12.7"), []string{"fix: trim"}, says("greet", "scheme", "number"))
	if err != nil {
		t.Fatal(err)
	}
	if first := left.GetReasons()[0]; first.GetKind() != buildv1.ReleaseReason_KIND_FIRST_RELEASE || first.GetSummary() != "1 tag spelled as its tag is read by none of its writings, and was passed over" {
		t.Errorf("the old scheme left out: %v", left.GetReasons())
	}
}

// One version at two commits: every commit is kept. The branch's own is
// the release it comes after; two in the branch's history are refused,
// naming both tags. The control: one commit with two writings.
func TestOneVersionAtTwoCommits(t *testing.T) {
	marked := historyOf(says("greet"), config.Writing{Marker: ".Final"})
	lastOf(t, "the branch's own", &strategies{}, "release/1.0", []vcs.Tag{at("greet/v1.0.0.Final", "elsewhere", false), at("greet/v1.0.0", "r0", true)}, []config.Release{marked}, "1.0.0", "r0")
	lastOf(t, "one commit, two writings", &strategies{}, "release/1.0", []vcs.Tag{at("greet/v1.0.0.Final", "r0", true), at("greet/v1.0.0", "r0", true)}, []config.Release{marked}, "1.0.0", "r0")
	_, err := planGreet(&strategies{}, "release/1.0", 0, []vcs.Tag{at("greet/v1.0.0.Final", "r1", true), at("greet/v1.0.0", "r0", true)}, []string{"fix: trim"}, marked)
	var mistake *model.Mistake
	if !errors.As(err, &mistake) || !strings.Contains(err.Error(), "greet was released as 1.0.0 at two commits of this branch's history, tagged greet/v1.0.0 and greet/v1.0.0.Final") {
		t.Errorf("one version at two commits of the branch: %v", err)
	}
	// Off a line too.
	if _, err := planGreet(offLine(), "main", 0, []vcs.Tag{at("greet/v1.0.0.Final", "r1", true), at("greet/v1.0.0", "r0", true)}, []string{"fix: trim"}, marked); err == nil || !strings.Contains(err.Error(), "at two commits of this branch's history") {
		t.Errorf("one version at two commits, off a line: %v", err)
	}
	// Found released at the commit planned at, by its own writing first.
	greet, err := planGreet(&strategies{}, "release/1.0", 0, []vcs.Tag{at("greet/v1.0.0.Final", "head", true), at("greet/v1.0.0", "head", true)}, nil, marked)
	if err != nil {
		t.Fatal(err)
	}
	if greet.GetTag() != "greet/v1.0.0" {
		t.Errorf("found released as the tag %q, want its own writing's", greet.GetTag())
	}
}

// Tags made before Frontseat are releases where the unit's writing reads
// them: Netty's, Jackson's, Jenkins'. The control: a writing that does
// not read them finds none, and says how many it passed over.
func TestTagsMadeBeforeFrontseatAreRead(t *testing.T) {
	expectMoves(t, offLine, map[string]moves{
		"netty":   {"main", 0, reachable("netty-4.2.23.Final"), []string{"fix: trim"}, []config.Release{says("greet", "tag", "netty-{version}", "marker", ".Final")}, "4.2.24.Final", "netty-4.2.24.Final"},
		"jackson": {"main", 0, reachable("jackson-bom-2.18.2"), []string{"fix: trim"}, []config.Release{says("greet", "tag", "jackson-bom-{version}")}, "2.18.3", "jackson-bom-2.18.3"},
		"jenkins": {"main", 0, reachable("jenkins-2.596"), []string{"fix: trim"}, []config.Release{says("greet", "tag", "jenkins-{version}", "scheme", "major-minor")}, "2.597", "jenkins-2.597"},
	})
	greet, err := planGreet(offLine(), "main", 0, reachable("netty-4.2.23.Final"), []string{"fix: trim"}, says("greet", "tag", "netty-{version}"))
	if err != nil {
		t.Fatal(err)
	}
	if first := greet.GetReasons()[0]; first.GetKind() != buildv1.ReleaseReason_KIND_FIRST_RELEASE || !strings.HasPrefix(first.GetSummary(), "1 tag ") {
		t.Errorf("a writing with no marker: %v", greet.GetReasons())
	}
}

// A marker added, changed and removed keeps the releases of each writing
// the unit's history lists. The control: a writing not listed is passed
// over, and said.
func TestAMarkerAddedChangedAndRemovedKeepsItsReleases(t *testing.T) {
	netty := reachable("greet/v4.2.22", "greet/v4.2.23.Final")
	expectMoves(t, offLine, map[string]moves{
		"changed to .GA": {"main", 0, netty, []string{"fix: trim"}, []config.Release{historyOf(says("greet", "marker", ".GA"), config.Writing{Marker: ".Final"}, config.Writing{})}, "4.2.24.GA", "greet/v4.2.24.GA"},
		"removed":        {"main", 0, netty, []string{"fix: trim"}, []config.Release{historyOf(says("greet"), config.Writing{Marker: ".Final"})}, "4.2.24", "greet/v4.2.24"},
		"added":          {"main", 0, reachable("greet/v4.2.22"), []string{"fix: trim"}, []config.Release{historyOf(says("greet", "marker", ".Final"), config.Writing{})}, "4.2.23.Final", "greet/v4.2.23.Final"},
	})
	lastOf(t, "changed to .GA", offLine(), "main", netty, []config.Release{historyOf(says("greet", "marker", ".GA"), config.Writing{Marker: ".Final"}, config.Writing{})}, "4.2.23.Final", "tagged1")
	greet, err := planGreet(offLine(), "main", 0, netty, []string{"fix: trim"}, says("greet", "marker", ".GA"))
	if err != nil {
		t.Fatal(err)
	}
	if first := greet.GetReasons()[0]; first.GetKind() != buildv1.ReleaseReason_KIND_FIRST_RELEASE || !strings.HasPrefix(first.GetSummary(), "2 tags ") {
		t.Errorf("writings not listed: %v", greet.GetReasons())
	}
}

// An entry of history that is the unit's own writing, or another
// entry's, is said twice, and refused; the same entries written apart
// are not.
func TestAWritingSaidTwiceInHistoryIsRefused(t *testing.T) {
	for name, said := range map[string]config.Release{
		"its own writing":  historyOf(says("greet", "scheme", "number"), config.Writing{Scheme: "number"}),
		"its own, spelled": historyOf(says("greet"), config.Writing{Tag: "{unit}/v{version}", Scheme: "semver"}),
		"another entry":    historyOf(says("greet"), config.Writing{Marker: ".Final"}, config.Writing{Marker: ".Final", Scheme: "semver"}),
	} {
		if _, err := planGreet(&strategies{}, "release/1.0", 0, nil, []string{"fix: trim"}, said); err == nil || !strings.Contains(err.Error(), "said twice") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := planGreet(&strategies{}, "release/1.0", 0, nil, []string{"fix: trim"}, historyOf(says("greet"), config.Writing{Marker: ".Final"}, config.Writing{Scheme: "major-minor"})); err != nil {
		t.Errorf("control, writings apart: %v", err)
	}
}

// A unit made of members released before continues above their history,
// read by its own writings: a synced group's among it.
func TestAUnitMadeOfMembersReleasedBeforeContinuesAboveTheirHistory(t *testing.T) {
	history := on("main", []string{"banner/v7", "ticker/v5"}, "fix: trim")
	plan, err := release.Plan(context.Background(), company(says("system:kiosk", "scheme", "number")), offLine(), history, asking("system:kiosk"))
	if err != nil {
		t.Fatal(err)
	}
	if kiosk := unitOf(t, plan, "kiosk"); kiosk.GetLastVersion() != "7" || kiosk.GetNextVersion() != "8" {
		t.Errorf("kiosk continues from %q to %q", kiosk.GetLastVersion(), kiosk.GetNextVersion())
	}
	history = on("main", []string{"retail/v2026.0.4"}, "fix: trim")
	history["services"].time = inYear(2026)
	plan, err = release.Plan(context.Background(), company(says("domain:retail", "scheme", "calendar"), says("system:kiosk", "grouping", "independent")), offLine(), history, asking("banner"))
	if err != nil {
		t.Fatal(err)
	}
	if banner := unitOf(t, plan, "banner"); banner.GetLastVersion() != "2026.0.4" || banner.GetNextVersion() != "2026.0.5" {
		t.Errorf("banner continues from %q to %q", banner.GetLastVersion(), banner.GetNextVersion())
	}
}

// The settings of a unit are its group's: a member of a synced group
// that says its scheme, marker or history is refused, naming the
// setting; its own flavour it says.
func TestAMemberOfASyncedGroupSaysItsFlavourAndNothingOfItsUnitsWriting(t *testing.T) {
	for _, said := range []config.Release{says("banner", "scheme", "number"), says("banner", "marker", ".Final"), historyOf(says("banner"), config.Writing{Marker: ".Final"})} {
		if _, err := release.Resolve(company(said)); err == nil || !strings.Contains(err.Error(), "is the group's to say") {
			t.Errorf("%v: %v", said.Settings, err)
		}
	}
	resolved, err := release.Resolve(company(says("banner", "flavour", "-jre")))
	if err != nil {
		t.Fatal(err)
	}
	if banner, _ := resolved.Of(ref("banner")); banner.Flavour != "-jre" || banner.SetBy["flavour"] != ref("banner") {
		t.Errorf("banner's flavour is %q, set by %v", banner.Flavour, banner.SetBy["flavour"])
	}
	if ticker, _ := resolved.Of(ref("ticker")); ticker.Flavour != "" {
		t.Errorf("ticker's flavour is %q, which banner said", ticker.Flavour)
	}
}

// Of one value tagged at two commits, the release a prerelease comes
// after is the one in the branch's history, whichever writing reads it:
// its commits are read since that one. The control is the same value
// tagged at one commit, outside the branch's history.
func TestOfOneValueAtTwoCommitsAPrereleaseComesAfterTheBranchsOwn(t *testing.T) {
	marked := historyOf(says("greet"), config.Writing{Marker: ".Final"})
	greet := lastOf(t, "the branch's own", &strategies{prereleases: true}, "main", []vcs.Tag{at("greet/v1.0.0", "elsewhere", false), at("greet/v1.0.0.Final", "r1", true)}, []config.Release{marked}, "1.0.0.Final", "r1")
	if greet != nil && !greet.GetPrerelease() {
		t.Errorf("main released %v", greet)
	}
	lastOf(t, "control, elsewhere alone", &strategies{prereleases: true}, "main", []vcs.Tag{at("greet/v1.0.0", "elsewhere", false)}, []config.Release{marked}, "1.0.0", "elsewhere")
}

// Off a line, a release is above every release of its unit, wherever
// its tag is: it comes after the highest, and its commits are those the
// branch has that that one lacks. On a line it is held to the line's
// own. The control is the same branch with no higher release elsewhere.
func TestAReleaseOffALineIsAboveEveryReleaseOfItsUnit(t *testing.T) {
	history := on("main", nil, "fix: trim")
	history["services"].tags = []vcs.Tag{at("greet/v1.4.2", "r0", true), at("greet/v1.9.0", "elsewhere", false)}
	if greet := greetOf(t, "a release below one elsewhere", offLine(), history); greet != nil && (greet.GetLastVersion() != "1.9.0" || greet.GetNextVersion() != "1.9.1") {
		t.Errorf("a release below one elsewhere: %s after %s", greet.GetNextVersion(), greet.GetLastVersion())
	}
	if greet, err := planGreet(offLine(), "main", 0, []vcs.Tag{at("greet/v1.4.2", "r0", true), at("greet/v1.4.1", "elsewhere", false)}, []string{"fix: trim"}); err != nil || greet.GetNextVersion() != "1.4.3" {
		t.Errorf("control, nothing higher elsewhere: %v, %v", greet.GetNextVersion(), err)
	}
	if greet, err := planGreet(&strategies{}, "release/1.4", 0, []vcs.Tag{at("greet/v1.4.2", "r0", true), at("greet/v1.9.0", "elsewhere", false)}, []string{"fix: trim"}); err != nil || greet.GetNextVersion() != "1.4.3" {
		t.Errorf("on its line, a later line's release elsewhere: %v, %v", greet.GetNextVersion(), err)
	}
}

// A tag one unit's history spells as another unit's own tag would name
// two releases, and is refused, naming both; a history of a tag of its
// own is not.
func TestAHistoryThatSpellsAnotherUnitsTagsIsRefused(t *testing.T) {
	if _, err := release.Resolve(company(historyOf(says("greet"), config.Writing{Tag: "kiosk/v{version}"}))); err == nil || !strings.Contains(err.Error(), "spell their tags alike in services: kiosk/v{version}") {
		t.Errorf("a history that spells kiosk's tags: %v", err)
	}
	if _, err := release.Resolve(company(historyOf(says("greet"), config.Writing{Tag: "rel/greet-{version}"}))); err != nil {
		t.Errorf("control, a history of its own: %v", err)
	}
}

// An initial version is of its scheme's own width, inherited or said
// beside it: under major-minor two numbers, never a maintenance
// release's three; and the refusal does not repeat it. The control is
// two numbers.
func TestAnInitialVersionIsOfItsSchemesWidth(t *testing.T) {
	inherited := []config.Release{says("system:kiosk", "scheme", "major-minor", "initial", "1.2.3")}
	history := on("main", nil, "fix: trim")
	_, err := release.Plan(context.Background(), company(inherited...), offLine(), history, asking("system:kiosk"))
	if err == nil || !strings.Contains(err.Error(), "spec.frontseat.release.initial is no version the scheme major-minor releases first") || strings.Contains(err.Error(), "1.2.3") {
		t.Errorf("an initial version of three numbers under major-minor: %v", err)
	}
	plan, err := release.Plan(context.Background(), company(says("system:kiosk", "scheme", "major-minor", "initial", "1.2")), offLine(), on("main", nil, "fix: trim"), asking("system:kiosk"))
	if err != nil || unitOf(t, plan, "kiosk").GetNextVersion() != "1.2" {
		t.Errorf("control, two numbers: %v", err)
	}
}

// A release tagged at two commits of the branch's history refuses only
// what comes after it: a branch that releases nothing says so. The
// control is a release branch, which is refused.
func TestOneVersionAtTwoCommitsRefusesOnlyWhatComesAfterIt(t *testing.T) {
	marked := historyOf(says("greet"), config.Writing{Marker: ".Final"})
	twice := []vcs.Tag{at("greet/v1.0.0.Final", "r1", true), at("greet/v1.0.0", "r0", true)}
	greet, err := planGreet(&strategies{}, "main", 0, twice, []string{"fix: trim"}, marked)
	if err != nil || greet.GetReasons()[0].GetKind() != buildv1.ReleaseReason_KIND_BRANCH {
		t.Errorf("a branch that releases nothing: %v, %v", greet.GetReasons(), err)
	}
	if _, err := planGreet(&strategies{}, "release/1.0", 0, twice, []string{"fix: trim"}, marked); err == nil || !strings.Contains(err.Error(), "at two commits") {
		t.Errorf("control, a release branch: %v", err)
	}
}
