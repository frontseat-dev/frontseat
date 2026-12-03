package build_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	. "github.com/onsi/gomega"
)

// uv / A workspace is installed offline from what its fetch kept, as one
// project; a file none of its projects holds runs nothing again, and an
// edit of a project's source installs again and fetches nothing.
func TestAUvWorkspaceIsInstalledOfflineFromWhatItsFetchKept(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	// A uv workspace of a virtual root and two projects, as uv 0.13 wrote
	// its lock: lib, which uv builds itself (uv_build), and hlib, built by
	// hatchling, which no lock pins, depending on idna 3.10 of PyPI.
	workspace := spec.uvWorkspace("uv: {}", "uv", "uv")
	var kinds []string
	for _, project := range workspace.projects() {
		kinds = append(kinds, project.GetKind())
	}
	spec.Expect(kinds).To(ConsistOf("uv-workspace"))
	const fetch, install = "//:uv.fetch/packages", "//:uv.install"
	built := workspace.build(of(install))
	spec.Expect(built.outcome()).To(Equal("SUCCESS"), "%s\n%s\n%s", built.diagnostics(), built.printed(fetch), built.printed(install))
	spec.Expect(built.printed(install)).To(SatisfyAll(ContainSubstring("+ hlib==0.1.0"), ContainSubstring("+ idna==3.10"), ContainSubstring("+ lib==0.1.0")))
	// Built again with nothing changed, nothing is installed again.
	spec.Expect(workspace.build(of(install)).cameFrom(install)).NotTo(Equal("executed"))

	// A file the workspace's projects do not hold changed, by a word no
	// build saw: nothing runs again.
	workspace.write("docs/notes.md", "# Notes\n\nChanged, and read by nothing of the build: "+nonce(spec)+"\n")
	unrelated := workspace.build(of(install)).succeeded()
	spec.Expect(unrelated.ranOnAWorker()).To(BeZero(), unrelated.ranSince(built))

	// A project's source changed: the install runs again, since uv builds
	// the project from its directory, and the fetch, which reads the
	// manifests and the lock alone, does not.
	installsAgainAndFetchesNothing(spec, workspace, "packages/hlib/src/hlib/__init__.py")

	// The control: the lock changed, by a comment uv reads past, and the
	// fetch runs again.
	workspace.write("uv.lock", workspace.file("uv.lock")+"\n# "+nonce(spec)+"\n")
	locked := workspace.build(of(install)).succeeded()
	spec.Expect(locked.cameFrom(fetch)).To(Equal("executed"), locked.diagnostics())

	// A manifest the lock no longer matches is refused by uv, as a
	// developer's `uv sync --locked` refuses it, and nothing is installed.
	workspace.write("packages/lib/pyproject.toml", strings.Replace(workspace.file("packages/lib/pyproject.toml"), `version = "0.1.0"`, `version = "0.2.0"`, 1))
	stale := workspace.build(of(install))
	spec.Expect(stale.outcome()).To(Equal("BUILD_FAILURE"), stale.diagnostics())
	spec.Expect(stale.printed(fetch)).To(ContainSubstring("--locked"))
	spec.Expect(stale.outcomeOf(install)).To(Equal("skipped"))
}

// uv / What a workspace's projects are built with is resolved by uv, a
// range as it is written, into a record of each requirement at one
// version with the sha256 of each of its files, which the fetch reads and
// brings into the cache checked, and so is kept by: the install builds
// offline with what the record holds.
func TestAUvWorkspaceIsBuiltWithWhatItsResolveRecorded(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	// hlib is built by hatchling, named by no version.
	workspace := spec.uvWorkspace("uv: {}", "uv", "uv")
	const resolve, fetch, install = "//:uv.fetch/build", "//:uv.fetch/packages", "//:uv.install"
	built := workspace.build(of(install))
	spec.Expect(built.outcome()).To(Equal("SUCCESS"), "%s\n%s\n%s\n%s", built.diagnostics(), built.printed(resolve), built.printed(fetch), built.printed(install))
	spec.Expect(built.printed(resolve)).To(SatisfyAll(MatchRegexp(`(?m)^hatchling==\S+ \\$`), ContainSubstring("--hash=sha256:")))
	spec.Expect(built.needsOf(fetch)).To(ContainElement(resolve))
	spec.Expect(built.printed(install)).To(ContainSubstring("+ hlib==0.1.0"))

	// The control: hatchling named by a range is resolved as uv resolves
	// it, and not refused.
	manifest := "packages/hlib/pyproject.toml"
	workspace.write(manifest, strings.Replace(workspace.file(manifest), `requires = ["hatchling"]`, `requires = ["hatchling>=1.27,<2"]`, 1))
	ranged := workspace.build(of(install))
	spec.Expect(ranged.outcome()).To(Equal("SUCCESS"), "%s\n%s", ranged.diagnostics(), ranged.printed(resolve))
	spec.Expect(ranged.printed(resolve)).To(MatchRegexp(`(?m)^hatchling==1\.`))
}

