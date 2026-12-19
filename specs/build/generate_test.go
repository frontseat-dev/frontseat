package build_test

import (
	"context"

	connect "connectrpc.com/connect/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	. "github.com/onsi/gomega"

	"github.com/frontseat-dev/frontseat/sdk/go"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	"github.com/frontseat-dev/frontseat/testsupport/testforge"
	"github.com/frontseat-dev/frontseat/testsupport/testpins"
)

// `frontseat generate` runs what generates source, whatever it is named
// and whichever plugin declared it, or an entity's own action that says
// what it generates; holds the checkout's copy of what it generated to
// it; and with --fix writes what is out of step. The specs use db, a Go
// module whose Component's own action runs sqlc into .gen/, which goes
// into internal/db beside a file written by hand there:
//
//	spec:
//	  frontseat:
//	    actions:
//	      queries:
//	        command: [sqlc, generate]
//	        tools: [sqlc]
//	        inputs: [sqlc.yaml, schema.sql, query.sql]
//	        outputs: [.gen/]
//	        generates:
//	          - output: .gen/
//	            into: internal/db
//	            files: [db.go, models.go, "*.sql.go"]

// generates asks for a build of what generates source: what `frontseat
// generate` asks for.
func generates() asking {
	return func(r *buildv1.CreateBuildRequest) { r.Generates = true }
}

const (
	queries = "//db:custom.queries"
	// sqlcWrites are the files sqlc generates of db's queries, where they
	// go in the checkout.
	sqlcDB, sqlcModels, sqlcQueries = "db/internal/db/db.go", "db/internal/db/models.go", "db/internal/db/query.sql.go"
)

// generatingQueries is db, a Go module whose Component's own action runs
// sqlc, pinned, in a repository of git, committed with no copy of what
// sqlc generates; owned is what db's catalog file says of its generated
// directory, under spec.frontseat.generated, if anything.
func (spec *scenario) generatingQueries(owned string) *Workspace {
	spec.Helper()
	workspace := spec.goWorkspace()
	testpins.Sqlc(spec.TB, workspace.directory)
	workspace.queriesOwned(owned)
	workspace.write("db/go.mod", "module example.com/db\n\ngo 1.27\n")
	workspace.write("db/sqlc.yaml", "version: \"2\"\nsql:\n  - engine: sqlite\n    schema: schema.sql\n    queries: query.sql\n    gen:\n      go:\n        package: db\n        out: .gen\n")
	workspace.write("db/schema.sql", "CREATE TABLE authors (\n  id INTEGER PRIMARY KEY,\n  name TEXT NOT NULL\n);")
	workspace.write("db/query.sql", "-- name: GetAuthor :one\nSELECT * FROM authors WHERE id = ? LIMIT 1;")
	workspace.write("db/internal/db/doc.go", "// Package db is written by hand beside what sqlc generates.\npackage db")
	workspace.write("db/main.go", "package main\n\nimport \"example.com/db/internal/db\"\n\nfunc main() { _ = db.New }")
	spec.git(workspace.directory, "init", "--quiet")
	return workspace.committed("the queries")
}

// queriesOwned writes db's catalog file, saying owned of its generated
// directory.
func (w *Workspace) queriesOwned(owned string) *Workspace {
	w.scenario.Helper()
	action := "    actions:\n      queries:\n        command: [sqlc, generate]\n        tools: [sqlc]\n        inputs: [sqlc.yaml, schema.sql, query.sql]\n        outputs: [.gen/]\n        generates:\n          - output: .gen/\n            into: internal/db\n            files: [db.go, models.go, \"*.sql.go\"]\n"
	if owned != "" {
		action += "    generated:\n" + owned
	}
	return w.write("db/catalog-info.yaml", testforge.ConsentingComponent("db", action))
}

