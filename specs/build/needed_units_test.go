package build_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	. "github.com/onsi/gomega"
)

// A release of a unit must not ship what was built against a state of
// what it requires that was never released. What a unit requires is what
// the production actions of its members' projects need: kiosk's programs
// call greet. So a plan holds every unit a unit that moves needs. Such a
// unit moves too where it has no release, or is not as its last release
// was built: where what that release was built from, in the workspace
// its tag records, is not what it would be built from now. Otherwise it
// holds, and is built as that release.
//
// Every tag a release writes records the workspace it was planned in, in
// its message: every repository at its commit.

// Releases / What is released / A unit that moves releases what it needs that was never released.
func TestAUnitThatMovesReleasesWhatItNeedsThatWasNeverReleased(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.onRelease("1.0")

	plan := workspace.plan(spec.releaseOf("banner"))

	spec.Expect(plan.units()).To(Equal([]string{"greet", "kiosk"}))
	spec.Expect(plan.unit("greet").next()).To(Equal("1.0.0"))
	spec.Expect(len(plan.unit("greet").why())).To(BeNumerically(">=", 2))
	spec.Expect(plan.unit("greet").why()[:2]).To(Equal([]string{"first release", "needed: by kiosk"}))
	spec.Expect(plan.unit("kiosk").dependsOn()).To(Equal([]string{"greet"}))
	// The control: what needs nothing of another unit is released alone.
	spec.Expect(workspace.plan(spec.releaseOf("greet")).units()).To(Equal([]string{"greet"}))
}

// Releases / What is released / What a unit that moves needs holds where it is as it was released, and moves where it is not.
func TestWhatAUnitThatMovesNeedsHoldsAsItWasReleasedAndMovesWhereItIsNot(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.onRelease("1.0")
	first := workspace.release(spec.releaseOf("banner"))
	spec.Expect(first.tagsOf("greet")).To(Equal([]string{"services:greet/v1.0.0"}))
	// A file of greet's no action that ships reads changes, and kiosk's
	// own source: greet is what it was released as, for what kiosk is
	// built with is not that file.
	workspace.write("services/greet/README.md", "greet says hello")
	workspace.commitsAll("services", "docs: say what greet does")
	workspace.commits("fix: scroll the ticker", "services/ticker/ticker.go")

	held := workspace.plan(spec.releaseOf("banner"))

	spec.Expect(held.units()).To(Equal([]string{"greet", "kiosk"}))
	spec.Expect(held.unit("kiosk").next()).To(Equal("1.0.1"))
	spec.Expect(held.unit("greet").next()).To(BeEmpty(), "greet says %v", held.unit("greet").why())
	spec.Expect(held.unit("greet").why()).To(Equal([]string{"unchanged"}))

	// The control: greet's source changes, by a commit that calls for no
	// release of its own. What kiosk would be built with is not what
	// greet was released as, so greet moves with it.
	workspace.commits("chore: tidy the greeting", "services/greet/greet.go")

	moved := workspace.plan(spec.releaseOf("banner"))

	spec.Expect(moved.unit("greet").next()).To(Equal("1.0.1"))
	spec.Expect(moved.unit("greet").why()).To(HaveExactElements("needed: by kiosk", HavePrefix("not as released: what greet is built from")))
}

// Releases / What is released / A unit whose tag records no workspace moves once where what moves needs it.
func TestAUnitWhoseTagRecordsNoWorkspaceMovesOnceWhereWhatMovesNeedsIt(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	// Tagged as a person tags, or a release before records were written.
	workspace := spec.onRelease("1.0").tagged("services", "kiosk/v1.0.0").tagged("services", "greet/v1.0.0")
	workspace.commits("fix: scroll the ticker", "services/ticker/ticker.go")

	plan := workspace.plan(spec.releaseOf("banner"))

	spec.Expect(plan.unit("greet").next()).To(Equal("1.0.1"))
	spec.Expect(plan.unit("greet").why()).To(Equal([]string{"needed: by kiosk", "not as released: its tag greet/v1.0.0 records no workspace it was released in"}))
	// Once: released, its tag records its workspace, and the next
	// release of kiosk holds it.
	plan.release()
	workspace.commits("fix: scroll the ticker again", "services/ticker/ticker.go")
	spec.Expect(workspace.plan(spec.releaseOf("banner")).unit("greet").why()).To(Equal([]string{"unchanged"}))

	// The control: the same commit tagged with its record holds.
	recorded := spec.onRelease("1.0").released("services", "kiosk/v1.0.0").released("services", "greet/v1.0.0")
	recorded.commits("fix: scroll the ticker", "services/ticker/ticker.go")

	spec.Expect(recorded.plan(spec.releaseOf("banner")).unit("greet").why()).To(Equal([]string{"unchanged"}))
}

