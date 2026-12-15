package build_test

import (
	. "github.com/onsi/gomega"
	"testing"
)

// A build runs every action of the workspace but its tests: for a Go
// module that is linting, compiling and linking its tests' program; a
// test runs the tests and what they need. The actions run on the grid, never on
// the machine you asked from, and the grid keeps what each one answered.
//
// A build belongs to the daemon, not to whoever asked for it. It starts
// at once, carries on if you go away, and can be followed, picked up
// again or cancelled by anyone who knows its name.
//
// The specs use the company's source, and of it the repository lab, whose
// entities misbehave on purpose: broken, whose code the linter refuses
// and nothing else does; failing, which has a test that fails; slow,
// whose test takes two minutes. The entity unpinned is in a repository
// that pins no tools.
// Builds / A build of healthy source succeeds.
func TestABuildOfHealthySourceSucceeds(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	spec.workspaceOf("gateway").build().succeeded()
}

// Builds / Every action of every module is run.
func TestEveryActionOfEveryModuleIsRun(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	build := spec.workspaceOf("gateway").build()

	// The lint, the format and the compile of each of its two modules,
	// and for each what lists what it is built with and what compiles
	// that, as its compile has it and as its lint does; and for
	// gateway, what compiles what it is built with of greet, in the
	// workspace, both ways; and the standard library compiled as each
	// has it, once for each of the two repositories. greet, whose graph
	// the grid evaluates, is linted one package at a time (lint/.), and
	// what it is built with and its repository's standard library are
	// compiled for the platform vet is for besides.
	spec.Expect(build.passed()).To(Equal(20))
}

// Builds / A second build is answered from what the grid kept.
func TestASecondBuildIsAnsweredFromWhatTheGridKept(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.workspaceOf("gateway")
	workspace.build()

	second := workspace.build()

	spec.Expect(second.ranOnAWorker()).To(BeZero())
}

// Builds / What the grid kept still counts as passed.
func TestWhatTheGridKeptStillCountsAsPassed(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.workspaceOf("gateway")
	workspace.build()

	second := workspace.build()

	// Every action of the first, gateway's compiles of what it is
	// built with of greet and each repository's standard library among
	// them.
	spec.Expect(second.passed()).To(Equal(20))
}

// Builds / Source that does not pass the linter fails the build.
func TestSourceThatDoesNotPassTheLinterFailsTheBuild(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	build := spec.workspaceOf("broken").build()

	spec.Expect(build.outcome()).To(Equal("BUILD_FAILURE"))
}

// Builds / The action that failed is named.
func TestTheActionThatFailedIsNamed(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	build := spec.workspaceOf("broken").build()

	// broken is linted one package at a time: its one package's lint.
	spec.Expect(build.failed()).To(Equal([]string{"//lab/broken:go.lint/."}), build.says())
}

// Builds / One failure does not stop the other actions.
func TestOneFailureDoesNotStopTheOtherActions(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	build := spec.workspaceOf("broken").build()

	// Its format and its compile, what lists what it is built with and
	// what compiles that, for its compile, as it is debugged and for the
	// platform vet is for, what vet learns of what it imports, and the
	// standard library compiled as each has it; and not the lint of its
	// one package, which failed.
	spec.Expect(build.passed()).To(Equal(10), "%v", build.actions())
}

// Builds / A test that fails ends the build as tests failed.
func TestATestThatFailsEndsTheBuildAsTestsFailed(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	build := spec.workspaceOf("failing").build(testsOnly())

	spec.Expect(build.outcome()).To(Equal("TESTS_FAILED"))
}

// Builds / A build carries on without whoever asked for it.
func TestABuildCarriesOnWithoutWhoeverAskedForIt(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	build := spec.workspaceOf("slow").start(testsOnly())

	spec.Expect(build.state()).To(Equal("running"))
}

// Builds / A build can be cancelled.
func TestABuildCanBeCancelled(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	build := spec.workspaceOf("slow").start(testsOnly())

	build.cancel()

	spec.Expect(build.outcome()).To(Equal("INTERRUPTED"))
}

// Builds / A build tells its story in events, numbered from one without a gap.
func TestABuildTellsItsStoryInEventsNumberedFromOneWithoutAGap(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	build := spec.workspaceOf("gateway").build()

	numbers := build.eventNumbers()

	spec.Expect(numbers).NotTo(BeEmpty())
	spec.Expect(numbers).To(Equal(counting(len(numbers))))
}

// Builds / A plan larger than a message is told in parts, each saying how many actions the whole has.
func TestAPlanLargerThanAMessageIsToldInParts(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	// Six components, each of fifty-five actions with names of two
	// hundred and forty characters, each read by every one of fifty-eight
	// others: 19,140 needs of 269 bytes encoded, some five megabytes of
	// what those wait for, more than a client reads of one message, and
	// each catalog file some 800 kilobytes.
	build := spec.wideChain(6, 55, 58).succeeded()

	parts := build.planParts()
	spec.Expect(len(parts)).To(BeNumerically(">", 1))
	// Beside the parts' actions, chain's own and what the Go plugin
	// builds of it.
	total := len(gathered(parts))
	spec.Expect(total).To(BeNumerically(">", 6*(55+58)))
	spec.Expect(parts[0].GetRoots()).NotTo(BeEmpty())
	for _, part := range parts {
		spec.Expect(part.GetTotal()).To(BeEquivalentTo(total))
	}
	spec.Expect(build.actions()).To(HaveLen(total))
	// The control: a plan of a few actions is told in one part.
	small := spec.workspaceOf("chain").build().planParts()
	spec.Expect(small).To(HaveLen(1))
	spec.Expect(small[0].GetTotal()).To(BeEquivalentTo(len(gathered(small))))
}

// Builds / The last event is the end of the build.
func TestTheLastEventIsTheEndOfTheBuild(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	build := spec.workspaceOf("gateway").build()

	spec.Expect(build.lastEventIsItsEnd()).To(BeTrue())
}

// Builds / Whoever lost the connection picks up where they were.
func TestWhoeverLostTheConnectionPicksUpWhereTheyWere(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	build := spec.workspaceOf("gateway").build()

	spec.Expect(build.followedAgainAfter(3)).To(Equal(4))
}

// Builds / A build nobody started is not found.
func TestABuildNobodyStartedIsNotFound(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	spec.Expect(spec.emptyWorkspace().askingAfter("build_nobody")).To(BeRefusedSaying("no build has the id"))
}

// Builds / A repository that does not pin its tools cannot be built.
func TestARepositoryThatDoesNotPinItsToolsCannotBeBuilt(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	build := spec.workspaceOf("unpinned").build()

	spec.Expect(build.outcome()).To(Equal("BUILD_FAILURE"))
}
