package build_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	. "github.com/onsi/gomega"

	"github.com/frontseat-dev/frontseat/testsupport/testforge"
	"github.com/frontseat-dev/frontseat/testsupport/testpins"
)

// A generator that writes in place, among files people write, where
// nobody draws the line between the two, says what it may change
// (changes), and its result is what it changed: every path it wrote,
// made, linked or removed, a file it wrote with the bytes it held
// already among them. `frontseat build` of what reaches it, and
// `frontseat generate`, run it and hold the checkout to what it changed,
// and with --fix write what is out of step. The specs use stamp, a
// Component whose own action is such a generator:
//
//	spec:
//	  frontseat:
//	    actions:
//	      generate:
//	        command: [sh, -c, "cat source.txt > copied.txt && printf 'correct\n' > blind.txt"]
//	        inputs: ["**"]
//	        changes: [copied.txt, blind.txt]

const stamped = "//stamp:custom.generate"

// stamping is a repository of git of the Component stamp, whose own action
// runs script in its directory, changing what changes says, committed
// with what files hold; source.txt holds what is the spec's own, so that
// nothing another run kept answers it.
func (spec *scenario) stamping(script, changes string, files map[string]string) *Workspace {
	spec.Helper()
	workspace := spec.goWorkspace()
	workspace.stampedBy(script, changes)
	workspace.write("stamp/source.txt", nonce(spec))
	for at, content := range files {
		workspace.write(at, content)
	}
	spec.git(workspace.directory, "init", "--quiet")
	return workspace.committed("the stamp")
}

// stampedBy writes stamp's catalog file, its action running script and
// changing what changes says.
func (w *Workspace) stampedBy(script, changes string) *Workspace {
	w.scenario.Helper()
	return w.write("stamp/catalog-info.yaml", testforge.ConsentingComponent("stamp", `    actions:
      generate:
        command: [sh, -c, "`+script+`"]
        inputs: ["**"]
        changes: `+changes+`
`))
}

// copying is the generator that copies source.txt to copied.txt and
// writes blind.txt without reading it.
const copying = `cat source.txt > copied.txt && printf 'correct\\n' > blind.txt`

// Code generation / A file a generator wrote without reading it is held to what it wrote, from a result kept, and fixed as a fresh run leaves it.
func TestAFileWrittenWithoutReadingItIsHeldToWhatItWroteFromAResultKept(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	// The checkout holds what the generator writes already: blind.txt
	// "correct", and copied.txt a copy of source.txt.
	workspace := spec.stamping(copying, "[copied.txt, blind.txt]", map[string]string{"stamp/blind.txt": "correct", "stamp/other.txt": "written by hand"})
	workspace.write("stamp/copied.txt", workspace.file("stamp/source.txt")).committed("the copy")
	first := workspace.build(of("stamp/"), generates())
	spec.Expect(first.outcome()).To(Equal("SUCCESS"), first.diagnostics())
	spec.Expect(first.cameFrom(stamped)).To(Equal("executed"))
	spec.Expect(first.rewritesOf(stamped)).To(BeEmpty())

	// blind.txt edited to something else: out of step, though the
	// generator never read it. (The worker records the name it looked up
	// before it wrote it, so the result kept is not used here, and it
	// runs again: either way, what it wrote is what the file should say.)
	workspace.write("stamp/blind.txt", "stale")
	stale := workspace.build(of("stamp/"), generates())
	spec.Expect(stale.outcome()).To(Equal("BUILD_FAILURE"))
	spec.Expect(stale.outcomeOf(stamped)).To(Equal("rewritten"))
	spec.Expect(stale.saysOf(stamped)).To(SatisfyAll(ContainSubstring("stamp/blind.txt"), Not(ContainSubstring("copied.txt")), ContainSubstring("generate --fix")))
	fixed := workspace.build(of("stamp/"), generates(), fixing())
	spec.Expect(fixed.outcome()).To(Equal("SUCCESS"), fixed.diagnostics())
	spec.Expect(fixed.patched()).To(ConsistOf("stamp/blind.txt"))
	spec.Expect(workspace.file("stamp/blind.txt")).To(Equal("correct"))

	// What a run forced fresh leaves, byte for byte: the same generator
	// told something of its own, over the stale file.
	workspace.write("stamp/blind.txt", "stale")
	workspace.stampedBy(copying+" && true "+nonce(spec), "[copied.txt, blind.txt]")
	fresh := workspace.build(of("stamp/"), generates(), fixing())
	spec.Expect(fresh.outcome()).To(Equal("SUCCESS"), fresh.diagnostics())
	spec.Expect(fresh.cameFrom(stamped)).To(Equal("executed"))
	spec.Expect(workspace.file("stamp/blind.txt")).To(Equal("correct"))

	// The control: the same edit to a file the generator neither read nor
	// wrote is in step, and untouched by --fix, from the result kept of
	// the tree before it.
	settled := workspace.build(of("stamp/"), generates())
	spec.Expect(settled.outcome()).To(Equal("SUCCESS"), settled.diagnostics())
	workspace.write("stamp/other.txt", "stale")
	untouched := workspace.build(of("stamp/"), generates(), fixing())
	spec.Expect(untouched.outcome()).To(Equal("SUCCESS"), untouched.diagnostics())
	spec.Expect(untouched.cameFrom(stamped)).To(Equal("grid_cache"))
	spec.Expect(untouched.patched()).To(BeEmpty())
	spec.Expect(workspace.file("stamp/other.txt")).To(Equal("stale"))
}

