package build_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	. "github.com/onsi/gomega"

	"github.com/frontseat-dev/frontseat/internal/testing/testmodule"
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

// Standard REAPI includes every declared file in the action digest.
func TestChangingAnUnreadDeclaredFileChangesTheKeyButNotTheOutput(t *testing.T) {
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
	unread := first.afterUnreadChange(of("app/"))
	spec.Expect(unread.action(compile)).NotTo(Equal(first.action(compile)))
	spec.Expect(unread.printed(compile)).To(Equal(first.printed(compile)))

	workspace.write("app/a.txt", "a, changed "+nonce(spec)+"\n")
	read := workspace.build(of("app/")).succeeded()
	spec.Expect(read.cameFrom(compile)).To(Equal("executed"), read.diagnostics())
	spec.Expect(read.printed(compile)).NotTo(Equal(first.printed(compile)))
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

// The worker chooses the physical root. The project runs in app beneath it.
func TestAnEvaluationRunsOnAWorkerAtTheGridsRoot(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := evaluatingWorkspace(spec)
	workspace.write("app/evaluating.txt", "where\n# "+nonce(spec)+"\n")
	build := workspace.build(of("app/")).succeeded()
	spec.Expect(build.printed("//app:evaluating.compile")).To(HaveSuffix("/app"), build.diagnostics())
}

// The files a compile observes determine its output. A standard REAPI
// key also includes the files the command never opens.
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
	previous := first
	for _, step := range []struct {
		path, content string
		changesOutput bool
	}{
		{"app/b.txt", "b, changed\n", false},
		{"app/a.txt", "a, changed\n", true},
		{"app/maybe.txt", "maybe\n", true},
		{"app/d/two", "2\n", true},
		{"app/c.txt", "c\n", false},
	} {
		workspace.write(step.path, step.content)
		var next *Build
		if step.changesOutput {
			next = workspace.build(of("app/")).succeeded()
			spec.Expect(next.cameFrom(compile)).To(Equal("executed"), next.diagnostics())
			spec.Expect(next.printed(compile)).NotTo(Equal(previous.printed(compile)), step.path)
		} else {
			next = previous.afterUnreadChange(of("app/"))
			spec.Expect(next.printed(compile)).To(Equal(previous.printed(compile)), step.path)
		}
		previous = next
	}
}

// Other builds of this command must not displace an exact cache hit.
// A fresh daemon with the same inputs can also retrieve that result.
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
	elsewhere := made("", "b\n")
	for i := range 13 {
		elsewhere.write("app/a.txt", fmt.Sprintf("other %d\n", i))
		spec.Expect(elsewhere.build(of("app/")).succeeded().cameFrom(compile)).To(Equal("executed"))
	}
	workspace.build(of("app/")).ranNothingSince(first)
	another := made("a\n", "b\n").build(of("app/")).succeeded()
	spec.Expect(another.cameFrom(compile)).To(Equal("grid_cache"), another.diagnostics())
	spec.Expect(another.printed(compile)).To(Equal(first.printed(compile)))
}

// Concurrent slots can use different working directories. Reading the same
// repository-relative file must still produce identical output.
func TestWhatAnActionHeldToTheRootMakesIsTheSameOnEverySlot(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := evaluatingWorkspace(spec)
	word := nonce(spec)
	workspace.write("shared.txt", "shared\n")
	const projects = 6
	for i := range projects {
		workspace.write(fmt.Sprintf("p%d/evaluating.txt", i), fmt.Sprintf("run sleep 4 && cd .. && cat shared.txt # %s %d\n", word, i))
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
	spec.Expect(strings.TrimSpace(printed[0])).To(Equal("shared"))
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

// A plain worker returns no access record. The Plan must read the exact
// provider manifest. A requirement without that read is refused.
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

func TestNativeManifestMetadataReachesAnalysis(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := evaluatingWorkspace(spec)
	workspace.write("app/evaluating.txt", "stdout\nbuild first.txt\n")
	workspace.write("app/first.txt", "ordinary input\n")
	for _, name := range []string{"first", "second"} {
		workspace.write("_metadata/metadata.mod", "module example.org/other\n")
		workspace.write("app/metadata.mod", "module \"example.org/"+name+"\"\n")
		build := workspace.build(of("app/")).succeeded()
		spec.Expect(build.printed("//app:evaluating.compile")).To(ContainSubstring("example.org/"+name), build.diagnostics())
	}
}

func TestNativeManifestMetadataSharedAcrossRootsDuringPlan(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := evaluatingWorkspace(spec)
	workspace.write("app/evaluating.txt", "native lib/metadata.mod\n")
	for _, name := range []string{"before", "after"} {
		workspace.write("lib/metadata.mod", "module example.org/"+name+"\n")
		build := workspace.build(of("app/")).succeeded()
		spec.Expect(build.printed("//app:evaluating.compile")).To(ContainSubstring("example.org/"+name), build.diagnostics())
	}
}

func TestNativeManifestMetadataFailureNamesTheManifestAndRecovers(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := evaluatingWorkspace(spec)
	workspace.write("app/evaluating.txt", "stdout\n")
	workspace.write("app/metadata.mod", "notadirective invalid\n")
	failed := workspace.build(of("app/")).ended()
	spec.Expect(failed.diagnostics()).To(And(ContainSubstring("app/metadata.mod"), ContainSubstring("unknown directive")), failed.diagnostics())
	spec.Expect(failed.outcome()).To(Equal("BUILD_FAILURE"), failed.diagnostics())
	workspace.write("app/metadata.mod", "module example.org/recovered\n")
	again := workspace.build(of("app/")).succeeded()
	spec.Expect(again.printed("//app:evaluating.compile")).To(ContainSubstring("example.org/recovered"))
}

func TestNativeManifestMetadataReachesArrange(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := evaluatingWorkspace(spec)
	workspace.write("app/site/evaluating.txt", "export dist mkdir -p dist && echo fresh > dist/index.html\n")
	workspace.write("app/evaluating.txt", "show arranged app/site\nrequires app/site\n")
	for _, member := range []string{"first", "second"} {
		workspace.write("go.work", "go 1.24\nuse ./"+member+"\n")
		built := workspace.build().succeeded()
		spec.Expect(built.printed("//app:evaluating.compile")).To(ContainSubstring("./"+member), built.diagnostics())
	}
}