// committed commits everything of a checkout that is one repository.
func (w *Workspace) committed(message string) *Workspace {
	w.scenario.Helper()
	w.scenario.git(w.directory, "add", "--all")
	w.scenario.git(w.directory, "-c", "user.name=someone", "-c", "user.email=someone@example.com", "commit", "--quiet", "--allow-empty", "-m", message)
	return w
}

// queriesWritten is generatingQueries with its owner saying the checkout
// keeps a copy, which a run asked to fix has written.
func (spec *scenario) queriesWritten() *Workspace {
	spec.Helper()
	workspace := spec.generatingQueries("      - directory: internal/db\n        checked-in: true\n")
	written := workspace.build(of("db"), generates(), fixing())
	spec.Expect(written.outcome()).To(Equal("SUCCESS"), written.diagnostics())
	return workspace
}

// Code generation / Generate runs what generates source whatever it is named, and nothing else but what it needs.
func TestGenerateRunsWhatGeneratesSourceWhateverItIsNamedAndNothingElse(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.generatingQueries("")
	generated := workspace.build(of("db"), generates())
	spec.Expect(generated.outcome()).To(Equal("SUCCESS"), generated.diagnostics())
	spec.Expect(generated.actions()).To(ContainElement(queries))
	spec.Expect(generated.actions()).NotTo(ContainElement("//db:go.compile"))
	// A checkout that keeps no copy is given none.
	spec.Expect(workspace.has(sqlcDB)).To(BeFalse())

	// The control: a build of the same target builds the module, from
	// what sqlc generated.
	built := workspace.build(of("db"))
	spec.Expect(built.outcome()).To(Equal("SUCCESS"), built.diagnostics())
	spec.Expect(built.actions()).To(ContainElements(queries, "//db:go.compile"))
}

// Code generation / Generate of what holds nothing that generates source ends NO_GENERATORS_FOUND.
func TestGenerateOfWhatHoldsNothingThatGeneratesSourceEndsNoGeneratorsFound(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.generatingQueries("")
	workspace.write("other/go.mod", "module example.com/other\n\ngo 1.27\n").write("other/main.go", "package main\n\nfunc main() {}")
	none := workspace.build(of("other/"), generates())
	spec.Expect(none.outcome()).To(Equal("NO_GENERATORS_FOUND"))
	spec.Expect(none.says()).To(ContainSubstring("nothing other/ points at generates source"))
	spec.Expect(none.actions()).To(BeEmpty())

	// The control: pointed at the module that generates, it runs.
	some := workspace.build(of("db"), generates())
	spec.Expect(some.outcome()).To(Equal("SUCCESS"), some.diagnostics())
}

