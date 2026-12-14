package build_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/testsupport/testpins"
	. "github.com/onsi/gomega"
)

// A Crossplane Configuration is a directory that holds its metadata,
// crossplane.yaml, and the YAML of its objects. Its package is built by
// `crossplane xpkg build`, with the crossplane the repository pins, into
// a file named for the Configuration, which is what its project ships;
// its examples are validated against its own definitions by `crossplane
// resource validate`, given nothing it would download.
//
// Crossplane writes a package of the objects it read, not of their
// files: the same objects give the same bytes, however the files that
// hold them were written. A Configuration whose metadata names no
// package is refused by name before anything runs, though Crossplane
// would build it.

// The fixture's actions, and the Component's own action that prints the
// package's digest, which reads what the package left.
const (
	crossplanePackage  = "//app:crossplane.package"
	crossplaneValidate = "//app:crossplane.validate"
	crossplaneDigest   = "//app:custom.digest"
)

// Crossplane Configurations / A Configuration built twice, of files that differ in nothing it holds, is the same package; one that holds something else is another.
func TestAConfigurationBuiltTwiceOfFilesThatDifferInNothingItHoldsIsTheSamePackage(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.crossplaneWorkspace()
	definition := workspace.file("app/apis/definition.yaml")
	// Each build is of a comment no build has had, so that the grid has
	// kept neither and both are run: the package holds no comment.
	written := func(when string) string {
		return fmt.Sprintf("# %s, at %d\n%s", when, time.Now().UnixNano(), definition)
	}
	workspace.write("app/apis/definition.yaml", written("built first"))
	first := workspace.build(of(crossplaneDigest)).succeeded()
	spec.Expect(first.cameFrom(crossplanePackage)).To(Equal("executed"))
	workspace.write("app/apis/definition.yaml", written("built again"))
	again := workspace.build(of(crossplaneDigest)).succeeded()
	spec.Expect(again.cameFrom(crossplanePackage)).To(Equal("executed"))
	// Two actions, each run, of one package.
	spec.Expect(again.action(crossplanePackage)).NotTo(Equal(first.action(crossplanePackage)))
	spec.Expect(digestIn(spec, again.printed(crossplaneDigest))).To(Equal(digestIn(spec, first.printed(crossplaneDigest))))

	// The control: a definition that says something else is another
	// package.
	workspace.write("app/apis/definition.yaml", strings.Replace(written("built otherwise"), "enum: [eu, us]", "enum: [eu, us, ap]", 1))
	otherwise := workspace.build(of(crossplaneDigest)).succeeded()
	spec.Expect(digestIn(spec, otherwise.printed(crossplaneDigest))).NotTo(Equal(digestIn(spec, first.printed(crossplaneDigest))))
}

// Crossplane Configurations / A Configuration whose metadata names no package is refused by name, and one that names it is built.
func TestAConfigurationWhoseMetadataNamesNoPackageIsRefusedByName(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.crossplaneWorkspace()
	named := workspace.file("app/crossplane.yaml")
	workspace.write("app/crossplane.yaml", strings.Replace(named, "metadata:\n  name: network\n", "", 1))
	_, finding := workspace.projectRefused("INVALID_MANIFEST", "crossplane.plugins.frontseat.dev")
	spec.Expect(finding.GetRuleId()).To(Equal("crossplane/invalid-manifest"))
	spec.Expect(finding.GetSourceLocation().GetPath()).To(Equal("app/crossplane.yaml"))
	spec.Expect(workspace.build().outcome()).To(Equal("BUILD_FAILURE"))

	// The control: the same metadata, naming its package, is a project,
	// and its package is built.
	workspace.write("app/crossplane.yaml", named)
	spec.Expect(rootsOf(workspace.projects())).To(ContainElement("app"))
	workspace.build(of(crossplanePackage)).succeeded()
}

// Crossplane Configurations / A Configuration is named as crossplane xpkg build takes it, and one its package file cannot be named for is refused by name.
func TestAConfigurationIsNamedAsXpkgTakesIt(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.crossplaneWorkspace()
	named := workspace.file("app/crossplane.yaml")
	// A name xpkg builds that is no name Kubernetes takes for an object.
	workspace.write("app/crossplane.yaml", strings.Replace(named, "name: network\n", "name: Net_Work\n", 1))
	spec.Expect(workspace.build(of(crossplanePackage)).succeeded().outcome()).To(Equal("SUCCESS"))

	// The control: a name its package file cannot be named for.
	workspace.write("app/crossplane.yaml", strings.Replace(named, "name: network\n", "name: net/work\n", 1))
	_, finding := workspace.projectRefused("INVALID_MANIFEST", "crossplane.plugins.frontseat.dev")
	spec.Expect(finding.GetSourceLocation().GetPath()).To(Equal("app/crossplane.yaml"))
}

