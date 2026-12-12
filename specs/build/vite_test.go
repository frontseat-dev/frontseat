package build_test

import (
	"slices"
	"strings"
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

	// The package is built, and its test run, by a build and a test of
	// the workspace.
	both := func() (*Build, *Build) { return workspace.builtAndTested(viteCompile, viteTest) }
	first, firstTested := both()
	spec.Expect(first.says()).To(BeEmpty())
	spec.Expect(first.outcome()).To(Equal("SUCCESS"), "%s\n%s", first.diagnostics(), first.printed(viteCompile))
	spec.Expect(firstTested.outcome()).To(Equal("SUCCESS"), "%s\n%s", firstTested.diagnostics(), firstTested.printed(viteTest))
	spec.Expect(firstTested.outcomeOf(viteTest)).To(Equal("passed"))
	spec.Expect(first.cameFrom(viteCompile)).To(Equal("executed"))
	spec.Expect(firstTested.cameFrom(viteTest)).To(Equal("executed"))
	again, againTested := both()
	spec.Expect(again.cameFrom(viteCompile)).NotTo(Equal("executed"))
	spec.Expect(againTested.cameFrom(viteTest)).NotTo(Equal("executed"))

	// A file neither reads changed, nothing runs again.
	workspace.write("docs/notes.md", "# Notes\n\nChanged, and read by nothing of the build: "+nonce(spec)+"\n")
	unrelated, unrelatedTested := both()
	unrelated.ranNothingSince(again)
	unrelatedTested.ranNothingSince(againTested)

	// The control: the module above the package, which the configuration
	// imports, changed, both run again, and the test that holds the
	// greeting to it fails, as Vitest fails it.
	workspace.write("shared/greeting.ts", "export const greeting = \"hi\";\n"+"// "+nonce(spec)+"\n")
	changed, changedTested := both()
	spec.Expect(changed.cameFrom(viteCompile)).To(Equal("executed"), changed.diagnostics())
	spec.Expect(changed.outcomeOf(viteCompile)).To(Equal("passed"), changed.diagnostics())
	spec.Expect(changedTested.cameFrom(viteTest)).To(Equal("executed"), changedTested.diagnostics())
	spec.Expect(changedTested.outcome()).To(Equal("TESTS_FAILED"), changedTested.diagnostics())
	spec.Expect(changedTested.printed(viteTest)).To(ContainSubstring("hi grid"))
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
	missing := workspace.build(of(viteTest), testsOnly())
	spec.Expect(missing.cameFrom(viteTest)).To(Equal("executed"), missing.diagnostics())
	spec.Expect(missing.outcome()).To(Equal("TESTS_FAILED"), "%s\n%s", missing.diagnostics(), missing.printed(viteTest))

	// The control: the snapshot written, as Vitest writes it, passes.
	workspace.write("web/src/__snapshots__/snapshot.test.ts.snap", "// Vitest Snapshot v1, https://vitest.dev/guide/snapshot.html\n\nexports[`is held to its snapshot 1`] = `\n{\n  \"greeting\": \"hello\",\n}\n`;\n")
	held := workspace.build(of(viteTest), testsOnly())
	spec.Expect(held.outcome()).To(Equal("SUCCESS"), "%s\n%s", held.diagnostics(), held.printed(viteTest))
}

// Vite / Whether Vitest ran tests is what its own JUnit report says: a run
// of no test file, which Vitest passes as it is told, is idle, and a run
// of it alone ends NO_TESTS_FOUND, kept as a passing run is. The control
// is the package with its test file, which passes.
func TestAVitestRunOfNoTestFileIsIdle(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := vitestPassing(spec)
	workspace.remove("web/src/greet.test.ts")
	// With no test file, the runner still reads its configuration.
	const config = "web/vite.config.ts"
	workspace.write(config, workspace.file(config)+"\n// "+nonce(spec)+"\n")
	none := workspace.build(of(viteTest), testsOnly())
	spec.Expect(none.cameFrom(viteTest)).To(Equal("executed"), none.diagnostics())
	spec.Expect(none.outcomeOf(viteTest)).To(Equal("idle"), "%s\n%s", none.diagnostics(), none.printed(viteTest))
	spec.Expect(none.outcome()).To(Equal("NO_TESTS_FOUND"), none.diagnostics())
	again := workspace.build(of(viteTest), testsOnly())
	spec.Expect(again.cameFrom(viteTest)).NotTo(Equal("executed"), again.diagnostics())
	spec.Expect(again.outcomeOf(viteTest)).To(Equal("idle"), again.diagnostics())
}

