package build_test

import (
	"encoding/json"
	"testing"

	. "github.com/onsi/gomega"
)

// Package install / A standalone npm package or a member of a pnpm or
// Yarn workspace may declare hooks. Installation keeps the dependencies
// while leaving the workspace's scripts to its own declared actions.
func TestPackageInstallationDoesNotRunWorkspaceLifecycleScripts(t *testing.T) {
	t.Parallel()

	t.Run("npm", func(t *testing.T) {
		spec := newScenario(t)
		workspace := spec.npmWorkspace("npm: {}, backstage: {}", "esbuild")
		writeFailingPackageScripts(spec, workspace, "web/package.json", "preinstall", "postinstall", "preprepare", "prepare", "postprepare", "dependencies")
		// esbuild's npm postinstall replaces its launcher with the Linux ELF binary.
		workspace.write("web/catalog-info.yaml", `apiVersion: backstage.io/v1alpha1
kind: Component
metadata: {name: hook-check}
spec:
  type: service
  lifecycle: production
  owner: team
  frontseat:
    actions:
      hook-check:
        command: [node, -e, "const fs = require('node:fs'); if (fs.readFileSync('node_modules/esbuild/bin/esbuild').subarray(1, 4).toString() !== 'ELF') process.exit(1)"]
        tools: [node]
        inputs: [":npm.install"]
`)
		const install, checked = "//web:npm.install", "//web:custom.hook-check"
		built := workspace.build(of(checked))
		spec.Expect(built.outcomeOf(checked)).To(Equal("passed"), "%s\n%s\n%s", built.diagnostics(), built.printed(install), built.printed(checked))
	})

	t.Run("pnpm", func(t *testing.T) {
		spec := newScenario(t)
		workspace := spec.pnpmWorkspace("pnpm", "pnpm: {}")
		writeFailingPackageScripts(spec, workspace, "package.json", "pnpm:devPreinstall", "preprepare")
		writeFailingPackageScripts(spec, workspace, "packages/lib/package.json", "postinstall", "postprepare")
		const install = "//:pnpm.install"
		built := workspace.build(of(install))
		spec.Expect(built.outcomeOf(install)).To(Equal("passed"), "%s\n%s", built.diagnostics(), built.printed(install))
	})

	t.Run("Yarn", func(t *testing.T) {
		spec := newScenario(t)
		workspace := spec.yarnWorkspace("yarn: {}", "yarn", "portal")
		writeFailingPackageScripts(spec, workspace, "portal/package.json", "preinstall")
		writeFailingPackageScripts(spec, workspace, "portal/packages/lib/package.json", "postinstall")
		const install = "//portal:yarn.install"
		built := workspace.build(of(install))
		spec.Expect(built.outcomeOf(install)).To(Equal("passed"), "%s\n%s", built.diagnostics(), built.printed(install))
	})
}

// pnpm / An allowed dependency hook runs only during the offline install.
// Its output remains available even beside a failing workspace hook.
func TestPnpmKeepsAllowedDependencyLifecycleOutputFromOfflineInstall(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := spec.pnpmWorkspace("pnpm-install-hooks", "pnpm: {}, backstage: {}")
	writeFailingPackageScripts(spec, workspace, "packages/app/package.json", "postinstall")
	workspace.write("catalog-info.yaml", `apiVersion: backstage.io/v1alpha1
kind: Component
metadata: {name: hook-check}
spec:
  type: service
  lifecycle: production
  owner: team
  frontseat:
    actions:
      hook-check:
        command: [node, -e, "const fs = require('node:fs'); const installed = fs.realpathSync('packages/app/node_modules/hook-dependency'); const relative = require('node:path').relative(process.cwd(), installed); if (!fs.readFileSync(installed + '/hook-ran', 'utf8').endsWith('/' + relative)) process.exit(1)"]
        tools: [node]
        inputs: [":pnpm.install"]
`)
	const fetch, install, checked = "//:pnpm.fetch", "//:pnpm.install", "//:custom.hook-check"
	built := workspace.build(of(checked))
	spec.Expect(built.outcomeOf(checked)).To(Equal("passed"), "%s\n%s\n%s", built.diagnostics(), built.printed(install), built.printed(checked))
	spec.Expect(built.printed(fetch)).NotTo(ContainSubstring("dependency-postinstall-ran"))
	spec.Expect(built.printed(install)).To(ContainSubstring("dependency-postinstall-ran"))
}

// Set the named scripts to fail. With no names, clear the scripts for the control.
func writeFailingPackageScripts(spec *scenario, workspace *Workspace, path string, hooks ...string) {
	spec.Helper()
	var manifest map[string]json.RawMessage
	spec.Expect(json.Unmarshal([]byte(workspace.file(path)), &manifest)).To(Succeed())
	scripts := map[string]string{}
	if existing := manifest["scripts"]; existing != nil && len(hooks) > 0 {
		spec.Expect(json.Unmarshal(existing, &scripts)).To(Succeed())
	}
	for _, hook := range hooks {
		scripts[hook] = "node -e \"process.exit(73)\""
	}
	var err error
	manifest["scripts"], err = json.Marshal(scripts)
	spec.Expect(err).NotTo(HaveOccurred())
	encoded, err := json.Marshal(manifest)
	spec.Expect(err).NotTo(HaveOccurred())
	workspace.write(path, string(encoded))
}
