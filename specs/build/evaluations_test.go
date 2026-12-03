package build_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	. "github.com/onsi/gomega"

	"github.com/frontseat-dev/frontseat/testsupport/testmodule"
)

// A project whose own tool says what it is made of is planned from what
// that tool said, run on the grid: the plugin's evaluation writes the
// project's file to the file it leaves, and its Plan, given what was
// left, declares the compile of the file it names (sdk/plugin/examples/evaluating.rs). The
// evaluation is no step of the build. The project's file changed to name
// another file, the build compiles that one: the control that what the
// compile reads is what the evaluation said, and nothing Analyze said.
func TestAProjectIsBuiltAsItsOwnToolSaysItIsMadeOnTheGrid(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	module, err := testmodule.SDKExample("evaluating")
	spec.Expect(err).NotTo(HaveOccurred())
	workspace := spec.goWorkspace(module)
	workspace.write("frontseat.yaml", "plugins: {evaluating: {}}\n")
	workspace.write("app/evaluating.txt", "build first.txt\n")
	workspace.write("app/first.txt", "what the first file holds\n")
	workspace.write("app/second.txt", "what the second file holds\n")

	build := workspace.build(of("app/")).succeeded()
	spec.Expect(build.outcomeOf("//app:evaluating.compile")).To(Equal("passed"), build.diagnostics())
	spec.Expect(build.printed("//app:evaluating.compile")).To(ContainSubstring("what the first file holds"))
	for _, action := range build.actions() {
		spec.Expect(strings.HasSuffix(action, ".evaluate")).To(BeFalse(), "the evaluation %s is a step of the build", action)
	}

	workspace.write("app/evaluating.txt", "build second.txt\n")
	again := workspace.build(of("app/")).succeeded()
	spec.Expect(again.printed("//app:evaluating.compile")).To(ContainSubstring("what the second file holds"), again.diagnostics())
}

// What a project's evaluation prints is the result its Plan reads where
// its plugin says so (ResultSource.stdout): the Plan is given what was
// printed, byte for byte, and plans the compile that says its digest.
// The control is the same evaluation writing the same answer to a file,
// which plans the same compile from a result of the same digest.
func TestAnEvaluationsStandardOutputIsWhatItsPlanReads(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := evaluatingWorkspace(spec)
	word := nonce(spec)
	workspace.write("app/evaluating.txt", "digest\n# "+word+"\n")
	written := workspace.build(of("app/")).succeeded()
	digest := written.printed("//app:evaluating.compile")
	spec.Expect(digest).To(HaveLen(64), written.diagnostics())

	workspace.write("app/evaluating.txt", "digest\nstdout\n# "+word+"\n")
	printed := workspace.build(of("app/")).succeeded()
	spec.Expect(printed.printed("//app:evaluating.compile")).To(Equal(digest), printed.diagnostics())
}

// An action that reaches no network is kept by what it is seen to read,
// whatever its plugin says: a compile given two files that reads one is
// not run again when the other changes, and is when the one it reads
// does, the control.
func TestAnActionGivenAFileItNeverReadsIsNotRunAgainWhenItChanges(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := evaluatingWorkspace(spec)
	workspace.write("app/evaluating.txt", "read a.txt b.txt\n")
	workspace.write("app/a.txt", "a "+nonce(spec)+"\n")
	workspace.write("app/b.txt", "b\n")
	const compile = "//app:evaluating.compile"
	first := workspace.build(of("app/")).succeeded()
	spec.Expect(first.cameFrom(compile)).To(Equal("executed"), first.diagnostics())

	workspace.write("app/b.txt", "b, changed "+nonce(spec)+"\n")
	unread := workspace.build(of("app/")).succeeded()
	spec.Expect(unread.cameFrom(compile)).To(Equal("grid_cache"), unread.diagnostics())

	workspace.write("app/a.txt", "a, changed "+nonce(spec)+"\n")
	read := workspace.build(of("app/")).succeeded()
	spec.Expect(read.cameFrom(compile)).To(Equal("executed"), read.diagnostics())
}

