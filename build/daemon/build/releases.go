package build

import (
	"context"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/frontseat-dev/frontseat/build/engine/engine/evaluate"
	"github.com/frontseat-dev/frontseat/build/engine/engine/graph"
	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/engine/release"
	"github.com/frontseat-dev/frontseat/build/engine/engine/source"
	"github.com/frontseat-dev/frontseat/build/engine/exec"
	"github.com/frontseat-dev/frontseat/build/engine/exec/publish"
	"github.com/frontseat-dev/frontseat/build/engine/exec/tools"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
	"github.com/frontseat-dev/frontseat/common/record"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
	"github.com/frontseat-dev/frontseat/sdk/go/entity"
)

// errReleaseNotFound is what asking for a release no daemon made, or one
// it remembers no more, fails with.
var errReleaseNotFound = errors.New("no release has that id")

// releases are the releases a daemon has made. A release carries out a
// plan: it builds the plan's units for production, and tags each unit
// that moves, in the daemon's checkout, once the build has passed.
// Each tag is then pushed to where its repository was brought from, and
// nothing else leaves the checkout: a release whose tags are not all
// there ends unpushed, and says why.
//
// A daemon makes one release at a time. What it remembers of them it
// remembers while it runs; what a release did that lasts is the tags.
type releases struct {
	graph *graphService

	mu       sync.Mutex
	made     []*made
	stopping bool
	// ctx is cancelled when the daemon ends, and joined waits for every
	// release then being made to have stopped.
	ctx    context.Context
	cancel context.CancelFunc
	joined sync.WaitGroup
}

// made is one release, as it is now.
type made struct {
	lasting[*buildv1.Release]
	// etag is the plan's.
	etag string
	// opening is, by repository, where the release's actions open a
	// directory whose name begins with a dot (plan.Opened).
	opening map[string][]string
	// build is the production build made with it, nil where it builds
	// nothing; cancelled says CancelRelease stopped it, under mu.
	build     *build
	cancelled bool
}

// cancelling has a release stop before it begins tagging, and says
// whether it will: one that has ended changes nothing and is as good as
// stopped; one that tags, pushes or publishes already is carried
// through.
func (m *made) cancelling() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.over() {
		return true
	}
	if m.state.GetState() != buildv1.Release_STATE_BUILDING {
		return false
	}
	m.cancelled = true
	return true
}

// stop stops a release that has not begun tagging, by cancelling its
// build, and says whether it is stopped; carrying it out then ends it
// cancelled.
func (m *made) stop() bool {
	if !m.cancelling() {
		return false
	}
	if m.build != nil && !m.over() {
		m.build.cancel()
	}
	return true
}

// stopped is whether CancelRelease stopped the release.
func (m *made) stopped() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cancelled
}

// tagging moves a release on to tagging, where it was not cancelled
// first, and says whether it did.
func (m *made) tagging() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancelled {
		return false
	}
	m.state.State = buildv1.Release_STATE_TAGGING
	return true
}

func newReleases(graph *graphService) *releases {
	ctx, cancel := context.WithCancel(context.Background())
	return &releases{graph: graph, ctx: ctx, cancel: cancel}
}

// stop ends every release being made, which then fails having tagged
// only what it had, and waits for each to have stopped. It is called
// before the builds are stopped: a release waits on a build.
func (rs *releases) stop() {
	rs.mu.Lock()
	rs.stopping = true
	rs.mu.Unlock()
	rs.cancel()
	rs.joined.Wait()
}

func (rs *releases) get(id string) (*made, error) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	for _, m := range rs.made {
		if m.state.GetId() == id {
			return m, nil
		}
	}
	return nil, errReleaseNotFound
}

// list is the releases remembered, newest first.
func (rs *releases) list() []*buildv1.Release {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	out := make([]*buildv1.Release, 0, len(rs.made))
	for i := len(rs.made) - 1; i >= 0; i-- {
		out = append(out, rs.made[i].snapshot())
	}
	return out
}

// refusedRelease is a release refused before it began, with the status
// it is refused by.
type refusedRelease struct {
	code    codes.Code
	reason  string
	message string
}

func (r *refusedRelease) Error() string { return r.message }

