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
	spec.Expect(unrelated.ranOnAWorker()).To(BeZero(), unrelated.diagnostics())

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
	// The package checks and emits nothing, so tsc --build keeps its build
	// information beside tsconfig.json, where a developer's own build of
	// it left this. The worker dates every file alike, and tsc --build
	// takes a project whose build information is no older than its
	// sources for built, and writes it again over the repository's file,
	// which an action may not write.
	base := workspace.file("tsconfig.base.json")
	workspace.write("tsconfig.base.json", strings.Replace(base, "\"outDir\": \"${configDir}/dist\",\n    \"rootDir\": \"${configDir}/src\",", "\"noEmit\": true,", 1))
	workspace.write("web/tsconfig.tsbuildinfo", `{"version":"7.0.2","root":["./src/index.ts","./src/value.ts"],"packageJsons":["./package.json"]}`)
	workspace.write("web/src/value.ts", "export const value: number = \"41\";\n")
	refused := workspace.build(of(typescriptCompile))
	spec.Expect(refused.says()).To(ContainSubstring("build information tsc --build would write over"), refused.diagnostics())

	// The control: the file ignored, as a build's, the compile runs, and
	// the type error beside it fails it, as tsc fails it.
	workspace.write(".frontseatignore", "web/tsconfig.tsbuildinfo\n")
	wrong := workspace.build(of(typescriptCompile))
	spec.Expect(wrong.says()).To(BeEmpty(), wrong.diagnostics())
	spec.Expect(wrong.cameFrom(typescriptCompile)).To(Equal("executed"), wrong.diagnostics())
	spec.Expect(wrong.outcome()).To(Equal("BUILD_FAILURE"), "%s\n%s", wrong.diagnostics(), wrong.printed(typescriptCompile))
	spec.Expect(wrong.printed(typescriptCompile)).To(ContainSubstring("TS2322"))
}
