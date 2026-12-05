package build_test

import (
	"testing"

	. "github.com/onsi/gomega"
)

// A package of esbuild has no configuration of esbuild's that says what
// it bundles and where: its compile is refused by name, whatever its build
// script runs, and the build is an action written on its Component,
// which runs on the grid with the esbuild of the package's installation.

const esbuildCompile = "//web:esbuild.compile"

// esbuildBundle is the Component's own action that bundles the package,
// as the fixture's build script would: given the package's installation,
// its sources and the shared source above it that tsconfig.json's paths
// lead esbuild to.
const esbuildBundle = "apiVersion: backstage.io/v1alpha1\nkind: Component\nmetadata: {name: web}\nspec:\n  type: service\n  lifecycle: production\n  owner: team\n  frontseat:\n    actions:\n      bundle:\n        command: [node_modules/.bin/esbuild, src/index.ts, --bundle, --platform=node, --outfile=dist/index.js]\n        tools: [node]\n        inputs: [\":npm.install\", \"src/**\", tsconfig.json, package.json, \"/shared/**\"]\n        outputs: [dist/index.js]\n"

// esbuild / A package's build is refused by name, and the same build written as the Component's action bundles it on the grid.
func TestAPackagesEsbuildBuildIsRefusedByNameAndWrittenAsAnActionItIsBundled(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := spec.npmWorkspace("npm: {}, esbuild: {}, backstage: {}", "esbuild")
	refused := workspace.build(of(esbuildCompile))
	spec.Expect(refused.outcome()).To(Equal("BUILD_FAILURE"), refused.diagnostics())
	spec.Expect(refused.diagnostics()).To(ContainSubstring("esbuild has no configuration"))

	// The control: the build written as the Component's action, and the
	// plugin listed no longer, bundles the package.
	workspace.write("frontseat.yaml", "plugins: {npm: {}, backstage: {}}\n")
	workspace.write("web/catalog-info.yaml", esbuildBundle)
	workspace.write("shared/greet.ts", workspace.file("shared/greet.ts")+"\n// "+nonce(spec)+"\n")
	const bundle = "//web:custom.bundle"
	built := workspace.build(of(bundle))
	spec.Expect(built.says()).To(BeEmpty(), built.diagnostics())
	spec.Expect(built.outcome()).To(Equal("SUCCESS"), "%s\n%s", built.diagnostics(), built.printed(bundle))
	spec.Expect(built.cameFrom(bundle)).To(Equal("executed"))
}