// create carries out a plan. The request is planned again, and must come
// to the plan the etag names; the repositories it is planned from must be
// their commits, with nothing uncommitted. A release of the same plan
// that is being made is the one returned.
func (rs *releases) create(ctx context.Context, request *buildv1.CreateReleaseRequest) (*made, error) {
	if request.GetEtag() == "" {
		return nil, &refusedRelease{codes.InvalidArgument, "ETAG_MISSING", "name the plan to release, by its etag"}
	}
	evaluated, err := rs.graph.evaluated(ctx)
	if err != nil {
		return nil, err
	}
	workspace := rs.graph.builds.workspace
	w, done := rs.graph.builds.planning(evaluated)
	planned, err := release.Prepare(ctx, w, strategies(rs.graph.builds.plugins), workspace, &buildv1.PlanReleaseRequest{Entities: request.GetEntities()})
	done()
	if err != nil {
		return nil, err
	}
	if planned.Plan.GetEtag() != request.GetEtag() {
		return nil, &refusedRelease{codes.Aborted, "ETAG_MISMATCH", "the plan is no longer what releasing would do; plan again"}
	}
	if err := reachesUnplanned(evaluated, planned.Plan); err != nil {
		return nil, err
	}
	// What moves is built for production, as a production build builds
	// it: every member that has something to build, in every directory of
	// its own. A member that builds nothing, as an API described beside
	// the code that serves it, is released with its unit and built by
	// nothing.
	var targets []string
	for _, unit := range planned.Plan.GetUnits() {
		if unit.GetNextVersion() == "" {
			continue
		}
		for _, member := range unit.GetMembers() {
			target := entity.FromProto(member).String()
			if _, err := plan.Pointed(evaluated.Actions, evaluated.Entities, []string{target}, nil); err == nil {
				targets = append(targets, target)
			}
		}
	}
	// A release is of commits: what is not committed is in no tag, and
	// what a unit is built from is in every repository of the workspace.
	// What its build opens beneath a directory whose name begins with a
	// dot is what that build plans, for production, of what moves: a
	// package built for production alone among it, and no check or test
	// it does not run.
	opening, err := rs.opening(ctx, targets)
	if err != nil {
		return nil, err
	}
	for _, at := range planned.Plan.GetCommits() {
		if err := rs.committed(ctx, at.GetRepository(), opening[at.GetRepository()]); err != nil {
			return nil, err
		}
	}
	// A workspace's daemon publishes nothing yet: what publishes runs
	// where the daemon is, which is the workspace's sandbox, and that is
	// let through to no forge or registry. It is refused before anything
	// is built or tagged, and not once the tags are pushed, where a
	// publish that fails leaves a release that is not finished by making
	// it again. A daemon given a checkout, as a job's is, publishes.
	if !workspace.Alone() {
		if label, found := publishedBy(evaluated.Actions, evaluated.Entities, planned, nil); found {
			return nil, &refusedRelease{codes.Unimplemented, "PUBLISH_NOT_SERVED", fmt.Sprintf("%s publishes what this release ships, and a release from a workspace publishes nothing: release from a checkout the daemon was given, a directory with no workspace's manifest, as a job does", label)}
		}
	}
	// A prerelease its unit tags is published only by what tells it is
	// one: an action that names nothing of a prerelease would publish it
	// as a release. It is refused before anything is built or tagged.
	unaware := func(unit *buildv1.ReleaseUnit, action plan.Action) bool {
		return unit.GetPrerelease() && !pluginhost.NamesPrerelease(action.Declared)
	}
	if label, found := publishedBy(evaluated.Actions, evaluated.Entities, planned, unaware); found {
		return nil, &refusedRelease{codes.Unimplemented, "PUBLISH_NOT_SERVED", fmt.Sprintf("%s publishes, and names nothing of a prerelease (%s), so it would publish this prerelease as a release: a prerelease is published only by what is told it is one", label, pluginhost.Prerelease)}
	}
	rs.mu.Lock()
	defer rs.mu.Unlock()
	if rs.stopping {
		return nil, errStopped
	}
	for _, m := range rs.made {
		if m.over() {
			continue
		}
		if m.etag == request.GetEtag() {
			return m, nil
		}
		return nil, &refusedRelease{codes.FailedPrecondition, "RELEASE_BUSY", fmt.Sprintf("the release %s is being made; a daemon makes one at a time", m.state.GetId())}
	}
	id, err := newID("rel_", 8)
	if err != nil {
		return nil, err
	}
	m := &made{
		etag:    request.GetEtag(),
		opening: opening,
		lasting: lasting[*buildv1.Release]{ended: make(chan struct{}), state: &buildv1.Release{
			Id: id, Plan: planned.Plan, State: buildv1.Release_STATE_BUILDING,
			CreateTime: timestamppb.New(rs.graph.builds.clock()),
		}},
	}
	// What moves is built for production by a build made with the
	// release, so that whoever made it follows the build it is answered
	// with.
	var built *build
	if len(targets) > 0 {
		if built, err = rs.graph.builds.create(rs.ctx, typev1.Profile_PROFILE_PRODUCTION, targets, nil, false, false, false, nil, versionsOf(planned)); err != nil {
			return nil, err
		}
		m.state.BuildId = built.snapshot().GetId()
		m.build = built
	}
	rs.made = remembered(append(rs.made, m))
	rs.joined.Add(1)
	go func() {
		defer rs.joined.Done()
		rs.carryOut(m, planned, built)
	}()
	return m, nil
}