// uv / What `uv pip` alone reads of a workspace's settings,
// `[tool.uv.pip]`, which the developer's `uv sync` does not, changes
// nothing of what its projects are built with: a valid workspace whose
// pip settings would leave its build backends out of a record, and reach
// no index, is built.
func TestWhatUvPipAloneReadsChangesNothingAWorkspaceIsBuiltWith(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.uvWorkspace("uv: {}", "uv", "uv")
	const resolve, install = "//:uv.fetch/build", "//:uv.install"
	workspace.write("pyproject.toml", workspace.file("pyproject.toml")+"\n[tool.uv.pip]\nno-emit-package = [\"hatchling\", \"setuptools\", \"uv-build\"]\nno-index = true\n")
	built := workspace.build(of(install))
	spec.Expect(built.outcome()).To(Equal("SUCCESS"), "%s\n%s\n%s", built.diagnostics(), built.printed(resolve), built.printed(install))
	spec.Expect(built.printed(resolve)).To(MatchRegexp(`(?m)^hatchling==\S+ \\$`))
	spec.Expect(built.printed(install)).To(ContainSubstring("+ hlib==0.1.0"))
}

// uv / The resolve is kept by what it resolves alone: it reads no file,
// so an edit of the workspace's manifest that changes no build
// requirement resolves nothing again, and a build requirement or a
// setting the sync resolves build requirements by, changed, does.
func TestAUvResolveIsKeptByWhatItResolvesAlone(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.uvWorkspace("uv: {}", "uv", "uv")
	const resolve = "//:uv.fetch/build"
	workspace.build(of(resolve)).succeeded()

	// The root's description changed: the resolve is not run again.
	workspace.write("pyproject.toml", strings.Replace(workspace.file("pyproject.toml"), `version = "0.1.0"`, `version = "0.1.0"`+"\ndescription = \""+nonce(spec)+"\"", 1))
	described := workspace.build(of(resolve)).succeeded()
	spec.Expect(described.cameFrom(resolve)).NotTo(Equal("executed"), described.diagnostics())

	// The control: a build requirement changed, and it is resolved again.
	// A resolve is kept by what it resolves alone, so each run changes it
	// to what no run before resolved: a version that does not exist is
	// left out.
	now := time.Now()
	manifest := "packages/hlib/pyproject.toml"
	workspace.write(manifest, strings.Replace(workspace.file(manifest), `requires = ["hatchling"]`, fmt.Sprintf(`requires = ["hatchling>=1.20,!=0.0.%d"]`, now.UnixNano()), 1))
	required := workspace.build(of(resolve)).succeeded()
	spec.Expect(required.cameFrom(resolve)).To(Equal("executed"), required.diagnostics())

	// A setting the sync resolves build requirements by changed, and it
	// is resolved again, by it: nothing newer than the date, so the
	// hatchling of then (1.32.4) and not the newest (1.33.0, uploaded on
	// 2026-10-28), while the uv-build another member asks for is there
	// (0.13.0, uploaded on 2026-10-09). A time of that day's first hour,
	// of no run before.
	cutoff := time.Date(2026, 10, 15, 0, 0, 0, 0, time.UTC).Add(time.Duration(now.UnixNano() % int64(time.Hour)))
	workspace.write("pyproject.toml", workspace.file("pyproject.toml")+"\n[tool.uv]\nexclude-newer = \""+cutoff.Format(time.RFC3339Nano)+"\"\n")
	dated := workspace.build(of(resolve)).succeeded()
	spec.Expect(dated.cameFrom(resolve)).To(Equal("executed"), dated.diagnostics())
	spec.Expect(dated.printed(resolve)).To(MatchRegexp(`(?m)^hatchling==1\.32\.4 `))
}

