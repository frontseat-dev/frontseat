package release_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/build/engine/engine/config"
	"github.com/frontseat-dev/frontseat/build/engine/engine/release"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/common/vcs"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

// inYear is a time in a year, in seconds since the epoch: when a commit
// was made.
func inYear(year int) int64 { return time.Date(year, time.June, 1, 12, 0, 0, 0, time.UTC).Unix() }

// planGreet plans greet over tags of the services repository, on a
// branch, with commits since and the head committed at a time, under
// what the catalog says; it returns greet, or why it was refused.
func planGreet(answering *strategies, branch string, committed int64, tags []vcs.Tag, messages []string, said ...config.Release) (*buildv1.ReleaseUnit, error) {
	history := on(branch, nil, messages...)
	history["services"].tags, history["services"].time = tags, committed
	plan, err := release.Plan(context.Background(), company(said...), answering, history, asking("greet"))
	if err != nil {
		return nil, err
	}
	for _, unit := range plan.GetUnits() {
		if unit.GetEntity().GetName() == "greet" {
			return unit, nil
		}
	}
	return nil, errors.New("the plan has no greet")
}

// reachable are tags in the branch's history, each at a commit of its
// own: tagged0, tagged1, as on says them.
func reachable(names ...string) []vcs.Tag {
	var out []vcs.Tag
	for i, name := range names {
		out = append(out, vcs.Tag{Name: name, Revision: fmt.Sprintf("tagged%d", i), Reachable: true})
	}
	return out
}

// moves holds greet's next version and tag, planned as a case says.
type moves struct {
	branch   string
	time     int64
	tags     []vcs.Tag
	messages []string
	said     []config.Release
	next     string
	tag      string
}

func expectMoves(t *testing.T, answering func() *strategies, cases map[string]moves) {
	t.Helper()
	for name, c := range cases {
		greet, err := planGreet(answering(), c.branch, c.time, c.tags, c.messages, c.said...)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if greet.GetNextVersion() != c.next || greet.GetTag() != c.tag {
			t.Errorf("%s: planned %q tagged %q, want %q tagged %q", name, greet.GetNextVersion(), greet.GetTag(), c.next, c.tag)
		}
	}
}

func offLine() *strategies { return &strategies{offLine: true} }

// Under major-minor, a version is two numbers: a fix and a feature each
// move the second, a breaking change the first. A line of two numbers is
// one version, then its maintenance releases, each the next of a third
// number, whatever a release elsewhere is at. Jenkins' weekly and its
// long-term lines, Jackson's parent.
func TestAMajorMinorUnitMovesItsSecondNumberAndItsLinesKeepAThird(t *testing.T) {
	jenkins := says("greet", "scheme", "major-minor", "tag", "jenkins-{version}")
	elsewhere := vcs.Tag{Name: "jenkins-2.596", Revision: "weekly"}
	expectMoves(t, offLine, map[string]moves{
		"a weekly fix":            {"main", 0, reachable("jenkins-2.596"), []string{"fix: trim"}, []config.Release{jenkins}, "2.597", "jenkins-2.597"},
		"a weekly feature":        {"main", 0, reachable("jenkins-2.596"), []string{"feat: greet"}, []config.Release{jenkins}, "2.597", "jenkins-2.597"},
		"a breaking change":       {"main", 0, reachable("jenkins-2.596"), []string{"break: drop"}, []config.Release{jenkins}, "3.0", "jenkins-3.0"},
		"jackson's parent":        {"main", 0, reachable("greet/v2.24"), []string{"feat: more"}, []config.Release{says("greet", "scheme", "major-minor")}, "2.25", "greet/v2.25"},
		"a line's first":          {"release/2.541", 0, append(reachable("jenkins-2.540"), elsewhere), []string{"fix: trim"}, []config.Release{jenkins}, "2.541", "jenkins-2.541"},
		"its first maintenance":   {"release/2.541", 0, append(reachable("jenkins-2.541"), elsewhere), []string{"feat: backport"}, []config.Release{jenkins}, "2.541.1", "jenkins-2.541.1"},
		"its second maintenance":  {"release/2.541", 0, append(reachable("jenkins-2.541", "jenkins-2.541.1"), elsewhere), []string{"fix: trim"}, []config.Release{jenkins}, "2.541.2", "jenkins-2.541.2"},
		"a line of one number":    {"release/2", 0, reachable("jenkins-2.596"), []string{"feat: greet"}, []config.Release{jenkins}, "2.597", "jenkins-2.597"},
		"semver, beside, as ever": {"main", 0, reachable("greet/v1.4.2"), []string{"feat: greet"}, nil, "1.5.0", "greet/v1.5.0"},
	})
	// A breaking change leaves a line of one number.
	if _, err := planGreet(&strategies{}, "release/2", 0, reachable("jenkins-2.596"), []string{"break: drop"}, jenkins); err == nil || !strings.Contains(err.Error(), "greet 3.0 leaves the line 2 of release/2") {
		t.Errorf("a breaking change on the line 2: %v", err)
	}
}