// Vite / A package whose configuration moves Vitest's root is tested, and
// its report is read from the package where the test runs. The control
// is the plain package, tested.
func TestAVitestTestWhoseConfigurationMovesItsRootIsReadByItsReport(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := vitestPassing(spec)
	workspace.write("web/vite.config.ts", strings.Replace(workspace.file("web/vite.config.ts"), "  build: {", "  test: { root: \"src\" },\n  build: {", 1))
	moved := workspace.build(of(viteTest), testsOnly())
	spec.Expect(moved.cameFrom(viteTest)).To(Equal("executed"), moved.diagnostics())
	spec.Expect(moved.outcomeOf(viteTest)).To(Equal("passed"), "%s\n%s", moved.diagnostics(), moved.printed(viteTest))
	spec.Expect(moved.printed(viteTest)).To(ContainSubstring("1 passed"))

	workspace.write("web/catalog-info.yaml", greeterComponent(true)+"---\n"+greeterResource(greeterService))
	workspace.write("web/src/service.test.ts", `import { expect, test } from "vitest";

test("the action reaches its service from its own root", () => {
  expect(process.env.GREETER_ADDR).toBeTruthy();
});
`)
	served := workspace.build(of(viteTest), testsOnly())
	spec.Expect(served.cameFrom(viteTest)).To(Equal("executed"), served.diagnostics())
	spec.Expect(served.outcomeOf(viteTest)).To(Equal("passed"), "%s\n%s", served.diagnostics(), served.printed(viteTest))
	spec.Expect(served.printed(viteTest)).To(ContainSubstring("2 passed"))
}

// Vite / A Vitest suite is tested by Vitest itself, and no script of its
// package runs: its test script, which would fail, and the hooks npm runs
// around it (pretest, posttest), which would leave a file the suite looks
// for, are neither run nor read. The control: the package as it is,
// whose test script runs Vitest, tested.
func TestAVitestSuiteIsTestedByVitestItselfAndNoScriptOfItsPackageRuns(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := vitestPassing(spec)
	hook := func(name string) string {
		return `"node -e \"require('fs').writeFileSync('hooked-` + name + `', '')\""`
	}
	workspace.write("web/package.json", strings.Replace(workspace.file("web/package.json"), `"test": "vitest"`, `"pretest": `+hook("pre")+`, "test": "node -e \"process.exit(3)\"", "posttest": `+hook("post"), 1))
	workspace.write("web/src/hooks.test.ts", "import { existsSync } from \"node:fs\";\nimport { expect, test } from \"vitest\";\n\ntest(\"no hook of the package ran\", () => {\n  expect(existsSync(\"hooked-pre\")).toBe(false);\n  expect(existsSync(\"hooked-post\")).toBe(false);\n});\n")
	tested := workspace.build(of(viteTest), testsOnly())
	spec.Expect(tested.cameFrom(viteTest)).To(Equal("executed"), tested.diagnostics())
	spec.Expect(tested.outcomeOf(viteTest)).To(Equal("passed"), "%s\n%s", tested.diagnostics(), tested.printed(viteTest))
	spec.Expect(tested.printed(viteTest)).To(ContainSubstring("2 passed"))
}

// Vite / The reporters and the report file a configuration names are
// replaced by the test's own, so a configuration that writes a report of
// its own elsewhere is tested and read, including a configuration that
// puts the file in the JUnit reporter's options. The plain package is
// the control.
func TestAVitestConfigurationsReportersAreReplacedByTheTestsOwn(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := vitestPassing(spec)
	config := workspace.file("web/vite.config.ts")
	configured := func(test string) {
		workspace.write("web/vite.config.ts", strings.Replace(config, "  build: {", "  test: "+test+",\n  build: {", 1))
	}
	configured(`{ reporters: ["json"], outputFile: "elsewhere.json" }`)
	replaced := workspace.build(of(viteTest), testsOnly())
	spec.Expect(replaced.cameFrom(viteTest)).To(Equal("executed"), replaced.diagnostics())
	spec.Expect(replaced.outcomeOf(viteTest)).To(Equal("passed"), "%s\n%s", replaced.diagnostics(), replaced.printed(viteTest))
	spec.Expect(replaced.printed(viteTest)).To(ContainSubstring("1 passed"))
	configured(`{ reporters: [["junit", { outputFile: "elsewhere.xml" }]] }`)
	replaced = workspace.build(of(viteTest), testsOnly())
	spec.Expect(replaced.cameFrom(viteTest)).To(Equal("executed"), replaced.diagnostics())
	spec.Expect(replaced.outcomeOf(viteTest)).To(Equal("passed"), "%s\n%s", replaced.diagnostics(), replaced.printed(viteTest))
	spec.Expect(replaced.printed(viteTest)).To(ContainSubstring("1 passed"))
}