// uv / A record that holds a backend older than the newest is what the
// install builds with: hlib requires hatchling by no version, and its
// build fails unless the hatchling that builds it is of 1.25, which is
// the newest the record holds where the settings say nothing of
// hatchling newer than 2024-10-01 (1.25.0; 1.26.0 was uploaded on
// 2024-11-10). The control: the same build with nothing said of when,
// whose record holds the newest, fails, saying the hatchling it was
// built with.
func TestAUvWorkspaceIsBuiltWithTheBackendItsRecordHolds(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.uvWorkspace("uv: {}", "uv", "uv")
	const resolve, install = "//:uv.fetch/build", "//:uv.install"
	// A build hook of hlib's own that fails its build where hatchling is
	// not of 1.25, saying which it is.
	workspace.write("packages/hlib/hatch_build.py", "from hatchling.__about__ import __version__\nfrom hatchling.builders.hooks.plugin.interface import BuildHookInterface\n\n\nclass Held(BuildHookInterface):\n    def initialize(self, version, build_data):\n        if not __version__.startswith(\"1.25.\"):\n            raise SystemExit(f\"built with hatchling {__version__}\")\n")
	manifest := "packages/hlib/pyproject.toml"
	workspace.write(manifest, workspace.file(manifest)+"\n[tool.hatch.build.hooks.custom]\n")
	root := workspace.file("pyproject.toml")
	workspace.write("pyproject.toml", root+"\n[tool.uv]\nexclude-newer-package = { hatchling = \"2024-10-01T00:00:00Z\" }\n")
	held := workspace.build(of(install))
	spec.Expect(held.outcome()).To(Equal("SUCCESS"), "%s\n%s\n%s", held.diagnostics(), held.printed(resolve), held.printed(install))
	spec.Expect(held.printed(resolve)).To(MatchRegexp(`(?m)^hatchling==1\.25\.0 `))
	spec.Expect(held.printed(install)).To(ContainSubstring("+ hlib==0.1.0"))

	// The control: nothing said of when, the record holds the newest
	// hatchling, which the hook refuses, saying it.
	workspace.write("pyproject.toml", root)
	newest := workspace.build(of(install))
	spec.Expect(newest.outcome()).To(Equal("BUILD_FAILURE"), newest.diagnostics())
	spec.Expect(newest.printed(resolve)).NotTo(MatchRegexp(`(?m)^hatchling==1\.25\.`))
	spec.Expect(newest.printed(install)).To(MatchRegexp(`built with hatchling 1\.(2[6-9]|[3-9]\d)\.`))
}

// uv / Every build is held to the build constraints the lock records,
// where uv sync takes them, which uv records of the root's manifest
// though a uv.toml is there: hlib's backend is resolved below 1.20, as the
// root's build-constraint-dependencies says, and the install builds hlib
// offline with it.
func TestAUvWorkspacesBuildsAreHeldToTheConstraintsItsLockRecords(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.uvWorkspace("uv: {}", "uv", "uv")
	const resolve, install = "//:uv.fetch/build", "//:uv.install"
	workspace.write("uv.toml", "# What uv reads in place of the manifest's [tool.uv].\n")
	workspace.write("pyproject.toml", workspace.file("pyproject.toml")+"\n[tool.uv]\nbuild-constraint-dependencies = [\"hatchling<1.20\"]\n")
	// What uv lock writes of it, after the members.
	workspace.write("uv.lock", strings.Replace(workspace.file("uv.lock"), "    \"lib\",\n]\n", "    \"lib\",\n]\nbuild-constraints = [{ name = \"hatchling\", specifier = \"<1.20\" }]\n", 1))
	built := workspace.build(of(install))
	spec.Expect(built.outcome()).To(Equal("SUCCESS"), "%s\n%s\n%s", built.diagnostics(), built.printed(resolve), built.printed(install))
	spec.Expect(built.printed(resolve)).To(MatchRegexp(`(?m)^hatchling==1\.1\d\.`))
	spec.Expect(built.printed(install)).To(ContainSubstring("+ hlib==0.1.0"))
}

