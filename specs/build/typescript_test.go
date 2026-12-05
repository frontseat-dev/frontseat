package build_test

import (
	"strings"
	"testing"

	. "github.com/onsi/gomega"
)

// A package that depends on TypeScript and holds a tsconfig.json is
// compiled as `tsc --build` compiles it, with the TypeScript of its own
// installation, on the grid. The compile is observed, given the whole
// repository: what TypeScript reads, a base configuration above the
// package among it, keeps it, and nothing else does.

const typescriptCompile = "//web:typescript.compile"

// TypeScript / A package is compiled as tsc --build compiles it, and kept by what TypeScript read, a base above the package among it.
func TestAPackageIsCompiledAsTscBuildCompilesItAndKeptByWhatTypeScriptRead(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := spec.npmWorkspace("npm: {}, typescript: {}, backstage: {}", "typescript")
	// What this run reads is its own, so that its first build runs.
	workspace.write("web/src/index.ts", workspace.file("web/src/index.ts")+"\n// "+nonce(spec)+"\n")

	first := workspace.build(of(typescriptCompile))
	spec.Expect(first.says()).To(BeEmpty())
	spec.Expect(first.outcome()).To(Equal("SUCCESS"), "%s\n%s", first.diagnostics(), first.printed(typescriptCompile))
	spec.Expect(first.cameFrom(typescriptCompile)).To(Equal("executed"))
	spec.Expect(workspace.build(of(typescriptCompile)).cameFrom(typescriptCompile)).NotTo(Equal("executed"))

	// A file TypeScript does not read changed, nothing runs again.
	workspace.write("docs/notes.md", "# Notes\n\nChanged, and read by nothing of the build: "+nonce(spec)+"\n")
	unrelated := workspace.build(of(typescriptCompile)).succeeded()
	spec.Expect(unrelated.ranOnAWorker()).To(BeZero(), unrelated.ranSince(first))

	// The control: the base above the package, which TypeScript read
	// through the package's extends, changed to refuse what the package
	// does, fails the compile, as tsc fails it.
	base := workspace.file("tsconfig.base.json")
	workspace.write("tsconfig.base.json", strings.Replace(base, `"strict": true,`, `"strict": true, "noUnusedLocals": true,`, 1))
	stricter := workspace.build(of(typescriptCompile))
	spec.Expect(stricter.cameFrom(typescriptCompile)).To(Equal("executed"))
	spec.Expect(stricter.outcome()).To(Equal("BUILD_FAILURE"), stricter.diagnostics())
	spec.Expect(stricter.printed(typescriptCompile)).To(ContainSubstring("TS6133"))

	// A type error in a source fails it too.
	workspace.write("tsconfig.base.json", base)
	workspace.write("web/src/value.ts", "export const value: number = \"41\";\n")
	wrong := workspace.build(of(typescriptCompile))
	spec.Expect(wrong.outcome()).To(Equal("BUILD_FAILURE"), wrong.diagnostics())
	spec.Expect(wrong.printed(typescriptCompile)).To(ContainSubstring("TS2322"))
}

// TypeScript / A compile requires its package's own installation, and is compiled where npm installs it.
func TestACompileRequiresItsPackagesOwnInstallation(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := spec.npmWorkspace("typescript: {}, backstage: {}", "typescript")
	refused := workspace.build(of(typescriptCompile))
	spec.Expect(refused.says()).To(ContainSubstring("TypeScript requires the installed dependencies of this package at its own root"))
	// The control: npm listed beside it installs the package, and the
	// compile passes.
	workspace.write("frontseat.yaml", "plugins: {npm: {}, typescript: {}, backstage: {}}\n")
	control := workspace.build(of(typescriptCompile))
	spec.Expect(control.says()).To(BeEmpty())
	spec.Expect(control.outcome()).To(Equal("SUCCESS"), control.diagnostics())
}

// TypeScript / Build information from a build elsewhere, which tsc --build would write over, is refused by name, and decides nothing once it is ignored.
func TestBuildInformationFromABuildElsewhereIsRefusedAndDecidesNothingOnceIgnored(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := spec.npmWorkspace("npm: {}, typescript: {}, backstage: {}", "typescript")
	// The emitting project and a developer's local build use the same
	// information file. A worker must not overwrite the checkout's copy.
	workspace.write("web/tsconfig.json", `{
  "extends": "../tsconfig.base.json",
  "compilerOptions": {"incremental": true, "tsBuildInfoFile": "./tsconfig.tsbuildinfo"},
  "include": ["src"]
}`)
	workspace.write("web/tsconfig.tsbuildinfo", `{"version":"7.0.2","root":["./src/index.ts","./src/value.ts"],"packageJsons":["./package.json"]}`)
	workspace.write("web/src/value.ts", "export const value: number = \"41\";\n")
	refused := workspace.build(of(typescriptCompile))
	spec.Expect(refused.says()).To(ContainSubstring("build information tsc would write over"), refused.diagnostics())

	// The control: the file ignored, as a build's, the compile runs, and
	// the type error beside it fails it, as tsc fails it.
	workspace.write(".frontseatignore", "web/tsconfig.tsbuildinfo\n")
	wrong := workspace.build(of(typescriptCompile))
	spec.Expect(wrong.says()).To(BeEmpty(), wrong.diagnostics())
	spec.Expect(wrong.cameFrom(typescriptCompile)).To(Equal("executed"), wrong.diagnostics())
	spec.Expect(wrong.outcome()).To(Equal("BUILD_FAILURE"), "%s\n%s", wrong.diagnostics(), wrong.printed(typescriptCompile))
	spec.Expect(wrong.printed(typescriptCompile)).To(ContainSubstring("TS2322"))
}

