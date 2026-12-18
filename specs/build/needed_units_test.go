package build_test

import (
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