// Under number, a version is one number, and every bump moves it by one.
// A line of it is that version and nothing after it.
func TestANumberUnitMovesByOneForAnyBumpAndItsLineIsOneVersion(t *testing.T) {
	number := says("greet", "scheme", "number")
	expectMoves(t, offLine, map[string]moves{
		"a fix":             {"main", 0, reachable("greet/v108"), []string{"fix: trim"}, []config.Release{number}, "109", "greet/v109"},
		"a feature":         {"main", 0, reachable("greet/v108"), []string{"feat: greet"}, []config.Release{number}, "109", "greet/v109"},
		"a breaking change": {"main", 0, reachable("greet/v108"), []string{"break: drop"}, []config.Release{number}, "109", "greet/v109"},
		"first":             {"main", 0, nil, []string{"fix: trim"}, []config.Release{number}, "1", "greet/v1"},
		"its line":          {"release/109", 0, reachable("greet/v108"), []string{"fix: trim"}, []config.Release{number}, "109", "greet/v109"},
	})
	if _, err := planGreet(&strategies{}, "release/109", 0, reachable("greet/v108", "greet/v109"), []string{"fix: trim"}, number); err == nil || !strings.Contains(err.Error(), "greet 110 leaves the line 109 of release/109") {
		t.Errorf("a second release on the line 109: %v", err)
	}
	// A line of two numbers is none of number's.
	var wrong *release.WrongAnswer
	if _, err := planGreet(&strategies{}, "release/1.0", 0, reachable("greet/v108"), []string{"fix: trim"}, number); !errors.As(err, &wrong) || !strings.Contains(err.Error(), "a line of the scheme number is one number") {
		t.Errorf("a line of two numbers under number: %v", err)
	}
}

