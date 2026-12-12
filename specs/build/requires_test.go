package build_test

import (
	"testing"

	. "github.com/onsi/gomega"

	"github.com/frontseat-dev/frontseat/testsupport/testforge"
)

// Nobody writes what a project needs of another. Its ecosystem's own
// files already say it: a go.mod requires a module, a pom.xml depends on
// an artifact, a package.json on a package. A plugin reads that, and
// says of its own project what it can be required by.
//
// Where what one project requires is something another project of the
// workspace provides, the first is built with the second: it is handed
// the other's source, or what the other built, whichever its tool
// needs, placed where its tool looks. For a Go module that is the source
// of the module it requires.
//
// What nothing in the workspace provides comes from outside it.
//
// What a project's own repository provides is what it is given, whatever
// another repository provides by the same name. Where its own repository
// provides none, and two others do, it is refused, naming both.
//
// Because what is handed is known by its content, a change in what a
// project requires changes what requires it, and nothing else.
//
// You can always ask what a project requires, where that is said, and
// what provides it. Nothing is run to answer.
//
// The specs use the company's source. greet is a library; hello, beside
// it in the repository services, and gateway, in the repository platform,
// call it, and each says so on the fifth line of its go.mod. log is a
// library nothing requires. In the repository lab, outsider requires a
// module nothing in the company holds, and twins is two modules that go
// by one name.
// What a project requires / A module that requires another in the workspace is built with it.
func TestAModuleThatRequiresAnotherInTheWorkspaceIsBuiltWithIt(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	spec.workspaceOf("gateway").build().succeeded()
}

// What a project requires / A module that requires one beside it in its repository is built with it.
func TestAModuleThatRequiresOneBesideItInItsRepositoryIsBuiltWithIt(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	build := spec.workspaceOf("hello").build()

	spec.Expect(build.outcome()).To(Equal("SUCCESS"))
}

// What a project requires / What a project requires is said with the line that says it, the version its lock resolves it to, and what provides it.
func TestWhatAProjectRequiresIsSaidWithTheLineThatSaysItTheVersionItsLockResolvesItToAndWhatProvidesIt(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.workspaceOf("gateway")

	spec.Expect(workspace.requires("platform/gateway")).To(Equal([]Requirement{{
		what:       "go:example.com/greet",
		saidAt:     "platform/gateway/go.mod:5",
		at:         "v0.0.0",
		providedBy: "services/greet",
	}}))
}

// What a project requires / What nothing in the workspace provides is from outside it.
func TestWhatNothingInTheWorkspaceProvidesIsFromOutsideIt(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.workspaceOf("outsider")

	spec.Expect(workspace.requires("lab/outsider")).To(Equal([]Requirement{{
		what:       "go:example.com/elsewhere",
		saidAt:     "lab/outsider/go.mod:5",
		at:         "v1.0.0",
		providedBy: "outside the workspace",
	}}))
}

// What a project requires / A change in what a project requires changes what requires it.
func TestAChangeInWhatAProjectRequiresChangesWhatRequiresIt(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.workspaceOf("gateway")
	before := workspace.build()

	workspace.write("services/greet/greet.go", "package greet\n\n// Hello is a greeting.\nfunc Hello() string { return \"good day\" }")
	after := workspace.build()

	spec.Expect(after.action("//platform/gateway:go.compile")).NotTo(Equal(before.action("//platform/gateway:go.compile")))
}

// What a project requires / A change in what a project requires changes nothing that does not require it.
func TestAChangeInWhatAProjectRequiresChangesNothingThatDoesNotRequireIt(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.workspaceOf("gateway").add("log")
	before := workspace.build()

	workspace.write("services/greet/greet.go", "package greet\n\n// Hello is a greeting.\nfunc Hello() string { return \"good day\" }")
	after := workspace.build()

	spec.Expect(after.action("//platform/log:go.compile")).To(Equal(before.action("//platform/log:go.compile")))
}

// What a project requires / A change in the tests of what a project requires changes nothing that requires it.
func TestAChangeInTheTestsOfWhatAProjectRequiresChangesNothingThatRequiresIt(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.workspaceOf("gateway")
	before := workspace.build()

	workspace.write("services/greet/greet_test.go", "package greet\n\nimport \"testing\"\n\nfunc TestHello(t *testing.T) {\n\tif Hello() == \"\" {\n\t\tt.Fatal(\"no greeting\")\n\t}\n}")
	after := workspace.build()

	spec.Expect(after.action("//platform/gateway:go.compile")).To(Equal(before.action("//platform/gateway:go.compile")))
}

// What a project requires / Two projects of one repository that provide the same thing are refused, naming both.
func TestTwoProjectsOfOneRepositoryThatProvideTheSameThingAreRefusedNamingBoth(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	build := spec.workspaceOf("twins").build()

	spec.Expect(build.says()).To(ContainSubstring("go:example.com/twin is provided by lab/twins/one (go) and lab/twins/two (go)"))
}

// ownGreet gives gateway a module of its own repository that goes by
// greet's name, nested in its directory, and has gateway call what only
// that one has: hello, in services, calls what only services' greet has.
func ownGreet(workspace *Workspace) *Workspace {
	workspace.write("platform/gateway/greet/go.mod", "module example.com/greet\n\ngo 1.27\n")
	workspace.write("platform/gateway/greet/greet.go", "package greet\n\n// Platform is the platform's own greeting.\nfunc Platform() string { return \"platform\" }")
	return workspace.write("platform/gateway/main.go", "package main\n\nimport \"example.com/greet\"\n\nfunc main() { println(greet.Platform()) }")
}

