package release_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/config"
	"github.com/frontseat-dev/frontseat/build/engine/engine/release"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
	"github.com/frontseat-dev/frontseat/common/vcs"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
	"github.com/frontseat-dev/frontseat/sdk/go/entity"
)

// commit is a commit's full hash, as git writes one, by a number.
func commit(n int) string { return fmt.Sprintf("%040x", n) }

// ledger is the linear history of a repository: commit 1 first, each
// changing the directories it names; the repository stands at the last.
type ledger struct {
	branch  string
	changed [][]string
	tags    []vcs.Tag
}

func (l *ledger) head() string { return commit(len(l.changed)) }

// at is the number of a commit.
func (l *ledger) at(revision string) int {
	for i := range l.changed {
		if commit(i+1) == revision {
			return i + 1
		}
	}
	return 0
}

// ledgers are a workspace's repositories' histories.
type ledgers map[string]*ledger

func (h ledgers) Standing(_ context.Context, name string) (vcs.Standing, error) {
	l, ok := h[name]
	if !ok {
		return vcs.Standing{}, fmt.Errorf("no repository %s", name)
	}
	return vcs.Standing{Branch: l.branch, Revision: l.head(), DefaultBranch: "main", Time: 1}, nil
}

func (h ledgers) Tags(_ context.Context, name string) ([]vcs.Tag, error) { return h[name].tags, nil }

func (h ledgers) Changes(_ context.Context, name, since string, directories []string) ([]vcs.Change, error) {
	l := h[name]
	var out []vcs.Change
	for i, changed := range l.changed {
		if i+1 <= l.at(since) {
			continue
		}
		// A change says its kind first where it is not a fix.
		kind := "fix:"
		if len(changed) > 0 && strings.HasSuffix(changed[0], ":") {
			kind, changed = changed[0], changed[1:]
		}
		for _, directory := range directories {
			if slices.Contains(changed, directory) {
				out = append(out, vcs.Change{Revision: commit(i + 1), Message: kind + " " + strings.Join(changed, " and "), Time: int64(i + 1)})
				break
			}
		}
	}
	return out, nil
}

func (ledgers) TagName(context.Context, string) error { return nil }

func (ledgers) TagObject(_ context.Context, _, name, revision, message string) (string, error) {
	return tagObject(name, revision, message), nil
}

// commits is where each repository stands.
func (h ledgers) commits() map[string]string {
	out := map[string]string{}
	for name, l := range h {
		out[name] = l.head()
	}
	return out
}

// released tags a commit of a repository as a release writes the tag,
// with the record of the workspace as it was then: every repository at
// the same commit number, or its last.
func (h ledgers) released(repository, tag string, at int) ledgers {
	l := h[repository]
	then := map[string]string{}
	for name, other := range h {
		then[name] = commit(min(at, len(other.changed)))
	}
	message := release.RecordOf(repository, then).Text()
	l.tags = append(l.tags, vcs.Tag{Name: tag, Revision: commit(at), Reachable: true, Object: tagObject(tag, commit(at), message), Message: message})
	return h
}

// unrecorded tags a commit as a person, or a daemon before records were
// written, tags one: with no message.
func (h ledgers) unrecorded(repository, tag string, at int) ledgers {
	h[repository].tags = append(h[repository].tags, vcs.Tag{Name: tag, Revision: commit(at), Reachable: true, Object: commit(at)})
	return h
}

// judged says, by the tag of a unit's last release, what a judge would
// of it; a tag it was not told of is as released, with no flavour.
type judged struct {
	verdicts map[string]release.Verdict
	asked    []string
	err      error
}

func (j *judged) AsReleased(_ context.Context, last release.Last) (release.Verdict, error) {
	j.asked = append(j.asked, last.Tag)
	if j.err != nil {
		return release.Verdict{}, j.err
	}
	if last.Record.This.Commit != last.Revision {
		return release.Verdict{}, fmt.Errorf("asked of a record of %s for a tag of %s", last.Record.This.Commit, last.Revision)
	}
	return j.verdicts[last.Tag], nil
}

