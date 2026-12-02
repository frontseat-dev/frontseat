package build_test

import (
	"testing"

	. "github.com/onsi/gomega"
)

// pnpm / A workspace is installed offline from the store its fetch kept,
// as one project named by its directory where its root says no name.
func TestAPnpmWorkspaceIsInstalledOfflineFromTheStoreItsFetchKept(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	// A pnpm workspace at the repository's root, of no name, and two
	// packages, as pnpm 11 wrote its lock: app links lib and depends on
	// is-number 7, lib on is-number 6. is-number 7 is patched by a patch
	// beside no patches/ (fixes/), which the fetch and the install read,
	// and the workspace's .pnpmfile.cjs, whose checksum the lock holds,
	// is loaded by the install and never by the networked fetch, with
	// the file beside it that it requires.
	workspace := spec.pnpmWorkspace("pnpm: {}")
	var named []string
	for _, project := range workspace.projects() {
		named = append(named, project.GetKind()+" "+project.GetName())
	}
	spec.Expect(named).To(ConsistOf("pnpm-install ."))
	const fetch, install = "//:pnpm.fetch", "//:pnpm.install"
	built := workspace.build(of(install))
	spec.Expect(built.outcome()).To(Equal("SUCCESS"), "%s\n%s\n%s", built.diagnostics(), built.printed(fetch), built.printed(install))
	// Built again with nothing changed, nothing is installed again.
	spec.Expect(workspace.build(of(install)).cameFrom(install)).NotTo(Equal("executed"))

	// The pnpmfile requires a file beside it, which the install is given.
	// The control: without it, the install fails.
	helper := workspace.file("pnpmfile-helper.cjs")
	workspace.remove("pnpmfile-helper.cjs")
	lacking := workspace.build(of(install))
	spec.Expect(lacking.outcome()).To(Equal("BUILD_FAILURE"), lacking.diagnostics())
	spec.Expect(lacking.printed(install)).To(ContainSubstring("pnpmfile-helper"))
	workspace.write("pnpmfile-helper.cjs", helper)

	// The control: a root that says a name is named by it.
	workspace.write("package.json", `{"name":"portal","private":true}`)
	named = nil
	for _, project := range workspace.projects() {
		named = append(named, project.GetKind()+" "+project.GetName())
	}
	spec.Expect(named).To(ConsistOf("pnpm-install portal"))

	// A manifest the lock no longer matches is refused by pnpm, as a
	// developer's `pnpm install --frozen-lockfile` refuses it, and nothing
	// is installed.
	workspace.write("packages/lib/package.json", `{"name":"lib","version":"1.0.0","dependencies":{"is-number":"5.0.0"}}`)
	stale := workspace.build(of(install))
	spec.Expect(stale.outcome()).To(Equal("BUILD_FAILURE"), stale.diagnostics())
	spec.Expect(stale.printed(install)).To(ContainSubstring("OUTDATED_LOCKFILE"))
}