// reachesUnplanned refuses a plan where a member of a unit it moves, or
// what building it needs, reaches a project that could not be planned
// (evaluate.Evaluation.ReachesUnplanned): only its Plan could say what
// it is built of. A plan that moves nothing that reaches one is made.
func reachesUnplanned(evaluated evaluate.Evaluation, planned *buildv1.ReleasePlan) error {
	var members []string
	for _, unit := range planned.GetUnits() {
		if unit.GetNextVersion() == "" {
			continue
		}
		for _, member := range unit.GetMembers() {
			members = append(members, entity.FromProto(member).String())
		}
	}
	if len(members) == 0 {
		return nil
	}
	if err := evaluated.ReachesUnplanned(members); err != nil {
		return err
	}
	var pointing []string
	for _, member := range members {
		if _, err := plan.Pointed(evaluated.Actions, evaluated.Entities, []string{member}, nil); err == nil {
			pointing = append(pointing, member)
		}
	}
	if len(pointing) == 0 {
		return nil
	}
	needed, _, err := plan.Of(evaluated.Actions, evaluated.Entities, pointing, nil)
	if err != nil {
		return err
	}
	return evaluated.NeedsUnplanned(needed)
}

// versionsOf is what a plan tells the build made for it: each member of
// a unit that moves is released at the unit's version, with its own
// flavour last, under the unit's tag, as part of that unit, at the
// commit planned; each member of a unit the release holds, as what
// moves needs it, its unit's last release, at the commit that release
// tagged.
func versionsOf(planned *release.Planned) *versions {
	out := &versions{units: map[string]pluginhost.Version{}, moves: map[string]bool{}}
	for member, told := range planned.Told {
		out.units[member.String()] = pluginhost.Version{Version: told.Version, Tag: told.Tag, Commit: told.Commit, Unit: told.Unit.String()}
		out.moves[member.String()] = told.Moves
	}
	return out
}

// opening is, by repository, where the production build of targets
// opens a directory whose name begins with a dot (plan.Opened), as the
// build a release makes of them plans it; nothing where there is no
// target.
func (rs *releases) opening(ctx context.Context, targets []string) (map[string][]string, error) {
	if len(targets) == 0 {
		return nil, nil
	}
	src, entities, err := rs.graph.source(ctx)
	if err != nil {
		return nil, graphFailure(err)
	}
	production, err := rs.graph.builds.evaluation.Build(ctx, src, typev1.Profile_PROFILE_PRODUCTION, entities, targets, nil)
	if err != nil {
		return nil, graphFailure(err)
	}
	// What it runs is what its build runs: no test.
	needed, _ := plan.Untested(production.Needed, production.Asked)
	return plan.Opened(needed), nil
}

