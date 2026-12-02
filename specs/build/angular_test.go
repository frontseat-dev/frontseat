package build_test

import (
	"strings"
	"testing"

	. "github.com/onsi/gomega"
)

// Each application of an Angular workspace is built by `ng build`, and
// each project tested by `ng test` on Vitest, on the grid, with the CLI of
// the package's own installation. Each action is observed, given the
// whole repository: what the CLI read, a module the application imports
// from above the package among it, keeps it, and nothing else does.

const (
	angularCompile = "//web:angular.compile/web"
	angularTest    = "//web:angular.test/web"
)

// Angular / An application is built by ng build and tested by ng test on Vitest, each kept by what the CLI read, a module above the package among it.
func TestAnApplicationIsBuiltAndTestedByTheAngularCLIEachKeptByWhatItRead(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	// The workspace as ng new writes it, npm named its package manager.
	workspace := spec.npmWorkspace("npm: {}, angular: {}, backstage: {}", "angular")
	// What this run reads is its own, so that its first build runs.
	workspace.write("shared/greeting.ts", workspace.file("shared/greeting.ts")+"\n// "+nonce(spec)+"\n")

	first := workspace.build(of(angularCompile, angularTest))
	spec.Expect(first.says()).To(BeEmpty())
	spec.Expect(first.outcome()).To(Equal("SUCCESS"), "%s\n%s\n%s\n%s", first.diagnostics(), first.printed("//web:npm.install"), first.printed(angularCompile), first.printed(angularTest))
	spec.Expect(first.outcomeOf(angularTest)).To(Equal("passed"))
	spec.Expect(first.cameFrom(angularCompile)).To(Equal("executed"))
	spec.Expect(first.cameFrom(angularTest)).To(Equal("executed"))
	again := workspace.build(of(angularCompile, angularTest))
	spec.Expect(again.cameFrom(angularCompile)).NotTo(Equal("executed"))
	spec.Expect(again.cameFrom(angularTest)).NotTo(Equal("executed"))

	// A file the CLI does not read changed, nothing runs again.
	workspace.write("docs/notes.md", "# Notes\n\nChanged, and read by nothing of the build: "+nonce(spec)+"\n")
	unrelated := workspace.build(of(angularCompile, angularTest)).succeeded()
	spec.Expect(unrelated.ranOnAWorker()).To(BeZero(), unrelated.ranSince(again))

	// The control: the module above the package that the application
	// imports changed, both run again, and the test that holds the title
	// to it fails, as ng test fails it.
	workspace.write("shared/greeting.ts", "export const greeting = 'grid';\n"+"// "+nonce(spec)+"\n")
	changed := workspace.build(of(angularCompile, angularTest))
	spec.Expect(changed.cameFrom(angularCompile)).To(Equal("executed"), changed.diagnostics())
	spec.Expect(changed.outcomeOf(angularCompile)).To(Equal("passed"), changed.diagnostics())
	spec.Expect(changed.cameFrom(angularTest)).To(Equal("executed"), changed.diagnostics())
	spec.Expect(changed.outcome()).To(Equal("TESTS_FAILED"), changed.diagnostics())
	spec.Expect(changed.printed(angularTest)).To(ContainSubstring("Hello, grid"))
}

// Angular / Tests in Karma are refused by name and alone: the test fails saying why, and the application is built.
func TestATestInKarmaIsRefusedAloneAndTheApplicationIsBuilt(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := spec.npmWorkspace("npm: {}, angular: {}, backstage: {}", "angular")
	workspace.write("shared/greeting.ts", workspace.file("shared/greeting.ts")+"\n// "+nonce(spec)+"\n")
	workspace.write("web/angular.json", strings.Replace(workspace.file("web/angular.json"), `"builder": "@angular/build:unit-test"`, `"builder": "@angular/build:karma"`, 1))

	// The control: the application alone is built.
	compiled := workspace.build(of(angularCompile))
	spec.Expect(compiled.outcome()).To(Equal("SUCCESS"), compiled.diagnostics())

	built := workspace.build(of(angularCompile, angularTest))
	spec.Expect(built.outcomeOf(angularCompile)).To(Equal("passed"), built.diagnostics())
	spec.Expect(built.outcomeOf(angularTest)).To(Equal("failed"), built.diagnostics())
	spec.Expect(built.cameFrom(angularTest)).To(Equal("daemon"))
	spec.Expect(built.saysOf(angularTest)).To(ContainSubstring("run in Karma"))
	var rules []string
	for _, diagnostic := range built.result(angularTest).GetDiagnostics() {
		rules = append(rules, diagnostic.GetRuleId())
	}
	spec.Expect(rules).To(Equal([]string{"angular/karma-not-served"}))
	// No test ran: the run is a build that failed, and not tests that
	// failed.
	spec.Expect(built.outcome()).To(Equal("BUILD_FAILURE"), built.diagnostics())
}
