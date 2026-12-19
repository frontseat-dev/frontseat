package release_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/config"
	"github.com/frontseat-dev/frontseat/build/engine/engine/release"
	"github.com/frontseat-dev/frontseat/common/vcs"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
)

// graph is the services repository's history as commits and their
// parents, with tags, standing on a branch at a commit: which tags its
// branch reaches, and which commits are since a release, are read from
// the graph as git reads them (git for-each-ref --merged, git log
// since..HEAD). Every other repository stands at a commit of no tags.
type graph struct {
	branch, head string
	time         int64
	order        []string
	parents      map[string][]string
	messages     map[string]string
	// elsewhere are the commits that change none of the unit's files.
	elsewhere map[string]bool
	tags      []vcs.Tag
	// since are what the unit's commits were read since, in turn.
	since []string
}

// history is a graph of one commit, root, that changed nothing of the
// unit's, standing on main.
func history() *graph {
	return &graph{branch: "main", head: "root", order: []string{"root"}, parents: map[string][]string{}, messages: map[string]string{"root": "chore: begin"}, elsewhere: map[string]bool{"root": true}}
}

// commit adds a commit that changed greet, of a message, after its
// parents.
func (g *graph) commit(id, message string, parents ...string) *graph {
	g.order = append(g.order, id)
	g.parents[id], g.messages[id] = parents, message
	return g
}

// besides adds a commit after its parents that changed none of greet's
// files.
func (g *graph) besides(id string, parents ...string) *graph {
	g.elsewhere[id] = true
	return g.commit(id, "fix: something else", parents...)
}

// tag tags a commit.
func (g *graph) tag(name, at string) *graph {
	g.tags = append(g.tags, vcs.Tag{Name: name, Revision: at})
	return g
}

// released tags a commit as a release writes its tag: with the record
// of the commits it was planned at.
func (g *graph) released(name, at string, plan *buildv1.ReleasePlan) *graph {
	commits := map[string]string{}
	for _, each := range plan.GetCommits() {
		commits[each.GetRepository()] = each.GetCommit()
	}
	message := release.RecordOf("services", commits).Text()
	g.tags = append(g.tags, vcs.Tag{Name: name, Revision: at, Object: tagObject(name, at, message), Message: message})
	return g
}

// standing has the repository stand on a branch at a commit.
func (g *graph) standing(branch, head string) *graph {
	g.branch, g.head = branch, head
	return g
}

// reaches is every commit in a commit's history, itself among them.
func (g *graph) reaches(id string) map[string]bool {
	out := map[string]bool{}
	for queue := []string{id}; len(queue) > 0; queue = queue[1:] {
		if !out[queue[0]] {
			out[queue[0]] = true
			queue = append(queue, g.parents[queue[0]]...)
		}
	}
	return out
}

func (g *graph) Standing(_ context.Context, name string) (vcs.Standing, error) {
	if name != "services" {
		return vcs.Standing{Branch: g.branch, Revision: "other", DefaultBranch: "main"}, nil
	}
	return vcs.Standing{Branch: g.branch, Revision: g.head, DefaultBranch: "main", Time: g.time}, nil
}

func (g *graph) Tags(_ context.Context, name string) ([]vcs.Tag, error) {
	if name != "services" {
		return nil, nil
	}
	reached := g.reaches(g.head)
	var out []vcs.Tag
	for _, tag := range g.tags {
		out = append(out, vcs.Tag{Name: tag.Name, Revision: tag.Revision, Reachable: reached[tag.Revision], Object: tag.Object, Message: tag.Message})
	}
	return out, nil
}

func (g *graph) Changes(_ context.Context, name, since string, _ []string) ([]vcs.Change, error) {
	if name != "services" {
		return nil, nil
	}
	g.since = append(g.since, since)
	reached, before := g.reaches(g.head), map[string]bool{}
	if since != "" {
		before = g.reaches(since)
	}
	var out []vcs.Change
	for i, id := range g.order {
		if reached[id] && !before[id] && !g.elsewhere[id] {
			out = append(out, vcs.Change{Revision: id, Message: g.messages[id], Time: int64(i + 1)})
		}
	}
	return out, nil
}

func (g *graph) TagObject(_ context.Context, _, name, revision, message string) (string, error) {
	return tagObject(name, revision, message), nil
}

func (g *graph) TagName(ctx context.Context, name string) error {
	return histories(nil).TagName(ctx, name)
}

