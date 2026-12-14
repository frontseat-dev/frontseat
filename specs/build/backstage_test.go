package build_test

import (
	"runtime"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/stack/testsupport/testgrid"
	"github.com/frontseat-dev/frontseat/testsupport/testpins"
	. "github.com/onsi/gomega"
)

// Backstage / The CLI builds, lints and tests each package of a
// repository as its role says, from the Yarn install, and builds none
// again where nothing changed.
func TestTheBackstageCLIBuildsLintsAndTestsEachPackageAsItsRoleSays(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	// The archive's backstage-hello, as `backstage-cli new` lays one out:
	// a common library, a frontend plugin and a backend plugin linking
	// it, and a backend packing the backend plugin, with better-sqlite3,
	// whose native module the install builds from source.
	workspace := spec.yarnWorkspace("yarn: {}, backstage: {}", "backstage", "")
	writeFailingPackageScripts(spec, workspace, "package.json", "preinstall")
	kinds := map[string]string{}
	for _, project := range workspace.projects() {
		kinds[project.GetRef().GetRoot()+" "+project.GetKind()] = project.GetName()
	}
	spec.Expect(kinds).To(Equal(map[string]string{
		" yarn-install":                           "root",
		" backstage-repository":                   "root",
		"plugins/hello backstage-package":         "@hello/common",
		"plugins/hello-react backstage-package":   "@hello/react",
		"plugins/hello-backend backstage-package": "@hello/backend",
		"packages/backend backstage-package":      "backend",
	}))
	labels := []string{
		"//:backstage.compile/types",
		"//plugins/hello:backstage.compile",
		"//plugins/hello-react:backstage.compile",
		"//plugins/hello-backend:backstage.compile",
		"//packages/backend:backstage.package",
		"//plugins/hello-react:backstage.lint",
	}
	built := workspace.build(of(labels...))
	spec.Expect(built.says()).To(BeEmpty())
	spec.Expect(built.outcome()).To(Equal("SUCCESS"), "%s\n%s", built.diagnostics(), built.printed("//:yarn.install"))
	// The backend packs the plugin as the plugin's own build left it.
	spec.Expect(built.printed("//packages/backend:backstage.package")).To(ContainSubstring("Moving @hello/backend into dist workspace"))
	spec.Expect(workspace.build(of(labels...)).cameFrom("//packages/backend:backstage.package")).NotTo(Equal("executed"))
	// Each package's tests, the one that reads the shared contract by a
	// path its Component's catalog file names among them.
	tests := []string{
		"//plugins/hello:backstage.test",
		"//plugins/hello-react:backstage.test",
		"//plugins/hello-backend:backstage.test",
		"//packages/backend:backstage.test",
	}
	tested := workspace.build(of(tests...), testsOnly())
	spec.Expect(tested.outcome()).To(Equal("SUCCESS"), tested.diagnostics())
	for _, label := range tests {
		spec.Expect(tested.outcomeOf(label)).To(Equal("passed"), "%s\n%s", label, tested.printed(label))
	}
	// A change to the library makes its build and the backend's that
	// packs it other actions than they were, which the grid builds (or
	// built, for a run of this spec before): neither is the build of the
	// library before it changed.
	library, backend := "//plugins/hello:backstage.compile", "//packages/backend:backstage.package"
	workspace.write("plugins/hello/src/index.ts", workspace.file("plugins/hello/src/index.ts")+"\nexport const again = true;\n")
	changed := workspace.build(of(labels...))
	spec.Expect(changed.outcome()).To(Equal("SUCCESS"), changed.diagnostics())
	spec.Expect(changed.action(library)).NotTo(Equal(built.action(library)))
	spec.Expect(changed.action(backend)).NotTo(Equal(built.action(backend)))

	// A package with no test left: the CLI has Jest pass a run of none
	// (--passWithNoTests), and Jest's own report says none ran, so its
	// test is idle and not passed, and a run of it alone ends
	// NO_TESTS_FOUND. The control is its tests passing, above.
	common := "//plugins/hello:backstage.test"
	workspace.remove("plugins/hello/src/index.test.ts")
	workspace.remove("plugins/hello/src/contract.test.ts")
	// Give this empty-suite invocation its own action on the shared grid.
	source := "plugins/hello/src/index.ts"
	workspace.write(source, workspace.file(source)+"\n// "+nonce(spec)+"\n")
	none := workspace.build(of(common), testsOnly())
	spec.Expect(none.cameFrom(common)).To(Equal("executed"), none.diagnostics())
	spec.Expect(none.outcomeOf(common)).To(Equal("idle"), "%s\n%s", none.diagnostics(), none.printed(common))
	spec.Expect(none.outcome()).To(Equal("NO_TESTS_FOUND"), none.diagnostics())
}

