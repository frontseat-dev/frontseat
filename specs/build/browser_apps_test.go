package build_test

import (
	"fmt"
	"strings"
	"testing"

	. "github.com/onsi/gomega"
)

// A consumer has only the compiler's output. Use the filenames in its HTML
// so missing hashed assets or a directory of sources cannot pass this check.
func browserConsumer(workspace *Workspace, action, directory, marker string) {
	workspace.write("web/catalog-info.yaml", fmt.Sprintf(`apiVersion: backstage.io/v1alpha1
kind: Component
metadata: {name: web}
spec:
  type: service
  lifecycle: production
  owner: team
  frontseat:
    actions:
      served:
        tools: [node]
        inputs: [%q]
        command:
          - node
          - -e
          - |
            const fs = require('node:fs')
            const path = require('node:path')
            const [root, marker] = process.argv.slice(1)
            const html = fs.readFileSync(path.join(root, 'index.html'), 'utf8')
            const scripts = [...html.matchAll(/<script\b[^>]*\bsrc="([^"]+)"/gi)].map(match => match[1])
            const styles = [...html.matchAll(/<link\b[^>]*>/gi)]
              .filter(([tag]) => /\brel="stylesheet"/i.test(tag))
              .map(([tag]) => tag.match(/\bhref="([^"]+)"/i)[1])
            const asset = url => fs.readFileSync(path.join(root, url.split(/[?#]/)[0]), 'utf8')
            if (!scripts.map(asset).some(script => script.includes(marker))) throw Error('entry bundle does not contain ' + marker)
            const inline = [...html.matchAll(/<style\b[^>]*>([\s\S]*?)<\/style>/gi)].map(match => match[1])
            if (![...inline, ...styles.map(asset)].some(css => css.includes('--heading-color'))) throw Error('missing application CSS')
          - %q
          - %q
`, action, directory, marker))
}

func TestReactBuildsWithViteAndChecksItsTypedComponents(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := spec.npmFixture("npm: {}, vite: {}, typescript: {}, backstage: {}", "react", "vite", "typescript")
	browserConsumer(workspace, ":vite.compile", "dist", "FrontseatReactPage")
	const served = "//web:custom.served"
	const check = "//web:typescript.check"
	good := workspace.build(of(served, check), production())
	spec.Expect(good.outcome()).To(Equal("SUCCESS"), good.diagnostics())
	spec.Expect(good.actions()).To(ContainElements(viteCompile, check, served))
	spec.Expect(good.actions()).NotTo(ContainElement(typescriptCompile))
	component := workspace.file("web/src/main.tsx")
	workspace.write("web/src/main.tsx", strings.Replace(component, `title="FrontseatReactPage"`, `title={42}`, 1))
	bad := workspace.build(of(check), production())
	spec.Expect(bad.outcome()).To(Equal("BUILD_FAILURE"), bad.diagnostics())
	spec.Expect(bad.printed(check)).To(ContainSubstring("TS2322"))
}

func TestAngularPublishesItsBrowserBundleAndChecksItsTemplates(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := spec.npmWorkspace("npm: {}, angular: {}, typescript: {}, backstage: {}", "angular", "typescript")
	workspace.write("web/src/app/app.html", "<h1>FrontseatAngularPage</h1>\n<router-outlet />")
	workspace.write("web/src/styles.css", "h1 { --heading-color: rebeccapurple; color: var(--heading-color); }")
	browserConsumer(workspace, ":angular.compile/web", "dist/web/browser", "FrontseatAngularPage")
	const served = "//web:custom.served"
	good := workspace.build(of(served), production())
	spec.Expect(good.outcome()).To(Equal("SUCCESS"), good.diagnostics())
	spec.Expect(good.actions()).To(ContainElements(angularCompile, served))
	workspace.write("web/src/app/app.html", "<h1>{{ missingMember }}</h1>\n<router-outlet />")
	bad := workspace.build(of(angularCompile), production())
	spec.Expect(bad.outcome()).To(Equal("BUILD_FAILURE"), bad.diagnostics())
	spec.Expect(bad.printed(angularCompile)).To(ContainSubstring("missingMember"))
}
