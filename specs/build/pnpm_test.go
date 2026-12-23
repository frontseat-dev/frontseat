package build_test

import (
	"strings"
	"testing"

	. "github.com/onsi/gomega"
)

// pnpm / The networked action verifies the same workspace the offline
// install sees, with lifecycle scripts suppressed even for a root hook.
func TestPnpmVerifiesTheWorkspaceBeforeItsOfflineInstall(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := spec.pnpmWorkspace("pnpm", "pnpm: {}")
	workspace.remove(".pnpmfile.cjs")
	lock := workspace.file("pnpm-lock.yaml")
	before, after, found := strings.Cut(lock, "pnpmfileChecksum:")
	spec.Expect(found).To(BeTrue())
	_, rest, _ := strings.Cut(after, "\n")
	workspace.write("pnpm-lock.yaml", before+rest)
	workspace.write("pnpm-workspace.yaml", workspace.file("pnpm-workspace.yaml")+"\nminimumReleaseAge: 1440\n")
	writeFailingPackageScripts(spec, workspace, "package.json", "pnpm:devPreinstall", "preinstall")
	const fetch, install = "//:pnpm.fetch", "//:pnpm.install"
	built := workspace.build(of(install))
	spec.Expect(built.outcome()).To(Equal("SUCCESS"), "%s\n%s\n%s", built.diagnostics(), built.printed(fetch), built.printed(install))

	// A stale member must be caught while fetching.
	workspace.write("packages/lib/package.json", `{"name":"lib","dependencies":{"is-number":"7.0.0"}}`)
	stale := workspace.build(of(install))
	spec.Expect(stale.outcome()).To(Equal("BUILD_FAILURE"), stale.diagnostics())
	spec.Expect(stale.printed(fetch)).To(ContainSubstring("ERR_PNPM_OUTDATED_LOCKFILE"))
}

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
	workspace := spec.pnpmWorkspace("pnpm", "pnpm: {}")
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

// pnpm / What pnpm copies into an install, from inside the workspace, is
// given to the install: a workspace package another injects that pnpm
// copies, and a directory a package depends on by `file:`; and a tarball,
// whose integrity the lock holds, which the fetch reads too. A workspace
// package injected that pnpm dedupes to a link is linked, and given whole
// to no action.
func TestWhatPnpmCopiesIntoAnInstallIsGivenToIt(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	// app injects lib and peer and depends on is-number 7: pnpm links lib,
	// whose dependencies are its own, and copies peer, whose peer
	// is-number is app's; and app depends on vendor/tool, a directory, and
	// on vendor/thing-1.0.0.tgz, a tarball, each by `file:`, as pnpm 11
	// wrote its lock.
	workspace := spec.pnpmWorkspace("pnpm-copied", "pnpm: {}")
	const fetch, install = "//:pnpm.fetch", "//:pnpm.install"
	built := workspace.build(of(install))
	spec.Expect(built.outcome()).To(Equal("SUCCESS"), "%s\n%s\n%s", built.diagnostics(), built.printed(fetch), built.printed(install))

	// A file of what is copied, changed by a word no build saw, installs
	// again, and the fetch is not run again for it.
	for _, file := range []string{"packages/peer/index.js", "vendor/tool/index.js"} {
		workspace.appends(file, "// "+nonce(spec)+"\n")
		again := workspace.build(of(install))
		spec.Expect(again.outcome()).To(Equal("SUCCESS"), again.diagnostics())
		spec.Expect(again.cameFrom(install)).To(Equal("executed"), file)
		spec.Expect(again.cameFrom(fetch)).NotTo(Equal("executed"), file)
	}
	// The control: a file of a package nothing copies, the one pnpm links
	// though it is injected among them, changed, installs nothing again.
	for _, file := range []string{"packages/lib/index.js", "packages/app/index.js"} {
		workspace.appends(file, "// "+nonce(spec)+"\n")
		spec.Expect(workspace.build(of(install)).cameFrom(install)).NotTo(Equal("executed"), file)
	}

	// A tarball that is not what the lock holds is refused by pnpm, which
	// checks it by its integrity as it fetches.
	workspace.appends("vendor/thing-1.0.0.tgz", "\x00")
	unlike := workspace.build(of(install))
	spec.Expect(unlike.outcome()).To(Equal("BUILD_FAILURE"), unlike.diagnostics())
	spec.Expect(unlike.printed(fetch)).To(ContainSubstring("ERR_PNPM_TARBALL_INTEGRITY"))
}