// TypeScript / A project that references another of its package's is built by tsc --build, and keeps what each wrote, whatever the package's scripts say.
func TestAProjectThatReferencesAnotherIsBuiltByTscBuildAndKeepsWhatEachWrote(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := spec.npmWorkspace("npm: {}, typescript: {}, backstage: {}", "typescript")
	// A project of the package's own, which declares what the package's
	// sources import from where it writes.
	workspace.write("web/shared/tsconfig.json", "{\"extends\": \"../../tsconfig.base.json\", \"compilerOptions\": {\"composite\": true}, \"include\": [\"src\"]}\n")
	workspace.write("web/shared/src/value.ts", "export const value: number = 41;\n// "+nonce(spec)+"\n")
	workspace.write("web/src/value.ts", "export { value } from \"../shared/dist/value.js\";\n")
	workspace.write("web/src/index.ts", "import { value } from \"./value.js\";\n\nexport const answer: number = value + 1;\n")
	// A build script that says otherwise is not read.
	manifest := workspace.file("web/package.json")
	workspace.write("web/package.json", strings.Replace(manifest, `"build": "tsc --build"`, `"build": "tsc -p tsconfig.json --outDir elsewhere"`, 1))
	workspace.write("web/catalog-info.yaml", "apiVersion: backstage.io/v1alpha1\nkind: Component\nmetadata: {name: web}\nspec:\n  type: service\n  lifecycle: production\n  owner: team\n  frontseat:\n    actions:\n      compiled:\n        command: [node, -e, \"for (const f of ['dist/index.js', 'shared/dist/value.js', 'shared/dist/value.d.ts']) require('node:fs').accessSync(f)\"]\n        tools: [node]\n        inputs: [\":typescript.compile\"]\n")
	const compiled = "//web:custom.compiled"

	// The control: the package's own project alone, which imports what
	// the shared project would have written, fails as tsc fails it.
	config := workspace.file("web/tsconfig.json")
	alone := workspace.build(of(typescriptCompile))
	spec.Expect(alone.outcome()).To(Equal("BUILD_FAILURE"), alone.diagnostics())
	spec.Expect(alone.printed(typescriptCompile)).To(ContainSubstring("TS2307"))

	workspace.write("web/tsconfig.json", strings.Replace(config, `"include"`, `"references": [{"path": "./shared"}], "include"`, 1))
	built := workspace.build(of(compiled))
	spec.Expect(built.says()).To(BeEmpty(), built.diagnostics())
	spec.Expect(built.outcome()).To(Equal("SUCCESS"), "%s\n%s\n%s", built.diagnostics(), built.printed(typescriptCompile), built.printed(compiled))
}

// TypeScript / A configuration that writes out of its package is refused by name, and the same beneath it is built.
func TestAConfigurationThatWritesOutOfItsPackageIsRefusedByName(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := spec.npmWorkspace("npm: {}, typescript: {}, backstage: {}", "typescript")
	base := workspace.file("tsconfig.base.json")
	workspace.write("tsconfig.base.json", strings.Replace(base, `"outDir": "${configDir}/dist",`, `"outDir": "${configDir}/../out",`, 1))
	refused := workspace.build(of(typescriptCompile))
	spec.Expect(refused.says()).To(ContainSubstring("TypeScript writes where nothing it leaves can be kept"), refused.diagnostics())
	// The control: the same written beneath the package is built.
	workspace.write("tsconfig.base.json", base)
	control := workspace.build(of(typescriptCompile))
	spec.Expect(control.says()).To(BeEmpty(), control.diagnostics())
	spec.Expect(control.outcome()).To(Equal("SUCCESS"), control.diagnostics())
}

// TypeScript / A package whose scripts, and the hooks npm runs around them (prebuild, postbuild, pretest, posttest), would fail is accepted and built by tsc itself: no script, nor hook, ever runs; the control is the same package with no scripts, built alike.
func TestAPackagesScriptsAndTheirHooksAreAcceptedAndNeverRun(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	for _, c := range []struct {
		name  string
		hooks []string
	}{
		{"scripts and hooks that would fail", []string{"prebuild", "build", "postbuild", "pretest", "posttest"}},
		{"no scripts", nil},
	} {
		workspace := spec.npmWorkspace("npm: {}, typescript: {}, backstage: {}", "typescript")
		writeFailingPackageScripts(spec, workspace, "web/package.json", c.hooks...)
		workspace.write("web/src/index.ts", workspace.file("web/src/index.ts")+"\n// "+nonce(spec)+"\n")
		built := workspace.build(of(typescriptCompile))
		spec.Expect(built.says()).To(BeEmpty(), c.name)
		spec.Expect(built.outcome()).To(Equal("SUCCESS"), "%s: %s\n%s", c.name, built.diagnostics(), built.printed(typescriptCompile))
		spec.Expect(built.cameFrom(typescriptCompile)).To(Equal("executed"), c.name)
	}
}