// Under calendar, a version is a year, a train and a patch. Every bump
// is the next patch; a release of a later year, by when the commit
// planned at was made and never by the clock, is that year's .0.0; an
// earlier commit, or history tagged ahead of its time, stays on the last
// release's train. A line opens a train and holds its year.
func TestACalendarUnitMovesByItsCommitsYearAndOtherwiseByAPatch(t *testing.T) {
	calendar := says("greet", "scheme", "calendar")
	expectMoves(t, offLine, map[string]moves{
		"a fix":                     {"main", inYear(2026), reachable("greet/v2026.0.1"), []string{"fix: trim"}, []config.Release{calendar}, "2026.0.2", "greet/v2026.0.2"},
		"a breaking change":         {"main", inYear(2026), reachable("greet/v2026.0.1"), []string{"break: drop"}, []config.Release{calendar}, "2026.0.2", "greet/v2026.0.2"},
		"a new year":                {"main", inYear(2027), reachable("greet/v2026.0.1"), []string{"fix: trim"}, []config.Release{calendar}, "2027.0.0", "greet/v2027.0.0"},
		"an earlier year's commit":  {"main", inYear(2025), reachable("greet/v2026.0.1"), []string{"fix: trim"}, []config.Release{calendar}, "2026.0.2", "greet/v2026.0.2"},
		"history tagged ahead":      {"main", inYear(2026), reachable("greet/v2027.1.4"), []string{"fix: trim"}, []config.Release{calendar}, "2027.1.5", "greet/v2027.1.5"},
		"a first release":           {"main", inYear(2026), nil, []string{"fix: trim"}, []config.Release{calendar}, "2026.0.0", "greet/v2026.0.0"},
		"a line opens a train":      {"release/2026.1", inYear(2026), reachable("greet/v2026.0.3"), []string{"fix: trim"}, []config.Release{calendar}, "2026.1.0", "greet/v2026.1.0"},
		"a train's next":            {"release/2026.1", inYear(2026), reachable("greet/v2026.1.0"), []string{"feat: greet"}, []config.Release{calendar}, "2026.1.1", "greet/v2026.1.1"},
		"a line holds its year":     {"release/2026.0", inYear(2027), reachable("greet/v2026.0.1"), []string{"fix: trim"}, []config.Release{calendar}, "2026.0.2", "greet/v2026.0.2"},
		"semver beside, by commits": {"main", inYear(2027), reachable("greet/v1.4.2"), []string{"fix: trim"}, nil, "1.4.3", "greet/v1.4.3"},
	})
	// The same plan whenever it is made: by the commit's year alone.
	first, _ := planGreet(offLine(), "main", inYear(2027), reachable("greet/v2026.0.1"), []string{"fix: trim"}, calendar)
	again, _ := planGreet(offLine(), "main", inYear(2027), reachable("greet/v2026.0.1"), []string{"fix: trim"}, calendar)
	if first.GetNextVersion() != again.GetNextVersion() {
		t.Errorf("one commit planned two ways: %s and %s", first.GetNextVersion(), again.GetNextVersion())
	}
	// Its first release is of its year, so an initial version is not said.
	if _, err := planGreet(offLine(), "main", inYear(2026), nil, []string{"fix: trim"}, says("greet", "scheme", "calendar", "initial", "1.0.0")); err == nil || !strings.Contains(err.Error(), "spec.frontseat.release.initial is not said under the scheme calendar") {
		t.Errorf("an initial version under calendar: %v", err)
	}
}

// A unit that changes scheme continues above its history: the last
// release's value is cut to the scheme's width and then moved, so no
// scheme takes it below what it was released as.
func TestAUnitThatChangesSchemeContinuesAboveItsHistory(t *testing.T) {
	from := func(scheme, to string) []config.Release {
		return []config.Release{historyOf(says("greet", "scheme", to), config.Writing{Scheme: scheme})}
	}
	expectMoves(t, offLine, map[string]moves{
		"semver to number":      {"main", inYear(2026), reachable("greet/v1.12.7"), []string{"fix: trim"}, from("semver", "number"), "2", "greet/v2"},
		"semver to major-minor": {"main", inYear(2026), reachable("greet/v1.12.7"), []string{"fix: trim"}, from("semver", "major-minor"), "1.13", "greet/v1.13"},
		"number to semver":      {"main", inYear(2026), reachable("greet/v108"), []string{"fix: trim"}, from("number", "semver"), "108.0.1", "greet/v108.0.1"},
		"semver to calendar":    {"main", inYear(2026), reachable("greet/v3.1.2"), []string{"fix: trim"}, from("semver", "calendar"), "2026.0.0", "greet/v2026.0.0"},
		"calendar to semver":    {"main", inYear(2026), reachable("greet/v2026.0.1"), []string{"fix: trim"}, from("calendar", "semver"), "2026.0.2", "greet/v2026.0.2"},
	})
}

// A prerelease's least increment is its scheme's: a branch heading for a
// line not cut yet is above every release by the least its scheme moves
// for that bump, never by a semantic version's.
func TestAPrereleaseIsAboveTheUnitsReleasesByItsSchemesLeastIncrement(t *testing.T) {
	committed := inYear(2026)
	stamp := time.Unix(committed, 0).UTC().Format("20060102150405")
	for name, c := range map[string]struct {
		said config.Release
		tag  string
		want string
	}{
		"semver":      {says("greet", "tag", "{unit}/v{version}"), "greet/v1.4.2", "1.5.0"},
		"major-minor": {says("greet", "scheme", "major-minor"), "greet/v2.596", "2.597"},
		"number":      {says("greet", "scheme", "number"), "greet/v108", "109"},
		"calendar":    {says("greet", "scheme", "calendar"), "greet/v2026.0.1", "2026.0.2"},
	} {
		greet, err := planGreet(&strategies{prereleases: true}, "main", committed, reachable(c.tag), []string{"fix: trim"}, c.said)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if want := c.want + "-main-" + stamp; greet.GetNextVersion() != want {
			t.Errorf("%s: a prerelease of the default branch is %s, want %s", name, greet.GetNextVersion(), want)
		}
	}
}