// evaluatingWorkspace is a checkout the SDK's evaluating example plans,
// with a daemon that loads it.
func evaluatingWorkspace(spec *scenario) *Workspace {
	spec.Helper()
	module, err := testmodule.SDKExample("evaluating")
	spec.Expect(err).NotTo(HaveOccurred())
	workspace := spec.goWorkspace(module)
	workspace.write("frontseat.yaml", "plugins: {evaluating: {}}\n")
	return workspace
}

// nonce is a word no build before this one was given: what holds it is
// made anew, and no grid kept anything of it.
func nonce(spec *scenario) string {
	return fmt.Sprintf("%s-%d", strings.ReplaceAll(spec.Name(), "/", "-"), time.Now().UnixNano())
}

// A project's evaluation runs on a worker of the grid, at the one root
// every action held to it runs at: what it left, which says where it
// ran, plans the compile that prints it again. The evaluation is of a
// file no build before was given, so nothing kept answers it; the
// compile, the same wherever the evaluation ran, may be.
func TestAnEvaluationRunsOnAWorkerAtTheGridsRoot(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := evaluatingWorkspace(spec)
	workspace.write("app/evaluating.txt", "where\n# "+nonce(spec)+"\n")
	build := workspace.build(of("app/")).succeeded()
	spec.Expect(build.printed("//app:evaluating.compile")).To(Equal("/slot/build/action/root/app"), build.diagnostics())
}

// An observed compile is kept by what the worker saw it touch: built
// again after a file it did not read changed, it is answered by what was
// kept; after a file it read changed, after a name it found absent was
// made, and after a directory it listed came to list another name, it
// runs again. The control is the first change made once more, to
// another file it does not read: answered again.
func TestAnObservedCompileIsKeptByWhatItTouched(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := evaluatingWorkspace(spec)
	workspace.write("app/evaluating.txt", "run cat a.txt; test -e maybe.txt && cat maybe.txt; ls d; echo "+nonce(spec)+"\n")
	workspace.write("app/a.txt", "a\n")
	workspace.write("app/b.txt", "b\n")
	workspace.write("app/d/one", "1\n")
	const compile = "//app:evaluating.compile"
	first := workspace.build(of("app/")).succeeded()
	spec.Expect(first.cameFrom(compile)).To(Equal("executed"), first.diagnostics())
	for _, step := range []struct {
		what, path, content, from string
	}{
		{"a file it did not read changed", "app/b.txt", "b, changed\n", "grid_cache"},
		{"a file it read changed", "app/a.txt", "a, changed\n", "executed"},
		{"a name it found absent was made", "app/maybe.txt", "maybe\n", "executed"},
		{"a directory it listed lists another name", "app/d/two", "2\n", "executed"},
		{"the control: another file it did not read changed", "app/c.txt", "c\n", "grid_cache"},
	} {
		workspace.write(step.path, step.content)
		again := workspace.build(of("app/")).succeeded()
		spec.Expect(again.cameFrom(compile)).To(Equal(step.from), "%s: %s", step.what, again.diagnostics())
	}
}

// An observed action a daemon built is found again by it after a file it
// did not read changed, however many builds of the same command
// elsewhere the grid kept since: the grid's index of its weak key lists
// the dozen most recent, which more than a dozen other builds push it
// out of. The control is another daemon, given the same files, which
// knows only what the index lists, and runs it.
func TestWhatADaemonBuiltIsFoundAgainByItWhateverOtherBuildsWereKeptSince(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	const compile = "//app:evaluating.compile"
	command := "run cat a.txt; echo " + nonce(spec) + "\n"
	made := func(a, b string) *Workspace {
		workspace := evaluatingWorkspace(spec)
		workspace.write("app/evaluating.txt", command)
		workspace.write("app/a.txt", a)
		workspace.write("app/b.txt", b)
		return workspace
	}
	workspace := made("a\n", "b\n")
	first := workspace.build(of("app/")).succeeded()
	spec.Expect(first.cameFrom(compile)).To(Equal("executed"), first.diagnostics())
	// Thirteen builds elsewhere of the same command, each of a file it
	// reads otherwise.
	elsewhere := made("", "b\n")
	for i := range 13 {
		elsewhere.write("app/a.txt", fmt.Sprintf("other %d\n", i))
		spec.Expect(elsewhere.build(of("app/")).succeeded().cameFrom(compile)).To(Equal("executed"))
	}
	workspace.write("app/b.txt", "b, changed\n")
	again := workspace.build(of("app/")).succeeded()
	spec.Expect(again.ranOnAWorker()).To(BeZero(), again.ranSince(first))
	another := made("a\n", "b, changed\n").build(of("app/")).succeeded()
	spec.Expect(another.cameFrom(compile)).To(Equal("executed"), another.diagnostics())
}

