package build_test

import (
	"context"
	"strings"
	"testing"
	"time"

	. "github.com/onsi/gomega"

	"github.com/frontseat-dev/frontseat/internal/testing/testmodule"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
	"github.com/frontseat-dev/frontseat/sdk/go/buildclient"
)

// The specs of Go a generator writes use a producer of the workspace's
// own, the SDK's generating example (sdk/plugin/examples/generating.rs):
// the directory lib holds a Go module and a generating.toml, whose action
// copies what lib/_template holds into lib/gen, every .go file of which
// is generated source. Nothing generated is in the checkout. The module
// lib ships for linux/amd64, and app, a module of its own, requires it.

// generatedInto is a workspace of the module lib, of which the generator
// writes each file given into lib/gen, and the module app that requires
// it, with a daemon that loads the generating example.
func (spec *scenario) generatedInto(generated map[string]string) *Workspace {
	spec.Helper()
	module, err := testmodule.SDKExample("generating")
	spec.Expect(err).NotTo(HaveOccurred())
	workspace := spec.goWorkspace(module)
	workspace.write("frontseat.yaml", "plugins: {go: {}, generating: {}, backstage: {}}\n")
	workspace.write("lib/catalog-info.yaml", "apiVersion: backstage.io/v1alpha1\nkind: Component\nmetadata: {name: lib}\nspec:\n  type: library\n  lifecycle: production\n  owner: team\n  frontseat:\n    platforms: [linux/amd64]\n")
	workspace.write("lib/go.mod", "module example.com/lib\n\ngo 1.27\n")
	workspace.write("lib/generating.toml", "into = \"gen\"\n")
	workspace.write("lib/lib.go", "// Package lib is written by hand.\npackage lib\n")
	for name, content := range generated {
		workspace.write("lib/_template/"+name, content)
	}
	workspace.write("app/go.mod", "module example.com/app\n\ngo 1.27\n\nrequire example.com/lib v0.0.0\n")
	workspace.write("app/main.go", "package main\n\nimport _ \"example.com/lib\"\n\nfunc main() {}\n")
	return workspace
}

// embedding is a generated file of the package gen that embeds a file
// written by hand beside it, beneath a directory whose name begins with
// a dot, and what app imports of it.
const embedding = "package gen\n\nimport _ \"embed\"\n\n//go:embed .well-known/x.txt\nvar Data string\n"

// Generated Go / A generated file that embeds a file written beside it is compiled with that file, in its module and in a module that requires it.
func TestAGeneratedFileThatEmbedsAFileWrittenBesideItIsCompiledWithThatFile(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := spec.generatedInto(map[string]string{"embedded.go": embedding})
	workspace.write("lib/gen/.well-known/x.txt", "written by hand\n")
	workspace.write("app/main.go", "package main\n\nimport \"example.com/lib/gen\"\n\nfunc main() { println(gen.Data) }\n")
	spec.Expect(workspace.has("lib/gen/embedded.go")).To(BeFalse())

	built := workspace.build(of("//lib:go.compile", "//app:go.compile"))
	spec.Expect(built.outcome()).To(Equal("SUCCESS"), built.diagnostics())
	spec.Expect(built.actions()).To(ContainElement("//lib:generating.generate"))
	spec.Expect(built.outcomeOf("//lib:go.compile")).To(Equal("passed"), built.diagnostics())
	spec.Expect(built.outcomeOf("//app:go.compile")).To(Equal("passed"), built.diagnostics())
	spec.Expect(workspace.has("lib/gen/embedded.go")).To(BeFalse())

	// The control: without the file, what embeds it does not compile,
	// as the go command fails it.
	workspace.remove("lib/gen/.well-known/x.txt")
	missing := workspace.build(of("//lib:go.compile"))
	spec.Expect(missing.outcome()).NotTo(Equal("SUCCESS"))
	spec.Expect(missing.diagnostics()).To(ContainSubstring("no matching files found"))
}

// hello is a program, and its test, that only the generator writes.
var hello = map[string]string{
	"cmd/hello/main.go":      "package main\n\nfunc main() { println(greeting()) }\n\nfunc greeting() string { return \"hello\" }\n",
	"cmd/hello/main_test.go": "package main\n\nimport \"testing\"\n\nfunc TestGreeting(t *testing.T) {\n\tif greeting() != \"hello\" {\n\t\tt.Fatal(greeting())\n\t}\n}\n",
}

// Generated Go / A program that only a generator writes is offered and packaged, and its test is planned and runs.
func TestAProgramOnlyAGeneratorWritesIsOfferedPackagedAndTested(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := spec.generatedInto(hello)

	tested := workspace.build(testsOnly())
	spec.Expect(tested.outcome()).To(Equal("SUCCESS"), tested.diagnostics())
	spec.Expect(tested.outcomeOf("//lib:go.test/gen/cmd/hello")).To(Equal("passed"), tested.diagnostics())

	packaged := workspace.build(production(), only("package"))
	spec.Expect(packaged.outcome()).To(Equal("SUCCESS"), packaged.diagnostics())
	spec.Expect(packaged.outcomeOf("//lib:go.package/hello-linux-amd64")).To(Equal("passed"), packaged.diagnostics())

	// The program is built to be run; where the daemon's platform is not
	// the workers', it is built and then refused as that.
	offered := workspace.runOf("//lib:go.run/hello")
	spec.Expect(offered.outcome() == "SUCCESS" || strings.Contains(offered.diagnostics(), "was built for the workers'")).To(BeTrue(), offered.diagnostics())

	// The control: a generator that writes no program offers none, and
	// plans neither its test nor its package.
	none := spec.generatedInto(map[string]string{"embedded.go": "package gen\n"})
	testedNone := none.build(testsOnly())
	spec.Expect(testedNone.actions()).NotTo(ContainElement(HavePrefix("//lib:go.test/gen/cmd")))
	packagedNone := none.build(production(), only("package"))
	spec.Expect(packagedNone.actions()).NotTo(ContainElement(HavePrefix("//lib:go.package/hello")))
	notOffered := none.runOf("//lib:go.run/hello")
	spec.Expect(notOffered.outcome()).NotTo(Equal("SUCCESS"))
	spec.Expect(notOffered.diagnostics()).NotTo(ContainSubstring("was built for the workers'"))
	spec.Expect(notOffered.diagnostics()).To(ContainSubstring("there is no program //lib:go.run/hello"))
}

// runOf asks the daemon to run a program and follows the build that
// makes it to its end, then stops the run: where the program is run is
// the daemon's machine, whose platform need not be the grid's.
func (w *Workspace) runOf(target string) *Build {
	w.scenario.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	run, err := w.daemon().Run(ctx, buildclient.RunRequest{Target: target})
	w.scenario.Expect(err).NotTo(HaveOccurred())
	defer func() { _, _ = run.Cancel(context.Background()) }()
	id, err := run.BuildID(ctx)
	w.scenario.Expect(err).NotTo(HaveOccurred())
	return (&Build{scenario: w.scenario, of: w, run: &buildv1.Build{Id: id}}).ended()
}