// Code generation / A file a generator read, edited, runs it again; a stale tree fixed is in step.
func TestAnEditedFileAGeneratorReadRunsItAgainAndAStaleTreeFixedIsInStep(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	// copied.txt is stale: generate is out of step, and --fix writes it.
	workspace := spec.stamping(copying, "[copied.txt, blind.txt]", map[string]string{"stamp/blind.txt": "correct", "stamp/copied.txt": "stale"})
	stale := workspace.build(of("stamp/"), generates())
	spec.Expect(stale.outcomeOf(stamped)).To(Equal("rewritten"))
	spec.Expect(stale.saysOf(stamped)).To(ContainSubstring("stamp/copied.txt"))
	fixed := workspace.build(of("stamp/"), generates(), fixing())
	spec.Expect(fixed.outcome()).To(Equal("SUCCESS"), fixed.diagnostics())
	spec.Expect(workspace.file("stamp/copied.txt")).To(Equal(workspace.file("stamp/source.txt")))
	// On the fixed tree it finds nothing to do, and a build of it again
	// runs nothing.
	inStep := workspace.build(of("stamp/"), generates())
	spec.Expect(inStep.outcome()).To(Equal("SUCCESS"), inStep.diagnostics())
	spec.Expect(inStep.rewritesOf(stamped)).To(BeEmpty())
	kept := workspace.build(of("stamp/"), generates())
	spec.Expect(kept.cameFrom(stamped)).To(Equal("grid_cache"))

	// The control: source.txt, which it read, edited, it runs again, and
	// copied.txt is out of step.
	workspace.write("stamp/source.txt", nonce(spec)+" edited")
	edited := workspace.build(of("stamp/"), generates())
	spec.Expect(edited.cameFrom(stamped)).To(Equal("executed"))
	spec.Expect(edited.outcomeOf(stamped)).To(Equal("rewritten"))
	spec.Expect(edited.saysOf(stamped)).To(ContainSubstring("stamp/copied.txt"))
}

// Code generation / What a generator removes, makes executable and links is recorded, compared and written.
func TestARemovalAModeAndALinkAreRecordedComparedAndWritten(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	const making = `rm -f old.txt && cp source.txt run.sh && chmod +x run.sh && ln -sfn run.sh latest`
	workspace := spec.stamping(making, "[old.txt, run.sh, latest]", map[string]string{"stamp/old.txt": "no longer generated"})
	checked := workspace.build(of("stamp/"), generates())
	spec.Expect(checked.outcomeOf(stamped)).To(Equal("rewritten"), checked.diagnostics())
	spec.Expect(checked.saysOf(stamped)).To(SatisfyAll(ContainSubstring("stamp/old.txt"), ContainSubstring("stamp/run.sh"), ContainSubstring("stamp/latest")))
	fixed := workspace.build(of("stamp/"), generates(), fixing())
	spec.Expect(fixed.outcome()).To(Equal("SUCCESS"), fixed.diagnostics())
	spec.Expect(workspace.has("stamp/old.txt")).To(BeFalse())
	info, err := os.Stat(filepath.Join(workspace.directory, "stamp/run.sh"))
	spec.Expect(err).NotTo(HaveOccurred())
	spec.Expect(info.Mode() & 0o111).NotTo(BeZero())
	spec.Expect(os.Readlink(filepath.Join(workspace.directory, "stamp/latest"))).To(Equal("run.sh"))
	// In step once written.
	again := workspace.build(of("stamp/"), generates())
	spec.Expect(again.outcome()).To(Equal("SUCCESS"), again.diagnostics())
	spec.Expect(again.rewritesOf(stamped)).To(BeEmpty())

	// The control: the mode taken away by hand is out of step again.
	spec.Expect(os.Chmod(filepath.Join(workspace.directory, "stamp/run.sh"), 0o644)).To(Succeed())
	moded := workspace.build(of("stamp/"), generates())
	spec.Expect(moded.outcomeOf(stamped)).To(Equal("rewritten"))
	spec.Expect(moded.saysOf(stamped)).To(ContainSubstring("stamp/run.sh"))
}