// committed holds a repository of the workspace to being its commit, as
// far as a build reads it: nothing its version control system says is
// uncommitted, or cannot say is committed, and nothing that system
// ignores that a run would read all the same, what it opens beneath a
// directory whose name begins with a dot among it (source.Seen).
func (rs *releases) committed(ctx context.Context, repository string, opening []string) error {
	workspace := rs.graph.builds.workspace
	uncommitted, err := workspace.Uncommitted(ctx, repository)
	if err != nil {
		return fmt.Errorf("the history of %s could not be read: %w", repository, err)
	}
	ignored, directory, err := workspace.Ignored(ctx, repository)
	if err != nil {
		return fmt.Errorf("the history of %s could not be read: %w", repository, err)
	}
	read, err := source.Seen(directory, opening, ignored)
	if err != nil {
		return fmt.Errorf("%s could not be read: %w", repository, err)
	}
	if len(uncommitted) > 0 {
		return &model.Mistake{Message: fmt.Sprintf("%s has changes that are not committed (%s); a release is of a commit", repository, some(uncommitted))}
	}
	if len(read) > 0 {
		return &model.Mistake{Message: fmt.Sprintf("%s holds files its commit does not, which a build reads (%s); a release is of a commit", repository, some(read)), Help: "remove them, or name them in " + source.IgnoreFile}
	}
	return nil
}

// some names the first few of a list, and says how many more there are.
func some(paths []string) string {
	if len(paths) > 3 {
		return fmt.Sprintf("%s and %d more", strings.Join(paths[:3], ", "), len(paths)-3)
	}
	return strings.Join(paths, ", ")
}

// pushWithin is how long one tag may take to be pushed.
const pushWithin = 5 * time.Minute