// What a project requires / What two repositories each provide is provided to each by its own.
func TestWhatTwoRepositoriesEachProvideIsProvidedToEachByItsOwn(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := ownGreet(spec.workspaceOf("hello", "gateway"))

	spec.Expect(workspace.requires("platform/gateway")).To(Equal([]Requirement{{
		what: "go:example.com/greet", saidAt: "platform/gateway/go.mod:5", at: "v0.0.0", providedBy: "platform/gateway/greet",
	}}))
	spec.Expect(workspace.requires("services/hello")).To(Equal([]Requirement{{
		what: "go:example.com/greet", saidAt: "services/hello/go.mod:5", at: "v0.0.0", providedBy: "services/greet",
	}}))
	// Each compiles only against its own repository's greet.
	built := workspace.build().succeeded()
	spec.Expect(built.outcomeOf("//platform/gateway:go.compile")).To(Equal("passed"))
	spec.Expect(built.outcomeOf("//services/hello:go.compile")).To(Equal("passed"))
}

// What a project requires / What its own repository does not provide and two others do is refused, naming both.
func TestWhatItsOwnRepositoryDoesNotProvideAndTwoOthersDoIsRefusedNamingBoth(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := ownGreet(spec.workspaceOf("hello", "gateway", "outsider"))
	workspace.write("lab/outsider/go.mod", "module example.com/outsider\n\ngo 1.27\n\nrequire example.com/greet v0.0.0\n")

	spec.Expect(workspace.build().says()).To(ContainSubstring("go:example.com/greet, which lab/outsider (go) requires, is provided by platform/gateway/greet (go) and services/greet (go) and by no project of its own repository"))
}

// A local replace names a module of the consumer's repository by its
// directory. The consumer is compiled and tested with that module's source,
// and with that of a module it requires through another, as its tidy go.mod
// lists it, though neither version could be downloaded.
func TestGoBuildsWithVerifiedLocalReplacements(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	w := spec.goWorkspace()
	w.write("leaf/go.mod", "module local/leaf\n\ngo 1.27")
	w.write("leaf/leaf.go", "package leaf\nconst Message = \"hello\"")
	w.write("middle/go.mod", "module example.org/middle\n\ngo 1.27\nrequire local/leaf v0.0.0\nreplace local/leaf => ../leaf")
	w.write("middle/middle.go", "package middle\nimport \"local/leaf\"\nconst Message = leaf.Message")
	w.write("app/go.mod", "module example.org/app\n\ngo 1.27\nrequire example.org/middle v0.0.0\nrequire local/leaf v0.0.0 // indirect\nreplace (\nexample.org/middle => ../middle\nlocal/leaf => ../leaf\n)")
	w.write("app/go.sum", "example.org/middle v0.0.0 h1:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=")
	w.write("app/main.go", "package main\nimport \"example.org/middle\"\nfunc main() { println(middle.Message) }")
	w.write("app/expected.txt", "hello")
	w.write("app/main_test.go", "package main\nimport ( _ \"embed\"; \"strings\"; \"testing\"; \"example.org/middle\" )\n//go:embed expected.txt\nvar expected string\nfunc TestReplacement(t *testing.T) { if middle.Message != strings.TrimSpace(expected) { t.Fatal(middle.Message) } }")
	w.build(of("//app:go.compile")).succeeded()
	w.build(of("//app:go.test/."), testsOnly()).succeeded()
}

// A module fetched from outside may require what its consumer replaces by
// a directory of its repository: cobra requires mousetrap, which the
// consumer replaces, though its go.sum still locks it. Nothing is fetched of
// mousetrap, and the consumer is built and tested with what it fetched.
func TestAFetchedModuleIsBuiltWithWhatItsConsumerReplacesByADirectory(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	w := spec.goWorkspace()
	w.write("mousetrap/go.mod", "module github.com/inconshreveable/mousetrap\n\ngo 1.27\n")
	w.write("mousetrap/mousetrap.go", "package mousetrap\n\nfunc StartedByExplorer() bool { return false }\n")
	w.write("cli/go.mod", "module example.org/cli\n\ngo 1.27\n\nrequire github.com/spf13/cobra v1.8.1\n\nrequire (\n\tgithub.com/inconshreveable/mousetrap v1.1.0 // indirect\n\tgithub.com/spf13/pflag v1.0.5 // indirect\n)\n\nreplace github.com/inconshreveable/mousetrap => ../mousetrap\n")
	w.write("cli/go.sum", testforge.ToolLock)
	w.write("cli/main.go", "package main\n\nimport \"github.com/spf13/cobra\"\n\nfunc main() { _ = (&cobra.Command{Use: \"cli\"}).Execute() }\n")
	w.write("cli/main_test.go", "package main\n\nimport (\n\t\"testing\"\n\n\t\"github.com/spf13/cobra\"\n)\n\nfunc TestUse(t *testing.T) {\n\tif (&cobra.Command{Use: \"cli\"}).Name() != \"cli\" {\n\t\tt.Fatal(\"no name\")\n\t}\n}\n")
	built := w.build(of("//cli:go.compile", "//cli:go.test/."))
	built.succeeded()
	spec.Expect(spec.fetches(built)).NotTo(ContainElement(ContainSubstring("mousetrap")))
	spec.Expect(spec.fetches(built)).To(ContainElement(ContainSubstring("github.com/spf13/cobra@v1.8.1")))
	w.build(of("//cli:go.test/."), testsOnly()).succeeded()
}