// Code generation / A tracked file an ignore pattern matches is compared and written; an ignored byproduct is neither a failure nor written.
func TestATrackedFileAnIgnorePatternMatchesIsComparedAndAnIgnoredByproductIsNot(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	const writing = `printf 'generated\\n' > kept.out && printf 'built\\n' > scratch.out`
	workspace := spec.stamping(writing, "[\"*.out\"]", map[string]string{".gitignore": "*.out"})
	// kept.out is tracked though *.out is ignored: the repository's.
	workspace.write("stamp/kept.out", "stale")
	spec.git(workspace.directory, "add", "--force", "stamp/kept.out")
	workspace.committed("the kept output")
	checked := workspace.build(of("stamp/"), generates())
	spec.Expect(checked.outcomeOf(stamped)).To(Equal("rewritten"), checked.diagnostics())
	spec.Expect(checked.saysOf(stamped)).To(SatisfyAll(ContainSubstring("stamp/kept.out"), Not(ContainSubstring("scratch.out"))))
	fixed := workspace.build(of("stamp/"), generates(), fixing())
	spec.Expect(fixed.outcome()).To(Equal("SUCCESS"), fixed.diagnostics())
	spec.Expect(workspace.file("stamp/kept.out")).To(Equal("generated"))
	// The control: scratch.out, ignored and untracked, a byproduct, is
	// neither compared nor written.
	spec.Expect(workspace.has("stamp/scratch.out")).To(BeFalse())
	spec.Expect(fixed.patched()).To(ConsistOf("stamp/kept.out"))
}

// Code generation / A change a generator may not make fails it, naming the path.
func TestAChangeAGeneratorMayNotMakeFailsItNamingThePath(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.stamping(`printf 'x\\n' > outside.txt`, "[inside.txt]", nil)
	outside := workspace.build(of("stamp/"), generates())
	spec.Expect(outside.outcome()).To(Equal("BUILD_FAILURE"))
	spec.Expect(outside.outcomeOf(stamped)).To(Equal("errored"))
	spec.Expect(outside.saysOf(stamped)).To(SatisfyAll(ContainSubstring("stamp/outside.txt"), ContainSubstring("none of the patterns")))
	spec.Expect(workspace.has("stamp/outside.txt")).To(BeFalse())
	// In .git, which is the repository's: refused before anything runs.
	workspace.stampedBy(`true`, "[\".git/**\"]")
	inGit := workspace.build(of("stamp/"), generates())
	spec.Expect(inGit.outcome()).To(Equal("BUILD_FAILURE"))
	spec.Expect(inGit.says()).To(ContainSubstring(".git or .frontseat"))

	// The control: the same write, which its patterns select, is made.
	workspace.stampedBy(`printf 'x\\n' > outside.txt`, "[outside.txt]")
	inside := workspace.build(of("stamp/"), generates(), fixing())
	spec.Expect(inside.outcome()).To(Equal("SUCCESS"), inside.diagnostics())
	spec.Expect(workspace.file("stamp/outside.txt")).To(Equal("x"))
}

// Code generation / Two in-place generators of one directory are refused only where a run writes.
func TestTwoInPlaceGeneratorsOfOneDirectoryAreRefusedOnlyWhereARunWrites(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	// Both in step: copied.txt a copy of source.txt, and blind.txt what
	// each writes there.
	workspace := spec.stamping(copying, "[copied.txt, blind.txt]", map[string]string{"stamp/blind.txt": "correct"})
	workspace.write("stamp/copied.txt", workspace.file("stamp/source.txt"))
	workspace.write("stamp/catalog-info.yaml", testforge.ConsentingComponent("stamp", `    actions:
      generate:
        command: [sh, -c, "`+copying+`"]
        inputs: ["**"]
        changes: ["*.txt"]
      other:
        command: [sh, -c, "printf 'correct\\n' > blind.txt"]
        inputs: ["**"]
        changes: [blind.txt]
`)).committed("two generators")
	// A build, which writes nothing, holds each to the checkout as it is.
	built := workspace.build(of("stamp/"))
	spec.Expect(built.outcome()).To(Equal("SUCCESS"), built.diagnostics())
	spec.Expect(built.actions()).To(ContainElements(stamped, "//stamp:custom.other"))

	// The control: a run that writes refuses both, naming each other.
	refused := workspace.build(of("stamp/"), generates(), fixing())
	spec.Expect(refused.outcome()).To(Equal("BUILD_FAILURE"))
	spec.Expect(refused.outcomeOf(stamped)).To(Equal("failed"))
	spec.Expect(refused.saysOf(stamped)).To(SatisfyAll(ContainSubstring("//stamp:custom.other"), ContainSubstring("stamp/blind.txt")))
	spec.Expect(refused.saysOf("//stamp:custom.other")).To(ContainSubstring(stamped))
	refusedBuild := workspace.build(of("stamp/"), fixing())
	spec.Expect(refusedBuild.outcome()).To(Equal("BUILD_FAILURE"))
	spec.Expect(refusedBuild.outcomeOf(stamped)).To(Equal("failed"))
}

// Code generation / An edit made while generate runs is not written over.
func TestAnEditMadeWhileGenerateRunsIsNotWrittenOver(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.stamping(`sleep 15 && cat source.txt > copied.txt`, "[copied.txt]", map[string]string{"stamp/copied.txt": "stale"})
	running := workspace.start(of("stamp/"), generates(), fixing())
	running.started(stamped)
	workspace.write("stamp/copied.txt", "edited while it ran")
	held := running.ended()
	spec.Expect(held.outcome()).NotTo(Equal("SUCCESS"))
	spec.Expect(held.saysOf(stamped)).To(ContainSubstring("stamp/copied.txt"))
	spec.Expect(workspace.file("stamp/copied.txt")).To(Equal("edited while it ran"))
	// The control: run again, it writes what is out of step now.
	fixed := workspace.build(of("stamp/"), generates(), fixing())
	spec.Expect(fixed.outcome()).To(Equal("SUCCESS"), fixed.diagnostics())
	spec.Expect(workspace.file("stamp/copied.txt")).To(Equal(workspace.file("stamp/source.txt")))
}

