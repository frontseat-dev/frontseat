package build_test

import (
	"testing"

	. "github.com/onsi/gomega"
)

// A package whose build script is an esbuild command is bundled by that
// script on the grid, with the esbuild of its own installation. The
// compile is observed, given the whole repository: what esbuild reads, a
// source above the package that tsconfig.json's paths lead it to among
// it, keeps it, and nothing else does.

const esbuildCompile = "//web:esbuild.compile"

// esbuild / A package is bundled as its build script runs esbuild, and kept by what esbuild read, a source above the package among it.
func TestAPackageIsBundledAsItsBuildScriptRunsEsbuildAndKeptByWhatEsbuildRead(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := spec.npmWorkspace("npm: {}, esbuild: {}, backstage: {}", "esbuild")
	// What this run reads is its own, so that its first build runs.
	workspace.write("shared/greet.ts", workspace.file("shared/greet.ts")+"\n// "+nonce(spec)+"\n")

	first := workspace.build(of(esbuildCompile))
	spec.Expect(first.says()).To(BeEmpty())
	spec.Expect(first.outcome()).To(Equal("SUCCESS"), "%s\n%s", first.diagnostics(), first.printed(esbuildCompile))
	spec.Expect(first.cameFrom(esbuildCompile)).To(Equal("executed"))
	spec.Expect(workspace.build(of(esbuildCompile)).cameFrom(esbuildCompile)).NotTo(Equal("executed"))

	// A file esbuild does not read changed, nothing runs again.
	workspace.write("docs/notes.md", "# Notes\n\nChanged, and read by nothing of the build: "+nonce(spec)+"\n")
	unrelated := workspace.build(of(esbuildCompile)).succeeded()
	spec.Expect(unrelated.ranOnAWorker()).To(BeZero(), unrelated.ranSince(first))

	// The control: the source above the package, which esbuild reached
	// through tsconfig.json's paths, changed, the bundle is made again;
	// changed so that it does not parse, the compile fails as esbuild
	// fails it.
	workspace.write("shared/greet.ts", "export function greet(name: string): string {\n  return `hi ${name}`;\n}\n"+"// "+nonce(spec)+"\n")
	changed := workspace.build(of(esbuildCompile)).succeeded()
	spec.Expect(changed.cameFrom(esbuildCompile)).To(Equal("executed"), changed.diagnostics())
	workspace.write("shared/greet.ts", "export function greet(name: string): string {\n")
	broken := workspace.build(of(esbuildCompile))
	spec.Expect(broken.outcome()).To(Equal("BUILD_FAILURE"), broken.diagnostics())
	spec.Expect(broken.printed(esbuildCompile)).To(ContainSubstring("shared/greet.ts"))
}