// carryOut builds a plan's units, tags those that move, and pushes the
// tags.
func (rs *releases) carryOut(m *made, planned *release.Planned, built *build) {
	end := func(state buildv1.Release_State, failure string) {
		now := rs.graph.builds.clock()
		m.change(func(r *buildv1.Release) {
			r.State, r.Failure, r.EndTime = state, failure, timestamppb.New(now)
		})
		close(m.ended)
	}
	fail := func(format string, a ...any) {
		end(buildv1.Release_STATE_FAILED, fmt.Sprintf(format, a...))
	}
	ctx := rs.ctx
	workspace := rs.graph.builds.workspace
	planning := planned.Plan
	commit := map[string]string{}
	for _, at := range planning.GetCommits() {
		commit[at.GetRepository()] = at.GetCommit()
	}
	if built != nil {
		if !built.wait(ctx.Done()) {
			fail("the daemon ended before its units were built; nothing is tagged")
			return
		}
		if m.stopped() {
			end(buildv1.Release_STATE_CANCELLED, "")
			return
		}
		if ran := built.snapshot(); ran.GetExitCode() != exitSuccess {
			fail("the production build %s ended %s; nothing is tagged", ran.GetId(), bazelName(ran.GetExitCode()))
			return
		}
	}
	// What the build packaged is what the release ships, each file of a
	// Component by its name among that Component's: two of one name of
	// one Component could not both be published, and the release says
	// which before anything is tagged. A directory a package left ships
	// each file within it, by its path from it.
	shipped := map[string][]artifact{}
	if built != nil {
		shipped = built.shipped()
	}
	var with *publishing
	if built != nil {
		with = built.published()
	}
	publishing := with != nil && len(with.actions) > 0
	for _, unit := range planning.GetUnits() {
		if unit.GetNextVersion() == "" {
			continue
		}
		for _, member := range unit.GetMembers() {
			ref := entity.FromProto(member)
			files, err := rs.files(ctx, shipped[ref.String()])
			if err != nil {
				fail("%v; nothing is tagged", err)
				return
			}
			shipped[ref.String()] = files
			// Names are held apart whatever their case: a daemon's disk
			// may take two that differ in it for one file.
			named := map[string]artifact{}
			for _, each := range files {
				// A name a publish could not be given is said before
				// anything is tagged, and not once the tags are pushed.
				if err := publish.Named(each.file.GetName()); err != nil && publishing {
					fail("%s left what cannot be published: %v; nothing is tagged", each.file.GetLabel(), err)
					return
				}
				folded := strings.ToLower(each.file.GetName())
				if other, taken := named[folded]; taken && other.at != each.at {
					fail("%s and %s are each left as %s's artifact named %s, by %s and %s; nothing is tagged", other.at, each.at, ref.Short(), each.file.GetName(), other.file.GetLabel(), each.file.GetLabel())
					return
				}
				named[folded] = each
			}
			// A file is never where another's directory is: both could
			// not be given.
			for _, each := range files {
				name := strings.ToLower(each.file.GetName())
				for within := path.Dir(name); within != "."; within = path.Dir(within) {
					if other, taken := named[within]; taken {
						fail("%s is left as %s's artifact named %s, by %s, and %s as one within it, by %s; nothing is tagged", other.at, ref.Short(), other.file.GetName(), other.file.GetLabel(), each.at, each.file.GetLabel())
						return
					}
				}
			}
		}
	}
	// A publish given its artifacts as arguments is given them as files
	// of one directory, as a forge's release holds them: two of one base
	// name could not both be, and the release says which before anything
	// is tagged.
	if publishing {
		var one, other string
		label, clash := publishedBy(with.actions, with.entities, planned, func(unit *buildv1.ReleaseUnit, action plan.Action) bool {
			if !pluginhost.NamesArtifacts(action.Declared) {
				return false
			}
			var flat bool
			one, other, flat = publish.Flat(artifactsOf(unit, shipped))
			return flat
		})
		if clash {
			fail("%s and %s are each given as %s to %s, which is given them all; nothing is tagged", one, other, path.Base(one), label)
			return
		}
	}
	if !m.tagging() {
		end(buildv1.Release_STATE_CANCELLED, "")
		return
	}
	// What was built is what is tagged: each repository is still the
	// commit it was planned from, with nothing uncommitted. A change that
	// was made and undone while the build ran is not seen here.
	for _, at := range planning.GetCommits() {
		standing, err := workspace.Standing(ctx, at.GetRepository())
		switch {
		case err == nil && standing.Revision != at.GetCommit():
			err = fmt.Errorf("it stands at %s", standing.Revision)
		case err == nil:
			err = rs.committed(ctx, at.GetRepository(), m.opening[at.GetRepository()])
		}
		if err != nil {
			fail("%s is no longer the commit %s it was planned from: %v; nothing is tagged", at.GetRepository(), at.GetCommit(), err)
			return
		}
	}
	tagged := false
	for _, unit := range planning.GetUnits() {
		if ctx.Err() != nil {
			fail("the daemon ended before every unit was tagged")
			return
		}
		ref := entity.FromProto(unit.GetEntity())
		repository := planned.Repositories[ref]
		became := &buildv1.ReleasedUnit{Entity: unit.GetEntity()}
		if unit.GetNextVersion() != "" {
			for _, member := range unit.GetMembers() {
				for _, each := range shipped[entity.FromProto(member).String()] {
					became.Artifacts = append(became.Artifacts, each.file)
				}
			}
			sort.Slice(became.Artifacts, func(i, j int) bool {
				a, b := became.Artifacts[i], became.Artifacts[j]
				if a.GetEntity().GetNamespace() != b.GetEntity().GetNamespace() {
					return a.GetEntity().GetNamespace() < b.GetEntity().GetNamespace()
				}
				if a.GetEntity().GetName() != b.GetEntity().GetName() {
					return a.GetEntity().GetName() < b.GetEntity().GetName()
				}
				return a.GetName() < b.GetName()
			})
		}
		switch {
		case unit.GetNextVersion() != "" && unit.GetTag() == "":
			// A prerelease its unit does not tag is built, and that is
			// all a release makes of it here.
			became.Version = unit.GetNextVersion()
			m.change(func(r *buildv1.Release) { r.Units = append(r.Units, became) })
			continue
		case unit.GetNextVersion() != "":
			// Each tag records the workspace the release was planned in:
			// every repository at its commit.
			if err := workspace.Tag(ctx, repository, unit.GetTag(), commit[repository], release.RecordOf(repository, planned.Commits).Text()); err != nil {
				fail("%s could not be tagged %s: %v", ref.Name, unit.GetTag(), err)
				return
			}
			became.Version = unit.GetNextVersion()
		case len(unit.GetReasons()) > 0 && unit.GetReasons()[0].GetKind() == buildv1.ReleaseReason_KIND_RELEASED:
			became.Version, became.AlreadyReleased = unit.GetLastVersion(), true
		default:
			// A unit that holds is neither built nor tagged.
			continue
		}
		became.Tags = []*buildv1.ReleaseTag{{Repository: repository, Name: unit.GetTag(), Commit: commit[repository]}}
		m.change(func(r *buildv1.Release) { r.Units = append(r.Units, became) })
		tagged = true
	}
	// A release of nothing that was tagged has nothing to send.
	if !tagged {
		end(buildv1.Release_STATE_SUCCEEDED, "")
		return
	}
	// Each tag is sent to where its repository was brought from, the tag
	// alone, those of units found released already among them: a release
	// whose tags were not all sent is finished by making it again. A
	// workspace that may not push is refused there, and its tags stay in
	// the daemon's checkout, which the release then says.
	m.change(func(r *buildv1.Release) { r.State = buildv1.Release_STATE_PUSHING })
	for _, unit := range m.snapshot().GetUnits() {
		for _, tag := range unit.GetTags() {
			if ctx.Err() != nil {
				end(buildv1.Release_STATE_UNPUSHED, "the daemon ended before every tag was pushed; its tags are in the workspace")
				return
			}
			// A remote that takes a push and never answers would hold
			// the daemon's one release for as long as it runs.
			pushing, cancel := context.WithTimeout(ctx, pushWithin)
			err := workspace.PushTag(pushing, tag.GetRepository(), tag.GetName())
			cancel()
			if err != nil {
				end(buildv1.Release_STATE_UNPUSHED, fmt.Sprintf("%s was not pushed from %s: %v; its tags are in the workspace, and the release made again sends them", tag.GetName(), tag.GetRepository(), err))
				return
			}
		}
	}
	// What was shipped is published: by each action that publishes, for
	// each unit of its own that was tagged here. A unit found released
	// already had nothing built to publish, and a prerelease that is not
	// tagged has no tag to publish under.
	failed, stopped := rs.publish(ctx, m, planned, built, commit, shipped)
	if stopped {
		end(buildv1.Release_STATE_FAILED, "the daemon ended before everything was published; every tag is pushed, and a publish it ended may be half done")
		return
	}
	if len(failed) > 0 {
		end(buildv1.Release_STATE_FAILED, fmt.Sprintf("%s could not be published; every tag is pushed, and what was published stays: a release is published again once its tag and what was published of it are taken back", strings.Join(failed, " and ")))
		return
	}
	end(buildv1.Release_STATE_SUCCEEDED, "")
}

