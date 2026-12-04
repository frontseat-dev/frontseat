package build_test

import (
	"strings"
	"testing"

	. "github.com/onsi/gomega"
)

// brokenGenerator is the workspace of generated Go, its schema made
// malformed, beside a module of its own, tool, that requires nothing
// generated: the generator fails before the module it writes into, which
// app requires, can be planned.
func (spec *scenario) brokenGenerator() *Workspace {
	spec.Helper()
	workspace := spec.generatedGo()
	workspace.write("tool/go.mod", "module example.com/tool\n\ngo 1.27\n")
	workspace.write("tool/main.go", "package main\n\nfunc main() {}\n")
	workspace.write("api/hello/v1/hello.proto", "syntax = \"proto3\";\nmessage {")
	return workspace
}

// A project that could not be planned / A build of what reaches no such project is planned and passes; one of what requires it fails, naming the generator that failed.
func TestABuildThatReachesNoProjectThatCouldNotBePlannedPassesAndOneThatRequiresItFailsNamingWhy(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := spec.brokenGenerator()

	apart := workspace.build(of("./tool"), only("compile"))
	spec.Expect(apart.outcome()).To(Equal("SUCCESS"), apart.diagnostics())
	spec.Expect(apart.outcomeOf("//tool:go.compile")).To(Equal("passed"))

	// The control: app requires the module the generator writes into.
	reaching := workspace.build(of("./app"), only("compile"))
	spec.Expect(reaching.outcome()).NotTo(Equal("SUCCESS"))
	spec.Expect(reaching.actions()).To(BeEmpty())
	spec.Expect(reaching.diagnostics()).To(And(ContainSubstring("api/gen/go"), ContainSubstring("//api:buf.generate")))
}

// A project that could not be planned / A program that reaches no such project is run; one that requires it is refused, naming the generator that failed.
func TestAProgramThatReachesNoProjectThatCouldNotBePlannedRunsAndOneThatRequiresItIsRefused(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := spec.brokenGenerator()

	// Where the daemon's platform is not the workers', the program is
	// built and then refused as that.
	apart := workspace.runOf("//tool:go.run/tool")
	spec.Expect(apart.outcome() == "SUCCESS" || strings.Contains(apart.diagnostics(), "was built for the workers'")).To(BeTrue(), apart.diagnostics())

	// The control: app's program requires the module the generator
	// writes into.
	reaching := workspace.runOf("//app:go.run/application")
	spec.Expect(reaching.outcome()).NotTo(Equal("SUCCESS"))
	spec.Expect(reaching.diagnostics()).To(And(ContainSubstring("api/gen/go"), ContainSubstring("//api:buf.generate")))
}