// vitestPassing is the Vite fixture, of a change of its own, whose test
// is run and passes: the control of what is changed in it after.
func vitestPassing(spec *scenario) *Workspace {
	spec.Helper()
	workspace := spec.npmWorkspace("npm: {}, vite: {}, backstage: {}, container: {}", "vite", "container")
	workspace.write("web/src/greet.ts", workspace.file("web/src/greet.ts")+"\n// "+nonce(spec)+"\n")
	tested := workspace.build(of(viteTest), testsOnly())
	spec.Expect(tested.outcomeOf(viteTest)).To(Equal("passed"), "%s\n%s", tested.diagnostics(), tested.printed(viteTest))
	return workspace
}

// Vite / What vite build writes where a computed configuration says is what an action that reads the compile is given, and so is dist/ where the configuration says nothing.
func TestWhatViteBuildWritesWhereItsConfigurationSaysIsReadByWhatReadsTheCompile(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	for _, c := range []struct{ name, outDir, place string }{
		// The control: nothing said, Vite writes dist/.
		{"the default", "", "dist"},
		// A program's own computation, which no reading of its text knows.
		{"a computed directory", `outDir: ["bu", "ild"].join(""),`, "build"},
	} {
		workspace := spec.npmWorkspace("npm: {}, vite: {}, backstage: {}", "vite")
		config := workspace.file("web/vite.config.ts")
		workspace.write("web/vite.config.ts", strings.Replace(config, "build: {", "build: {\n    "+c.outDir+" // "+nonce(spec), 1))
		// What reads the compile: the Component's own action, which
		// fails where the bundle Vite wrote is not where it is given.
		workspace.write("web/catalog-info.yaml", "apiVersion: backstage.io/v1alpha1\nkind: Component\nmetadata: {name: web}\nspec:\n  type: service\n  lifecycle: production\n  owner: team\n  frontseat:\n    actions:\n      bundled:\n        command: [node, -e, \"require('node:fs').accessSync('"+c.place+"/greet.js')\"]\n        tools: [node]\n        inputs: [\":vite.compile\"]\n")
		const bundled = "//web:custom.bundled"
		built := workspace.build(of(bundled))
		spec.Expect(built.says()).To(BeEmpty(), c.name)
		spec.Expect(built.outcome()).To(Equal("SUCCESS"), "%s: %s\n%s\n%s", c.name, built.diagnostics(), built.printed(viteCompile), built.printed(bundled))
	}
}

// Vite / A package whose configuration only tests is tested by Vitest and given no vite build, which would fail it, whatever its build script says; and one with a page to build is built.
func TestAPackageWhoseViteConfigurationOnlyTestsIsGivenNoBuild(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	for _, c := range []struct {
		name  string
		page  bool
		built bool
		// script: a build script that runs vite build.
		script bool
	}{
		// Vitest's settings alone: no library, no input and no
		// index.html, of which vite build builds nothing and fails.
		{"a configuration that only tests", false, false, false},
		// The control: an index.html, which vite build builds.
		{"a page to build", true, true, false},
		// A build script that runs vite build over the same settings is
		// not read: Vite says it builds nothing.
		{"a build script that runs vite build", false, false, true},
	} {
		workspace := spec.npmWorkspace("npm: {}, vite: {}, backstage: {}", "vite")
		workspace.write("web/vite.config.ts", "import { defineConfig } from \"vite\";\n\nexport default defineConfig({ define: { __GREETING__: JSON.stringify(\"hello\") }, test: { environment: \"node\" } });\n// "+nonce(spec)+"\n")
		if c.page {
			workspace.write("web/index.html", "<script type=\"module\" src=\"/src/greet.ts\"></script>\n")
		}
		if c.script {
			manifest := workspace.file("web/package.json")
			workspace.write("web/package.json", strings.Replace(manifest, `"test": "vitest"`, `"test": "vitest", "build": "vite build"`, 1))
		}
		built := workspace.build()
		spec.Expect(built.outcome()).To(Equal("SUCCESS"), "%s: %s", c.name, built.diagnostics())
		tested := workspace.build(testsOnly())
		spec.Expect(tested.outcomeOf(viteTest)).To(Equal("passed"), "%s: %s\n%s", c.name, tested.diagnostics(), tested.printed(viteTest))
		spec.Expect(slices.Contains(built.actions(), viteCompile)).To(Equal(c.built), "%s: %v", c.name, built.actions())
	}
}

