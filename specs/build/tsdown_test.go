package build_test

import (
	"path"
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
	spec.Expect(unrelated.ranOnAWorker()).To(BeZero(), unrelated.ranSince(first))

	// The control: the base above the package, which the configuration
	// imports, changed to an entry that is not there, fails the build
	// where tsdown's own build fails: the evaluation resolves where the
	// configuration writes and bundles nothing, and the compile finds no
	// entry.
	base := workspace.file("shared/tsdown.base.ts")
	workspace.write("shared/tsdown.base.ts", strings.Replace(base, "src/index.ts", "src/absent.ts", 1)+"\n// "+nonce(spec)+"\n")
	missing := workspace.build(of(tsdownCompile))
	spec.Expect(missing.outcome()).To(Equal("BUILD_FAILURE"), missing.diagnostics())
	spec.Expect(missing.failed()).To(ContainElement(tsdownCompile), missing.diagnostics())
	spec.Expect(missing.printed(tsdownCompile)).To(ContainSubstring("Cannot resolve entry module src/absent.ts"), missing.diagnostics())
}

// tsdown / A package whose build script runs tsdown is bundled as that script runs it, where its arguments say it writes, and what reads the compile is given that.
func TestAPackageIsBundledAsItsBuildScriptRunsTsdownWhereItsArgumentsSay(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	for _, c := range []struct {
		name, script, place, file string
		// named: no configuration, the entry the script names alone.
		named bool
	}{
		// The control: no argument says where, tsdown writes dist/.
		{"the default", "tsdown --minify", "dist", "index.mjs", false},
		// An argument the build script gives, which no configuration says.
		{"an output directory the script names", "tsdown --minify -d lib", "lib", "index.mjs", false},
		// The entry the script names, with no configuration and no
		// src/index.ts that tsdown would take without one.
		{"an entry the script names", "tsdown src/cli.ts -d lib", "lib", "cli.mjs", true},
		// Entries the script names by a glob it quotes, for tsdown to read.
		{"entries a quoted glob names", "tsdown 'src/*.ts' --out-dir lib", "lib", "cli.mjs", true},
		// What the build runs beside tsdown, before it, runs as npm runs it.
		{"a clean before it", "rm -rf lib && tsdown -d lib", "lib", "index.mjs", false},
	} {
		workspace := spec.npmWorkspace("npm: {}, tsdown: {}, backstage: {}", "tsdown")
		manifest := workspace.file("web/package.json")
		workspace.write("web/package.json", strings.Replace(manifest, `"private": true,`, `"private": true,`+"\n  \"scripts\": {\"build\": \""+c.script+"\"},", 1))
		source := workspace.file("web/src/index.ts") + "\n// " + nonce(spec) + "\n"
		if c.named {
			workspace.remove("web/tsdown.config.ts").remove("web/src/index.ts")
			workspace.write("web/src/cli.ts", source)
		} else {
			workspace.write("web/src/index.ts", source)
		}
		// What reads the compile: the Component's own action, which
		// fails where the bundle tsdown wrote is not where it is given.
		workspace.write("web/catalog-info.yaml", "apiVersion: backstage.io/v1alpha1\nkind: Component\nmetadata: {name: web}\nspec:\n  type: service\n  lifecycle: production\n  owner: team\n  frontseat:\n    actions:\n      bundled:\n        command: [node, -e, \"require('node:fs').accessSync('"+c.place+"/"+c.file+"')\"]\n        tools: [node]\n        inputs: [\":tsdown.compile\"]\n")
		const bundled = "//web:custom.bundled"
		built := workspace.build(of(bundled))
		spec.Expect(built.says()).To(BeEmpty(), c.name)
		spec.Expect(built.outcome()).To(Equal("SUCCESS"), "%s: %s\n%s\n%s", c.name, built.diagnostics(), built.printed(tsdownCompile), built.printed(bundled))
	}
}