// chain is a workspace of services, where a requires b and b requires
// c, and d stands apart; each a component of its own directory.
func chain(judge release.Judge, said ...config.Release) release.Workspace {
	return release.Workspace{
		Entities: []release.Entity{component("a", "services"), component("b", "services"), component("c", "services"), component("d", "services")},
		Said:     said,
		Listed:   map[string][]string{"services": {"go", "release"}},
		Requires: map[entity.Ref][]entity.Ref{ref("a"): {ref("b")}, ref("b"): {ref("c")}},
		Judge:    judge,
	}
}

// chained is the chain's history: commit 1 makes everything, and each
// commit after changes the directories given.
func chained(changes ...[]string) ledgers {
	l := &ledger{branch: "main", changed: [][]string{{"a", "b", "c", "d"}}}
	l.changed = append(l.changed, changes...)
	return ledgers{"services": l}
}

// planOf plans releasing what is named, offline from any line.
func planOf(t *testing.T, w release.Workspace, history release.History, names ...string) *release.Planned {
	t.Helper()
	planned, err := release.Prepare(context.Background(), w, &strategies{offLine: true}, history, asking(names...))
	if err != nil {
		t.Fatal(err)
	}
	return planned
}

// kinds are a unit's reasons, each as "kind" or "kind by" / "kind on"
// where it names a unit.
func kinds(unit *buildv1.ReleaseUnit) []string {
	var out []string
	for _, reason := range unit.GetReasons() {
		kind := strings.ToLower(strings.TrimPrefix(reason.GetKind().String(), "KIND_"))
		switch {
		case reason.GetNeededBy() != nil:
			kind += " by " + reason.GetNeededBy().GetName()
		case reason.GetRequirement() != nil:
			kind += " on " + reason.GetRequirement().GetName()
		}
		out = append(out, kind)
	}
	return out
}

func TestAUnitThatMovesReleasesWhatItNeedsThatIsNotAsReleased(t *testing.T) {
	// a changed; b and c were released at commit 1, and c changed
	// since with nothing its commits call a release for.
	history := chained([]string{"a"}).released("services", "a/v1.0.0", 1).released("services", "b/v1.0.0", 1).released("services", "c/v1.0.0", 1)
	history["services"].changed = append(history["services"].changed, []string{"c"})
	judge := &judged{verdicts: map[string]release.Verdict{
		"b/v1.0.0": {Differs: "c is not what b's last release was built with", Requirement: ref("c")},
		"c/v1.0.0": {Differs: "c/c.go differs"},
	}}
	planned := planOf(t, chain(judge), history, "a")
	if got := plannedUnits(planned.Plan); got != "c b a" {
		t.Fatalf("the plan releases %s", got)
	}
	if got := kinds(unitOf(t, planned.Plan, "c")); !slices.Contains(got, "needed by b") {
		t.Errorf("c says %v", got)
	}
	b := unitOf(t, planned.Plan, "b")
	if got := kinds(b); !slices.Equal(got, []string{"needed by a", "not_as_released on c"}) || b.GetNextVersion() != "1.0.1" {
		t.Errorf("b moves to %s and says %v", b.GetNextVersion(), got)
	}
	if told := planned.Told[ref("c")]; !told.Moves || told.Version != unitOf(t, planned.Plan, "c").GetNextVersion() {
		t.Errorf("c is told %+v", told)
	}
}

func TestAUnitThatMovesHoldsWhatItNeedsThatIsAsReleasedAndTellsItItsRelease(t *testing.T) {
	history := chained([]string{"a"}).released("services", "a/v1.0.0", 1).released("services", "b/v1.0.0", 1).released("services", "c/v1.0.0", 1)
	judge := &judged{verdicts: map[string]release.Verdict{"c/v1.0.0": {Flavours: map[entity.Ref]string{ref("c"): "-jre"}}}}
	planned := planOf(t, chain(judge), history, "a")
	if got := plannedUnits(planned.Plan); got != "c b a" {
		t.Fatalf("the plan holds %s", got)
	}
	for _, name := range []string{"b", "c"} {
		if unit := unitOf(t, planned.Plan, name); unit.GetNextVersion() != "" || !slices.Equal(kinds(unit), []string{"unchanged"}) {
			t.Errorf("%s moves to %q and says %v", name, unit.GetNextVersion(), kinds(unit))
		}
	}
	// Each is told its own release, with its flavour then.
	if got, want := planned.Told[ref("c")], (release.Told{Version: "1.0.0-jre", Tag: "c/v1.0.0", Commit: commit(1), Unit: ref("c")}); got != want {
		t.Errorf("c is told %+v, want %+v", got, want)
	}
	if got := planned.Told[ref("b")]; got.Tag != "b/v1.0.0" || got.Moves {
		t.Errorf("b is told %+v", got)
	}
	// The control: c not as released moves, and b with it.
	judge.verdicts["c/v1.0.0"] = release.Verdict{Differs: "c/c.go differs"}
	if got := plannedUnits(planOf(t, chain(judge), history, "a").Plan); got != "c b a" || unitOf(t, planOf(t, chain(judge), history, "a").Plan, "b").GetNextVersion() == "" {
		t.Errorf("with c not as released, b holds: %s", got)
	}
}

