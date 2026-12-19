package build_test

import (
	"testing"

	. "github.com/onsi/gomega"
)

// Frontseat builds the release graph: its units, what each depends on,
// each one's last release and the commits since. It does not decide how a
// version moves, or what a branch releases: plugins do, and a repository
// can list a plugin of its own that does either its own way.
//
// A branching strategy says what a branch releases of a unit: whether it
// releases at all, stable or prerelease, and held to which line. One
// comes with frontseat, Release Flow, the default: a release branch,
// release/1.26, releases, held to the line its name gives, and every
// other branch releases a prerelease of the version it is heading for:
// the default branch of the next minor at least. Trunk, which a unit
// names, differs in the default branch alone, which releases, stable
// and held to no line. A repository's own plugin may serve another. A prerelease is spelled by frontseat, as the
// unit's settings say, from the branch and from when the commit it is
// planned at was made.
//
// A versioning strategy says what a unit's next version is and why, told
// its commits. Conventional commits are the default.
//
// A unit names its strategies in spec.frontseat.release, as
// "<plugin>:<name>", inherited like every release setting. Frontseat
// checks what a strategy answers: a version on the branch's line, and
// new. A release comes after the highest release, wherever its tag is,
// of what it is held to: its line's, or with no line the unit's. The
// plan says which strategy answered for each unit.

// Release strategies / A unit that says nothing of how it branches branches by Release Flow.
func TestAUnitThatSaysNothingOfHowItBranchesBranchesByReleaseFlow(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.releasable().releaseWorkspace()

	spec.Expect(workspace.releaseSetting("greet", "branching")).To(Equal(Setting{"release:release-flow", "the default"}))
}

// Release strategies / Release Flow / The default branch releases a prerelease of the next minor.
func TestTheDefaultBranchReleasesAPrereleaseOfTheNextMinor(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.releasable().releaseWorkspace().tagged("services", "greet/v1.26.0")
	workspace.changesGreet("fix: trim the greeting")

	greet := workspace.unitOf("greet")

	spec.Expect(greet.next()).To(MatchRegexp(`^1\.27\.0-main-\d{14}$`))
	spec.Expect(greet.last()).To(Equal("1.26.0"))
	spec.Expect(greet.channel()).To(Equal("main"))
}

// Release strategies / Release Flow / Another branch releases a prerelease of what its commits call for.
func TestAnotherBranchReleasesAPrereleaseOfWhatItsCommitsCallFor(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.releasable().releaseWorkspace().tagged("services", "greet/v1.26.0")
	workspace.onBranch("services", "fix/trim").
		changesGreet("fix: trim the greeting")

	greet := workspace.unitOf("greet")

	spec.Expect(greet.next()).To(MatchRegexp(`^1\.26\.1-fix-trim-\d{14}$`))
	spec.Expect(greet.channel()).To(Equal("fix-trim"))
}

// Release strategies / Release Flow / A release branch releases, held to the line its name gives.
func TestAReleaseBranchReleasesHeldToTheLineItsNameGives(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.onRelease("1.26").tagged("services", "greet/v1.26.0").
		changesGreet("fix: trim the greeting")

	spec.Expect(workspace.unitOf("greet").next()).To(Equal("1.26.1"))
}

// Release strategies / Release Flow / A branch cut for a line not yet released releases the line's first version.
func TestABranchCutForALineNotYetReleasedReleasesTheLineSFirstVersion(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.releasable().releaseWorkspace().tagged("services", "greet/v1.26.3")
	workspace.onBranch("services", "release/1.27").
		changesGreet("fix: trim the greeting")

	spec.Expect(workspace.unitOf("greet").next()).To(Equal("1.27.0"))
}

// Release strategies / Release Flow / A unit never released is released, on a release branch, at the line's first version.
func TestAUnitNeverReleasedIsReleasedOnAReleaseBranchAtTheLineSFirstVersion(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.onRelease("0.77").
		changesGreet("fix: trim the greeting")

	greet := workspace.unitOf("greet")

	spec.Expect(greet.next()).To(Equal("0.77.0"))
	spec.Expect(greet.why()).To(ContainElement("first release"))
}

// Release strategies / Release Flow / An initial version that is not on a release branch's line is refused, naming both.
func TestAnInitialVersionThatIsNotOnAReleaseBranchSLineIsRefusedNamingBoth(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	sound := spec.releasable().releases("greet", "initial: 0.77.0").releaseWorkspace()
	sound.onBranch("services", "release/0.77")
	workspace := spec.releasable().releases("greet", "initial: 0.1.0").releaseWorkspace()
	workspace.onBranch("services", "release/0.77")

	allowed := sound.unitOf("greet")
	_, refusal := workspace.planning(spec.releaseOf("greet"))

	spec.Expect(allowed.next()).To(Equal("0.77.0"))
	spec.Expect(refusal).To(BeRefusedSaying("greet: spec.frontseat.release.initial: 0.1.0 is not on the line 0.77 of release/0.77"))
}

// Release strategies / Release Flow / A line cut after another comes after it, though that one's tags are on its own branch.
func TestALineCutAfterAnotherComesAfterItThoughThatOneSTagsAreOnItsOwnBranch(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.onRelease("1.26").
		changesGreet("fix: steady the greeting").tagged("services", "greet/v1.26.0").
		changesGreet("fix: steady it again").tagged("services", "greet/v1.26.1")
	workspace.switchTo("services", "main").
		changesGreet("feat: greet by name").
		onBranch("services", "release/1.27")

	spec.expectMoved(workspace.unitOf("greet"), "1.26.1", "1.27.0", "own change: feat: greet by name")
}