// Backstage / A production build installs a backend's production
// dependencies on a worker of each platform its entity ships for, and is
// refused by name, PLATFORM_NOT_SERVED, before anything runs, for a
// platform whose workers the daemon's settings do not name: the local
// stack's grid has workers of its own architecture alone, so a backend
// shipped for the other is refused there, never built on the wrong
// workers. The control: shipped for the grid's own architecture, which
// the settings name, the install runs and leaves the backend's
// node_modules.
func TestABackendsProductionInstallIsRefusedAPlatformTheSettingsDoNotName(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	native, other := "arm64", "amd64"
	if runtime.GOARCH == "amd64" {
		native, other = other, native
	}
	served := map[string]map[string]string{"linux/" + native: testgrid.Platform()}
	shipped := func(arch string) *Workspace {
		workspace := spec.yarnWorkspaceOn("yarn: {}, backstage: {}", "backstage", "", served)
		workspace.write("packages/backend/catalog-info.yaml", backendCatalog(arch, ""))
		return workspace
	}
	install := func(arch string) string { return "//packages/backend:backstage.install/production-linux-" + arch }

	refused := shipped(other).build(of(install(other)), production())
	spec.Expect(refused.outcome()).To(Equal("BUILD_FAILURE"), refused.diagnostics())
	spec.Expect(refused.ranOnAWorker()).To(BeZero())
	rules := []string{}
	for _, diagnostic := range refused.run.GetDiagnostics() {
		rules = append(rules, diagnostic.GetRuleId())
	}
	spec.Expect(rules).To(ContainElement("settings/platform-not-served"), refused.says())
	spec.Expect(refused.says()).To(ContainSubstring("linux/" + other))

	built := shipped(native).build(of(install(native)), production())
	spec.Expect(built.outcome()).To(Equal("SUCCESS"), built.diagnostics())
	spec.Expect(built.outcomeOf(install(native))).To(Equal("passed"), built.printed(install(native)))
}