func TestAUnitReleasedWithWhatItNeedsBeforeThatWasReleasedSinceMoves(t *testing.T) {
	// b was released with c at commit 1; c changed at 2 and was
	// released then: c matches its tag, and b is not what it was built
	// with.
	history := chained([]string{"a"}, []string{"c"}).released("services", "a/v1.0.0", 1).released("services", "b/v1.0.0", 1).released("services", "c/v1.1.0", 3)
	judge := &judged{verdicts: map[string]release.Verdict{"b/v1.0.0": {Differs: "c is not what b's last release was built with", Requirement: ref("c")}}}
	planned := planOf(t, chain(judge), history, "a")
	if b := unitOf(t, planned.Plan, "b"); b.GetNextVersion() == "" {
		t.Errorf("b holds: %v", kinds(b))
	}
	if c := unitOf(t, planned.Plan, "c"); c.GetNextVersion() != "" || planned.Told[ref("c")].Version != "1.1.0" {
		t.Errorf("c moves to %q, told %+v", c.GetNextVersion(), planned.Told[ref("c")])
	}
	// The control: b released after c's release, as released, holds.
	history = history.released("services", "b/v1.0.1", 3)
	judge.verdicts["b/v1.0.1"] = release.Verdict{}
	if b := unitOf(t, planOf(t, chain(judge), history, "a").Plan, "b"); b.GetNextVersion() != "" {
		t.Errorf("b released with c as it is moves: %v", kinds(b))
	}
}

func TestANeededUnitWithNoReleaseIsReleasedFirstAndSaysWhatNeedsIt(t *testing.T) {
	history := chained([]string{"a"}).released("services", "a/v1.0.0", 1).released("services", "c/v1.0.0", 1)
	planned := planOf(t, chain(&judged{}), history, "a")
	b := unitOf(t, planned.Plan, "b")
	if got := kinds(b); b.GetNextVersion() != "0.1.0" || len(got) < 2 || got[0] != "first_release" || got[1] != "needed by a" {
		t.Errorf("b moves to %q and says %v", b.GetNextVersion(), got)
	}
}