// Vite / A build with write disabled still checks its input and runs build
// hooks. It passes with no output, keeps any file a hook writes in outDir,
// and surfaces the native error when that same input is broken.
func TestAViteBuildWithWriteDisabledStillRunsAndKeepsWhatItsHooksWrite(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := spec.npmWorkspace("npm: {}, vite: {}, backstage: {}", "vite")
	config := workspace.file("web/vite.config.ts")
	config = strings.Replace(config, "  build: {", "  build: {\n    write: false, // "+nonce(spec), 1)
	workspace.write("web/vite.config.ts", config)
	built := workspace.build(of(viteCompile))
	spec.Expect(built.outcomeOf(viteCompile)).To(Equal("passed"), "%s\n%s", built.diagnostics(), built.printed(viteCompile))

	source := workspace.file("web/src/greet.ts")
	workspace.write("web/src/greet.ts", source+"\nexport const missing = ;\n")
	broken := workspace.build(of(viteCompile))
	spec.Expect(broken.outcomeOf(viteCompile)).To(Equal("failed"), "%s\n%s", broken.diagnostics(), broken.printed(viteCompile))
	spec.Expect(broken.printed(viteCompile)).To(ContainSubstring("greet.ts"))
	workspace.write("web/src/greet.ts", source)

	workspace.write("web/vite.config.ts", strings.Replace(config, "  build: {", `  plugins: [{
    name: "keep-hook-product",
    async generateBundle() {
      const fs = await import("node:fs/promises");
      await fs.mkdir("dist", { recursive: true });
      await fs.writeFile("dist/hook.txt", "ready");
    },
  }],
  build: {`, 1))
	workspace.write("web/catalog-info.yaml", `apiVersion: backstage.io/v1alpha1
kind: Component
metadata: {name: web}
spec:
  type: service
  lifecycle: production
  owner: team
  frontseat:
    actions:
      read:
        command: [node, -e, "const fs = require('node:fs'); if (fs.existsSync('dist/greet.js') || fs.readFileSync('dist/hook.txt', 'utf8') !== 'ready') process.exit(1)"]
        tools: [node]
        inputs: [":vite.compile"]
`)
	const read = "//web:custom.read"
	retained := workspace.build(of(read))
	spec.Expect(retained.outcomeOf(read)).To(Equal("passed"), "%s\n%s\n%s", retained.diagnostics(), retained.printed(viteCompile), retained.printed(read))
}

// Vite / A configuration whose builder chooses what it builds, by a buildApp of its own, keeps what it writes where it writes it, as Vite itself says the builder is its own; and one whose builder builds every environment keeps what each writes.
func TestAViteBuilderThatChoosesWhatItBuildsKeepsWhatItWrote(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	for _, c := range []struct{ name, builder string }{
		// A buildApp of the configuration's own that builds nothing: what
		// each environment would write may or may not be there, and the
		// compile passes keeping what is.
		{"a buildApp that builds nothing", "builder: { buildApp: async () => {} },"},
		// The control: a builder of no buildApp of its own builds every
		// environment, and what the client writes is kept and read.
		{"a builder of Vite's own", "builder: {},"},
	} {
		workspace := spec.npmWorkspace("npm: {}, vite: {}, backstage: {}", "vite")
		config := workspace.file("web/vite.config.ts")
		workspace.write("web/vite.config.ts", strings.Replace(config, "build: {", c.builder+" // "+nonce(spec)+"\n  build: {", 1))
		built := workspace.build(of(viteCompile))
		spec.Expect(built.outcome()).To(Equal("SUCCESS"), "%s: %s\n%s", c.name, built.diagnostics(), built.printed(viteCompile))
	}
}