// publish runs what publishes each unit a release tagged, and notes on
// the unit what became of each. It returns which failed, each as the
// action and its unit; the release says why on the unit.
func (rs *releases) publish(ctx context.Context, m *made, planned *release.Planned, built *build, commit map[string]string, shipped map[string][]artifact) (failed []string, stopped bool) {
	if built == nil {
		return nil, false
	}
	with := built.published()
	if with == nil || len(with.actions) == 0 {
		return nil, false
	}
	builds := rs.graph.builds
	runner := publish.Runner{Grid: builds.answered, Tools: &tools.Shared{Executor: builds.executor, Answers: builds.answered, Platform: builds.platform, Root: exec.HeldRoot}, Kept: builds.tools, Given: builds.given}
	// Publishing is over once nothing of it still asks the grid.
	defer runner.Tools.Join()
	units := map[string]*buildv1.ReleaseUnit{}
	for _, unit := range planned.Plan.GetUnits() {
		units[entity.FromProto(unit.GetEntity()).String()] = unit
	}
	began := false
	owners := graph.Owning(with.entities)
	for at, became := range m.snapshot().GetUnits() {
		ref := entity.FromProto(became.GetEntity())
		unit := units[ref.String()]
		if became.GetAlreadyReleased() || len(became.GetTags()) == 0 || unit == nil {
			continue
		}
		repository := planned.Repositories[ref]
		of := publish.Release{
			Version:    pluginhost.Version{Version: unit.GetNextVersion(), Tag: unit.GetTag(), Commit: commit[repository], Unit: ref.String()},
			Notes:      unit.GetNotes(),
			Prerelease: unit.GetPrerelease(),
		}
		members := map[string]bool{}
		for _, member := range unit.GetMembers() {
			members[entity.FromProto(member).String()] = true
		}
		of.Artifacts = artifactsOf(unit, shipped)
		for _, action := range with.actions {
			if !publishes(action, owners, members, repository) {
				continue
			}
			// It runs in the directory of its own Component's artifacts;
			// where no entity owns it, in that of them all.
			of.Own = ""
			if owner, owned := owners.Of(action.Label.Path); owned {
				of.Own = publish.Of(owner.Ref.Namespace, owner.Ref.Name)
			}
			if !began {
				began = true
				m.change(func(r *buildv1.Release) { r.State = buildv1.Release_STATE_PUBLISHING })
			}
			// A daemon that is ending publishes nothing more, and what
			// it did not run did not fail.
			if ctx.Err() != nil {
				return failed, true
			}
			said := &buildv1.PublishResult{Label: action.Label.String()}
			// An entity's own publish is told its own version, its
			// flavour last, as its builds are; one no entity owns, the
			// unit's.
			told := of
			if owner, owned := owners.Of(action.Label.Path); owned {
				if version, member := planned.Versions[owner.Ref]; member {
					told.Version.Version = version
				}
			}
			var err error
			if told.Remote, err = builds.workspace.Remote(ctx, repository); err == nil {
				err = runner.Run(ctx, with.snapshot, action, told)
			}
			if err != nil && ctx.Err() != nil {
				said.Failure = "the daemon ended while it ran: it may be half done"
				m.change(func(r *buildv1.Release) { r.Units[at].Publishes = append(r.Units[at].Publishes, said) })
				return failed, true
			}
			if err != nil {
				said.Failure = err.Error()
				failed = append(failed, fmt.Sprintf("%s of %s", action.Label, ref.Name))
			}
			m.change(func(r *buildv1.Release) { r.Units[at].Publishes = append(r.Units[at].Publishes, said) })
		}
	}
	return failed, false
}