// Release strategies / Release Flow / An earlier line is still released on its own branch, after a later line is.
func TestAnEarlierLineIsStillReleasedOnItsOwnBranchAfterALaterLineIs(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.onRelease("1.26").
		changesGreet("fix: steady the greeting").tagged("services", "greet/v1.26.0")
	workspace.switchTo("services", "main").
		changesGreet("feat: greet by name").
		onBranch("services", "release/1.27").tagged("services", "greet/v1.27.0")
	workspace.switchTo("services", "release/1.26").
		changesGreet("fix: trim the greeting")

	greet := workspace.unitOf("greet")

	spec.Expect(greet.last()).To(Equal("1.26.0"))
	spec.Expect(greet.next()).To(Equal("1.26.1"))
}

// Release strategies / Release Flow / What leaves a release branch's line is refused.
func TestWhatLeavesAReleaseBranchSLineIsRefused(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.onRelease("1.26").tagged("services", "greet/v1.26.0").
		changesGreet("feat: greet by name")

	_, refusal := workspace.planning(spec.releaseOf("greet"))

	spec.Expect(refusal).To(BeRefusedSaying("greet 1.27.0 leaves the line 1.26 of release/1.26"))
}

// Release strategies / Release Flow / A line whose only release is tagged off its branch continues above it.
func TestALineWhoseOnlyReleaseIsTaggedOffItsBranchContinuesAboveIt(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	astray := spec.releasable().releaseWorkspace().onBranch("services", "hotfix").
		changesGreet("fix: steady the greeting").tagged("services", "greet/v1.26.0").
		switchTo("services", "main").onBranch("services", "release/1.26").
		changesGreet("fix: trim the greeting")

	spec.expectMoved(astray.unitOf("greet"), "1.26.0", "1.26.1", "own change: fix: trim the greeting")
}

// expectMoved holds that a unit is planned from a release to a version,
// moved by the reasons given, each as Unit.why says it.
func (spec *scenario) expectMoved(unit *Unit, last, next string, why ...string) {
	spec.Helper()
	spec.Expect(unit.last()).To(Equal(last))
	spec.Expect(unit.next()).To(Equal(next))
	spec.Expect(unit.why()).To(Equal(why))
}

// Release strategies / Trunk / The default branch releases, and its release is built at its version, tagged and pushed.
func TestUnderTrunkTheDefaultBranchReleasesBuiltAtItsVersionTaggedAndPushed(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	source := spec.versionedProgram("branching: release:trunk")
	workspace := source.releaseWorkspaceOf("services")
	plan := workspace.plan(spec.releaseOf("hello"))
	shipped := plan.release()

	// The control: a unit that says nothing releases a prerelease from
	// the default branch, with no tag.
	control := spec.versionedProgram("").releaseWorkspaceOf("services").unitOf("hello")

	spec.Expect(plan.unit("hello").next()).To(Equal("0.1.0"))
	spec.Expect(plan.unit("hello").tag()).To(Equal("hello/v0.1.0"))
	spec.Expect(plan.unit("hello").channel()).To(Equal("latest"))
	spec.Expect(shipped.state()).To(Equal("succeeded"), shipped.release.GetFailure())
	spec.Expect(shipped.built().printed("//services/hello:custom.says")).To(ContainSubstring("version=0.1.0;"))
	spec.Expect(spec.git(spec.TB.TempDir(), "ls-remote", "--tags", source.Repository("services"))).To(ContainSubstring("refs/tags/hello/v0.1.0"))
	spec.Expect(control.next()).To(MatchRegexp(`^0\.1\.0-main-\d{14}$`))
	spec.Expect(control.tag()).To(BeEmpty())
}

// Release strategies / Trunk / The default branch comes after a release tagged on a release branch, by its own commits.
func TestUnderTrunkTheDefaultBranchComesAfterAReleaseTaggedOnAReleaseBranch(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.releasable().releases("greet", "branching: release:trunk").releaseWorkspace()
	workspace.onBranch("services", "release/1.26").
		changesGreet("fix: steady the greeting").tagged("services", "greet/v1.26.0").
		changesGreet("fix: steady it again").tagged("services", "greet/v1.26.1")
	workspace.switchTo("services", "main").
		changesGreet("feat: greet by name")
	// The control: the same release tagged in main's history.
	control := spec.releasable().releases("greet", "branching: release:trunk").releaseWorkspace().
		tagged("services", "greet/v1.26.1").
		changesGreet("feat: greet by name")

	greet := workspace.unitOf("greet")

	spec.expectMoved(greet, "1.26.1", "1.27.0", "own change: feat: greet by name")
	spec.Expect(greet.tag()).To(Equal("greet/v1.27.0"))
	spec.Expect(greet.channel()).To(Equal("latest"))
	spec.Expect(control.unitOf("greet").next()).To(Equal("1.27.0"))
}

// Release strategies / Trunk / A maintenance line and the default branch release one line in turn.
func TestUnderTrunkAMaintenanceLineAndTheDefaultBranchReleaseOneLineInTurn(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.releasable().releases("greet", "branching: release:trunk").releaseWorkspace().
		tagged("services", "greet/v1.26.2")
	workspace.onBranch("services", "release/1.26").
		changesGreet("fix: on the line")
	workspace.switchTo("services", "main").
		changesGreet("fix: on main")

	main := workspace.unitOf("greet")
	workspace.tagged("services", "greet/v1.26.3").switchTo("services", "release/1.26")
	line := workspace.unitOf("greet")

	spec.expectMoved(main, "1.26.2", "1.26.3", "own change: fix: on main")
	spec.expectMoved(line, "1.26.3", "1.26.4", "own change: fix: on the line")
}