// copyingModule writes a Go module at root, of the package named for
// its directory, whose directive copies source.txt, the constant Value
// "fresh", over zz.go; zz.go holds what is given.
func (w *Workspace) copyingModule(root, zz string) *Workspace {
	w.scenario.Helper()
	name := filepath.Base(root)
	w.write(root+"/go.mod", "module example.com/"+name+"\n\ngo 1.27")
	w.write(root+"/catalog-info.yaml", testforge.ConsentingComponent(name, ""))
	w.write(root+"/generate.go", "package "+name+"\n\n//go:generate cp source.txt zz.go")
	w.write(root+"/source.txt", "package "+name+"\n\nconst Value = \"fresh\"")
	return w.write(root+"/zz.go", "package "+name+"\n\nconst Value = \""+zz+"\"")
}

// Code generation / A build holds an in-place generator's copy and writes nothing; --fix writes it.
func TestABuildHoldsAnInPlaceGeneratorsCopyAndWritesNothing(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.goWorkspace().copyingModule("gen", "stale")
	spec.git(workspace.directory, "init", "--quiet")
	workspace.committed("a stale copy")
	const producer = "//gen:go.generate"
	stale := workspace.build(of("gen/"))
	spec.Expect(stale.outcome()).To(Equal("BUILD_FAILURE"))
	spec.Expect(stale.outcomeOf(producer)).To(Equal("rewritten"), stale.diagnostics())
	spec.Expect(stale.saysOf(producer)).To(SatisfyAll(ContainSubstring("gen/zz.go"), ContainSubstring("generate --fix")))
	spec.Expect(workspace.file("gen/zz.go")).To(ContainSubstring(`"stale"`))

	// The control: build --fix of it writes it, and in step the build
	// passes.
	fixed := workspace.build(of(producer), fixing())
	spec.Expect(fixed.outcome()).To(Equal("SUCCESS"), fixed.diagnostics())
	spec.Expect(fixed.patched()).To(ContainElement("gen/zz.go"))
	spec.Expect(workspace.file("gen/zz.go")).To(ContainSubstring(`"fresh"`))
	inStep := workspace.build(of("gen/"))
	spec.Expect(inStep.outcome()).To(Equal("SUCCESS"), inStep.diagnostics())
	spec.Expect(inStep.actions()).To(ContainElement(producer))
}

// Code generation / A build holds only the in-place generators of what it is pointed at and reads.
func TestABuildHoldsOnlyTheGeneratorsOfWhatItIsPointedAt(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.goWorkspace().copyingModule("b", "stale")
	workspace.write("a/go.mod", "module example.com/a\n\ngo 1.27")
	workspace.write("a/main.go", "package main\n\nfunc main() {}")
	spec.git(workspace.directory, "init", "--quiet")
	workspace.committed("b stale, a apart")
	// a reads nothing of b: b's copy is none of its build's.
	apart := workspace.build(of("a/"))
	spec.Expect(apart.outcome()).To(Equal("SUCCESS"), apart.diagnostics())
	spec.Expect(apart.actions()).NotTo(ContainElement("//b:go.generate"))

	// The control: a build of b fails on it.
	own := workspace.build(of("b/"))
	spec.Expect(own.outcome()).To(Equal("BUILD_FAILURE"))
	spec.Expect(own.outcomeOf("//b:go.generate")).To(Equal("rewritten"))
}

// Code generation / A build of a project holds the in-place output of what it reads.
func TestABuildOfAProjectHoldsTheInPlaceOutputOfWhatItReads(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	// a compiles b, whose stale zz.go its directive would write again.
	workspace := spec.goWorkspace().copyingModule("b", "stale")
	workspace.write("a/go.mod", "module example.com/a\n\ngo 1.27\n\nrequire example.com/b v0.0.0")
	workspace.write("a/main.go", "package main\n\nimport \"example.com/b\"\n\nfunc main() { println(b.Value) }")
	workspace.write("c/go.mod", "module example.com/c\n\ngo 1.27")
	workspace.write("c/main.go", "package main\n\nfunc main() {}")
	spec.git(workspace.directory, "init", "--quiet")
	workspace.committed("a reads b, c reads nothing of it")
	reads := workspace.build(of("a/"))
	spec.Expect(reads.outcome()).To(Equal("BUILD_FAILURE"))
	spec.Expect(reads.outcomeOf("//b:go.generate")).To(Equal("rewritten"), reads.diagnostics())
	spec.Expect(reads.saysOf("//b:go.generate")).To(ContainSubstring("b/zz.go"))
	spec.Expect(workspace.file("b/zz.go")).To(ContainSubstring(`"stale"`))

	// The control: c reads nothing of b, and its build passes.
	apart := workspace.build(of("c/"))
	spec.Expect(apart.outcome()).To(Equal("SUCCESS"), apart.diagnostics())
	spec.Expect(apart.actions()).NotTo(ContainElement("//b:go.generate"))
}