// Releases / Releasing a plan / Every tag a release writes records the workspace it was planned in.
func TestEveryTagAReleaseWritesRecordsTheWorkspaceItWasPlannedIn(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.onRelease("1.0")
	services, platform := filepath.Join(workspace.directory, "services"), filepath.Join(workspace.directory, "platform")
	head, other := spec.git(services, "rev-parse", "HEAD"), spec.git(platform, "rev-parse", "HEAD")

	shipped := workspace.release(spec.releaseOf("banner"))

	spec.Expect(shipped.state()).NotTo(Equal("failed"), shipped.release.GetFailure())
	committed := spec.git(services, "show", "--no-patch", "--format=%ct", head)
	for _, tag := range []string{"greet/v1.0.0", "kiosk/v1.0.0"} {
		spec.Expect(spec.git(services, "cat-file", "-t", tag)).To(Equal("tag"), "%s has no message", tag)
		spec.Expect(spec.git(services, "cat-file", "tag", tag)).To(Equal(strings.Join([]string{
			"object " + head, "type commit", "tag " + tag, "tagger frontseat <> " + committed + " +0000", "",
			"frontseat release record 1", "", "this " + head + " services", "repository " + other + " platform",
		}, "\n")))
	}
	// Made again, the release is the one it was: its tags are there as
	// it writes them, and its plan is the plan that was made.
	again := workspace.plan(spec.releaseOf("banner"))
	spec.Expect(again.unit("greet").why()).To(Equal([]string{"released"}))
	spec.Expect(again.unit("kiosk").why()).To(Equal([]string{"released"}))
}

// Releases / Releasing a plan / A release made again of what needs another is the release it was.
func TestAReleaseMadeAgainOfWhatNeedsAnotherIsTheReleaseItWas(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.onRelease("1.0")
	planned := workspace.plan(spec.releaseOf("banner"))
	planned.release()

	again := workspace.plan(spec.releaseOf("banner"))

	spec.Expect(planned.units()).To(Equal([]string{"greet", "kiosk"}))
	spec.Expect(again.etag()).To(Equal(planned.etag()))
	spec.Expect(again.unit("greet").why()).To(Equal([]string{"released"}))
	// The control: a tag at the commit the plan would not write is
	// another plan.
	workspace.tagged("services", "kiosk/v1.0.0-rc.1")
	spec.Expect(workspace.plan(spec.releaseOf("banner")).etag()).NotTo(Equal(planned.etag()))
}

// acrossRepositories is the source made to release where log, in
// platform, requires gateway, in platform too, which requires greet and
// shared, in services: shared a module no entity owns. gateway is
// released alone, and both repositories stand on a release branch.
func (spec *scenario) acrossRepositories() *Workspace {
	spec.Helper()
	source := spec.releasable()
	source.required["log"] = []string{"gateway"}
	source.releases("log").releases("gateway", "grouping: independent")
	source.says("services", "shared/go.mod", "module example.com/shared\n\ngo 1.27\n")
	source.says("services", "shared/shared.go", "package shared\n")
	source.says("platform", "gateway/go.mod", "module example.com/gateway\n\ngo 1.27\n\nrequire (\n\texample.com/greet v0.0.0\n\texample.com/shared v0.0.0\n)\n")
	return source.releaseWorkspace().onBranch("services", "release/1.0").onBranch("platform", "release/1.0")
}

// Releases / What is released / What needs another repository is held as its record says that repository was, and moves where it moved on.
func TestWhatNeedsAnotherRepositoryIsHeldAsItsRecordSaysAndMovesWhereThatMovedOn(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.acrossRepositories()
	first := workspace.release(spec.releaseOf("log"))
	spec.Expect(first.state()).NotTo(Equal("failed"), first.release.GetFailure())
	spec.Expect(first.tagsOf("gateway")).To(Equal([]string{"platform:gateway/v1.0.0"}))
	spec.Expect(first.tagsOf("greet")).To(Equal([]string{"services:greet/v1.0.0"}))
	workspace.commits("fix: log more", "platform/log/log.go")

	held := workspace.plan(spec.releaseOf("log"))

	spec.Expect(held.unit("log").next()).To(Equal("1.0.1"))
	spec.Expect(held.unit("gateway").why()).To(Equal([]string{"unchanged"}))
	// services stands where greet was released.
	spec.Expect(held.unit("greet").why()).To(Equal([]string{"released"}))

	// The control: services moved on in what gateway is built from, in
	// a module no unit owns, which only what gateway's release recorded
	// of services tells.
	workspace.commits("chore: tidy what is shared", "services/shared/shared.go")

	moved := workspace.plan(spec.releaseOf("log"))

	spec.Expect(moved.unit("greet").why()).To(Equal([]string{"unchanged"}))
	spec.Expect(moved.unit("gateway").next()).To(Equal("1.0.1"))
	spec.Expect(moved.unit("gateway").why()).To(Equal([]string{"needed: by log", "not as released: what gateway is built from at platform/gateway is not what its release gateway/v1.0.0 was built from"}))

	// And where greet moved on, gateway moves with it, on greet.
	workspace.commits("chore: tidy the greeting", "services/greet/greet.go")
	spec.Expect(workspace.plan(spec.releaseOf("log")).unit("gateway").why()).To(HaveExactElements("needed: by log", "not as released: on greet"))
}

