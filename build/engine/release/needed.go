package release

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"

	"google.golang.org/protobuf/proto"

	"github.com/frontseat-dev/frontseat/common/vcs"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
	"github.com/frontseat-dev/frontseat/sdk/go/entity"
)

// Judge says whether a unit is as its last release was built: whether
// what that release was built from, its own inputs and those of
// everything it requires, in the workspace its record names, is what it
// would be built from now. The daemon judges, evaluating the workspace a
// record names; what cannot be known is said as a difference, and what
// failed (the grid, a remote, a cancellation) is an error, which fails
// the plan.
type Judge interface {
	AsReleased(ctx context.Context, last Last) (Verdict, error)
}

// Last is a unit's last release, as a judge is asked of it.
type Last struct {
	// Unit is the unit, Members its members now.
	Unit    entity.Ref
	Members []entity.Ref
	// Repository is the workspace's name for the repository it is
	// released from now.
	Repository string
	// Tag is the tag of its last release, and Revision the commit that
	// tag names.
	Tag, Revision string
	// Record is the workspace the release was planned in, as its tag
	// records it.
	Record Record
}

// Verdict is what a judge says of a unit.
type Verdict struct {
	// Differs says, in a line, what is not as the release was built:
	// the first of its own inputs that differs, or why its release
	// cannot be known. Empty, it is as released.
	Differs string
	// Requirement is the entity whose inputs differ, where it is one the
	// unit requires and no member of its own; the zero reference where
	// what differs is its own, or is not known.
	Requirement entity.Ref
	// Flavours are each member's flavour, as the workspace its release
	// recorded says it: what its version ended with then.
	Flavours map[entity.Ref]string
}

// unitPlan is one unit of a plan as it is being settled.
type unitPlan struct {
	unit       entity.Ref
	planned    *buildv1.ReleaseUnit
	repository string
	standing   vcs.Standing
	// last is the release it is planned after; nil where it has none.
	last *released
	// named is whether the request named it; needed whether a unit that
	// moves requires it, forced whether it moves for that alone.
	named, needed, forced bool
	// verdict is what was said of it where it was judged.
	verdict *Verdict
	// requirement is the unit that moves that made it move, where that
	// is why.
	requirement entity.Ref
}

// moves is whether the plan makes a new version of it.
func (u *unitPlan) moves() bool { return u.planned.GetNextVersion() != "" }

// releasedHere is whether the commit it is planned at carries its tag.
func (u *unitPlan) releasedHere() bool {
	reasons := u.planned.GetReasons()
	return len(reasons) > 0 && reasons[0].GetKind() == buildv1.ReleaseReason_KIND_RELEASED
}