// uv / A wheel beneath the workspace that a project depends on by path is
// given to the fetch and the install, which each check it by the sha256
// the lock holds.
func TestAUvWorkspacesWheelOfItsOwnIsInstalledCheckedByItsHash(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	// A virtual root that depends on vendor/thing-1.0.0-py3-none-any.whl
	// by path, as uv 0.13 wrote its lock.
	workspace := spec.uvWorkspace("uv: {}", "uv-wheel", "uv")
	const fetch, install = "//:uv.fetch/packages", "//:uv.install"
	built := workspace.build(of(install))
	spec.Expect(built.outcome()).To(Equal("SUCCESS"), "%s\n%s\n%s", built.diagnostics(), built.printed(fetch), built.printed(install))
	spec.Expect(built.printed(install)).To(ContainSubstring("+ thing==1.0.0"))

	// A wheel that is not what the lock holds is refused by uv as it
	// fetches, by its hash.
	workspace.appends("vendor/thing-1.0.0-py3-none-any.whl", "\x00")
	unlike := workspace.build(of(install))
	spec.Expect(unlike.outcome()).To(Equal("BUILD_FAILURE"), unlike.diagnostics())
	spec.Expect(unlike.printed(fetch)).To(ContainSubstring("Hash mismatch"))
}

// uv / A project the workspace depends on by path, beneath its root and
// no member of it, is built by the install from its directory, offline,
// as the workspace's own projects are: the fetch builds and runs nothing
// of it, and brings what it depends on of PyPI, and so an edit of its
// source installs again and fetches nothing.
func TestAUvWorkspacesPathDependencyIsBuiltByTheInstall(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	// A virtual root that depends by an editable path on vendored, a
	// project built by uv_build that depends on six of PyPI, which
	// nothing else does, as uv 0.13 wrote its lock.
	workspace := spec.uvWorkspace("uv: {}", "uv-path", "uv")
	const fetch, install = "//:uv.fetch/packages", "//:uv.install"
	built := workspace.build(of(install))
	spec.Expect(built.outcome()).To(Equal("SUCCESS"), "%s\n%s\n%s", built.diagnostics(), built.printed(fetch), built.printed(install))
	spec.Expect(built.printed(install)).To(SatisfyAll(ContainSubstring("+ vendored==0.1.0"), ContainSubstring("+ six==1.17.0")))
	spec.Expect(built.printed(fetch)).To(SatisfyAll(ContainSubstring("+ six==1.17.0"), Not(ContainSubstring("vendored"))))

	// vendored's source changed: the install runs again, and the fetch,
	// which reads no project's source, does not.
	installsAgainAndFetchesNothing(spec, workspace, "vendored/src/vendored/__init__.py")

	// The control: vendored's manifest, which the fetch reads for what
	// vendored is built with, changed by a comment, and the fetch runs
	// again.
	workspace.write("vendored/pyproject.toml", workspace.file("vendored/pyproject.toml")+"\n# "+nonce(spec)+"\n")
	manifest := workspace.build(of(install)).succeeded()
	spec.Expect(manifest.cameFrom(fetch)).To(Equal("executed"), manifest.diagnostics())
}

// installsAgainAndFetchesNothing changes the source of a project uv
// builds, `module`, by a word no build saw, and holds that the install
// runs again, since uv builds the project from its directory, and the
// fetch, which reads no project's source, does not.
func installsAgainAndFetchesNothing(spec *scenario, workspace *Workspace, module string) {
	spec.Helper()
	const fetch, install = "//:uv.fetch/packages", "//:uv.install"
	workspace.write(module, workspace.file(module)+"\nWORD = \""+nonce(spec)+"\"\n")
	edited := workspace.build(of(install)).succeeded()
	spec.Expect(edited.cameFrom(install)).To(Equal("executed"), edited.diagnostics())
	spec.Expect(edited.cameFrom(fetch)).NotTo(Equal("executed"), edited.diagnostics())
}