// Code generation / A generator that cannot run fails the build, said not run and why.
func TestAGeneratorThatCannotRunFailsTheBuildAsNotRun(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	operator := func(pinned bool) *Workspace {
		spec.Helper()
		workspace := spec.goWorkspace()
		if pinned {
			testpins.ControllerGen(spec.TB, workspace.directory)
		}
		workspace.write("operator/go.mod", "module example.com/operator\n\ngo 1.27")
		workspace.write("operator/catalog-info.yaml", testforge.ConsentingComponent("operator", ""))
		workspace.write("operator/api/v1/doc.go", "// Package v1 is the operator's API.\n// +kubebuilder:object:generate=true\npackage v1\n\n//go:generate controller-gen object paths=./...")
		workspace.write("operator/api/v1/types.go", "package v1\n\n// Widget is a thing the operator keeps.\ntype Widget struct {\n\tName string\n}")
		spec.git(workspace.directory, "init", "--quiet")
		return workspace.committed("the operator")
	}
	const producer = "//operator:go.generate"
	// controller-gen pinned nowhere: the directive cannot run it.
	unpinned := operator(false)
	broken := unpinned.build(of("operator/"))
	spec.Expect(broken.outcome()).To(Equal("BUILD_FAILURE"))
	spec.Expect(broken.outcomeOf(producer)).To(Equal("failed"), broken.diagnostics())
	spec.Expect(broken.saysOf(producer)).To(SatisfyAll(HavePrefix("not run, because"), ContainSubstring("controller-gen"), Not(ContainSubstring("generate --fix"))))
	spec.Expect(broken.rewritesOf(producer)).To(BeEmpty())

	// The control: pinned, it runs, and with its copy written and
	// committed the build passes.
	pinned := operator(true)
	pinned.build(of(producer), fixing()).succeeded()
	pinned.committed("the deep copies")
	built := pinned.build(of("operator/"))
	spec.Expect(built.outcome()).To(Equal("SUCCESS"), built.diagnostics())
	spec.Expect(built.outcomeOf(producer)).To(Equal("passed"))
}

// Code generation / A warm build runs no generator; an edit to what it read runs it alone.
func TestAWarmBuildRunsNoGenerator(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.stamping(copying, "[copied.txt, blind.txt]", map[string]string{"stamp/blind.txt": "correct"})
	workspace.write("stamp/copied.txt", workspace.file("stamp/source.txt")).committed("in step")
	first := workspace.build(of("stamp/"))
	spec.Expect(first.outcome()).To(Equal("SUCCESS"), first.diagnostics())
	spec.Expect(first.actions()).To(ContainElement(stamped))
	warm := workspace.build(of("stamp/"))
	warm.ranNothingSince(first)

	// The control: source.txt, which it read, edited, runs it alone, and
	// copied.txt is out of step.
	workspace.write("stamp/source.txt", nonce(spec)+" edited")
	edited := workspace.build(of("stamp/"))
	spec.Expect(edited.cameFrom(stamped)).To(Equal("executed"))
	spec.Expect(edited.ranOnAWorker()).To(Equal(1), edited.ranSince(warm))
	spec.Expect(edited.outcomeOf(stamped)).To(Equal("rewritten"))
}

// regionCatalog is sdk's catalog file: generators, each a Component's own
// action that writes a main.go into .<name>/ and says it goes into gen,
// compile, which reads gen, beside, which reads lib, and readme and
// notes, which read gen/README.md, none of theirs, by its name and by a
// pattern.
func regionCatalog(generators ...string) string {
	actions := "    actions:\n"
	for _, name := range generators {
		actions += "      " + name + ":\n        command: [sh, -c, \"mkdir -p ." + name + " && printf 'package main\\\\nfunc main() {}\\\\n' > ." + name + "/main.go\"]\n        outputs: [." + name + "/]\n        generates:\n          - output: ." + name + "/\n            into: gen\n            files: [\"*.go\"]\n"
	}
	actions += "      compile:\n        command: [sh, -c, \"cat gen/main.go\"]\n        inputs: [\"gen/*.go\"]\n"
	actions += "      beside:\n        command: [sh, -c, \"cat lib/lib.go\"]\n        inputs: [\"lib/*.go\"]\n"
	actions += "      readme:\n        command: [sh, -c, \"cat gen/README.md\"]\n        inputs: [gen/README.md]\n"
	actions += "      notes:\n        command: [sh, -c, \"cat gen/*.md\"]\n        inputs: [\"gen/*.md\"]\n"
	return testforge.ConsentingComponent("sdk", actions)
}

