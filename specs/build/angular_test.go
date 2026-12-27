package build_test

import (
	"strings"
	"testing"

	. "github.com/onsi/gomega"
)

// Each application of an Angular workspace is built by `ng build`, and
// each project tested by `ng test` on Vitest, on the grid, with the CLI of
// the package's own installation. The build includes shared modules above the package.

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

	// The application is built, and its test run, by a build and a
	// test of the workspace.
	both := func() (*Build, *Build) { return workspace.builtAndTested(angularCompile, angularTest) }
	first, firstTested := both()
	spec.Expect(first.says()).To(BeEmpty())
	spec.Expect(first.outcome()).To(Equal("SUCCESS"), "%s\n%s\n%s", first.diagnostics(), first.printed("//web:npm.install"), first.printed(angularCompile))
	spec.Expect(firstTested.outcome()).To(Equal("SUCCESS"), "%s\n%s", firstTested.diagnostics(), firstTested.printed(angularTest))
	spec.Expect(firstTested.outcomeOf(angularTest)).To(Equal("passed"))
	spec.Expect(first.cameFrom(angularCompile)).To(Equal("executed"))
	spec.Expect(firstTested.cameFrom(angularTest)).To(Equal("executed"))
	again, againTested := both()
	spec.Expect(again.cameFrom(angularCompile)).NotTo(Equal("executed"))
	spec.Expect(againTested.cameFrom(angularTest)).NotTo(Equal("executed"))

	workspace.write("docs/notes.md", "# Notes\n\nChanged, and read by nothing of the build: "+nonce(spec)+"\n")
	again.afterUnreadChange(of(angularCompile))
	againTested.afterUnreadChange(of(angularTest), testsOnly())

	// The control: the module above the package that the application
	// imports changed, both run again, and the test that holds the title
	// to it fails, as ng test fails it.
	workspace.write("shared/greeting.ts", "export const greeting = 'grid';\n"+"// "+nonce(spec)+"\n")
	changed, changedTested := both()
	spec.Expect(changed.cameFrom(angularCompile)).To(Equal("executed"), changed.diagnostics())
	spec.Expect(changed.outcomeOf(angularCompile)).To(Equal("passed"), changed.diagnostics())
	spec.Expect(changedTested.cameFrom(angularTest)).To(Equal("executed"), changedTested.diagnostics())
	spec.Expect(changedTested.outcome()).To(Equal("TESTS_FAILED"), changedTested.diagnostics())
	spec.Expect(changedTested.printed(angularTest)).To(ContainSubstring("Hello, grid"))
}

// Angular / Whether tests ran is what Vitest's own JUnit report says, and a
// project of no test file fails, as ng test fails it, before Vitest runs:
// the builder refuses it and writes no report. The control is the
// project with its test file, which passes, its report read.
func TestAProjectOfNoTestFileFailsAsNgTestFailsIt(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := spec.npmWorkspace("npm: {}, angular: {}, backstage: {}", "angular")
	tested := workspace.build(of(angularTest), testsOnly())
	spec.Expect(tested.outcomeOf(angularTest)).To(Equal("passed"), "%s\n%s", tested.diagnostics(), tested.printed(angularTest))

	workspace.remove("web/src/app/app.spec.ts")
	none := workspace.build(of(angularTest), testsOnly())
	spec.Expect(none.cameFrom(angularTest)).To(Equal("executed"), none.diagnostics())
	spec.Expect(none.outcomeOf(angularTest)).To(Equal("failed"), none.diagnostics())
	spec.Expect(none.printed(angularTest)).To(ContainSubstring("No tests found"))
}