// files are the files a member's packages left that it ships: each file
// as it is, and each file within a directory, which the grid lists, by
// its path from it, in the order of their names. A directory that holds
// a link, or no file, ships nothing, and is said.
func (rs *releases) files(ctx context.Context, left []artifact) ([]artifact, error) {
	var files []artifact
	for _, each := range left {
		if !each.directory {
			files = append(files, each)
			continue
		}
		listed, err := rs.graph.builds.answered.List(ctx, each.held)
		if err != nil {
			return nil, fmt.Errorf("%s left %s, whose files could not be listed: %w", each.file.GetLabel(), each.at, err)
		}
		if len(listed) == 0 {
			return nil, fmt.Errorf("%s left the directory %s, which holds no file to ship", each.file.GetLabel(), each.at)
		}
		for name, held := range listed {
			files = append(files, each.within(name, held))
		}
	}
	sort.SliceStable(files, func(i, j int) bool {
		if files[i].file.GetName() != files[j].file.GetName() {
			return files[i].file.GetName() < files[j].file.GetName()
		}
		return files[i].at < files[j].at
	})
	return files, nil
}

// artifactsOf is what a publish of a unit is given: each file its
// members ship, beneath the directory of its Component's artifacts.
func artifactsOf(unit *buildv1.ReleaseUnit, shipped map[string][]artifact) []publish.Artifact {
	var all []publish.Artifact
	for _, member := range unit.GetMembers() {
		for _, each := range shipped[entity.FromProto(member).String()] {
			owner := each.file.GetEntity()
			all = append(all, publish.Artifact{Of: publish.Of(owner.GetNamespace(), owner.GetName()), Name: each.file.GetName(), Held: each.held})
		}
	}
	return all
}

// publishes is whether an action that publishes is a unit's: its
// owner's unit's, or, where no entity owns it, as at a repository's
// root, each unit's of its repository.
func publishes(action plan.Action, owners graph.Owners, members map[string]bool, repository string) bool {
	owner, owned := owners.Of(action.Label.Path)
	return owned && members[owner.Ref.String()] || !owned && action.Repository == repository
}

// publishedBy is the first action that would publish a unit a plan
// tags, by its label, of those which says, or of any where which is nil:
// a unit found released already, or a prerelease that is not tagged, is
// published by nothing.
func publishedBy(actions []plan.Action, entities []record.Located, planned *release.Planned, which func(*buildv1.ReleaseUnit, plan.Action) bool) (string, bool) {
	owners := graph.Owning(entities)
	for _, unit := range planned.Plan.GetUnits() {
		if unit.GetNextVersion() == "" || unit.GetTag() == "" {
			continue
		}
		members := map[string]bool{}
		for _, member := range unit.GetMembers() {
			members[entity.FromProto(member).String()] = true
		}
		repository := planned.Repositories[entity.FromProto(unit.GetEntity())]
		for _, action := range actions {
			if action.IsPublish() && publishes(action, owners, members, repository) && (which == nil || which(unit, action)) {
				return action.Label.String(), true
			}
		}
	}
	return "", false
}

// busy says whether a release has not ended.
func (rs *releases) busy() bool {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	return anyGoing(rs.made)
}