// Backstage / An image of a backend holds its app as Backstage's own
// recipe lays it out: the production dependencies the backend's install
// leaves for the image's platform below, Yarn's links of workspaces kept
// as links (gib's preserve), and the bundle its package writes unpacked
// over them (gib's extract), owned by the base image's user. What the
// image holds is unpacked layer over layer, in the manifest's order, and
// run with the worker's Node: the backend resolves, the workspace plugin
// it links loads through its link and says what it exports, and the
// native module the install built for the platform opens a database. It is built so in a
// development build as in a production one, as Go's images are. The
// controls: the bundle copied packed into the same directory, which
// leaves the link leading nowhere and the plugin unloaded; and the
// dependencies copied as Jib copies, following the link, which gib
// refuses, the link leading nowhere it can read.
func TestABackstageBackendsImageHoldsItsAppAsBackstageLaysItOut(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	arch := runtime.GOARCH
	served := map[string]map[string]string{"linux/" + arch: testgrid.Platform()}
	workspace := spec.yarnWorkspaceOn("yarn: {}, backstage: {}, gib: {}", "backstage", "", served)
	testpins.Gib(spec.TB, workspace.directory)
	image := "packages-backend-linux-" + arch + ".tar"
	workspace.write("packages/backend/catalog-info.yaml", backendCatalog(arch, `    actions:
      inspect:
        inputs: [":gib.package/linux-`+arch+`"]
        tools: [node]
        command:
          - sh
          - -ec
          - |
            layers=$(tar -xOf `+image+` manifest.json | node -e 'let s="";process.stdin.on("data",d=>s+=d).on("end",()=>console.log(JSON.parse(s)[0].Layers.join("\n")))')
            mkdir -p root
            for layer in $layers; do
              tar -xOf `+image+` "$layer" | tar -tvz | grep -E ' app/(package.json)?$' || true
              tar -xOf `+image+` "$layer" | tar -xz -C root
            done
            cd root/app
            echo "link $(readlink node_modules/@hello/backend)"
            node -e 'require.resolve("./packages/backend"); const p = require("@hello/backend"); if (!p.helloPlugin) process.exit(3); new (require("better-sqlite3"))(":memory:").prepare("select 1").get(); console.log("loaded")'
`))
	layers := func(bundle string) string {
		return `apiVersion: jib/v1alpha1
kind: BuildFile
from:
  image: scratch
layers:
  properties:
    user: "65532"
    group: "65532"
  entries:
    - name: dependencies
      files:
        - src: dist-app/${os}_${arch}
          dest: /app
          preserve: true
    - name: app
      files:
        - src: dist/bundle.tar.gz
` + bundle
	}
	unpacked := layers("          dest: /app\n          extract: true\n")
	workspace.write("packages/backend/jib.yaml", unpacked)
	inspect := "//packages/backend:custom.inspect"
	packaged := "//packages/backend:gib.package/linux-" + arch
	install := "//packages/backend:backstage.install/production-linux-" + arch
	for _, request := range [][]asking{{of(inspect)}, {of(inspect), production()}} {
		built := workspace.build(request...)
		spec.Expect(built.outcome()).To(Equal("SUCCESS"), "%s\n%s", built.diagnostics(), built.printed(inspect))
		spec.Expect(built.needsOf(packaged)).To(ContainElements(install, "//packages/backend:backstage.package"))
		printed := built.printed(inspect)
		spec.Expect(printed).To(ContainSubstring("link ../../plugins/hello-backend"))
		spec.Expect(printed).To(ContainSubstring("loaded"))
		spec.Expect(printed).To(ContainSubstring("65532"))
		spec.Expect(printed).NotTo(ContainSubstring("0/0"))
	}

	// The control: the bundle copied packed, into the same directory. The
	// image is built, and the plugin is not found through its link.
	workspace.write("packages/backend/jib.yaml", layers("          dest: /app/bundle.tar.gz\n"))
	packed := workspace.build(of(inspect))
	spec.Expect(packed.outcome()).NotTo(Equal("SUCCESS"))
	spec.Expect(packed.outcomeOf(packaged)).To(Equal("passed"), packed.diagnostics())
	spec.Expect(packed.printed(inspect)).To(ContainSubstring("link ../../plugins/hello-backend"))
	spec.Expect(packed.printed(inspect)).To(ContainSubstring("Cannot find module"))
	spec.Expect(packed.printed(inspect)).NotTo(ContainSubstring("loaded"))

	// The control: the dependencies copied as Jib copies them.
	workspace.write("packages/backend/jib.yaml", strings.Replace(unpacked, "          preserve: true\n", "", 1))
	followed := workspace.build(of(packaged))
	spec.Expect(followed.outcome()).NotTo(Equal("SUCCESS"))
	spec.Expect(followed.printed(packaged)).To(ContainSubstring("non-file, non-directory"))
}

// backendCatalog is the catalog file of the fixture's backend, shipped for
// linux/<arch>, its frontseat section ending with more.
func backendCatalog(arch, more string) string {
	return `apiVersion: backstage.io/v1alpha1
kind: Component
metadata:
  name: backend
spec:
  type: service
  lifecycle: experimental
  owner: team
  subcomponentOf: backstage-hello
  frontseat:
    platforms: [linux/` + arch + `]
` + more
}