// over is greet's plan over a graph, under a strategy, with what the
// catalog says.
func over(answering *strategies, g *graph, said ...config.Release) (*buildv1.ReleasePlan, *buildv1.ReleaseUnit, error) {
	plan, err := release.Plan(context.Background(), company(said...), answering, g, asking("greet"))
	if err != nil {
		return nil, nil, err
	}
	for _, unit := range plan.GetUnits() {
		if unit.GetEntity().GetName() == "greet" {
			return plan, unit, nil
		}
	}
	return plan, nil, nil
}

// moved holds that greet is planned over a graph from a release to a
// version, its commits read since that release's commit, among others,
// and being exactly those given, by id.
func moved(t *testing.T, name string, answering *strategies, g *graph, last, next, since, commits string, said ...config.Release) *buildv1.ReleasePlan {
	t.Helper()
	g.since = nil
	plan, greet, err := over(answering, g, said...)
	if err != nil {
		t.Errorf("%s: %v", name, err)
		return nil
	}
	var reasons []string
	for _, reason := range greet.GetReasons() {
		reasons = append(reasons, reason.GetCommit().GetCommit())
	}
	if greet.GetLastVersion() != last || greet.GetNextVersion() != next || !slices.Contains(g.since, since) || strings.Join(reasons, " ") != commits {
		t.Errorf("%s: %q after %q, read since %q, moved by %q; want %q after %q, since %q, by %q", name, greet.GetNextVersion(), greet.GetLastVersion(), g.since, strings.Join(reasons, " "), next, last, since, commits)
	}
	return plan
}

// held holds that greet is planned over a graph to hold, for a reason,
// after a release.
func held(t *testing.T, name string, answering *strategies, g *graph, last string, why buildv1.ReleaseReason_Kind) {
	t.Helper()
	_, greet, err := over(answering, g)
	if err != nil {
		t.Errorf("%s: %v", name, err)
		return
	}
	if greet.GetNextVersion() != "" || greet.GetLastVersion() != last || greet.GetReasons()[0].GetKind() != why {
		t.Errorf("%s: %q after %q for %v; want it held after %q, %v", name, greet.GetNextVersion(), greet.GetLastVersion(), greet.GetReasons(), last, why)
	}
}

// trunk answers as the release plugin's trunk does.
func trunk() *strategies { return &strategies{trunk: true} }

// line is a line's history beside main: root, then m1 on main, where the
// line release/1.26 was cut, then l0 on that line tagged as given.
func line(tags ...string) *graph {
	g := history().commit("m1", "feat: greet", "root").commit("l0", "fix: steady the greeting", "m1")
	for _, tag := range tags {
		g.tag(tag, "l0")
	}
	return g
}

// Under trunk the default branch comes after the unit's highest
// release, wherever its tag is: here on a release branch main does not
// reach. Its commits are those main has that that release lacks. The
// control is the same release tagged in main's history, which plans the
// same version.
func TestUnderTrunkTheDefaultBranchComesAfterTheHighestReleaseWhereverItsTagIs(t *testing.T) {
	off := line("greet/v1.26.0").commit("l1", "fix: trim", "l0").tag("greet/v1.26.3", "l1").commit("m2", "feat: by name", "m1").standing("main", "m2")
	moved(t, "tagged off main", trunk(), off, "1.26.3", "1.27.0", "l1", "m2")
	in := history().commit("m1", "feat: greet", "root").tag("greet/v1.26.3", "m1").commit("m2", "feat: by name", "m1").standing("main", "m2")
	moved(t, "control, tagged in main's history", trunk(), in, "1.26.3", "1.27.0", "m1", "m2")
}

// A branch whose history parts from the unit's highest release comes
// after it, its commits exactly those it has that that release lacks; a
// branch with none of the unit's, beside it or behind it, holds, and
// never goes back.
func TestABranchApartFromTheHighestReleaseComesAfterItOrHolds(t *testing.T) {
	apart := func() *graph {
		return history().commit("m1", "fix: one", "root").commit("x", "fix: elsewhere", "m1").tag("greet/v1.4.0", "x")
	}
	moved(t, "ahead of it by its own commits", trunk(), apart().commit("m2", "fix: two", "m1").standing("main", "m2"), "1.4.0", "1.4.1", "x", "m2")
	held(t, "beside it with nothing of the unit's", trunk(), apart().besides("m2", "m1").standing("main", "m2"), "1.4.0", buildv1.ReleaseReason_KIND_UNCHANGED)
	held(t, "behind it", trunk(), apart().standing("main", "m1"), "1.4.0", buildv1.ReleaseReason_KIND_UNCHANGED)
	// Release Flow's prerelease of the default branch alike.
	_, greet, err := over(&strategies{prereleases: true}, apart().commit("m2", "fix: two", "m1").standing("main", "m2"))
	if err != nil || !strings.HasPrefix(greet.GetNextVersion(), "1.5.0-main-") || greet.GetLastVersion() != "1.4.0" {
		t.Errorf("Release Flow's default branch: %v, %v", greet, err)
	}
}