// Code generation / What reads what generators refused for what they claim would generate is refused too, told only what to keep; what reads a file they do not claim is not.
func TestWhatReadsARegionWhoseGeneratorsAreRefusedIsRefusedToo(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	// Three generators claim gen, which meet: each is refused, and a stale
	// copy of what they would write is committed there.
	workspace := spec.goWorkspace()
	workspace.write("sdk/catalog-info.yaml", regionCatalog("first", "second", "third"))
	workspace.write("sdk/gen/main.go", "package main\n\n// stale\nfunc main() {}")
	workspace.write("sdk/lib/lib.go", "package lib")
	workspace.write("sdk/gen/README.md", "written by hand")
	spec.git(workspace.directory, "init", "--quiet")
	workspace.committed("two generators of one region")
	refused := workspace.build(of("//sdk:custom.compile"), only("compile"))
	spec.Expect(refused.outcome()).To(Equal("BUILD_FAILURE"))
	spec.Expect(refused.says()).To(SatisfyAll(ContainSubstring("//sdk:custom.compile"), ContainSubstring("claim overlapping generated source directories")))
	spec.Expect(refused.actions()).To(BeEmpty())
	third := workspace.build(of("//sdk:custom.third"), only("third"))
	spec.Expect(third.outcome()).To(Equal("BUILD_FAILURE"))
	spec.Expect(third.outcomeOf("//sdk:custom.third")).To(Equal("failed"))
	spec.Expect(third.saysOf("//sdk:custom.third")).To(ContainSubstring("claim overlapping generated source directories"))

	// The control: what reads beside the region is built.
	beside := workspace.build(of("//sdk:custom.beside"), only("beside"))
	spec.Expect(beside.outcome()).To(Equal("SUCCESS"), beside.diagnostics())
	spec.Expect(beside.actions()).To(ConsistOf("//sdk:custom.beside"))
	// Nor is what reads a file of the region that none of them claims.
	readme := workspace.build(of("//sdk:custom.readme"), only("readme"))
	spec.Expect(readme.outcome()).To(Equal("SUCCESS"), readme.diagnostics())
	notes := workspace.build(of("//sdk:custom.notes"), only("notes"))
	spec.Expect(notes.outcome()).To(Equal("SUCCESS"), notes.diagnostics())
}

// Code generation / A test that reads, as its own input, what generators refused for what they claim would generate is refused.
func TestATestThatReadsARegionWhoseGeneratorsAreRefusedIsRefused(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	testing := func(input string) *Build {
		spec.Helper()
		workspace := spec.goWorkspace()
		workspace.write("sdk/catalog-info.yaml", regionCatalog("first", "second"))
		workspace.write("sdk/gen/main.go", "package main\n\n// stale\nfunc main() {}")
		workspace.write("sdk/lib/lib.go", "package lib")
		workspace.write("app/go.mod", "module example.com/app\n\ngo 1.27")
		workspace.write("app/catalog-info.yaml", testforge.ConsentingComponent("app", "    test:\n      inputs: [\""+input+"\"]\n"))
		workspace.write("app/app_test.go", "package app\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestRead(t *testing.T) {\n\tif _, err := os.ReadFile(\"../"+strings.TrimPrefix(input, "/")+"\"); err != nil {\n\t\tt.Fatal(err)\n\t}\n}")
		spec.git(workspace.directory, "init", "--quiet")
		workspace.committed("a test that reads sdk")
		return workspace.build(of("app/"), testsOnly())
	}
	refused := testing("/sdk/gen/main.go")
	spec.Expect(refused.outcome()).To(Equal("BUILD_FAILURE"))
	spec.Expect(refused.says()).To(ContainSubstring("claim overlapping generated source directories"))

	// The control: a test that reads beside the region runs.
	beside := testing("/sdk/lib/lib.go")
	spec.Expect(beside.outcome()).To(Equal("SUCCESS"), beside.diagnostics())
}

// Code generation / A release of stale generated source fails before it tags.
func TestAReleaseOfStaleGeneratedSourceFailsBeforeItTags(t *testing.T) {
	spec := newScenario(t)

	releasing := func(zz string) (*Workspace, *Shipped) {
		spec.Helper()
		source := spec.releasable()
		source.says("services", "greet/generate.go", "package greet\n\n//go:generate cp source.txt zz.go\n")
		source.says("services", "greet/source.txt", "package greet\n\nconst Value = \"fresh\"\n")
		source.says("services", "greet/zz.go", "package greet\n\nconst Value = \""+zz+"\"\n")
		checkout := source.checkoutOn("services", "release/1.0")
		return checkout, checkout.release(spec.releaseOf("greet"))
	}
	stale, refused := releasing("stale")
	spec.Expect(refused.state()).To(Equal("failed"))
	spec.Expect(refused.built().outcomeOf("//greet:go.generate")).To(Equal("rewritten"))
	spec.Expect(stale.tagsAtHead("")).To(BeEmpty())

	// The control: in step, it tags.
	inStep, released := releasing("fresh")
	spec.Expect(released.state()).To(Equal("succeeded"), released.built().diagnostics())
	spec.Expect(inStep.tagsAtHead("")).NotTo(BeEmpty())
}

