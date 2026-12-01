package build_test

import (
	"strings"
	"testing"

	. "github.com/onsi/gomega"
)

// A package that depends on tsdown and holds its configuration is bundled
// as tsdown bundles it on the grid, with the tsdown of its own
// installation. The configuration is a program: the compile is observed,
// given the whole repository, and what tsdown read, a base the
// configuration imports from above the package among it, keeps it, and
// nothing else does.

const tsdownCompile = "//web:tsdown.compile"

// tsdown / A package is bundled as tsdown bundles it, and kept by what its configuration and tsdown read, a base above the package among it.
func TestAPackageIsBundledAsTsdownBundlesItAndKeptByWhatItsConfigurationRead(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := spec.npmWorkspace("npm: {}, tsdown: {}, backstage: {}", "tsdown")
	// What this run reads is its own, so that its first build runs.
	workspace.write("web/src/index.ts", workspace.file("web/src/index.ts")+"\n// "+nonce(spec)+"\n")

	first := workspace.build(of(tsdownCompile))
	spec.Expect(first.says()).To(BeEmpty())
	spec.Expect(first.outcome()).To(Equal("SUCCESS"), "%s\n%s", first.diagnostics(), first.printed(tsdownCompile))
	spec.Expect(first.cameFrom(tsdownCompile)).To(Equal("executed"))
	spec.Expect(workspace.build(of(tsdownCompile)).cameFrom(tsdownCompile)).NotTo(Equal("executed"))

	// A file tsdown does not read changed, nothing runs again.
	workspace.write("docs/notes.md", "# Notes\n\nChanged, and read by nothing of the build: "+nonce(spec)+"\n")
	unrelated := workspace.build(of(tsdownCompile)).succeeded()
	spec.Expect(unrelated.ranOnAWorker()).To(BeZero(), unrelated.diagnostics())

	// The control: the base above the package, which the configuration
	// imports, changed to an entry that is not there, fails the build, as
	// tsdown fails it: tsdown, loading the configuration to say where it
	// writes, finds no entry, and the package is not planned.
	base := workspace.file("shared/tsdown.base.ts")
	workspace.write("shared/tsdown.base.ts", strings.Replace(base, "src/index.ts", "src/absent.ts", 1)+"\n// "+nonce(spec)+"\n")
	missing := workspace.build(of(tsdownCompile))
	spec.Expect(missing.outcome()).To(Equal("BUILD_FAILURE"), missing.diagnostics())
	spec.Expect(missing.says()).To(ContainSubstring("tsdown.evaluate"), missing.diagnostics())
}