// settle plans the units a request names and every unit they need: it
// is the plan of the repositories as if no unit's tag were at the commit
// planned at (P0) where every such tag is one that plan writes, as the
// plan writes it, so that a release made again is the release it was;
// and the plan of the repositories as they are otherwise.
func settle(ctx context.Context, w Workspace, resolved *Resolved, strategies Strategies, history History, request *buildv1.CreateReleaseRequest, named []entity.Ref) (*Planned, error) {
	asked := &once{history: history, stood: map[string]vcs.Standing{}, tagged: map[string][]vcs.Tag{}}
	commits, err := standingOf(ctx, w, asked)
	if err != nil {
		return nil, err
	}
	// What a release planned at these commits writes in each tag: a tag
	// that carries it is this plan's, or another plan's of the same
	// commits.
	asked.records = map[string]string{}
	for repository := range commits {
		asked.records[repository] = RecordOf(repository, commits).Text()
	}
	p0, err := closeOver(ctx, w, resolved, strategies, asked, named, true)
	if err != nil {
		return nil, err
	}
	for _, u := range p0 {
		if _, known := commits[u.repository]; !known {
			return nil, mistaken("%s is in %s, which the workspace does not list", u.unit, u.repository)
		}
	}
	carried, err := carriedOut(ctx, resolved, asked, p0)
	if err != nil {
		return nil, err
	}
	meant := p0
	if !carried {
		// A tag at the commit P0 does not write, as it writes it: the
		// plan is of the repositories as they are.
		if meant, err = closeOver(ctx, w, resolved, strategies, asked, named, false); err != nil {
			return nil, err
		}
	}
	plan := &buildv1.ReleasePlan{}
	for _, repository := range sortedKeys(commits) {
		plan.Commits = append(plan.Commits, &buildv1.RepositoryCommit{Repository: repository, Commit: commits[repository]})
	}
	written := &buildv1.ReleasePlan{Commits: plan.Commits}
	for _, u := range meant {
		written.Units = append(written.Units, u.planned)
	}
	key, err := releaseKey(request, written)
	if err != nil {
		return nil, err
	}
	out := &Planned{Key: key, Plan: plan, Repositories: map[entity.Ref]string{}, Versions: map[entity.Ref]string{}, Told: map[entity.Ref]Told{}, Commits: commits}
	for _, u := range meant {
		unit := u.planned
		if carried {
			unit = releasedAt(asked, resolved, u)
		}
		plan.Units = append(plan.Units, unit)
		out.Repositories[u.unit] = u.repository
		if err := tell(out, resolved, u, unit); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// tell says what each member of a unit is told of the release it is
// built as: what the plan makes it where it moves; the release at the
// commit planned where that commit carries its tag; and its last
// release where it holds as what moves needs it, proven as released.
func tell(out *Planned, resolved *Resolved, u *unitPlan, unit *buildv1.ReleaseUnit) error {
	members := resolved.Members(u.unit)
	switch {
	case unit.GetNextVersion() != "":
		for _, member := range members {
			told := unit.GetNextVersion() + resolved.settings[member].Flavour
			if !toldable(told) {
				return mistaken("%s would be told a version that is not at most %d bytes of digits, letters, dots and dashes beginning with a digit", member.Name, versionAtMost)
			}
			out.Versions[member] = told
			out.Told[member] = Told{Version: told, Tag: unit.GetTag(), Commit: u.standing.Revision, Unit: u.unit, Moves: true}
		}
	case len(unit.GetReasons()) > 0 && unit.GetReasons()[0].GetKind() == buildv1.ReleaseReason_KIND_RELEASED:
		for _, member := range members {
			if told := unit.GetLastVersion() + resolved.settings[member].Flavour; toldable(told) {
				out.Told[member] = Told{Version: told, Tag: unit.GetTag(), Commit: u.standing.Revision, Unit: u.unit}
			}
		}
	case u.needed && u.last != nil && u.verdict != nil && u.verdict.Differs == "":
		for _, member := range members {
			if told := u.last.text + u.verdict.Flavours[member]; toldable(told) {
				out.Told[member] = Told{Version: told, Tag: u.last.tag, Commit: u.last.revision, Unit: u.unit}
			}
		}
	}
	return nil
}

// closeOver plans the units named and, to a fixed point, every unit a
// unit that moves needs: each such unit that is not as released, has no
// release, or requires a unit that moves, moves too, and every member of
// a unit that moves counts, whoever reached it. Untagged, a unit's tags
// at the commit it is planned at are taken not to be there.
func closeOver(ctx context.Context, w Workspace, resolved *Resolved, strategies Strategies, asked *once, named []entity.Ref, untagged bool) ([]*unitPlan, error) {
	plans := map[entity.Ref]*unitPlan{}
	for _, unit := range named {
		planned, repository, standing, err := planUnit(ctx, w, resolved, strategies, asked, unit, untagged, false)
		if err != nil {
			return nil, err
		}
		plans[unit] = &unitPlan{unit: unit, planned: planned, repository: repository, standing: standing, last: asked.lasts[lastOf{unit, untagged}], named: true}
	}
	// unitOf is the unit that releases an entity; the zero reference for
	// one that is released as nothing.
	unitOf := func(ref entity.Ref) entity.Ref {
		settings, ok := resolved.Of(ref)
		if !ok {
			return entity.Ref{}
		}
		return settings.Unit
	}
	// requires are the units a unit requires, through what the
	// production actions of its members' projects need.
	requires := func(unit entity.Ref) []entity.Ref {
		seen := map[entity.Ref]bool{}
		var out []entity.Ref
		for _, member := range resolved.Members(unit) {
			for _, required := range w.Requires[member] {
				if on := unitOf(required); on != (entity.Ref{}) && on != unit && !seen[on] {
					seen[on] = true
					out = append(out, on)
				}
			}
		}
		sort.Slice(out, func(i, j int) bool { return out[i].String() < out[j].String() })
		return out
	}
	for {
		added := false
		// What the units that move need, transitively, through what
		// holds too: each by the units of it that require it, those that
		// move first.
		neededBy := map[entity.Ref][]entity.Ref{}
		var queue []entity.Ref
		for _, unit := range sortedUnits(plans) {
			if plans[unit].moves() {
				queue = append(queue, unit)
			}
		}
		reached := map[entity.Ref]bool{}
		for _, unit := range queue {
			reached[unit] = true
		}
		for ; len(queue) > 0; queue = queue[1:] {
			for _, on := range requires(queue[0]) {
				neededBy[on] = append(neededBy[on], queue[0])
				if !reached[on] {
					reached[on] = true
					queue = append(queue, on)
				}
			}
		}
		for unit, by := range neededBy {
			sort.SliceStable(by, func(i, j int) bool {
				one, other := plans[by[i]] != nil && plans[by[i]].moves(), plans[by[j]] != nil && plans[by[j]].moves()
				if one != other {
					return one
				}
				return by[i].String() < by[j].String()
			})
			neededBy[unit] = by
		}
		for _, unit := range sortedRefs(neededBy) {
			u := plans[unit]
			if u == nil {
				for _, each := range append([]entity.Ref{unit}, resolved.Members(unit)...) {
					if err := resolved.refused(each); err != nil {
						return nil, needing(unit, neededBy[unit][0], err)
					}
				}
				planned, repository, standing, err := planUnit(ctx, w, resolved, strategies, asked, unit, untagged, false)
				if err != nil {
					return nil, needing(unit, neededBy[unit][0], err)
				}
				u = &unitPlan{unit: unit, planned: planned, repository: repository, standing: standing, last: asked.lasts[lastOf{unit, untagged}]}
				plans[unit], added = u, true
				// A unit the request did not name moves for what moves
				// needs alone: where its own commits call for a release and
				// it is as its last release was built (they changed what
				// no release ships, a test of it), it holds.
				if u.moves() && u.last != nil && !firstRelease(u.planned) {
					verdict, err := judge(ctx, w, resolved, asked, u)
					if err != nil {
						return nil, err
					}
					if verdict.Differs == "" {
						u.verdict, u.planned = &verdict, heldAs(u)
					}
				}
			}
			u.needed = true
			if u.moves() {
				continue
			}
			if u.releasedHere() {
				// Released at the commit it is planned at, it cannot move
				// there: what moves is not built with it as released where
				// it requires a unit that moves, or where its release
				// recorded a workspace it is not as in. A tag there that
				// records nothing is taken as that release.
				if err := releasedAsIs(ctx, w, resolved, asked, u, plans, requires(unit), neededBy[unit][0]); err != nil {
					return nil, err
				}
				continue
			}
			// Held so far: it moves where it requires a unit that moves,
			// and where it is not as its last release was built.
			var why *buildv1.ReleaseReason
			for _, on := range requires(unit) {
				if plans[on] != nil && plans[on].moves() {
					u.requirement = on
					why = &buildv1.ReleaseReason{Kind: buildv1.ReleaseReason_KIND_NOT_AS_RELEASED, Bump: typev1.Bump_BUMP_NONE, Requirement: entity.Proto(on), Summary: fmt.Sprintf("%s moves, and %s is built with it", on.Name, unit.Name)}
					break
				}
			}
			if why == nil {
				verdict, err := judge(ctx, w, resolved, asked, u)
				if err != nil {
					return nil, err
				}
				u.verdict = &verdict
				if verdict.Differs != "" {
					why = &buildv1.ReleaseReason{Kind: buildv1.ReleaseReason_KIND_NOT_AS_RELEASED, Bump: typev1.Bump_BUMP_NONE, Summary: verdict.Differs}
					// Requirement is a unit: the one that releases the entity
					// that differs, where one does.
					if on := unitOf(verdict.Requirement); verdict.Requirement != (entity.Ref{}) && on != (entity.Ref{}) {
						why.Requirement = entity.Proto(on)
					}
				}
			}
			if why == nil {
				continue
			}
			planned, repository, standing, err := planUnit(ctx, w, resolved, strategies, asked, unit, untagged, true)
			if err != nil {
				return nil, needing(unit, neededBy[unit][0], err)
			}
			if planned.GetNextVersion() == "" {
				said := "it holds"
				if held := planned.GetReasons(); len(held) > 0 && held[0].GetSummary() != "" {
					said = held[0].GetSummary()
				}
				return nil, mistaken("%s needs %s, which is not as it was released and must be released with it, and it cannot be: %s", neededBy[unit][0].Name, unit.Name, said)
			}
			planned.Reasons = withReason(planned.Reasons, why)
			u.planned, u.repository, u.standing, u.forced, added = planned, repository, standing, true, true
		}
		if added {
			continue
		}
		// Each unit in the plan the request did not name, or that moves
		// only as what moves needs it, says which unit needs it.
		for _, unit := range sortedRefs(neededBy) {
			u := plans[unit]
			if u.moves() && (!u.named || u.forced) {
				u.planned.Reasons = withReason(u.planned.Reasons, &buildv1.ReleaseReason{Kind: buildv1.ReleaseReason_KIND_NEEDED, Bump: typev1.Bump_BUMP_NONE, NeededBy: entity.Proto(neededBy[unit][0])})
			}
		}
		break
	}
	units := sortedUnits(plans)
	dependsOn := unitDependencies(w, resolved, units)
	ordered, err := ordered(units, dependsOn)
	if err != nil {
		return nil, err
	}
	out := make([]*unitPlan, 0, len(ordered))
	for _, unit := range ordered {
		plans[unit].planned.DependsOn = entity.Protos(dependsOn[unit])
		out = append(out, plans[unit])
	}
	return out, nil
}

// firstRelease is whether a unit's plan is its first release.
func firstRelease(planned *buildv1.ReleaseUnit) bool {
	reasons := planned.GetReasons()
	return len(reasons) > 0 && reasons[0].GetKind() == buildv1.ReleaseReason_KIND_FIRST_RELEASE
}

// heldAs is a unit that moves for its own commits, held at its last
// release.
func heldAs(u *unitPlan) *buildv1.ReleaseUnit {
	held := proto.Clone(u.planned).(*buildv1.ReleaseUnit)
	held.NextVersion, held.Tag, held.Bump, held.Notes, held.Channel, held.Prerelease = "", "", typev1.Bump_BUMP_NONE, "", "", false
	held.LastVersion = u.last.text
	held.Reasons = []*buildv1.ReleaseReason{{Kind: buildv1.ReleaseReason_KIND_UNCHANGED, Bump: typev1.Bump_BUMP_NONE}}
	return held
}

// releasedAsIs refuses a unit released at the commit it is planned at
// that what moves cannot be built with as released: it requires a unit
// that moves, or its tag records a workspace it is not as in.
func releasedAsIs(ctx context.Context, w Workspace, resolved *Resolved, asked *once, u *unitPlan, plans map[entity.Ref]*unitPlan, requires []entity.Ref, by entity.Ref) error {
	cannot := func(why string) error {
		return mistaken("%s needs %s, which is released at the commit it is planned at and is not as it was released (%s), so it cannot be released with it: commit to %s, or release what it requires first", by.Name, u.unit.Name, why, u.unit.Name)
	}
	for _, on := range requires {
		if plans[on] != nil && plans[on].moves() {
			return cannot(on.Name + " moves")
		}
	}
	tag := u.planned.GetTag()
	for _, each := range asked.tagged[u.repository] {
		if each.Name != tag || each.Revision != u.standing.Revision {
			continue
		}
		if _, recorded := readRecordOf(&each); !recorded {
			return nil
		}
		at := &unitPlan{unit: u.unit, repository: u.repository, last: &released{tag: tag, revision: each.Revision, text: u.planned.GetLastVersion()}}
		verdict, err := judge(ctx, w, resolved, asked, at)
		if err != nil {
			return err
		}
		if verdict.Differs != "" {
			return cannot(verdict.Differs)
		}
		u.verdict = &verdict
	}
	return nil
}

// withReason puts a reason a unit moves as what moves needs it after
// its first release, where it has one, and before the rest: a unit
// needed says so first, and then why it is not as released.
func withReason(reasons []*buildv1.ReleaseReason, why *buildv1.ReleaseReason) []*buildv1.ReleaseReason {
	at := 0
	for at < len(reasons) && (reasons[at].GetKind() == buildv1.ReleaseReason_KIND_FIRST_RELEASE || reasons[at].GetKind() == buildv1.ReleaseReason_KIND_NEEDED) {
		at++
	}
	if why.GetKind() == buildv1.ReleaseReason_KIND_NOT_AS_RELEASED {
		for at < len(reasons) && reasons[at].GetKind() == buildv1.ReleaseReason_KIND_NOT_AS_RELEASED {
			at++
		}
	}
	out := make([]*buildv1.ReleaseReason, 0, len(reasons)+1)
	out = append(out, reasons[:at]...)
	out = append(out, why)
	return append(out, reasons[at:]...)
}

// needing is a unit a unit that moves needs that cannot be planned,
// said with what needs it.
func needing(unit, by entity.Ref, err error) error {
	var refusal *Refusal
	var wrong *WrongAnswer
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.As(err, &refusal) || errors.As(err, &wrong) {
		return err
	}
	return mistaken("%s needs %s, which cannot be planned: %v", by.Name, unit.Name, err)
}

// judge says whether a unit that holds is as its last release was
// built: a unit with no release, or whose tag records no workspace, is
// not, and is not evaluated; otherwise the workspace judges it.
func judge(ctx context.Context, w Workspace, resolved *Resolved, asked *once, u *unitPlan) (Verdict, error) {
	if u.last == nil {
		return Verdict{Differs: "it has no release"}, nil
	}
	if u.last.former {
		return Verdict{Differs: fmt.Sprintf("it was released only as %s, before it was released as itself", u.last.tag)}, nil
	}
	key := u.repository + "\x00" + u.last.tag
	if verdict, said := asked.verdicts[key]; said {
		return verdict, nil
	}
	var tag *vcs.Tag
	for i, each := range asked.tagged[u.repository] {
		if each.Name == u.last.tag {
			tag = &asked.tagged[u.repository][i]
		}
	}
	verdict := Verdict{Differs: fmt.Sprintf("its tag %s records no workspace it was released in", u.last.tag)}
	if record, read := readRecordOf(tag); read && w.Judge != nil {
		var err error
		if verdict, err = w.Judge.AsReleased(ctx, Last{Unit: u.unit, Members: resolved.Members(u.unit), Repository: u.repository, Tag: u.last.tag, Revision: u.last.revision, Record: record}); err != nil {
			return Verdict{}, err
		}
	} else if read {
		verdict = Verdict{Differs: "nothing here judges what its release was built from"}
	}
	if asked.verdicts == nil {
		asked.verdicts = map[string]Verdict{}
	}
	asked.verdicts[key] = verdict
	return verdict, nil
}

// readRecordOf is the record a tag carries, where it carries one.
func readRecordOf(tag *vcs.Tag) (Record, bool) {
	if tag == nil || tag.Message == "" || tag.Object == tag.Revision {
		return Record{}, false
	}
	return ReadRecord(tag.Message, tag.Revision)
}

// standingOf is where every repository of the workspace stands, by its
// name: those of the plan's units, and every other, since what a unit is
// built from is in the others too, and a plan of other commits there is
// another plan.
func standingOf(ctx context.Context, w Workspace, asked *once) (map[string]string, error) {
	commits := map[string]string{}
	for repository := range w.Listed {
		standing, _, err := asked.of(ctx, repository)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, mistaken("the history of %s could not be read: %v", repository, err)
		}
		commits[repository] = standing.Revision
	}
	return commits, nil
}

// carriedOut says whether the commits planned at carry the plan P0 that
// far: every tag of one of its units' own at the commit its unit is
// planned at that records these commits is the one P0 writes, the same
// object. Where none is there, nothing of it is carried out yet, which
// is P0 too; a tag there that records other commits, or nothing, is a
// release before, which P0 is planned after.
func carriedOut(ctx context.Context, resolved *Resolved, asked *once, p0 []*unitPlan) (bool, error) {
	for _, u := range p0 {
		tags := asked.tagged[u.repository]
		// Of a unit P0 moves, every tag of its own there is the one P0
		// writes: a person's beside it, a prerelease or another version,
		// is someone else's, and the plan is of the repository as it is.
		// Of one P0 holds, a tag there of other commits is a release
		// before, which P0 holds it as.
		own := oursAt(resolved, asked, u)
		if u.moves() {
			own = ownTagsAt(resolved.settings[u.unit], u.unit, tags, u.standing.Revision)
		}
		for _, name := range own {
			if !u.moves() || name != u.planned.GetTag() {
				return false, nil
			}
			wanted, err := asked.history.TagObject(ctx, u.repository, name, u.standing.Revision, asked.records[u.repository])
			if err != nil {
				if ctx.Err() != nil {
					return false, ctx.Err()
				}
				return false, mistaken("the history of %s could not be read: %v", u.repository, err)
			}
			for _, tag := range tags {
				if tag.Name == name && tag.Object != wanted {
					return false, nil
				}
			}
		}
	}
	return true, nil
}

// releasedAt is a unit of P0 as it is where the commit it is planned at
// carries the tag P0 writes: released, as the plan made it.
func releasedAt(asked *once, resolved *Resolved, u *unitPlan) *buildv1.ReleaseUnit {
	if !u.moves() || u.planned.GetTag() == "" {
		return u.planned
	}
	if !slices.Contains(oursAt(resolved, asked, u), u.planned.GetTag()) {
		return u.planned
	}
	released := proto.Clone(u.planned).(*buildv1.ReleaseUnit)
	released.LastVersion, released.NextVersion, released.Bump = u.planned.GetNextVersion(), "", typev1.Bump_BUMP_NONE
	released.Notes, released.Channel, released.Prerelease = "", "", false
	released.Reasons = []*buildv1.ReleaseReason{{Kind: buildv1.ReleaseReason_KIND_RELEASED, Bump: typev1.Bump_BUMP_NONE}}
	return released
}

// oursAt are the tags of a unit's own at the commit it is planned at
// that record the commits the workspace stands at.
func oursAt(resolved *Resolved, asked *once, u *unitPlan) []string {
	var out []string
	for _, name := range ownTagsAt(resolved.settings[u.unit], u.unit, asked.tagged[u.repository], u.standing.Revision) {
		for _, tag := range asked.tagged[u.repository] {
			if tag.Name == name && asked.ours(u.repository, tag) {
				out = append(out, name)
				break
			}
		}
	}
	return out
}

// RecordOf is the record of a plan's workspace a tag of one of its
// repositories carries, by each repository's commit.
func RecordOf(tagged string, commits map[string]string) Record { return vcs.RecordOf(tagged, commits) }

func sortedUnits(plans map[entity.Ref]*unitPlan) []entity.Ref {
	out := make([]entity.Ref, 0, len(plans))
	for unit := range plans {
		out = append(out, unit)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].String() < out[j].String() })
	return out
}

func sortedRefs[V any](of map[entity.Ref]V) []entity.Ref {
	out := make([]entity.Ref, 0, len(of))
	for ref := range of {
		out = append(out, ref)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].String() < out[j].String() })
	return out
}

func sortedKeys(of map[string]string) []string {
	out := make([]string, 0, len(of))
	for key := range of {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}