// directives is a Go module of a repository of git whose directives run
// as go generate runs them: a program of the module, run by go run with
// a quoted argument; one built into a path with a space and run by the
// next directive; a write into a sibling package; a directive reading
// what an earlier one wrote; a -command alias with $GOFILE; and a
// directive in a test file.
func (spec *scenario) directives() *Workspace {
	spec.Helper()
	workspace := spec.goWorkspace()
	workspace.write("gen/go.mod", "module example.com/gen\n\ngo 1.27")
	workspace.write("gen/catalog-info.yaml", testforge.ConsentingComponent("gen", ""))
	workspace.write("gen/cmd/stamp/main.go", `package main

import (
	"fmt"
	"os"
	"strings"
)

// stamp writes a Go file declaring a constant of each argument after
// the first, the file's name, each named for the file.
func main() {
	name := strings.TrimSuffix(strings.TrimPrefix(os.Args[1], "zz_"), ".go")
	var b strings.Builder
	fmt.Fprintf(&b, "// Code generated by stamp. DO NOT EDIT.\n\npackage %s\n\n", os.Getenv("GOPACKAGE"))
	for i, word := range os.Args[2:] {
		fmt.Fprintf(&b, "const %s%d = %q\n", strings.ToUpper(name[:1])+name[1:], i, word)
	}
	if err := os.WriteFile(os.Args[1], []byte(b.String()), 0o644); err != nil {
		panic(err)
	}
}`)
	workspace.write("gen/a/a.go", "package a\n\n//go:generate go run example.com/gen/cmd/stamp zz_one.go One \"two words\"\n//go:generate go build -o \"../tools dir/stamp\" example.com/gen/cmd/stamp\n//go:generate \"../tools dir/stamp\" zz_two.go Two built\n//go:generate -command stamping go run example.com/gen/cmd/stamp\n//go:generate stamping zz_$GOFILE three")
	workspace.write("gen/a/a_test.go", "package a\n\n//go:generate go run example.com/gen/cmd/stamp zz_test.go test")
	workspace.write("gen/b/b.go", "package b\n\n//go:generate sh -c \"cd ../a && GOPACKAGE=a go run example.com/gen/cmd/stamp zz_from_b.go b\"")
	workspace.write(".gitignore", "tools dir/")
	spec.git(workspace.directory, "init", "--quiet")
	return workspace.committed("the directives")
}

// Code generation / A module's directives are run by the go command in place, as go generate runs them.
func TestAModulesDirectivesAreRunByTheGoCommandInPlace(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.directives()
	const producer = "//gen:go.generate"
	checked := workspace.build(of("gen/"), generates())
	spec.Expect(checked.outcomeOf(producer)).To(Equal("rewritten"), checked.diagnostics())
	fixed := workspace.build(of("gen/"), generates(), fixing())
	spec.Expect(fixed.outcome()).To(Equal("SUCCESS"), fixed.diagnostics())
	spec.Expect(workspace.file("gen/a/zz_one.go")).To(ContainSubstring(`"two words"`))
	spec.Expect(workspace.file("gen/a/zz_two.go")).To(ContainSubstring(`"built"`))
	spec.Expect(workspace.file("gen/a/zz_a.go")).To(ContainSubstring(`"three"`))
	spec.Expect(workspace.file("gen/a/zz_test.go")).To(ContainSubstring(`"test"`))
	spec.Expect(workspace.file("gen/a/zz_from_b.go")).To(ContainSubstring(`"b"`))
	// What a directive built, ignored and untracked, is a byproduct.
	spec.Expect(workspace.has("gen/tools dir/stamp")).To(BeFalse())
	// Committed, it is in step; and a build of the module holds it, and
	// compiles what it wrote.
	workspace.committed("the generated files")
	again := workspace.build(of("gen/"), generates())
	spec.Expect(again.outcome()).To(Equal("SUCCESS"), again.diagnostics())
	spec.Expect(again.rewritesOf(producer)).To(BeEmpty())
	built := workspace.build(of("gen/"))
	spec.Expect(built.outcome()).To(Equal("SUCCESS"), built.diagnostics())
	spec.Expect(built.actions()).To(ContainElement(producer))
	spec.Expect(built.rewritesOf(producer)).To(BeEmpty())

	// The control: a module with no directive has no producer, and
	// generate of it finds nothing.
	workspace.write("plain/go.mod", "module example.com/plain\n\ngo 1.27").write("plain/main.go", "package main\n\nfunc main() {}")
	none := workspace.build(of("plain/"), generates())
	spec.Expect(none.outcome()).To(Equal("NO_GENERATORS_FOUND"))
}

// Code generation / controller-gen, pinned, run by a directive, writes its deep copies in place.
func TestControllerGenRunByADirectiveWritesItsDeepCopiesInPlace(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.goWorkspace()
	testpins.ControllerGen(spec.TB, workspace.directory)
	workspace.write("operator/go.mod", "module example.com/operator\n\ngo 1.27")
	workspace.write("operator/catalog-info.yaml", testforge.ConsentingComponent("operator", ""))
	workspace.write("operator/api/v1/doc.go", "// Package v1 is the operator's API.\n// +kubebuilder:object:generate=true\npackage v1\n\n//go:generate controller-gen object paths=./...")
	workspace.write("operator/api/v1/types.go", "package v1\n\n// Widget is a thing the operator keeps.\ntype Widget struct {\n\tName  string\n\tParts []string\n}")
	spec.git(workspace.directory, "init", "--quiet")
	workspace.committed("the operator")
	fixed := workspace.build(of("operator/"), generates(), fixing())
	spec.Expect(fixed.outcome()).To(Equal("SUCCESS"), fixed.diagnostics())
	deepCopy := workspace.file("operator/api/v1/zz_generated.deepcopy.go")
	spec.Expect(deepCopy).To(SatisfyAll(ContainSubstring("func (in *Widget) DeepCopyInto(out *Widget)"), ContainSubstring("copy(*out, *in)")))
	// The control: the deep copy edited by hand is out of step.
	workspace.committed("the deep copies").write("operator/api/v1/zz_generated.deepcopy.go", deepCopy+"\n// edited\n")
	edited := workspace.build(of("operator/"), generates())
	spec.Expect(edited.outcomeOf("//operator:go.generate")).To(Equal("rewritten"))
	spec.Expect(edited.saysOf("//operator:go.generate")).To(ContainSubstring("zz_generated.deepcopy.go"))
}

