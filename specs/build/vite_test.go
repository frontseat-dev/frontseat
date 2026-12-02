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
	spec.Expect(unrelated.ranOnAWorker()).To(BeZero(), unrelated.ranSince(again))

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

// Vite / A package whose configuration only tests is tested by Vitest and given no vite build, which would fail it, unless a script of it runs vite build, whose build fails as vite build fails it; and one with a page to build is built.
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
		// A build script that runs vite build over the same settings:
		// the build is declared, and fails as vite build fails.
		{"a build script that runs vite build", false, true, true},
	} {
		workspace := spec.npmWorkspace("npm: {}, vite: {}, backstage: {}", "vite")
		workspace.write("web/vite.config.ts", "import { defineConfig } from \"vite\";\n\nexport default defineConfig({ define: { __GREETING__: JSON.stringify(\"hello\") }, test: { environment: \"node\" } });\n// "+nonce(spec)+"\n")
		if c.page {
			workspace.write("web/index.html", "<script type=\"module\" src=\"/src/greet.ts\"></script>\n")
		}
		if c.script {
			manifest := workspace.file("web/package.json")
			workspace.write("web/package.json", strings.Replace(manifest, `"test": "vitest"`, `"test": "vitest", "build": "vite build"`, 1))
			failed := workspace.build()
			spec.Expect(failed.outcome()).To(Equal("BUILD_FAILURE"), "%s: %s", c.name, failed.diagnostics())
			spec.Expect(failed.failed()).To(ContainElement(viteCompile), "%s: %s", c.name, failed.diagnostics())
			continue
		}
		built := workspace.build()
		spec.Expect(built.outcome()).To(Equal("SUCCESS"), "%s: %s\n%s", c.name, built.diagnostics(), built.printed(viteTest))
		spec.Expect(built.outcomeOf(viteTest)).To(Equal("passed"), c.name)
		spec.Expect(slices.Contains(built.actions(), viteCompile)).To(Equal(c.built), "%s: %v", c.name, built.actions())
	}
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

// Vite / A build script that runs tsc and Vite runs once for both plugins, keeping what each wrote, a place beneath another read by itself, and two commands of their own stay two actions.
func TestABuildThatRunsTscAndViteRunsOnceForBoth(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := spec.npmWorkspace("npm: {}, vite: {}, typescript: {}, backstage: {}", "vite", "typescript")
	// tsc writes the package's declarations, and Vite its bundle.
	workspace.write("web/tsconfig.json", `{"compilerOptions": {"declaration": true, "emitDeclarationOnly": true, "outDir": "types", "rootDir": "src", "strict": true, "target": "es2022", "module": "esnext", "moduleResolution": "bundler", "types": []}, "include": ["src"], "exclude": ["src/**/*.test.ts"]}`+"\n")
	workspace.write("web/src/greet.ts", workspace.file("web/src/greet.ts")+"\n// "+nonce(spec)+"\n")
	workspace.write("web/catalog-info.yaml", "apiVersion: backstage.io/v1alpha1\nkind: Component\nmetadata: {name: web}\nspec:\n  type: service\n  lifecycle: production\n  owner: team\n  frontseat:\n    actions:\n      compiled:\n        command: [node, -e, \"for (const f of ['dist/greet.js', 'types/greet.d.ts']) require('node:fs').accessSync(f)\"]\n        tools: [node]\n        inputs: [\":typescript.compile\", \":vite.compile\"]\n")
	const compiled = "//web:custom.compiled"
	manifest := workspace.file("web/package.json")
	compiles := func(built *Build) []string {
		var compiles []string
		for _, action := range built.actions() {
			if strings.HasSuffix(action, ".compile") {
				compiles = append(compiles, action)
			}
		}
		return compiles
	}

	// The control: a build that runs tsc alone is compiled by it for
	// TypeScript, and Vite's compile runs vite build: two commands, two
	// actions.
	workspace.write("web/package.json", strings.Replace(manifest, `"test": "vitest"`, `"test": "vitest", "build": "tsc -b"`, 1))
	apart := workspace.build(of(typescriptCompile, viteCompile))
	spec.Expect(apart.outcome()).To(Equal("SUCCESS"), "%s\n%s\n%s", apart.diagnostics(), apart.printed(typescriptCompile), apart.printed(viteCompile))
	spec.Expect(compiles(apart)).To(ConsistOf(typescriptCompile, viteCompile))

	workspace.write("web/package.json", strings.Replace(manifest, `"test": "vitest"`, `"test": "vitest", "build": "tsc -b && vite build"`, 1))
	built := workspace.build(of(compiled))
	spec.Expect(built.says()).To(BeEmpty(), built.diagnostics())
	spec.Expect(built.outcome()).To(Equal("SUCCESS"), "%s\n%s\n%s", built.diagnostics(), built.printed(typescriptCompile), built.printed(compiled))
	spec.Expect(compiles(built)).To(Equal([]string{typescriptCompile}), "the build script runs once, for both plugins")
	spec.Expect(built.cameFrom(typescriptCompile)).To(Equal("executed"))
	asked := workspace.build(of(viteCompile))
	spec.Expect(compiles(asked)).To(Equal([]string{typescriptCompile}), "Vite's label is the one compile's")

	// tsc writes the declarations beneath where Vite writes its bundle,
	// and a catalog's action reads them alone, by their place: still a
	// place of the one compile's.
	workspace.write("web/tsconfig.json", strings.Replace(workspace.file("web/tsconfig.json"), `"outDir": "types"`, `"outDir": "dist/types"`, 1))
	workspace.write("web/package.json", strings.Replace(manifest, `"test": "vitest"`, `"test": "vitest", "build": "vite build && tsc -b"`, 1))
	workspace.write("web/catalog-info.yaml", "apiVersion: backstage.io/v1alpha1\nkind: Component\nmetadata: {name: web}\nspec:\n  type: service\n  lifecycle: production\n  owner: team\n  frontseat:\n    actions:\n      typed:\n        command: [node, -e, \"require('node:fs').accessSync('dist/types/greet.d.ts')\"]\n        tools: [node]\n        inputs: [\":dist/types\"]\n")
	const typed = "//web:custom.typed"
	nested := workspace.build(of(typed))
	spec.Expect(nested.says()).To(BeEmpty(), nested.diagnostics())
	spec.Expect(nested.outcome()).To(Equal("SUCCESS"), "%s\n%s\n%s", nested.diagnostics(), nested.printed(typescriptCompile), nested.printed(typed))
	spec.Expect(compiles(nested)).To(Equal([]string{typescriptCompile}), "the build script runs once, for both plugins")
}