// Code generation / A copy the index tracks and the working tree lost is out of step, and git rm is a decision.
func TestACopyTheIndexTracksAndTheWorkingTreeLostIsOutOfStepAndGitRmIsADecision(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	// The first copy: its owner says the checkout keeps one, before
	// anything is tracked, and --fix writes it.
	workspace := spec.generatingQueries("      - directory: internal/db\n        checked-in: true\n")
	first := workspace.build(of("db"), generates())
	spec.Expect(first.outcome()).To(Equal("BUILD_FAILURE"))
	spec.Expect(first.outcomeOf(queries)).To(Equal("rewritten"))
	spec.Expect(first.saysOf(queries)).To(SatisfyAll(ContainSubstring(sqlcDB), ContainSubstring(sqlcModels), ContainSubstring(sqlcQueries), ContainSubstring("generate --fix")))
	fixed := workspace.build(of("db"), generates(), fixing())
	spec.Expect(fixed.outcome()).To(Equal("SUCCESS"), fixed.diagnostics())
	spec.Expect(fixed.patched()).To(ConsistOf(sqlcDB, sqlcModels, sqlcQueries))
	spec.Expect(workspace.file(sqlcQueries)).To(ContainSubstring("GetAuthor"))
	written := workspace.file(sqlcQueries)
	// Committed, it is the index's to say: the owner says nothing more.
	workspace.queriesOwned("").committed("the generated queries")
	inStep := workspace.build(of("db"), generates())
	spec.Expect(inStep.outcome()).To(Equal("SUCCESS"), inStep.diagnostics())
	spec.Expect(inStep.rewritesOf(queries)).To(BeEmpty())

	// Deleted by hand, every file is missing: generate fails, naming
	// each, and so does a build that reads them.
	workspace.remove(sqlcDB).remove(sqlcModels).remove(sqlcQueries)
	lost := workspace.build(of("db"), generates())
	spec.Expect(lost.outcome()).To(Equal("BUILD_FAILURE"))
	spec.Expect(lost.saysOf(queries)).To(SatisfyAll(ContainSubstring(sqlcDB), ContainSubstring(sqlcModels), ContainSubstring(sqlcQueries)))
	spec.Expect(workspace.build(of("db")).outcomeOf(queries)).To(Equal("rewritten"))
	restored := workspace.build(of("db"), generates(), fixing())
	spec.Expect(restored.outcome()).To(Equal("SUCCESS"), restored.diagnostics())
	spec.Expect(workspace.file(sqlcQueries)).To(Equal(written))
	spec.Expect(spec.git(workspace.directory, "status", "--short")).To(BeEmpty())

	// The control: removed with git rm, the copy is no longer kept, which
	// the repository recorded: nothing is asked, and nothing written.
	spec.git(workspace.directory, "rm", "--quiet", sqlcDB, sqlcModels, sqlcQueries)
	removed := workspace.build(of("db"), generates())
	spec.Expect(removed.outcome()).To(Equal("SUCCESS"), removed.diagnostics())
	spec.Expect(removed.rewritesOf(queries)).To(BeEmpty())
	spec.Expect(workspace.has(sqlcDB)).To(BeFalse())
}

// Code generation / Fix deletes only what the generator's patterns own, naming each, and leaves a file written by hand.
func TestFixDeletesOnlyWhatTheGeneratorsPatternsOwnNamingEach(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.queriesWritten()
	const stale, hand = "db/internal/db/old.sql.go", "db/internal/db/doc.go"
	before := workspace.file(hand)
	workspace.write(stale, "package db\n")
	drifted := workspace.build(of("db"), generates())
	spec.Expect(drifted.outcomeOf(queries)).To(Equal("rewritten"))
	spec.Expect(drifted.saysOf(queries)).To(SatisfyAll(ContainSubstring(stale+": no longer generated"), Not(ContainSubstring("doc.go"))))
	fixed := workspace.build(of("db"), generates(), fixing())
	spec.Expect(fixed.outcome()).To(Equal("SUCCESS"), fixed.diagnostics())
	spec.Expect(fixed.saysOf(queries)).To(ContainSubstring("deleted " + stale))
	spec.Expect(workspace.has(stale)).To(BeFalse())
	spec.Expect(workspace.file(hand)).To(Equal(before), "--fix wrote a file written by hand")
}

// Code generation / A change to the index is a change a watch of what generate read answers.
func TestAChangeToTheIndexIsAChangeAWaitOfWhatGenerateReadAnswers(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.queriesWritten()
	read := workspace.build(of("db"), generates())
	spec.Expect(read.outcome()).To(Equal("SUCCESS"), read.diagnostics())
	waiting := func(within time.Duration) ([]string, error) { return read.changedWithin(within) }
	// The control: with nothing changed, nothing is answered.
	_, err := waiting(3 * time.Second)
	spec.Expect(err).To(HaveOccurred(), "a wait was answered with nothing changed")
	// git add changes the index alone: the files are as the build read
	// them.
	spec.git(workspace.directory, "add", "--all")
	changed, err := waiting(time.Minute)
	spec.Expect(err).NotTo(HaveOccurred())
	spec.Expect(changed).To(ContainElement(HaveSuffix(filepath.Join(".git", "index"))))
}