// Code generation / A directive the go command cannot read fails a build and generate, naming its file and line, and no test.
func TestADirectiveTheGoCommandCannotReadFailsABuildAndGenerateAndNoTest(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.goWorkspace()
	workspace.write("broken/go.mod", "module example.com/broken\n\ngo 1.27")
	workspace.write("broken/main.go", "package main\n\n//go:generate echo \"never closed\n\nfunc main() {}")
	spec.git(workspace.directory, "init", "--quiet")
	workspace.committed("a malformed directive")
	for _, how := range [][]asking{{of("broken/")}, {of("broken/"), generates()}} {
		failed := workspace.build(how...)
		spec.Expect(failed.outcome()).To(Equal("BUILD_FAILURE"))
		spec.Expect(failed.says() + failed.diagnostics()).To(ContainSubstring("main.go:3"))
	}
	// The control: a test runs no generator.
	tested := workspace.build(of("broken/"), testsOnly())
	spec.Expect(tested.outcome()).NotTo(Equal("BUILD_FAILURE"), tested.diagnostics())
}

// Code generation / A directive go generate never reaches declares no producer; one it reaches does.
func TestADirectiveGoGenerateNeverReachesDeclaresNoProducer(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.goWorkspace()
	directive := "package x\n\n//go:generate sh -c \"echo generated > zz.txt\"\n"
	workspace.write("app/go.mod", "module example.com/app\n\ngo 1.27")
	workspace.write("app/catalog-info.yaml", testforge.ConsentingComponent("app", ""))
	workspace.write("app/main.go", "package main\n\nfunc main() {}")
	workspace.write("app/testdata/x.go", directive)
	workspace.write("app/lib/testdata/x.go", directive)
	workspace.write("app/vendor/modules.txt", "")
	workspace.write("app/vendor/example.com/v/x.go", directive)
	workspace.write("app/_x/x.go", directive)
	workspace.write("app/.x/x.go", directive)
	workspace.write("app/_x.go", directive)
	spec.git(workspace.directory, "init", "--quiet")
	workspace.committed("directives go generate never reaches")
	none := workspace.build(of("app/"), generates())
	spec.Expect(none.outcome()).To(Equal("NO_GENERATORS_FOUND"), none.diagnostics())

	// The control: the same directive in a package of the module.
	workspace.write("app/lib/lib.go", directive)
	workspace.committed("a directive go generate reaches")
	generated := workspace.build(of("app/"), generates(), fixing())
	spec.Expect(generated.outcome()).To(Equal("SUCCESS"), generated.diagnostics())
	spec.Expect(generated.actions()).To(ContainElement("//app:go.generate"))
	spec.Expect(workspace.file("app/lib/zz.txt")).To(Equal("generated"))
	spec.Expect(workspace.has("app/testdata/zz.txt")).To(BeFalse())
}

// Code generation / A directive reads what another generator generates into its module, with or without the checkout's copy.
func TestADirectiveReadsWhatAnotherGeneratorGeneratesIntoItsModule(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.generatedElsewhere()
	workspace.write("lib/lib.go", "// Package lib is written by hand.\npackage lib\n\n//go:generate sh -c \"ls gen/hello/v1 > generated.txt\"\n")
	spec.git(workspace.directory, "init", "--quiet")
	workspace.committed("a directive that reads generated source")
	// No copy of what api generates into lib/gen is in the checkout.
	first := workspace.build(of("lib/"), generates(), fixing())
	spec.Expect(first.outcome()).To(Equal("SUCCESS"), first.diagnostics())
	spec.Expect(first.actions()).To(ContainElement("//lib:go.generate"))
	spec.Expect(workspace.file("lib/generated.txt")).To(Equal("hello.pb.go"))
	// The control: with the checkout's copy kept and committed beside, the
	// directive reads it as generated, and the checkout is in step.
	workspace.write("lib/catalog-info.yaml", testforge.ConsentingComponent("lib", "    generated:\n      - directory: gen\n        by: component:api\n        checked-in: true\n"))
	kept := workspace.build(of("lib/"), generates(), fixing())
	spec.Expect(kept.outcome()).To(Equal("SUCCESS"), kept.diagnostics())
	spec.Expect(workspace.has("lib/gen/hello/v1/hello.pb.go")).To(BeTrue())
	workspace.committed("the generated files")
	again := workspace.build(of("lib/"), generates())
	spec.Expect(again.outcome()).To(Equal("SUCCESS"), again.diagnostics())
	spec.Expect(again.rewritesOf("//lib:go.generate")).To(BeEmpty())
}