// What a strategy is told is the last release's value as three numbers,
// to weigh by, and the unit's scheme; never how the version is written.
func TestAStrategyIsToldTheLastReleasesValueAndTheScheme(t *testing.T) {
	answering := offLine()
	if _, err := planGreet(answering, "main", 0, reachable("greet/v108.Final"), []string{"fix: trim"}, says("greet", "scheme", "number", "marker", ".Final")); err != nil {
		t.Fatal(err)
	}
	if answering.asked.GetLastVersion() != "108.0.0" || answering.asked.GetUnit().GetScheme() != typev1.VersionScheme_VERSION_SCHEME_NUMBER {
		t.Errorf("the strategy was told %q of the scheme %v; want 108.0.0, number", answering.asked.GetLastVersion(), answering.asked.GetUnit().GetScheme())
	}
}

// A strategy that says the unit holds holds it, whatever its scheme.
func TestABumpOfNoneHoldsTheUnit(t *testing.T) {
	for scheme, tag := range map[string]string{"semver": "greet/v1.4.2", "major-minor": "greet/v2.596", "number": "greet/v108", "calendar": "greet/v2026.0.1"} {
		greet, err := planGreet(offLine(), "main", inYear(2027), reachable(tag), []string{"docs: say more"}, says("greet", "scheme", scheme))
		if err != nil {
			t.Errorf("%s: %v", scheme, err)
			continue
		}
		if greet.GetNextVersion() != "" || greet.GetReasons()[0].GetKind() != buildv1.ReleaseReason_KIND_UNCHANGED {
			t.Errorf("%s: a unit nothing moves is planned at %q, for %v", scheme, greet.GetNextVersion(), greet.GetReasons())
		}
	}
	// The control: a fix moves each.
	if greet, err := planGreet(offLine(), "main", inYear(2027), reachable("greet/v108"), []string{"fix: trim"}, says("greet", "scheme", "number")); err != nil || greet.GetNextVersion() != "109" {
		t.Errorf("a fix under number: %v, %v", greet.GetNextVersion(), err)
	}
}

// An increment past what a number holds is refused by name.
func TestAnIncrementThatDoesNotFitIsRefused(t *testing.T) {
	_, err := planGreet(offLine(), "main", 0, reachable("greet/v18446744073709551615"), []string{"fix: trim"}, says("greet", "scheme", "number"))
	var mistake *model.Mistake
	if !errors.As(err, &mistake) || !strings.Contains(err.Error(), "greet cannot move above 18446744073709551615: a number of it would not fit 64 bits") {
		t.Errorf("an increment that does not fit: %v", err)
	}
	if greet, err := planGreet(offLine(), "main", 0, reachable("greet/v18446744073709551614"), []string{"fix: trim"}, says("greet", "scheme", "number")); err != nil || greet.GetNextVersion() != "18446744073709551615" {
		t.Errorf("control, the last that fits: %v, %v", greet.GetNextVersion(), err)
	}
}

// A marker says a release is final: a release's version ends with it,
// in its tag and the plan, and a prerelease's has none.
func TestAReleaseCarriesItsUnitsMarkerAndAPrereleaseNone(t *testing.T) {
	final := says("greet", "marker", ".Final", "tag", "netty-{version}")
	expectMoves(t, offLine, map[string]moves{
		"a release":   {"main", 0, reachable("netty-4.2.23.Final"), []string{"fix: trim"}, []config.Release{final}, "4.2.24.Final", "netty-4.2.24.Final"},
		"on its line": {"release/4.2", 0, reachable("netty-4.2.23.Final"), []string{"fix: trim"}, []config.Release{final}, "4.2.24.Final", "netty-4.2.24.Final"},
	})
	committed := inYear(2026)
	greet, err := planGreet(&strategies{prereleases: true}, "main", committed, reachable("netty-4.2.23.Final"), []string{"fix: trim"}, final)
	if err != nil {
		t.Fatal(err)
	}
	if want := "4.3.0-main-" + time.Unix(committed, 0).UTC().Format("20060102150405"); greet.GetNextVersion() != want {
		t.Errorf("a prerelease is %s, want %s", greet.GetNextVersion(), want)
	}
}