// Code generation / A generator configuration no plugin finds takes no part, changes no build, and is listed with the line that enables it.
func TestAGeneratorConfigurationNoPluginFindsTakesNoPartAndIsListedWithTheLineThatEnablesIt(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.generatedElsewhere()
	workspace.write("tools/catalog-info.yaml", testforge.ConsentingComponent("tools", ""))
	// What the fixture's checks find (a proto not formatted as buf
	// formats it) is the same before and after.
	before := workspace.build()
	// Templates no plugin finds: one written for another directory, one
	// naming a generator nothing pins, one that does not parse, one
	// beneath examples/, and a fixture beneath testdata.
	workspace.write("tools/buf.gen.yaml", "version: v2\nplugins:\n  - local: protoc-gen-go\n    out: ../api/gen\ninputs:\n  - directory: ../api\n")
	workspace.write("tools/buf.gen.unpinned.yaml", "version: v2\nplugins:\n  - local: protoc-gen-nothing-pins\n    out: gen\n")
	workspace.write("tools/buf.gen.broken.yaml", "version: [v2\n")
	workspace.write("examples/buf.gen.yaml", "version: v2\nplugins:\n  - local: protoc-gen-go\n    out: gen\n")
	workspace.write("api/testdata/buf.gen.yaml", "version: v2\nplugins:\n  - local: protoc-gen-go\n    out: gen\n")
	after := workspace.build()
	spec.Expect(after.outcome()).To(Equal(before.outcome()), after.diagnostics())
	spec.Expect(after.actions()).To(Equal(before.actions()))
	spec.Expect(after.failed()).To(Equal(before.failed()))

	listed, err := frontseat.Collect(workspace.daemon().GeneratorConfigurations(context.Background()))
	spec.Expect(err).NotTo(HaveOccurred())
	byPath := map[string]*buildv1.GeneratorConfiguration{}
	for _, each := range listed {
		byPath[each.GetPath()] = each
	}
	spec.Expect(byPath).To(HaveLen(5))
	spec.Expect(byPath["api/buf.gen.lib.yaml"].GetProducers()).To(ConsistOf("//api:buf.generate/lib"))
	spec.Expect(byPath["tools/buf.gen.yaml"].GetEnable()).To(Equal("spec.frontseat.generators: [buf.gen.yaml] in tools/catalog-info.yaml"))
	spec.Expect(byPath["tools/buf.gen.unpinned.yaml"].GetEnable()).To(Equal("spec.frontseat.generators: [buf.gen.unpinned.yaml] in tools/catalog-info.yaml"))
	spec.Expect(byPath["tools/buf.gen.broken.yaml"].GetProducers()).To(BeEmpty())
	spec.Expect(byPath["examples/buf.gen.yaml"].GetEnable()).To(ContainSubstring("no Component owns examples"))
	spec.Expect(byPath).NotTo(HaveKey("api/testdata/buf.gen.yaml"))

	// Pointed at by its path, generate ends NO_GENERATORS_FOUND and says
	// what would enable it.
	pointed := workspace.build(of("tools/buf.gen.yaml"), generates())
	spec.Expect(pointed.outcome()).To(Equal("NO_GENERATORS_FOUND"))
	var ungenerated []string
	for _, each := range pointed.run.GetUngenerated() {
		ungenerated = append(ungenerated, each.GetPath()+": "+each.GetEnable())
	}
	spec.Expect(ungenerated).To(ContainElement("tools/buf.gen.yaml: spec.frontseat.generators: [buf.gen.yaml] in tools/catalog-info.yaml"))
	// The control: generate of the workspace runs what generates, and
	// lists the rest.
	whole := workspace.build(generates())
	spec.Expect(whole.outcome()).To(Equal("SUCCESS"), whole.diagnostics())
	spec.Expect(whole.actions()).NotTo(ContainElement("//api:buf.format"))
	spec.Expect(whole.actions()).To(ContainElement("//api:buf.generate/lib"))
	spec.Expect(whole.run.GetUngenerated()).To(HaveLen(4))
}

