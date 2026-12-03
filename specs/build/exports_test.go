package build_test

import (
	"testing"

	. "github.com/onsi/gomega"
)

// exported is a workspace of one project whose compile runs script and
// exports what line says (sdk/plugin/examples/evaluating.rs): `export
// <directory>` a path, `reported <directory>` the files beneath it the
// lines `made <path>` it prints name; and whose consume, given that
// export and what site/** selects, prints each file it was given beneath
// the directory.
func exported(spec *scenario, line, script string) *Workspace {
	spec.Helper()
	workspace := evaluatingWorkspace(spec)
	workspace.write("app/evaluating.txt", line+" "+script+" # "+nonce(spec)+"\n")
	return workspace
}

const (
	exporter = "//app:evaluating.compile"
	consumer = "//app:evaluating.compile/consume"
)

// What an action exports as a path is handed by its name to what reads
// the export, each file at its place. The control: a compile that does
// not leave the path it exports fails, naming it, and what reads it is
// not run.
func TestAnExportedDirectoryIsHandedByItsName(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	built := exported(spec, "export site/dist", "mkdir -p site/dist/css && echo a > site/dist/a.txt && echo c > site/dist/css/c.txt").build(of("app/")).succeeded()
	spec.Expect(built.printed(consumer)).To(Equal("./a.txt: a\n./css/c.txt: c\nconsumed"), built.diagnostics())

	unmade := exported(spec, "export site/dist", "true").build(of("app/"))
	spec.Expect(unmade.outcomeOf(exporter)).To(Equal("failed"), unmade.diagnostics())
	spec.Expect(unmade.saysOf(exporter)).To(ContainSubstring("site/dist"))
	spec.Expect(unmade.outcomeOf(consumer)).To(Equal("skipped"), unmade.diagnostics())
}

// What an action exports of what its tool reports is the files the
// report names, and nothing else it left there. The controls: a report
// that names what is not beneath the directory fails the action, naming
// it; and one that names nothing hands nothing.
func TestAReportedExportHandsOnlyWhatTheToolReported(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	made := "mkdir -p out && echo a > out/a.out && echo b > out/b.tmp"
	built := exported(spec, "reported out", made+" && echo made out/a.out").build(of("app/")).succeeded()
	spec.Expect(built.printed(consumer)).To(Equal("./a.out: a\nconsumed"), built.diagnostics())

	outside := exported(spec, "reported out", made+" && echo made ../x").build(of("app/"))
	spec.Expect(outside.outcomeOf(exporter)).To(Equal("failed"), outside.diagnostics())
	spec.Expect(outside.saysOf(exporter)).To(ContainSubstring(`"../x"`))

	none := exported(spec, "reported out", made).build(of("app/")).succeeded()
	spec.Expect(none.printed(consumer)).To(Equal("consumed"), none.diagnostics())
}

// What an action exports is what its run left, never what the checkout
// holds at the place: a stale copy there is neither given to the action
// nor handed to what reads the export, though what reads it selects
// site/** too. The control: the run's own file is handed.
func TestAnExportIsNeverTakenFromTheCheckout(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := exported(spec, "export site/dist", "ls site/dist 2>/dev/null; mkdir -p site/dist && echo fresh > site/dist/a.txt")
	workspace.write("app/site/dist/stale.txt", "stale\n")
	workspace.write("app/site/dist/old.html", "old\n")
	built := workspace.build(of("app/")).succeeded()
	spec.Expect(built.printed(exporter)).NotTo(ContainSubstring("stale"), built.diagnostics())
	spec.Expect(built.printed(consumer)).To(Equal("./a.txt: fresh\nconsumed"), built.diagnostics())
}

// What the repository holds at a place an action exports is source to
// every action that neither exports it nor is handed it, read as its own
// tool would read it: a Go program that embeds site/dist builds from what
// the checkout holds there, which keeps it. The guard, that neither what
// exports the place nor what is handed the export is given that copy, is
// TestAnExportIsNeverTakenFromTheCheckout.
func TestWhatTheCheckoutHoldsWhereAnActionExportsIsSourceToEveryOtherAction(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := exported(spec, "export site/dist", "mkdir -p site/dist && echo fresh > site/dist/index.html")
	workspace.write("frontseat.yaml", "plugins: {evaluating: {}, go: {}}\n")
	workspace.write("app/go.mod", "module example.com/site\n\ngo 1.27\n")
	workspace.write("app/main.go", "package main\n\nimport \"embed\"\n\n//go:embed site/dist\nvar site embed.FS\n\nfunc main() {\n\tread, _ := site.ReadFile(\"site/dist/index.html\")\n\tprint(string(read))\n}\n")
	workspace.write("app/site/dist/index.html", "committed\n")
	built := workspace.build(of("app/"), only("compile")).succeeded()
	spec.Expect(built.outcomeOf("//app:go.compile")).To(Equal("passed"), built.diagnostics())
	spec.Expect(built.printed(consumer)).To(Equal("./index.html: fresh\nconsumed"), built.diagnostics())
}

// What a project is handed of another's export, placed where the
// checkout holds the export's place, is the export alone: app, whose
// compile selects site/dist/** and is handed what app/site provides at
// app/site's root, prints app/site's fresh build and nothing the
// checkout holds there. The control: app not handed it reads the
// checkout at site/dist as it is.
func TestAnExportHandedToAnotherProjectIsWhatItIsGivenAtItsPlace(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	for name, c := range map[string]struct{ line, want string }{
		"handed":                  {"show site/dist app/site\nrequires app/site", "./index.html: fresh\nconsumed"},
		"the control: not handed": {"show site/dist", "./index.html: committed\n./old.html: old\nconsumed"},
	} {
		workspace := evaluatingWorkspace(spec)
		workspace.write("app/site/evaluating.txt", "export dist mkdir -p dist && echo fresh > dist/index.html # "+nonce(spec)+"\n")
		workspace.write("app/site/dist/index.html", "committed\n")
		workspace.write("app/site/dist/old.html", "old\n")
		workspace.write("app/evaluating.txt", c.line+"\n# "+nonce(spec)+"\n")
		built := workspace.build().succeeded()
		spec.Expect(built.printed("//app:evaluating.compile")).To(Equal(c.want), name+"\n"+built.diagnostics())
	}
}