// A flavour is a member's: no part of its unit's version or tag, and
// last in the version the member is told, of a release and a prerelease
// alike, so that the flavours of one unit move together, at one number
// and one tag.
func TestTheMembersOfAUnitAreToldItsVersionWithTheirOwnFlavours(t *testing.T) {
	committed := inYear(2026)
	stamp := time.Unix(committed, 0).UTC().Format("20060102150405")
	for name, c := range map[string]struct {
		branch       string
		said         []config.Release
		unit, tag    string
		banner, tick string
	}{
		"a release":                        {"release/33.5", nil, "33.5.0", "kiosk/v33.5.0", "33.5.0-jre", "33.5.0-android"},
		"a prerelease":                     {"main", nil, "33.5.0-main-" + stamp, "", "33.5.0-main-" + stamp + "-jre", "33.5.0-main-" + stamp + "-android"},
		"marked":                           {"release/33.5", []config.Release{says("system:kiosk", "marker", ".Final")}, "33.5.0.Final", "kiosk/v33.5.0.Final", "33.5.0.Final-jre", "33.5.0.Final-android"},
		"a member's own over its system's": {"release/33.5", []config.Release{says("system:kiosk", "flavour", "-jdk")}, "33.5.0", "kiosk/v33.5.0", "33.5.0-jre", "33.5.0-android"},
	} {
		said := append([]config.Release{says("banner", "flavour", "-jre"), says("ticker", "flavour", "-android")}, c.said...)
		history := on(c.branch, []string{"kiosk/v33.4.0"}, "feat: greet")
		history["services"].time = committed
		planned, err := release.Prepare(context.Background(), company(said...), &strategies{prereleases: true}, history, asking("system:kiosk"))
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		kiosk := unitOf(t, planned.Plan, "kiosk")
		if kiosk.GetNextVersion() != c.unit || kiosk.GetTag() != c.tag {
			t.Errorf("%s: kiosk is planned at %q tagged %q, want %q tagged %q", name, kiosk.GetNextVersion(), kiosk.GetTag(), c.unit, c.tag)
		}
		if banner, ticker := planned.Versions[ref("banner")], planned.Versions[ref("ticker")]; banner != c.banner || ticker != c.tick {
			t.Errorf("%s: banner is told %q and ticker %q, want %q and %q", name, banner, ticker, c.banner, c.tick)
		}
	}
	// A member that says none inherits its system's, and one of a unit
	// with none is told the unit's version as it is.
	planned, err := release.Prepare(context.Background(), company(says("system:kiosk", "flavour", "-jdk"), says("ticker", "flavour", "-android")), &strategies{}, on("release/33.5", []string{"kiosk/v33.4.0"}, "feat: greet"), asking("system:kiosk", "greet"))
	if err != nil {
		t.Fatal(err)
	}
	if banner, ticker, greet := planned.Versions[ref("banner")], planned.Versions[ref("ticker")], planned.Versions[ref("greet")]; banner != "33.5.0-jdk" || ticker != "33.5.0-android" || greet != "33.5.0" {
		t.Errorf("banner is told %q, ticker %q and greet %q", banner, ticker, greet)
	}
}

// What a member is told is held to what a tool takes as a version: a
// version longer than that is refused before anything is built.
func TestAVersionNoToolTakesIsRefusedBeforeAnythingIsBuilt(t *testing.T) {
	long := says("greet", "prerelease", "{branch}-{branch}")
	branch := "feat/" + strings.Repeat("x", 60)
	history := on(branch, nil, "fix: trim")
	_, err := release.Prepare(context.Background(), company(long), &strategies{prereleases: true}, history, asking("greet"))
	if err == nil || !strings.Contains(err.Error(), "greet would be told a version that is not at most 128 bytes") {
		t.Errorf("a version of more than 128 bytes: %v", err)
	}
	if _, err := release.Prepare(context.Background(), company(), &strategies{prereleases: true}, on(branch, nil, "fix: trim"), asking("greet")); err != nil {
		t.Errorf("control, the same branch spelled once: %v", err)
	}
}