// tsdown / A package whose tsdown writes its exports over its package.json is refused by name, as tsdown's own resolution says, and one that writes none is bundled.
func TestAPackageWhoseTsdownWritesItsExportsIsRefusedByName(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	for _, c := range []struct {
		name, setting string
		refused       bool
	}{
		// tsdown would write the package's exports over its package.json,
		// a source no action may write.
		{"exports written", "exports: true,", true},
		// The control: exports said and not written.
		{"exports not written", "exports: false,", false},
	} {
		workspace := spec.npmWorkspace("npm: {}, tsdown: {}, backstage: {}", "tsdown")
		config := workspace.file("web/tsdown.config.ts")
		workspace.write("web/tsdown.config.ts", strings.Replace(config, "defineConfig({", "defineConfig({\n  "+c.setting+" // "+nonce(spec)+"\n", 1))
		built := workspace.build(of(tsdownCompile))
		if c.refused {
			spec.Expect(built.outcome()).To(Equal("BUILD_FAILURE"), "%s: %s", c.name, built.diagnostics())
			spec.Expect(built.rules()).To(ContainElement("tsdown/rewrite-not-served"), "%s: %s", c.name, built.diagnostics())
			continue
		}
		spec.Expect(built.outcome()).To(Equal("SUCCESS"), "%s: %s\n%s", c.name, built.diagnostics(), built.printed(tsdownCompile))
	}
}

// tsdown / A package of no name, or of an empty one, of npm or the root of a pnpm workspace, is bundled with the installation its directory names, as its analysis found it, beside a package named as its directory is.
func TestAPackageOfNoNameIsBundledWithTheInstallationItsDirectoryNames(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	for _, c := range []struct {
		name, manifest, compile string
		workspace               func() *Workspace
		// beside is a package named as the nameless one's directory is.
		beside string
	}{
		// A package npm installs, as npm names one of no name by its
		// folder; beside it, npm's package named web.
		{"npm, of no name", "web/package.json", tsdownCompile, func() *Workspace {
			return spec.npmWorkspace("npm: {}, tsdown: {}", "tsdown")
		}, "web"},
		// A root of no name, which pnpm installs as it installs any.
		{"pnpm, of no name", "package.json", "//:tsdown.compile", func() *Workspace {
			return spec.pnpmWorkspace("tsdown-pnpm", "pnpm: {}, tsdown: {}", "tsdown")
		}, ""},
	} {
		for _, named := range []string{"none", "empty", "named"} {
			workspace := c.workspace()
			manifest := workspace.file(c.manifest)
			switch {
			case named == "none":
				// The fixture's own name, taken away.
				manifest = strings.Replace(manifest, `"name": "frontseat-tsdown-fixture",`, "", 1)
			case named == "empty":
				// An empty name, which npm takes for none.
				manifest = strings.Replace(manifest, `"name": "frontseat-tsdown-fixture",`, `"name": "",`, 1)
				if !strings.Contains(manifest, `"name"`) {
					manifest = strings.Replace(manifest, `"private": true,`, `"name": "", "private": true,`, 1)
				}
			case !strings.Contains(manifest, `"name"`):
				// The control: the package says its name.
				manifest = strings.Replace(manifest, `"private": true,`, `"name": "portal", "private": true,`, 1)
			}
			workspace.write(c.manifest, manifest)
			if c.beside != "" {
				workspace.write("site/package.json", `{"name": "`+c.beside+`", "private": true}`+"\n")
				workspace.write("site/package-lock.json", `{"name": "`+c.beside+`", "lockfileVersion": 3, "requires": true, "packages": {"": {"name": "`+c.beside+`"}}}`+"\n")
			}
			source := path.Join(path.Dir(c.manifest), "src/index.ts")
			workspace.write(source, workspace.file(source)+"\n// "+nonce(spec)+"\n")
			built := workspace.build(of(c.compile))
			spec.Expect(built.says()).To(BeEmpty(), "%s, named: %s", c.name, named)
			spec.Expect(built.outcome()).To(Equal("SUCCESS"), "%s, named: %s: %s\n%s", c.name, named, built.diagnostics(), built.printed(c.compile))
		}
	}
}