// A line comes after its highest release anywhere: a release of the line
// tagged on another branch is the line's, and the line releases above
// it, its commits those it has that that release lacks. A line whose
// only tag is outside its branch's history, as a release branch made
// again after its tag, continues above it. The control is both
// releases in the branch's history.
func TestALineComesAfterItsHighestReleaseAnywhere(t *testing.T) {
	beside := line("greet/v1.26.3").commit("y", "fix: hot", "l0").tag("greet/v1.26.5", "y").commit("l1", "fix: trim", "l0").standing("release/1.26", "l1")
	moved(t, "a release of the line on another branch", &strategies{}, beside, "1.26.5", "1.26.6", "y", "l1")
	inHistory := line("greet/v1.26.3").commit("y", "fix: hot", "l0").tag("greet/v1.26.5", "y").commit("l1", "fix: trim", "y").standing("release/1.26", "l1")
	moved(t, "control, both in its history", &strategies{}, inHistory, "1.26.5", "1.26.6", "y", "l1")
	again := line("greet/v1.26.0").commit("l1", "fix: trim", "m1").standing("release/1.26", "l1")
	moved(t, "made again after its only tag", &strategies{}, again, "1.26.0", "1.26.1", "l0", "l1")
	moved(t, "made again after its only tag, under trunk", trunk(), line("greet/v1.26.0").commit("l1", "fix: trim", "m1").standing("release/1.26", "l1"), "1.26.0", "1.26.1", "l0", "l1")
}

// The release a unit comes after may be tagged at two commits, as two
// writings of its value. One of them in the branch's history: it is
// that one. Two in it, or none in it and two elsewhere: which commit it
// was released at decides the commits and the notes, and is not known,
// so it is refused naming both. The control is one commit tagged in
// both writings.
func TestTheReleaseAUnitComesAfterIsTaggedAtOneCommitItCanTell(t *testing.T) {
	marked := historyOf(says("greet"), config.Writing{Marker: ".Final"})
	twice := func(first, second string) *graph {
		return history().commit("m1", "fix: one", "root").commit("e1", "fix: e1", "root").commit("e2", "fix: e2", "root").
			tag("greet/v1.0.0", first).tag("greet/v1.0.0.Final", second).commit("m2", "fix: two", "m1", "e1").standing("main", "m2")
	}
	moved(t, "one in the branch's history", trunk(), twice("e1", "e2"), "1.0.0", "1.0.1", "e1", "m1 m2", marked)
	refused := func(name string, g *graph, says string) {
		t.Helper()
		if _, _, err := over(trunk(), g, marked); err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("%s: %v, want %q", name, err, says)
		}
	}
	both := history().commit("e1", "fix: e1", "root").commit("e2", "fix: e2", "root").tag("greet/v1.0.0", "e1").tag("greet/v1.0.0.Final", "e2").commit("m2", "fix: two", "e1", "e2").standing("main", "m2")
	refused("two in the branch's history", both, "greet was released as 1.0.0 at two commits of this branch's history, tagged greet/v1.0.0 and greet/v1.0.0.Final")
	neither := twice("e1", "e2").commit("m3", "fix: three", "m1").standing("main", "m3")
	refused("none in it, two elsewhere", neither, "greet was released as 1.0.0 at two commits neither in this branch's history, tagged greet/v1.0.0 and greet/v1.0.0.Final")
	onLine := history().commit("m1", "fix: one", "root").commit("e1", "fix: e1", "root").commit("e2", "fix: e2", "root").
		tag("greet/v1.0.0", "e1").tag("greet/v1.0.0.Final", "e2").commit("l1", "fix: two", "m1").standing("release/1.0", "l1")
	if _, _, err := over(&strategies{}, onLine, marked); err == nil || !strings.Contains(err.Error(), "at two commits neither in this branch's history") {
		t.Errorf("on a line, none in it and two elsewhere: %v", err)
	}
	one := history().commit("m1", "fix: one", "root").commit("e1", "fix: e1", "root").tag("greet/v1.0.0", "e1").tag("greet/v1.0.0.Final", "e1").commit("m2", "fix: two", "m1").standing("main", "m2")
	moved(t, "control, one commit in both writings", trunk(), one, "1.0.0", "1.0.1", "e1", "m1 m2", marked)
}