func TestATagThatRecordsNoWorkspaceMovesItsUnitAndIsNotJudged(t *testing.T) {
	cases := map[string]func(ledgers) ledgers{
		"a tag with no message": func(h ledgers) ledgers { return h.unrecorded("services", "c/v1.0.0", 1) },
		"a person's message": func(h ledgers) ledgers {
			h["services"].tags = append(h["services"].tags, vcs.Tag{Name: "c/v1.0.0", Revision: commit(1), Reachable: true, Object: "o", Message: "the first release of c\n"})
			return h
		},
		"a record of another commit": func(h ledgers) ledgers {
			message := release.RecordOf("services", map[string]string{"services": commit(2)}).Text()
			h["services"].tags = append(h["services"].tags, vcs.Tag{Name: "c/v1.0.0", Revision: commit(1), Reachable: true, Object: "o", Message: message})
			return h
		},
		"a record of a later form": func(h ledgers) ledgers {
			message := strings.Replace(release.RecordOf("services", map[string]string{"services": commit(1)}).Text(), "record 1", "record 2", 1)
			h["services"].tags = append(h["services"].tags, vcs.Tag{Name: "c/v1.0.0", Revision: commit(1), Reachable: true, Object: "o", Message: message})
			return h
		},
	}
	for name, tagged := range cases {
		history := tagged(chained([]string{"a"}).released("services", "a/v1.0.0", 1).released("services", "b/v1.0.0", 1))
		judge := &judged{}
		planned := planOf(t, chain(judge), history, "a")
		c := unitOf(t, planned.Plan, "c")
		if c.GetNextVersion() != "1.0.1" || !slices.Contains(kinds(c), "not_as_released") {
			t.Errorf("%s: c moves to %q and says %v", name, c.GetNextVersion(), kinds(c))
		}
		if slices.Contains(judge.asked, "c/v1.0.0") {
			t.Errorf("%s: c's tag was judged", name)
		}
	}
	// The control: the same tag with its record is judged, and holds.
	judge := &judged{}
	planned := planOf(t, chain(judge), chained([]string{"a"}).released("services", "a/v1.0.0", 1).released("services", "b/v1.0.0", 1).released("services", "c/v1.0.0", 1), "a")
	if c := unitOf(t, planned.Plan, "c"); c.GetNextVersion() != "" || !slices.Contains(judge.asked, "c/v1.0.0") {
		t.Errorf("c with its record moves to %q; judged %v", c.GetNextVersion(), judge.asked)
	}
}

func TestANamedUnitThatHoldsMovesWhereAUnitThatMovesNeedsItAndItIsNotAsReleased(t *testing.T) {
	// a's change is a feature; b's a fix, which calls for no release
	// under a versioning that releases features alone.
	history := chained([]string{"feat:", "a"}, []string{"b"}).released("services", "a/v1.0.0", 1).released("services", "b/v1.0.0", 1).released("services", "c/v1.0.0", 1)
	judge := &judged{verdicts: map[string]release.Verdict{"b/v1.0.0": {Differs: "b/b.go differs"}}}
	strategy := &strategies{offLine: true}
	planned, err := release.Prepare(context.Background(), chain(judge), &onlyFeat{strategy}, history, asking("a", "b"))
	if err != nil {
		t.Fatal(err)
	}
	if b := unitOf(t, planned.Plan, "b"); b.GetNextVersion() != "1.0.1" || !slices.Equal(kinds(b), []string{"needed by a", "not_as_released"}) {
		t.Errorf("b moves to %q and says %v", b.GetNextVersion(), kinds(b))
	}
	// The control: named, changed, required by nothing that moves, it
	// holds, and is not judged.
	judge.asked = nil
	alone, err := release.Prepare(context.Background(), chain(judge), &onlyFeat{strategy}, history, asking("b"))
	if err != nil {
		t.Fatal(err)
	}
	if b := unitOf(t, alone.Plan, "b"); b.GetNextVersion() != "" || len(judge.asked) != 0 || plannedUnits(alone.Plan) != "b" {
		t.Errorf("b alone moves to %q, judged %v, plan %s", b.GetNextVersion(), judge.asked, plannedUnits(alone.Plan))
	}
}

// onlyFeat is a versioning that calls only a feature a release: a fix
// is a change that calls for none.
type onlyFeat struct{ *strategies }

func (o *onlyFeat) Version(ctx context.Context, plugin string, r *pluginv1.VersionRequest) (*pluginv1.VersionResponse, error) {
	answer, err := o.strategies.Version(ctx, plugin, r)
	if err != nil {
		return nil, err
	}
	if answer.GetBump() == typev1.Bump_BUMP_PATCH {
		answer.Bump, answer.Reasons = typev1.Bump_BUMP_NONE, nil
	}
	return answer, nil
}