// Vite / An unclaimed tsconfig with no output directory is a type check.
// Vite builds the package and Vitest runs its suite independently.
func TestAVitePackageCanBuildAndTestBesideATypeScriptCheck(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := spec.npmWorkspace("npm: {}, vite: {}, typescript: {}, backstage: {}", "vite", "typescript")
	workspace.write("web/tsconfig.json", `{"compilerOptions": {"strict": true, "target": "es2022", "module": "esnext", "moduleResolution": "bundler", "types": []}, "include": ["src"], "exclude": ["src/**/*.test.ts"]}`+"\n")
	const check = "//web:typescript.check"
	source := workspace.file("web/src/greet.ts") + "\n// " + nonce(spec) + "\n"
	workspace.write("web/src/greet.ts", source)
	passed := workspace.build(of(viteCompile, check))
	for _, action := range []string{viteCompile, check} {
		spec.Expect(passed.outcomeOf(action)).To(Equal("passed"), "%s\n%s", passed.diagnostics(), passed.printed(action))
	}
	spec.Expect(slices.Contains(passed.actions(), typescriptCompile)).To(BeFalse())
	tested := workspace.build(of(viteTest), testsOnly())
	spec.Expect(tested.outcomeOf(viteTest)).To(Equal("passed"), "%s\n%s", tested.diagnostics(), tested.printed(viteTest))

	workspace.write("web/src/greet.ts", source+"\nexport const wrong: number = \"only the type checker rejects this\";\n")
	failed := workspace.build(of(check))
	spec.Expect(failed.outcomeOf(check)).To(Equal("failed"), "%s\n%s", failed.diagnostics(), failed.printed(check))
	spec.Expect(failed.printed(check)).To(ContainSubstring("TS2322"))
	built := workspace.build(of(viteCompile))
	spec.Expect(built.outcomeOf(viteCompile)).To(Equal("passed"), "%s\n%s", built.diagnostics(), built.printed(viteCompile))
	tested = workspace.build(of(viteTest), testsOnly())
	spec.Expect(tested.outcomeOf(viteTest)).To(Equal("passed"), "%s\n%s", tested.diagnostics(), tested.printed(viteTest))
}

// Vite / A package that TypeScript and Vite each build from their own configuration is built by each, as two actions, whatever its build script runs, and what reads both is given both.
func TestAPackageTypeScriptAndViteEachBuildIsBuiltByEach(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := spec.npmWorkspace("npm: {}, vite: {}, typescript: {}, backstage: {}", "vite", "typescript")
	// tsc writes the package's declarations, and Vite its bundle.
	workspace.write("web/tsconfig.json", `{"compilerOptions": {"declaration": true, "emitDeclarationOnly": true, "outDir": "types", "rootDir": "src", "strict": true, "target": "es2022", "module": "esnext", "moduleResolution": "bundler", "types": []}, "include": ["src"], "exclude": ["src/**/*.test.ts"]}`+"\n")
	workspace.write("web/src/greet.ts", workspace.file("web/src/greet.ts")+"\n// "+nonce(spec)+"\n")
	// A build script that runs both is not read.
	manifest := workspace.file("web/package.json")
	workspace.write("web/package.json", strings.Replace(manifest, `"test": "vitest"`, `"test": "vitest", "build": "tsc -b && vite build --outDir elsewhere"`, 1))
	workspace.write("web/catalog-info.yaml", "apiVersion: backstage.io/v1alpha1\nkind: Component\nmetadata: {name: web}\nspec:\n  type: service\n  lifecycle: production\n  owner: team\n  frontseat:\n    actions:\n      compiled:\n        command: [node, -e, \"for (const f of ['dist/greet.js', 'types/greet.d.ts']) require('node:fs').accessSync(f)\"]\n        tools: [node]\n        inputs: [\":typescript.compile\", \":vite.compile\"]\n")
	const compiled = "//web:custom.compiled"
	built := workspace.build(of(compiled))
	spec.Expect(built.says()).To(BeEmpty(), built.diagnostics())
	spec.Expect(built.outcome()).To(Equal("SUCCESS"), "%s\n%s\n%s\n%s", built.diagnostics(), built.printed(typescriptCompile), built.printed(viteCompile), built.printed(compiled))
	spec.Expect(built.cameFrom(typescriptCompile)).To(Equal("executed"))
	spec.Expect(built.cameFrom(viteCompile)).To(Equal("executed"))
}