// A unit released at a commit and planned there again is released, with
// the etag the plan had before; a commit later it comes after that tag,
// by exactly the new commit. So on the default branch under trunk, and
// on a line, where the release came after one tagged elsewhere.
func TestAfterItsTagAUnitIsReleasedAndThenComesAfterIt(t *testing.T) {
	for name, c := range map[string]struct {
		g                      *graph
		answering              *strategies
		branch                 string
		before, after          string
		tag, last, next, since string
	}{
		"the default branch": {line("greet/v1.26.3").commit("m2", "feat: by name", "m1"), trunk(), "main", "m2", "m3", "greet/v1.27.0", "1.27.0", "1.27.1", "m2"},
		"a line":             {line("greet/v1.26.3").commit("y", "fix: hot", "l0").tag("greet/v1.26.5", "y").commit("m2", "fix: trim", "l0"), &strategies{}, "release/1.26", "m2", "m3", "greet/v1.26.6", "1.26.6", "1.26.7", "m2"},
	} {
		c.g.standing(c.branch, c.before)
		plan, greet, err := over(c.answering, c.g)
		if err != nil || greet.GetTag() != c.tag {
			t.Errorf("%s: planned %v, %v; want it tagged %s", name, greet, err, c.tag)
			continue
		}
		c.g.released(c.tag, c.before, plan)
		again, released, err := over(c.answering, c.g)
		if err != nil || released.GetReasons()[0].GetKind() != buildv1.ReleaseReason_KIND_RELEASED || again.GetEtag() != plan.GetEtag() {
			t.Errorf("%s: planned again at its tag %v, %v; want it released, with the etag it had", name, released, err)
			continue
		}
		c.g.commit(c.after, "fix: again", c.before).standing(c.branch, c.after)
		moved(t, name+", a commit later", c.answering, c.g, c.last, c.next, c.since, c.after)
	}
}

// Under trunk a maintenance line and the default branch may head for
// one version: whichever releases it first has it, and the other comes
// after it by the next, in either order. Neither is refused, and neither
// goes back. Once both have released, a branch is moved only by what
// neither release has: a commit that changed nothing of the unit holds
// it, and one that did is all that moves it.
func TestALineAndTheDefaultBranchReleaseInTurnInEitherOrder(t *testing.T) {
	beside := func() *graph {
		return history().commit("m1", "feat: greet", "root").tag("greet/v1.26.2", "m1").
			commit("l1", "fix: on the line", "m1").commit("m2", "fix: on main", "m1")
	}
	g := beside().standing("main", "m2")
	moved(t, "main first", trunk(), g, "1.26.2", "1.26.3", "m1", "m2")
	g.tag("greet/v1.26.3", "m2").standing("release/1.26", "l1")
	moved(t, "then the line", trunk(), g, "1.26.3", "1.26.4", "m2", "l1")
	g.tag("greet/v1.26.4", "l1").besides("m3", "m2").standing("main", "m3")
	held(t, "then main, with nothing of the unit's", trunk(), g, "1.26.4", buildv1.ReleaseReason_KIND_UNCHANGED)
	g.commit("m4", "fix: on main again", "m3").standing("main", "m4")
	moved(t, "then main, by its own", trunk(), g, "1.26.4", "1.26.5", "l1", "m4")

	g = beside().standing("release/1.26", "l1")
	moved(t, "the line first", trunk(), g, "1.26.2", "1.26.3", "m1", "l1")
	g.tag("greet/v1.26.3", "l1").standing("main", "m2")
	moved(t, "then main", trunk(), g, "1.26.3", "1.26.4", "l1", "m2")
	g.tag("greet/v1.26.4", "m2").besides("l2", "l1").standing("release/1.26", "l2")
	held(t, "then the line, with nothing of the unit's", trunk(), g, "1.26.4", buildv1.ReleaseReason_KIND_UNCHANGED)
	g.commit("l3", "fix: on the line again", "l2").standing("release/1.26", "l3")
	moved(t, "then the line, by its own", trunk(), g, "1.26.4", "1.26.5", "l1", "l3")
}

