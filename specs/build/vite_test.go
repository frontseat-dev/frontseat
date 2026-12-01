package build_test

import (
	"testing"

	. "github.com/onsi/gomega"
)

// A package of Vite and its configuration is built by `vite build`, and
// one of Vitest tested by its test script once, on the grid, with what
// its own installation holds. The configuration is a program: each action
// is observed, given the whole repository, and what Vite and Vitest read,
// a module the configuration imports from above the package among it,
// keeps it, and nothing else does.

const (
	viteCompile = "//web:vite.compile"
	viteTest    = "//web:vite.test"
)

// Vite / A package is built by vite build and tested by Vitest, each kept by what its configuration read, a module above the package among it.
func TestAPackageIsBuiltByViteAndTestedByVitestEachKeptByWhatItsConfigurationRead(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := spec.npmWorkspace("npm: {}, vite: {}, backstage: {}", "vite")
	// What this run reads is its own, so that its first build runs.
	workspace.write("web/src/greet.ts", workspace.file("web/src/greet.ts")+"\n// "+nonce(spec)+"\n")

	first := workspace.build(of(viteCompile, viteTest))
	spec.Expect(first.says()).To(BeEmpty())
	spec.Expect(first.outcome()).To(Equal("SUCCESS"), "%s\n%s\n%s", first.diagnostics(), first.printed(viteCompile), first.printed(viteTest))
	spec.Expect(first.outcomeOf(viteTest)).To(Equal("passed"))
	spec.Expect(first.cameFrom(viteCompile)).To(Equal("executed"))
	spec.Expect(first.cameFrom(viteTest)).To(Equal("executed"))
	again := workspace.build(of(viteCompile, viteTest))
	spec.Expect(again.cameFrom(viteCompile)).NotTo(Equal("executed"))
	spec.Expect(again.cameFrom(viteTest)).NotTo(Equal("executed"))

	// A file neither reads changed, nothing runs again.
	workspace.write("docs/notes.md", "# Notes\n\nChanged, and read by nothing of the build: "+nonce(spec)+"\n")
	unrelated := workspace.build(of(viteCompile, viteTest)).succeeded()
	spec.Expect(unrelated.ranOnAWorker()).To(BeZero(), unrelated.diagnostics())

	// The control: the module above the package, which the configuration
	// imports, changed, both run again, and the test that holds the
	// greeting to it fails, as Vitest fails it.
	workspace.write("shared/greeting.ts", "export const greeting = \"hi\";\n"+"// "+nonce(spec)+"\n")
	changed := workspace.build(of(viteCompile, viteTest))
	spec.Expect(changed.cameFrom(viteCompile)).To(Equal("executed"), changed.diagnostics())
	spec.Expect(changed.outcomeOf(viteCompile)).To(Equal("passed"), changed.diagnostics())
	spec.Expect(changed.cameFrom(viteTest)).To(Equal("executed"), changed.diagnostics())
	spec.Expect(changed.outcome()).To(Equal("TESTS_FAILED"), changed.diagnostics())
	spec.Expect(changed.printed(viteTest)).To(ContainSubstring("hi grid"))
}

// Vite / A snapshot that is not there fails a Vitest test, as it fails in CI, and one that is there passes it.
func TestASnapshotThatIsNotThereFailsAVitestTest(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := spec.npmWorkspace("npm: {}, vite: {}, backstage: {}", "vite")
	// Vitest writes a snapshot that is not there, and passes, unless it
	// is told it runs in CI: on the grid what it wrote is kept nowhere,
	// and the test would pass for ever with nothing held.
	workspace.write("web/src/snapshot.test.ts", "import { expect, test } from \"vitest\";\n\ntest(\"is held to its snapshot\", () => {\n  expect({ greeting: \"hello\" }).toMatchSnapshot();\n});\n")
	missing := workspace.build(of(viteTest))
	spec.Expect(missing.cameFrom(viteTest)).To(Equal("executed"), missing.diagnostics())
	spec.Expect(missing.outcome()).To(Equal("TESTS_FAILED"), "%s\n%s", missing.diagnostics(), missing.printed(viteTest))

	// The control: the snapshot written, as Vitest writes it, passes.
	workspace.write("web/src/__snapshots__/snapshot.test.ts.snap", "// Vitest Snapshot v1, https://vitest.dev/guide/snapshot.html\n\nexports[`is held to its snapshot 1`] = `\n{\n  \"greeting\": \"hello\",\n}\n`;\n")
	held := workspace.build(of(viteTest))
	spec.Expect(held.outcome()).To(Equal("SUCCESS"), "%s\n%s", held.diagnostics(), held.printed(viteTest))
}