// Releases / What is released / A unit whose record names a repository the workspace does not hold moves once where it is needed.
func TestAUnitWhoseRecordNamesARepositoryTheWorkspaceDoesNotHoldMovesOnce(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	source := spec.releasable()
	both := source.releaseWorkspace().onBranch("services", "release/1.0")
	first := both.release(spec.releaseOf("banner"))
	spec.Expect(first.state()).To(Equal("succeeded"), first.release.GetFailure())
	// greet's tag records services and platform; this workspace holds
	// services alone.
	alone := source.releaseWorkspaceOf("services").onBranch("services", "release/1.0")
	alone.commits("fix: scroll the ticker", "services/ticker/ticker.go")

	plan := alone.plan(spec.releaseOf("banner"))

	spec.Expect(plan.unit("greet").next()).To(Equal("1.0.1"))
	spec.Expect(plan.unit("greet").why()).To(Equal([]string{"needed: by kiosk", "not as released: its release greet/v1.0.0 was made in a workspace that held platform, which this one does not"}))
	// Once: released here, its tag records this workspace.
	plan.release()
	alone.commits("fix: scroll the ticker again", "services/ticker/ticker.go")
	spec.Expect(alone.plan(spec.releaseOf("banner")).unit("greet").why()).To(Equal([]string{"unchanged"}))

	// The control: the workspace that holds platform holds greet.
	both.commits("fix: scroll the ticker", "services/ticker/ticker.go")
	spec.Expect(both.plan(spec.releaseOf("banner")).unit("greet").why()).To(Equal([]string{"unchanged"}))
}

// Releases / What is released / A recorded commit the workspace lacks is fetched alone from where its repository was brought from.
func TestARecordedCommitTheWorkspaceLacksIsFetchedAloneFromWhereItWasBrought(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	source := spec.releasable()
	platform := filepath.Join(source.Dir, "platform")
	recorded := source.releaseWorkspace().onBranch("services", "release/1.0")
	// platform moves on where the release is made, to a commit its
	// remote keeps on no branch, which no clone brings.
	recorded.commits("chore: note the log", "platform/log/log.go")
	spec.git(filepath.Join(recorded.directory, "platform"), "push", "--quiet", "origin", "HEAD:refs/kept/recorded")
	kept := spec.git(filepath.Join(recorded.directory, "platform"), "rev-parse", "HEAD")
	spec.Expect(recorded.release(spec.releaseOf("banner")).state()).To(Equal("succeeded"))

	lacking := source.releaseWorkspace().onBranch("services", "release/1.0")
	lacking.commits("fix: scroll the ticker", "services/ticker/ticker.go")
	// Asked with nothing fetched that a partial clone lacks, as the
	// daemon asks it.
	holds := func(w *Workspace) bool {
		asked := exec.Command("git", "-C", filepath.Join(w.directory, "platform"), "cat-file", "-e", kept+"^{commit}")
		asked.Env = append(os.Environ(), "GIT_NO_LAZY_FETCH=1")
		return asked.Run() == nil
	}
	spec.Expect(holds(lacking)).To(BeFalse(), "the workspace holds the recorded commit already, so this proves nothing")
	refs := func() string {
		return spec.git(filepath.Join(lacking.directory, "platform"), "for-each-ref", "--format=%(refname) %(objectname)")
	}
	before := refs()

	spec.Expect(lacking.plan(spec.releaseOf("banner")).unit("greet").why()).To(Equal([]string{"unchanged"}))
	spec.Expect(holds(lacking)).To(BeTrue(), "the recorded commit was not fetched")
	spec.Expect(refs()).To(Equal(before), "more than the commit was fetched")

	// The control: where the remote has it no more, greet moves.
	spec.git(platform, "update-ref", "-d", "refs/kept/recorded")
	spec.git(platform, "reflog", "expire", "--expire=now", "--all")
	spec.git(platform, "gc", "--quiet", "--prune=now")
	gone := source.releaseWorkspace().onBranch("services", "release/1.0")
	gone.commits("fix: scroll the ticker", "services/ticker/ticker.go")
	spec.Expect(gone.plan(spec.releaseOf("banner")).unit("greet").why()).To(Equal([]string{"needed: by kiosk", "not as released: its release greet/v1.0.0 recorded platform at a commit neither it nor where it was brought from has"}))

	// And where the remote cannot be reached, the plan fails, and
	// nothing is released for a failure to look.
	unreached := source.releaseWorkspace().onBranch("services", "release/1.0")
	unreached.commits("fix: scroll the ticker", "services/ticker/ticker.go")
	away := platform + ".away"
	spec.Expect(os.Rename(platform, away)).To(Succeed())
	defer func() { spec.Expect(os.Rename(away, platform)).To(Succeed()) }()
	_, refusal := unreached.planning(spec.releaseOf("banner"))
	spec.Expect(refusal).To(HaveOccurred())
	spec.Expect(refusal.Error()).To(ContainSubstring("the workspace greet/v1.0.0 recorded could not be brought"))
}