func TestASyncedGroupNeededThroughOneMemberMovesWholeAndWhatItsOtherMembersNeed(t *testing.T) {
	// a requires b1, of the synced system b; b2 requires d, which
	// nothing else reaches.
	judge := &judged{verdicts: map[string]release.Verdict{"b/v1.0.0": {Differs: "b1/b1.go differs"}, "d/v1.0.0": {Differs: "d/d.go differs"}}}
	w := release.Workspace{
		Entities: []release.Entity{component("a", "services"), component("b1", "services", "system:b"), component("b2", "services", "system:b"), component("d", "services"), {Ref: ref("system:b"), Repository: "services"}},
		Listed:   map[string][]string{"services": {"go", "release"}},
		Requires: map[entity.Ref][]entity.Ref{ref("a"): {ref("b1")}, ref("b2"): {ref("d")}},
		Judge:    judge,
	}
	l := &ledger{branch: "main", changed: [][]string{{"a", "b1", "b2", "d"}, {"a"}}}
	history := ledgers{"services": l}.released("services", "a/v1.0.0", 1).released("services", "b/v1.0.0", 1).released("services", "d/v1.0.0", 1)
	planned := planOf(t, w, history, "a")
	if got := plannedUnits(planned.Plan); got != "d b a" {
		t.Fatalf("the plan is %s", got)
	}
	if b := unitOf(t, planned.Plan, "b"); b.GetNextVersion() == "" || len(b.GetMembers()) != 2 {
		t.Errorf("b moves to %q with %d members", b.GetNextVersion(), len(b.GetMembers()))
	}
	if d := unitOf(t, planned.Plan, "d"); d.GetNextVersion() == "" || !slices.Contains(kinds(d), "needed by b") {
		t.Errorf("d moves to %q and says %v", d.GetNextVersion(), kinds(d))
	}
	// The control: d as released holds, and is told its version.
	delete(judge.verdicts, "d/v1.0.0")
	planned = planOf(t, w, history, "a")
	if d := unitOf(t, planned.Plan, "d"); d.GetNextVersion() != "" || planned.Told[ref("d")].Version != "1.0.0" {
		t.Errorf("d as released moves to %q, told %+v", d.GetNextVersion(), planned.Told[ref("d")])
	}
}

func TestANeededUnitThatCannotMoveRefusesThePlanByName(t *testing.T) {
	// c is in platform, on a branch that releases nothing.
	w := chain(nil)
	w.Entities[2].Repository = "platform"
	w.Listed["platform"] = []string{"go", "release"}
	history := chained([]string{"a"}).released("services", "a/v1.0.0", 1).released("services", "b/v1.0.0", 1)
	history["services"].branch = "release/1.0"
	history["platform"] = &ledger{branch: "topic", changed: [][]string{{"c"}, {"c"}}}
	history = history.released("platform", "c/v1.0.0", 1)
	judge := &judged{verdicts: map[string]release.Verdict{"c/v1.0.0": {Differs: "c/c.go differs"}}}
	w.Judge = judge
	// Release Flow: a branch that is no release branch releases nothing.
	_, err := release.Prepare(context.Background(), w, &strategies{}, history, asking("a"))
	var mistake *model.Mistake
	if !errors.As(err, &mistake) || !strings.Contains(err.Error(), "needs c") || !strings.Contains(err.Error(), "topic releases nothing") {
		t.Fatalf("the plan is refused as %v", err)
	}
	// The control: c as released, the plan is made.
	delete(judge.verdicts, "c/v1.0.0")
	if _, err := release.Prepare(context.Background(), w, &strategies{}, history, asking("a")); err != nil && strings.Contains(err.Error(), "needs c") {
		t.Errorf("c as released refuses the plan: %v", err)
	}
}

func TestTwoHeldUnitsOfOneRepositoryAreEachToldTheirOwnRelease(t *testing.T) {
	history := chained([]string{"a"}, []string{"b"}, []string{"c"}).released("services", "a/v1.0.0", 1).released("services", "c/v2.0.0", 4).released("services", "b/v3.0.0", 3)
	planned := planOf(t, chain(&judged{}), history, "a")
	if got := planned.Told[ref("b")]; got.Version != "3.0.0" || got.Tag != "b/v3.0.0" || got.Commit != commit(3) {
		t.Errorf("b is told %+v", got)
	}
	if got := planned.Told[ref("c")]; got.Version != "2.0.0" || got.Tag != "c/v2.0.0" || got.Commit != commit(4) {
		t.Errorf("c is told %+v", got)
	}
}