// Code generation / A copy the checkout leaves out on purpose is neither compared nor written, and one it holds all the same is compared.
func TestACopyTheCheckoutLeavesOutOnPurposeIsNeitherComparedNorWritten(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.queriesWritten()
	workspace.queriesOwned("").committed("the generated queries")
	// Marked skip-worktree and there all the same, stale: compared, and
	// out of step.
	spec.git(workspace.directory, "update-index", "--skip-worktree", sqlcModels)
	workspace.write(sqlcModels, "package db\n")
	stale := workspace.build(of("db"), generates())
	spec.Expect(stale.outcomeOf(queries)).To(Equal("rewritten"))
	spec.Expect(stale.saysOf(queries)).To(ContainSubstring(sqlcModels))
	spec.git(workspace.directory, "update-index", "--no-skip-worktree", sqlcModels)
	spec.git(workspace.directory, "checkout", "--", sqlcModels)
	// A sparse checkout that leaves one file of the region out: the
	// present half is compared, in step, and the absent half is neither
	// compared nor written, and is said.
	spec.git(workspace.directory, "sparse-checkout", "set", "--no-cone", "/*", "!/"+sqlcQueries)
	spec.Expect(workspace.has(sqlcQueries)).To(BeFalse())
	sparse := workspace.build(of("db"), generates())
	spec.Expect(sparse.outcome()).To(Equal("SUCCESS"), sparse.diagnostics())
	spec.Expect(sparse.rewritesOf(queries)).To(BeEmpty())
	spec.Expect(sparse.saysOf(queries)).To(ContainSubstring(sqlcQueries + ": left out of the checkout on purpose"))
	fixed := workspace.build(of("db"), generates(), fixing())
	spec.Expect(fixed.outcome()).To(Equal("SUCCESS"), fixed.diagnostics())
	spec.Expect(workspace.has(sqlcQueries)).To(BeFalse(), "--fix wrote what the sparse checkout leaves out")
	// The control: the same file deleted by hand, the checkout not
	// sparse, is missing.
	spec.git(workspace.directory, "sparse-checkout", "disable")
	workspace.remove(sqlcQueries)
	lost := workspace.build(of("db"), generates())
	spec.Expect(lost.outcomeOf(queries)).To(Equal("rewritten"))
}

// slowly is an entity's own action of a Component of its own, slow, that
// generates a.txt into its gen, held there by the checkout (committed):
// what is written, and how long it takes, is the run's own.
func (w *Workspace) slowly(spec *scenario) *Workspace {
	w.scenario.Helper()
	w.write("slow/catalog-info.yaml", testforge.ConsentingComponent("slow", `    actions:
      generate:
        command: [sh, -c, "sleep 15 && mkdir -p .gen && cp slow.txt .gen/a.txt"]
        inputs: [slow.txt]
        outputs: [.gen/]
        generates:
          - output: .gen/
            into: gen
            files: ["*.txt"]
`))
	content := nonce(spec)
	w.write("slow/slow.txt", content)
	w.write("slow/gen/a.txt", content)
	return w.committed("the slow generator and its copy")
}

// Code generation / The index is read once as a build begins: a change to it while the build runs is the next build's.
func TestTheIndexChangedWhileACheckRunsIsReadByTheNextBuild(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.generatingQueries("").slowly(spec)
	// Deleted by hand: tracked and missing.
	workspace.remove("slow/gen/a.txt")
	const slow = "//slow:custom.generate"
	running := workspace.start(of("slow/"), generates())
	running.started(slow)
	// While it runs, the index stops tracking it: a decision the next
	// build reads, and this one does not.
	spec.git(workspace.directory, "rm", "--cached", "--quiet", "slow/gen/a.txt")
	held := running.ended()
	spec.Expect(held.outcomeOf(slow)).To(Equal("rewritten"), held.diagnostics())
	spec.Expect(held.saysOf(slow)).To(ContainSubstring("slow/gen/a.txt"))
	// The control: the next build reads the index as it is now.
	next := workspace.build(of("slow/"), generates())
	spec.Expect(next.outcome()).To(Equal("SUCCESS"), next.diagnostics())
	spec.Expect(next.rewritesOf(slow)).To(BeEmpty())
}