// What an action held to the grid's root makes is the same wherever it
// runs: compiles that print where they run and what a file holds, each
// another action by a word they do not print, leave the same bytes. Each
// runs for seconds, so that they run at once: a slot runs one action at
// a time, so two whose runs overlap, as their workers say, ran on two
// slots.
func TestWhatAnActionHeldToTheRootMakesIsTheSameOnEverySlot(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := evaluatingWorkspace(spec)
	word := nonce(spec)
	workspace.write("shared.txt", "shared\n")
	const projects = 6
	for i := range projects {
		workspace.write(fmt.Sprintf("p%d/evaluating.txt", i), fmt.Sprintf("run sleep 4 && cd .. && pwd && cat shared.txt # %s %d\n", word, i))
	}
	build := workspace.build().succeeded()
	type ran struct{ from, to time.Time }
	var printed []string
	var runs []ran
	digests := map[string]bool{}
	for i := range projects {
		label := fmt.Sprintf("//p%d:evaluating.compile", i)
		spec.Expect(build.cameFrom(label)).To(Equal("executed"), build.diagnostics())
		result := build.result(label)
		printed = append(printed, build.printed(label))
		digests[result.GetStdout().GetHash()] = true
		from := result.GetStartTime().AsTime()
		runs = append(runs, ran{from, from.Add(result.GetWorkerTime().AsDuration())})
	}
	spec.Expect(strings.TrimSpace(printed[0])).To(Equal("/slot/build/action/root\nshared"))
	spec.Expect(digests).To(HaveLen(1), "the compiles printed %q", printed)
	apart := 0
	for i := range runs {
		for j := i + 1; j < len(runs); j++ {
			if runs[i].from.Before(runs[j].to) && runs[j].from.Before(runs[i].to) {
				apart++
			}
		}
	}
	spec.Expect(apart).To(BeNumerically(">", 0), "no two compiles ran at once, so none is known to have run on another slot: %v", runs)
}

// A project's Plan that says it requires a project of the same
// repository is held to what the worker saw its evaluation read, on the
// grid: where its evaluation read that project's file, the build goes
// on. The control is a Plan that requires it where its evaluation did
// not read it: the build fails, naming the file no evaluation read.
func TestAPlansRequirementOfASiblingIsHeldToWhatTheWorkerSawRead(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		line  string
		fails bool
	}{
		"read":                  {"requires lib", false},
		"the control: not read": {"requires-unread lib", true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			spec := newScenario(t)
			workspace := evaluatingWorkspace(spec)
			workspace.write("app/evaluating.txt", "build first.txt\n"+c.line+"\n# "+nonce(spec)+"\n")
			workspace.write("app/first.txt", "first\n")
			workspace.write("lib/evaluating.txt", "build lib.txt\n")
			workspace.write("lib/lib.txt", "lib\n")
			build := workspace.build(of("app/"))
			if !c.fails {
				build.succeeded()
				return
			}
			spec.Expect(build.outcome()).To(Equal("BUILD_FAILURE"))
			spec.Expect(build.says()).To(ContainSubstring("lib/evaluating.txt no evaluation of it was seen to read"))
		})
	}
}