func TestAReleaseMadeAgainIsThePlanItWasWhateverOfItIsTagged(t *testing.T) {
	// a changed; b and c have no release: all three move.
	history := chained([]string{"a"}).released("services", "a/v1.0.0", 1)
	w := chain(&judged{})
	before := planOf(t, w, history, "a")
	if got := plannedUnits(before.Plan); got != "c b a" {
		t.Fatalf("the plan is %s", got)
	}
	tag := func(h ledgers, name string) ledgers {
		message := release.RecordOf("services", before.Commits).Text()
		head := h["services"].head()
		h["services"].tags = append(h["services"].tags, vcs.Tag{Name: name, Revision: head, Reachable: true, Object: tagObject(name, head, message), Message: message})
		return h
	}
	// One tag of three written: the same plan, the tagged unit released.
	once := tag(chained([]string{"a"}).released("services", "a/v1.0.0", 1), unitOf(t, before.Plan, "c").GetTag())
	after := planOf(t, w, once, "a")
	if after.Plan.GetEtag() != before.Plan.GetEtag() {
		t.Error("a release with one of its tags written is another plan")
	}
	if c := unitOf(t, after.Plan, "c"); !slices.Equal(kinds(c), []string{"released"}) || c.GetLastVersion() != unitOf(t, before.Plan, "c").GetNextVersion() {
		t.Errorf("c is %v at %s", kinds(c), c.GetLastVersion())
	}
	if b := unitOf(t, after.Plan, "b"); b.GetNextVersion() != unitOf(t, before.Plan, "b").GetNextVersion() {
		t.Errorf("b moves to %s", b.GetNextVersion())
	}
	// Every tag written: the same plan still.
	all := once
	for _, name := range []string{"b", "a"} {
		all = tag(all, unitOf(t, before.Plan, name).GetTag())
	}
	if done := planOf(t, w, all, "a"); done.Plan.GetEtag() != before.Plan.GetEtag() || !slices.Equal(kinds(unitOf(t, done.Plan, "a")), []string{"released"}) {
		t.Error("a release with every tag written is another plan")
	}
	// The control: a tag at the commit the plan would not write is
	// another plan, and so is its own tag with no record.
	for name, tagged := range map[string]ledgers{
		"another version": chained([]string{"a"}).released("services", "a/v1.0.0", 1).unrecorded("services", "c/v9.0.0", 2),
		"no record":       chained([]string{"a"}).released("services", "a/v1.0.0", 1).unrecorded("services", unitOf(t, before.Plan, "c").GetTag(), 2),
	} {
		if other := planOf(t, w, tagged, "a"); other.Plan.GetEtag() == before.Plan.GetEtag() {
			t.Errorf("%s: the plan is the one that was made", name)
		}
	}
}