// Code generation / A wait holds what the build's verdicts read of the index, not its bytes: git status rewriting it answers nothing.
func TestGitRewritingTheIndexWithTheSameEntriesAnswersNoWait(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.queriesWritten()
	workspace.committed("the generated queries")
	read := workspace.build(of("db"), generates())
	spec.Expect(read.outcome()).To(Equal("SUCCESS"), read.diagnostics())
	waiting := func(within time.Duration) ([]string, error) { return read.changedWithin(within) }
	// The index written again in another of git's formats, and git status
	// reading it: its bytes otherwise, its entries the same, and no file of
	// the working tree touched.
	index := filepath.Join(workspace.directory, ".git", "index")
	before, err := os.ReadFile(index)
	spec.Expect(err).NotTo(HaveOccurred())
	spec.git(workspace.directory, "update-index", "--index-version", "4")
	spec.git(workspace.directory, "status", "--short")
	after, err := os.ReadFile(index)
	spec.Expect(err).NotTo(HaveOccurred())
	spec.Expect(after).NotTo(Equal(before), "git did not write the index again, so this proves nothing")
	answered, err := waiting(5 * time.Second)
	spec.Expect(connect.CodeOf(err)).To(Equal(connect.CodeDeadlineExceeded), "a wait was answered by the index written again with the same entries: %v, %v", answered, err)
	// The controls: the rules of a sparse checkout, which say what the
	// verdict leaves out, changed; and the index no longer tracking a
	// file of the region, the working tree as it was.
	spec.git(workspace.directory, "sparse-checkout", "set", "--no-cone", "/*")
	changed, err := waiting(time.Minute)
	spec.Expect(err).NotTo(HaveOccurred())
	spec.Expect(changed).To(ContainElement(HaveSuffix(filepath.Join(".git", "index"))))
	spec.git(workspace.directory, "sparse-checkout", "disable")
	read = workspace.build(of("db"), generates())
	spec.Expect(read.outcome()).To(Equal("SUCCESS"), read.diagnostics())
	spec.git(workspace.directory, "rm", "--cached", "--quiet", sqlcModels)
	changed, err = waiting(time.Minute)
	spec.Expect(err).NotTo(HaveOccurred())
	spec.Expect(changed).To(ContainElement(HaveSuffix(filepath.Join(".git", "index"))))
}

// Code generation / Generate of the whole workspace is held to the projects its producers reach, and not refused for one no producer needs.
func TestGenerateIsRefusedOnlyWhereAProducerReachesAProjectThatCouldNotBePlanned(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.generatingQueries("")
	// A module that requires one no fetch can bring: its evaluation fails.
	workspace.write("broken/go.mod", "module example.com/broken\n\ngo 1.27\n\nrequire example.invalid/nothing v1.0.0\n")
	workspace.write("broken/go.sum", "example.invalid/nothing v1.0.0 h1:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=\nexample.invalid/nothing v1.0.0/go.mod h1:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=\n")
	workspace.write("broken/main.go", "package main\n\nimport _ \"example.invalid/nothing\"\n\nfunc main() {}")
	workspace.committed("a module that cannot be planned")
	// What a build of the whole workspace is refused for.
	built := workspace.build()
	spec.Expect(built.outcome()).To(Equal("BUILD_FAILURE"))
	spec.Expect(built.says()).To(ContainSubstring("could not be planned"))
	generated := workspace.build(generates())
	spec.Expect(generated.outcome()).To(Equal("SUCCESS"), generated.diagnostics())
	spec.Expect(generated.actions()).To(ContainElement(queries))
	// Pointed at the module, it is said why.
	pointed := workspace.build(of("broken/"), generates())
	spec.Expect(pointed.outcome()).To(Equal("BUILD_FAILURE"))
	spec.Expect(pointed.says()).To(SatisfyAll(ContainSubstring("could not be planned"), ContainSubstring("broken")))

	// The control: a producer that reads what the module builds reaches
	// it, and generate is refused, naming it.
	workspace.write("reader/catalog-info.yaml", testforge.ConsentingComponent("reader", `    actions:
      generate:
        command: [sh, -c, "mkdir -p .gen && echo read > .gen/read.txt"]
        inputs: ["//broken:go.compile"]
        outputs: [.gen/]
        generates:
          - output: .gen/
            into: gen
            files: ["*.txt"]
`))
	refused := workspace.build(generates())
	spec.Expect(refused.outcome()).To(Equal("BUILD_FAILURE"))
	spec.Expect(refused.says()).To(SatisfyAll(ContainSubstring("could not be planned"), ContainSubstring("broken")))
}