// Crossplane Configurations / What validate finds in an example is said at the example, and an example its definition holds passes.
func TestWhatValidateFindsInAnExampleIsSaidAtTheExample(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.crossplaneWorkspace()
	passed := workspace.build(of(crossplaneValidate)).succeeded()
	spec.Expect(passed.diagnosticsOf(crossplaneValidate)).To(BeEmpty())

	workspace.write("app/examples/network.yaml", strings.Replace(workspace.file("app/examples/network.yaml"), "region: eu", "region: mars", 1))
	failed := workspace.build(of(crossplaneValidate))
	spec.Expect(failed.outcomeOf(crossplaneValidate)).To(Equal("failed"), failed.diagnostics())
	found := failed.diagnosticsOf(crossplaneValidate)
	spec.Expect(found).To(HaveLen(1), failed.diagnostics())
	spec.Expect(found[0].GetRuleId()).To(Equal("crossplane/validate"))
	spec.Expect(found[0].GetMessage()).To(SatisfyAll(HavePrefix("Network default/eu: spec.region"), ContainSubstring("mars")))
	spec.Expect(found[0].GetSourceLocation().GetPath()).To(Equal("app/examples/network.yaml"))
	spec.Expect(found[0].GetSourceLocation().GetLine()).To(Equal(int32(1)))
}

// crossplaneWorkspace is the Crossplane plugin's fixture workspace, pinned
// as this repository is, and to crossplane: app is a Configuration of one definition, one
// Composition and one example. It is also a component with an action of
// its own, which reads the package and prints its sha256, so that a spec
// sees what the build left through the API; its catalog file beside the
// package is no object of it.
func (spec *scenario) crossplaneWorkspace() *Workspace {
	spec.Helper()
	workspace := spec.fixtureWorkspace("crossplane", "plugins:\n  crossplane: {}\n  backstage: {}\n")
	// This repository pins no crossplane: the fixture is pinned it as a
	// test's alone is.
	testpins.Crossplane(spec.TB, workspace.directory)
	return workspace.write("app/catalog-info.yaml", "apiVersion: backstage.io/v1alpha1\nkind: Component\nmetadata:\n  name: app\nspec:\n  type: library\n  lifecycle: production\n  owner: team\n  frontseat:\n    actions:\n      digest:\n        command: [sha256sum, network.xpkg]\n        inputs: [\":crossplane.package\"]\n")
}

// digestIn is the sha256 sha256sum printed of the package.
func digestIn(spec *scenario, printed string) string {
	spec.Helper()
	fields := strings.Fields(printed)
	spec.Expect(fields).To(HaveLen(2), printed)
	spec.Expect(fields[1]).To(Equal("network.xpkg"), printed)
	spec.Expect(fields[0]).To(HaveLen(64), printed)
	return fields[0]
}