// A new line comes after the highest release below it, and one tagged
// at two commits neither of which is in the branch's history is refused
// there too, naming both. The control is one commit tagged.
func TestANewLineComesAfterAReleaseBelowItThatItCanTell(t *testing.T) {
	marked := historyOf(says("greet"), config.Writing{Marker: ".Final"})
	below := func(second string) *graph {
		return history().commit("m1", "feat: greet", "root").commit("e1", "fix: e1", "root").commit("e2", "fix: e2", "root").
			tag("greet/v1.26.3", "e1").tag("greet/v1.26.3.Final", second).commit("l1", "fix: trim", "m1").standing("release/1.27", "l1")
	}
	if _, _, err := over(&strategies{}, below("e2"), marked); err == nil || !strings.Contains(err.Error(), "at two commits neither in this branch's history") {
		t.Errorf("a new line after a release tagged at two commits: %v", err)
	}
	moved(t, "control, one commit", &strategies{}, below("e1"), "1.26.3", "1.27.0", "e1", "m1 l1", marked)
}

// Under trunk the default branch releases each scheme as the scheme
// moves it, and a line of it as the line does: Jenkins' weekly and its
// line, commons-parent's number, and a calendar's patch, or its year's
// first where the commit is of a later year.
func TestUnderTrunkTheDefaultBranchReleasesEachSchemeAsItMoves(t *testing.T) {
	jenkins := says("greet", "tag", "jenkins-{version}", "scheme", "major-minor")
	weekly := history().commit("m1", "feat: weekly", "root").tag("jenkins-2.596", "m1").commit("m2", "fix: trim", "m1").standing("main", "m2")
	moved(t, "Jenkins' weekly", trunk(), weekly, "2.596", "2.597", "m1", "m2", jenkins)
	lts := history().commit("m1", "feat: weekly", "root").tag("jenkins-2.541", "m1").commit("l1", "fix: backport", "m1").tag("jenkins-2.541.1", "l1").
		commit("l2", "fix: another", "l1").commit("m2", "feat: weekly", "m1").tag("jenkins-2.596", "m2").standing("release/2.541", "l2")
	moved(t, "Jenkins' line", trunk(), lts, "2.541.1", "2.541.2", "l1", "l2", jenkins)
	number := history().commit("m1", "feat: parent", "root").tag("greet/v108", "m1").commit("m2", "feat: more", "m1").standing("main", "m2")
	moved(t, "commons-parent", trunk(), number, "108", "109", "m1", "m2", says("greet", "scheme", "number"))
	calendar := func(year int) *graph {
		g := history().commit("m1", "fix: one", "root").tag("greet/v2026.0.1", "m1").commit("m2", "fix: two", "m1").standing("main", "m2")
		g.time = inYear(year)
		return g
	}
	moved(t, "a calendar's patch", trunk(), calendar(2026), "2026.0.1", "2026.0.2", "m1", "m2", says("greet", "scheme", "calendar"))
	moved(t, "a calendar's new year", trunk(), calendar(2027), "2026.0.1", "2027.0.0", "m1", "m2", says("greet", "scheme", "calendar"))
}

// Under trunk any other branch releases a prerelease above everything
// released, wherever its tag is, and a prerelease is never the unit's
// last release: the default branch comes after the highest release.
func TestUnderTrunkAnotherBranchReleasesAPrereleaseAboveEverything(t *testing.T) {
	g := line("greet/v1.26.3").commit("f1", "fix: trim", "m1").standing("feat/x", "f1")
	_, greet, err := over(trunk(), g, says("greet", "prerelease-tag", "true"))
	if err != nil || !strings.HasPrefix(greet.GetNextVersion(), "1.26.4-feat-x-") || !greet.GetPrerelease() || !slices.Contains(g.since, "l0") {
		t.Fatalf("a prerelease of feat/x: %v, %v, since %q", greet, err, g.since)
	}
	g.tag(greet.GetTag(), "f1").commit("m2", "fix: on main", "f1").standing("main", "m2")
	moved(t, "main after a prerelease", trunk(), g, "1.26.3", "1.26.4", "l0", "f1 m2", says("greet", "prerelease-tag", "true"))
}