// Code generation / Several targets whose producers are in other Components, one of them read by an evaluation, are each generated, in either order, checked and fixed.
func TestSeveralTargetsAreEachGeneratedInEitherOrder(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.generatedTypeScript()
	// The TypeScript a Buf workspace in api generates into web, which
	// TypeScript's evaluation reads, kept by the checkout; and a second
	// region in another Component.
	workspace.write("web/catalog-info.yaml", strings.Replace(workspace.file("web/catalog-info.yaml"), "        by: component:api", "        by: component:api\n        checked-in: true", 1))
	workspace.write("lab/catalog-info.yaml", testforge.ConsentingComponent("lab", `    actions:
      generate:
        command: [sh, -c, "mkdir -p .gen && cp lab.txt .gen/lab.txt"]
        inputs: [lab.txt]
        outputs: [.gen/]
        generates:
          - output: .gen/
            into: gen
            files: ["*.txt"]
    generated:
      - directory: gen
        checked-in: true
`))
	workspace.write("lab/lab.txt", nonce(spec))
	const ts, lab = "//api:buf.generate/web", "//lab:custom.generate"
	for _, targets := range [][]string{{"web/packages/api/", "lab/"}, {"lab/", "web/packages/api/"}} {
		_ = os.RemoveAll(filepath.Join(workspace.directory, "web/packages/api/src/gen"))
		_ = os.RemoveAll(filepath.Join(workspace.directory, "lab/gen"))
		checked := workspace.build(of(targets...), generates())
		spec.Expect(checked.outcome()).To(Equal("BUILD_FAILURE"), "%v: %s", targets, checked.diagnostics())
		spec.Expect(checked.outcomeOf(ts)).To(Equal("rewritten"), "%v", targets)
		spec.Expect(checked.outcomeOf(lab)).To(Equal("rewritten"), "%v", targets)
		fixed := workspace.build(of(targets...), generates(), fixing())
		spec.Expect(fixed.outcome()).To(Equal("SUCCESS"), "%v: %s", targets, fixed.diagnostics())
		spec.Expect(fixed.actions()).To(ContainElements(ts, lab), "%v", targets)
		spec.Expect(workspace.has("web/packages/api/src/gen")).To(BeTrue(), "%v", targets)
		spec.Expect(workspace.has("lab/gen/lab.txt")).To(BeTrue(), "%v", targets)
	}
}

// changedWithin is what a wait for what the build read to change answers
// within so long: the paths that changed, or why it was not answered.
func (b *Build) changedWithin(within time.Duration) ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), within)
	defer cancel()
	answered, err := buildsAt(b.of.at).WaitSourceChanged(ctx, &buildv1.WaitSourceChangedRequest{BuildId: b.run.GetId()})
	return answered.GetSourceChanged().GetPaths(), err
}