// Crossplane projects / A Crossplane project packages its function of the runtime images another project leaves, of the same images each time; one whose image nothing leaves is refused naming it, and one that depends on a package is refused as not served.
func TestACrossplaneProjectPackagesItsFunctionFromItsRuntimeImages(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.crossplaneProjectWorkspace()
	const (
		project = "//fn:crossplane.package"
		digest  = "//fn:custom.digest"
	)
	xrd := workspace.file("fn/apis/xrd.yaml")
	written := func(when string) string {
		return fmt.Sprintf("# %s, at %d\n%s", when, time.Now().UnixNano(), xrd)
	}
	workspace.write("fn/apis/xrd.yaml", written("built first"))
	first := workspace.build(of(digest)).succeeded()
	spec.Expect(first.cameFrom(project)).To(Equal("executed"))
	spec.Expect(first.needsOf(project)).To(ContainElements("//fn/runtime:gib.package/linux-amd64", "//fn/runtime:gib.package/linux-arm64"))
	// Built again of a comment no build has had: run again, and the same
	// images. The archive's entries are in no fixed order (Crossplane
	// writes them as a map of Go's ranges), so what is held the same is
	// what the package holds, each entry named by its digest.
	workspace.write("fn/apis/xrd.yaml", written("built again"))
	again := workspace.build(of(digest)).succeeded()
	spec.Expect(again.cameFrom(project)).To(Equal("executed"))
	spec.Expect(again.printed(digest)).To(Equal(first.printed(digest)))

	// A runtime image nothing leaves is refused by name, before anything
	// runs; the images gib leaves, above, are the control.
	said := workspace.file("fn/crossplane-project.yaml")
	workspace.write("fn/crossplane-project.yaml", strings.Replace(said, "pathPrefix: runtime/fn-runtime-linux", "pathPrefix: runtime/function", 1))
	unprovided := workspace.build(of(project))
	spec.Expect(unprovided.outcome()).To(Equal("BUILD_FAILURE"), unprovided.diagnostics())
	spec.Expect(unprovided.rules()).To(ContainElement(fileProvidedByNothing), unprovided.diagnostics())
	spec.Expect(unprovided.diagnostics()).To(ContainSubstring("fn/runtime/function-amd64.tar"))

	// A project that depends on a package, which its build would resolve
	// from a registry, is refused as not served.
	workspace.write("fn/crossplane-project.yaml", strings.Replace(said, "  functions:", "  dependencies:\n    - type: xpkg\n      xpkg: {apiVersion: pkg.crossplane.io/v1, kind: Provider, package: xpkg.crossplane.io/crossplane-contrib/provider-nop, version: v0.4.0}\n  functions:", 1))
	_, finding := workspace.projectRefused("PROJECT_DEPENDENCIES_NOT_SERVED", "crossplane.plugins.frontseat.dev")
	spec.Expect(finding.GetSourceLocation().GetPath()).To(Equal("fn/crossplane-project.yaml"))
}

// crossplaneProjectWorkspace is a Crossplane project, fn, of one
// definition and one function, whose runtime image for each architecture
// gib builds of fn/runtime from scratch, named as gib names it; fn's
// Component ships for both, and has an action of its own that prints the
// package's digest.
func (spec *scenario) crossplaneProjectWorkspace() *Workspace {
	spec.Helper()
	workspace := spec.fixtureWorkspace("crossplane", "plugins:\n  crossplane: {}\n  gib: {}\n  backstage: {}\n", "gib")
	testpins.Crossplane(spec.TB, workspace.directory)
	testpins.Gib(spec.TB, workspace.directory)
	testpins.Crane(spec.TB, workspace.directory)
	workspace.write("fn/crossplane-project.yaml", "apiVersion: dev.crossplane.io/v1alpha1\nkind: Project\nmetadata:\n  name: fleet\nspec:\n  repository: ghcr.io/example/fleet\n  architectures: [amd64, arm64]\n  schemas:\n    languages: [go, json]\n  functions:\n    - source: Tarball\n      tarball:\n        name: function\n        pathPrefix: runtime/fn-runtime-linux\n")
	workspace.write("fn/apis/xrd.yaml", "apiVersion: apiextensions.crossplane.io/v2\nkind: CompositeResourceDefinition\nmetadata:\n  name: xnetworks.example.org\nspec:\n  group: example.org\n  names:\n    kind: XNetwork\n    plural: xnetworks\n  scope: Namespaced\n  versions:\n    - name: v1\n      served: true\n      referenceable: true\n      schema:\n        openAPIV3Schema:\n          type: object\n          properties:\n            spec:\n              type: object\n              properties:\n                region:\n                  type: string\n")
	workspace.write("fn/runtime/jib.yaml", "apiVersion: jib/v1alpha1\nkind: BuildFile\nfrom:\n  image: scratch\nentrypoint: [\"/function\"]\nlayers:\n  entries:\n    - name: program\n      files:\n        - src: static\n          dest: /\n")
	workspace.write("fn/runtime/static/function", "a function\n")
	return workspace.write("fn/catalog-info.yaml", "apiVersion: backstage.io/v1alpha1\nkind: Component\nmetadata:\n  name: fn\nspec:\n  type: service\n  lifecycle: production\n  owner: team\n  frontseat:\n    platforms: [linux/amd64, linux/arm64]\n    actions:\n      digest:\n        command: [sh, -ec, 'tar -tf fleet.xpkg | sort | sha256sum']\n        inputs: [\":crossplane.package\"]\n")
}