func TestAJudgeThatFailsFailsThePlanAndReleasesNothing(t *testing.T) {
	history := chained([]string{"a"}).released("services", "a/v1.0.0", 1).released("services", "b/v1.0.0", 1).released("services", "c/v1.0.0", 1)
	unreached := errors.New("the grid could not be reached")
	if _, err := release.Prepare(context.Background(), chain(&judged{err: unreached}), &strategies{offLine: true}, history, asking("a")); !errors.Is(err, unreached) {
		t.Errorf("a judge that failed is %v", err)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := release.Prepare(cancelled, chain(&judged{err: context.Canceled}), &strategies{offLine: true}, history, asking("a")); !errors.Is(err, context.Canceled) {
		t.Errorf("a cancelled plan is %v", err)
	}
}

// A unit needed whose repository stands at its release, tagged by a
// release planned at other commits, is that release: it holds, and a
// release made again of what needs it is the release it was.
func TestANeededUnitStandingAtItsReleaseHoldsAndAReleaseMadeAgainKeepsItsEtag(t *testing.T) {
	w := chain(&judged{})
	w.Entities[2].Repository = "platform"
	w.Listed["platform"] = []string{"go", "release"}
	fresh := func() ledgers {
		history := chained([]string{"a"}).released("services", "a/v1.0.0", 1).released("services", "b/v1.0.0", 1)
		history["platform"] = &ledger{branch: "main", changed: [][]string{{"c"}}}
		// c was released with services at its first commit; services
		// has moved since.
		return history.released("platform", "c/v1.0.0", 1)
	}
	before := planOf(t, w, fresh(), "a")
	if c := unitOf(t, before.Plan, "c"); c.GetNextVersion() != "" || !slices.Equal(kinds(c), []string{"released"}) {
		t.Fatalf("c, at its release, moves to %q and says %v", c.GetNextVersion(), kinds(c))
	}
	if got := before.Told[ref("c")]; got.Version != "1.0.0" || got.Commit != commit(1) {
		t.Errorf("c is told %+v", got)
	}
	tagged := fresh()
	message := release.RecordOf("services", before.Commits).Text()
	name, head := unitOf(t, before.Plan, "a").GetTag(), tagged["services"].head()
	tagged["services"].tags = append(tagged["services"].tags, vcs.Tag{Name: name, Revision: head, Reachable: true, Object: tagObject(name, head, message), Message: message})
	if after := planOf(t, w, tagged, "a"); after.Plan.GetEtag() != before.Plan.GetEtag() {
		t.Error("the release made again, with a's tag written, is another plan")
	}
}

// A unit the request did not name moves for what moves needs alone: its
// own commits that call for a release, where they changed nothing it is
// built from (a test of it), leave it held; where they did, it moves.
func TestANeededUnitWhoseCommitsChangedNothingItIsBuiltFromHolds(t *testing.T) {
	history := chained([]string{"a"}, []string{"c"}).released("services", "a/v1.0.0", 1).released("services", "b/v1.0.0", 1).released("services", "c/v1.0.0", 1)
	judge := &judged{verdicts: map[string]release.Verdict{}}
	planned := planOf(t, chain(judge), history, "a")
	if c := unitOf(t, planned.Plan, "c"); c.GetNextVersion() != "" || !slices.Equal(kinds(c), []string{"unchanged"}) || planned.Told[ref("c")].Version != "1.0.0" {
		t.Errorf("c, whose fix changed nothing it is built from, moves to %q and says %v", c.GetNextVersion(), kinds(c))
	}
	// The control: what it is built from changed, and it moves.
	judge.verdicts["c/v1.0.0"] = release.Verdict{Differs: "c/c.go differs"}
	if c := unitOf(t, planOf(t, chain(judge), history, "a").Plan, "c"); c.GetNextVersion() != "1.0.1" || !slices.Contains(kinds(c), "needed by b") {
		t.Errorf("c, whose source changed, moves to %q and says %v", c.GetNextVersion(), kinds(c))
	}
}

// What a judge names as a requirement is an entity; a reason names the
// unit that releases it.
func TestARequirementIsNamedByItsUnit(t *testing.T) {
	w := chain(nil)
	w.Entities[2].PartOf = []entity.Ref{ref("system:sea")}
	w.Entities = append(w.Entities, release.Entity{Ref: ref("system:sea"), Repository: "services"})
	history := chained([]string{"a"}).released("services", "a/v1.0.0", 1).released("services", "b/v1.0.0", 1).released("services", "sea/v1.0.0", 1)
	w.Judge = &judged{verdicts: map[string]release.Verdict{"b/v1.0.0": {Differs: "c is not what b was built with", Requirement: ref("c")}}}
	if got := kinds(unitOf(t, planOf(t, w, history, "a").Plan, "b")); !slices.Contains(got, "not_as_released on sea") {
		t.Errorf("b says %v", got)
	}
}

// A unit released at the commit it is planned at cannot move there: one
// that requires a unit that moves refuses the plan by name. The control
// is the same unit requiring nothing that moves, which holds as that
// release.
func TestAUnitReleasedWhereItIsPlannedThatRequiresAUnitThatMovesRefusesThePlan(t *testing.T) {
	w := chain(&judged{verdicts: map[string]release.Verdict{"c/v1.0.0": {Differs: "c/c.go differs"}}})
	w.Entities[1].Repository = "platform"
	w.Listed["platform"] = []string{"go", "release"}
	fresh := func(cChanges bool) ledgers {
		history := chained([]string{"a"}).released("services", "a/v1.0.0", 1).released("services", "c/v1.0.0", 1)
		if cChanges {
			history["services"].changed = append(history["services"].changed, []string{"feat:", "c"})
		}
		history["platform"] = &ledger{branch: "main", changed: [][]string{{"b"}}}
		return history.unrecorded("platform", "b/v1.0.0", 1)
	}
	_, err := release.Prepare(context.Background(), w, &strategies{offLine: true}, fresh(true), asking("a"))
	if err == nil || !strings.Contains(err.Error(), "a needs b, which is released at the commit") {
		t.Errorf("b, released where it stands and requiring c, which moves, is %v", err)
	}
	w.Judge = &judged{}
	if _, err := release.Prepare(context.Background(), w, &strategies{offLine: true}, fresh(false), asking("a")); err != nil {
		t.Errorf("the control: b requiring nothing that moves refuses the plan: %v", err)
	}
}

// Under trunk a needed unit that must move from the default branch,
// though its commits call for nothing, and whose last release is a
// maintenance line's, off the branch's history, moves by a minor at
// least, as its scheme takes one: the default branch never takes a
// line's versions, and never comes below the unit's highest release
// anywhere. The controls: its last release in the branch's history
// moves it by a patch, and under Release Flow, on its line, so does a
// line's.
func TestANeededUnitForcedFromTheDefaultBranchLeavesAMaintenanceLinesVersions(t *testing.T) {
	// b's last release is tagged at a commit of release/1.3, which main's
	// history does not hold; a moves by a feature, b's commits call for
	// nothing, and b is not as released.
	history := func(branch string, reachable bool, tags ...string) ledgers {
		h := chained([]string{"feat:", "a"}).released("services", "a/v1.0.0", 1)
		h["services"].branch = branch
		for i, tag := range tags {
			at := commit(90 + i)
			message := release.RecordOf("services", map[string]string{"services": at}).Text()
			h["services"].tags = append(h["services"].tags, vcs.Tag{Name: tag, Revision: at, Reachable: reachable, Object: tagObject(tag, at, message), Message: message})
		}
		return h
	}
	judge := &judged{verdicts: map[string]release.Verdict{}}
	for _, tag := range []string{"b/v1.3.0", "b/v1.4.2", "b/2026.1.0"} {
		judge.verdicts[tag] = release.Verdict{Differs: "b/b.go differs"}
	}
	nextOf := func(answering release.Strategies, h ledgers, said ...config.Release) string {
		t.Helper()
		planned, err := release.Prepare(context.Background(), chain(judge, said...), answering, h, asking("a"))
		if err != nil {
			t.Fatal(err)
		}
		b := unitOf(t, planned.Plan, "b")
		if !slices.Contains(kinds(b), "not_as_released") {
			t.Fatalf("b moves for %v", kinds(b))
		}
		return b.GetNextVersion()
	}
	trunk := &onlyFeat{&strategies{trunk: true}}
	for name, c := range map[string]struct {
		h    ledgers
		said []config.Release
		want string
	}{
		"a line's release":                 {history("main", false, "b/v1.3.0"), nil, "1.4.0"},
		"above the highest anywhere":       {history("main", false, "b/v1.3.0", "b/v1.4.2"), nil, "1.5.0"},
		"major-minor, a line's release":    {history("main", false, "b/v1.3"), []config.Release{says("b", "scheme", "major-minor")}, "1.4"},
		"number, a line's release":         {history("main", false, "b/v13"), []config.Release{says("b", "scheme", "number")}, "14"},
		"calendar, a line's release":       {history("main", false, "b/2026.1.0"), []config.Release{says("b", "scheme", "calendar", "tag", "b/{version}")}, "2026.2.0"},
		"control, in the branch's history": {history("main", true, "b/v1.3.0"), nil, "1.3.1"},
	} {
		for _, tag := range c.h["services"].tags {
			if _, judged := judge.verdicts[tag.Name]; !judged {
				judge.verdicts[tag.Name] = release.Verdict{Differs: "b/b.go differs"}
			}
		}
		if got := nextOf(trunk, c.h, c.said...); got != c.want {
			t.Errorf("%s: b moves to %s, want %s", name, got, c.want)
		}
	}
	// The control: under Release Flow, on its line, a line's release
	// moves by a patch.
	if got := nextOf(&onlyFeat{&strategies{}}, history("release/1.3", true, "b/v1.3.0")); got != "1.3.1" {
		t.Errorf("under Release Flow on its line b moves to %s, want 1.3.1", got)
	}
}