// Angular / Tests in Karma are refused by name and alone: the test fails saying why, and the application is built.
func TestATestInKarmaIsRefusedAloneAndTheApplicationIsBuilt(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := spec.npmWorkspace("npm: {}, angular: {}, backstage: {}", "angular")
	workspace.write("shared/greeting.ts", workspace.file("shared/greeting.ts")+"\n// "+nonce(spec)+"\n")
	config := workspace.file("web/angular.json")
	workspace.write("web/angular.json", strings.Replace(config, `"builder": "@angular/build:unit-test"`, `"builder": "@angular/build:karma"`, 1))

	// The control: the application alone is built.
	compiled := workspace.build(of(angularCompile))
	spec.Expect(compiled.outcome()).To(Equal("SUCCESS"), compiled.diagnostics())

	built := workspace.build(of(angularTest), testsOnly())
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

	// Use the same target with a runner selected by a chain of defaults.
	const unit = `"builder": "@angular/build:unit-test"`
	workspace.write("web/angular.json", strings.Replace(config, unit, unit+`,
        "defaultConfiguration": "browser, common",
        "configurations": {"browser":{"runner":"karma"}, "common":{"watch":false}}`, 1))
	defaulted := workspace.build(of(angularTest), testsOnly())
	spec.Expect(defaulted.saysOf(angularTest)).To(ContainSubstring("run in Karma"), defaulted.diagnostics())
}

// Angular / The CLI owns the configurations used to build the app and run its
// unit tests. A plain TypeScript project in the same solution is still checked.
func TestAngularAndTypeScriptEachBuildTheirOwnConfigurations(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := spec.npmWorkspace("npm: {}, angular: {}, typescript: {}, backstage: {}", "angular", "typescript")
	workspace.write("shared/greeting.ts", workspace.file("shared/greeting.ts")+"\n// "+nonce(spec)+"\n")

	angular := workspace.build()
	spec.Expect(angular.outcome()).To(Equal("SUCCESS"), angular.diagnostics())
	spec.Expect(angular.actions()).To(ContainElement(angularCompile))
	spec.Expect(workspace.build(testsOnly()).actions()).To(ContainElement(angularTest))
	spec.Expect(angular.actions()).NotTo(ContainElement(typescriptCompile))
	const check = "//web:typescript.check"
	spec.Expect(angular.actions()).NotTo(ContainElement(check))

	solution := workspace.file("web/tsconfig.json")
	workspace.write("web/tsconfig.json", strings.Replace(solution, `"references": [`, `"references": [{"path": "./tsconfig.tools.json"},`, 1))
	workspace.write("web/tsconfig.tools.json", `{"compilerOptions":{"noEmit":true,"outDir":"../../unused"},"include":["tools/**/*.ts"]}`)
	empty := workspace.build()
	spec.Expect(empty.outcome()).To(Equal("SUCCESS"), empty.diagnostics())
	spec.Expect(empty.actions()).NotTo(ContainElement(check))

	workspace.write("web/tools/check.ts", "export const answer: number = 42;")
	good := workspace.build(of(check))
	spec.Expect(good.outcome()).To(Equal("SUCCESS"), good.diagnostics())
	spec.Expect(good.actions()).To(ContainElement(check))

	workspace.write("web/tools/check.ts", "export const answer: number = 'wrong';")
	bad := workspace.build(of(check))
	spec.Expect(bad.outcome()).To(Equal("BUILD_FAILURE"), bad.diagnostics())
	spec.Expect(bad.printed(check)).To(ContainSubstring("TS2322"))
}

// Angular / A copy into src/assets outside Angular is advisory even when
// the grid answers from its cache. Reading the copier never executes it.
func TestAnAngularAssetCopyWarnsWithoutFailing(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	w := spec.npmWorkspace("npm: {}, angular: {}", "angular")
	w.write("web/package.json", strings.Replace(w.file("web/package.json"), `"build": "ng build"`, `"build": "node scripts/copy-assets.js && ng build"`, 1))
	const script = "web/scripts/copy-assets.js"
	const check = "//web:angular.lint/assets"
	w.write(script, "throw Error('do not run');\nfs.cpSync(input, 'src/assets/icons');\n")
	for range 2 {
		built := w.build(of(check))
		spec.Expect(built.outcome()).To(Equal("SUCCESS"), built.diagnostics())
		spec.Expect(built.saysOf(check)).To(ContainSubstring("warning: scripts/copy-assets.js"))
		spec.Expect(built.saysOf(check)).To(ContainSubstring("generates"))
	}
	w.write(script, "fs.cpSync(input, 'dist/icons');\n")
	clean := w.build(of(check))
	spec.Expect(clean.outcome()).To(Equal("SUCCESS"), clean.diagnostics())
	spec.Expect(clean.saysOf(check)).To(BeEmpty())
}
