package build_test

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/internal/testing/testgrid"
	"github.com/frontseat-dev/frontseat/internal/testing/testpins"
	. "github.com/onsi/gomega"
)

// One system has one tag. The local publisher receives each plugin’s
// packages, including the NuGet package without its build intermediates.
func TestOneSystemShipsAGoProgramACargoModuleAndAMavenLibraryAndBuildsADotnetProject(t *testing.T) {
	spec := newScenario(t)
	source := spec.versionedProgram("")
	services := filepath.Join(source.Dir, "services")
	testpins.Own(t, services)
	testpins.Dotnet(t, services)
	source.holdsMavenProject("library", "1.0.0", "", "").lists("services", "cargo", "wasm: true").lists("services", "dotnet")
	source.says("services", "module/Cargo.toml", `[package]
name = "module"
edition = "2021"
version = "0.1.0"

[lib]
crate-type = ["cdylib"]
`)
	source.says("services", "module/Cargo.lock", "version = 4\n\n[[package]]\nname = \"module\"\nversion = \"0.1.0\"\n")
	source.says("services", "module/src/lib.rs", "#[no_mangle]\npub extern \"C\" fn answer() -> u32 {\n    42\n}\n")
	source.says("services", "managed/Managed.csproj", `<Project Sdk="Microsoft.NET.Sdk">
  <PropertyGroup>
    <TargetFramework>net10.0</TargetFramework>
  </PropertyGroup>
</Project>
`)
	source.says("services", "managed/packages.lock.json", `{"version":1,"dependencies":{"net10.0":{}}}`)
	source.says("services", "managed/Answer.cs", "public class Answer { public const int Value = 42; }\n")
	into := t.TempDir()
	source.says("services", "catalog-info.yaml", `apiVersion: backstage.io/v1alpha1
kind: System
metadata:
  name: suite
spec:
  owner: team
  frontseat:
    actions:
      deliver:
        kind: publish
        command: [sh, -ec, 'cp "$@" "$0/"', '`+into+`', '{frontseat.artifacts}']
`)
	for _, name := range []string{"hello", "library", "module", "managed"} {
		catalog := name + "/catalog-info.yaml"
		text := "apiVersion: backstage.io/v1alpha1\nkind: Component\nmetadata:\n  name: " + name + "\nspec:\n  type: library\n  lifecycle: production\n  owner: team\n"
		if name == "hello" {
			program, err := os.ReadFile(filepath.Join(services, catalog))
			spec.Expect(err).NotTo(HaveOccurred())
			text = string(program)
		}
		source.says("services", catalog, strings.Replace(text, "spec:\n", "spec:\n  system: suite\n", 1))
	}

	checkout := source.checkoutOn("services", "release/1.0")
	shipped := checkout.release(spec.releaseOf("system:suite"))
	spec.Expect(shipped.state()).To(Equal("succeeded"), shipped.release.GetFailure())
	spec.Expect(shipped.release.GetUnits()).To(HaveLen(1))
	unit := shipped.release.GetUnits()[0]
	spec.Expect(unit.GetPublishes()).To(HaveLen(1))
	spec.Expect(unit.GetPublishes()[0].GetLabel()).To(Equal("//:custom.deliver"))
	spec.Expect(checkout.tagsAtHead("")).To(Equal([]string{"suite/v1.0.0"}))
	built := shipped.built()
	spec.Expect(built.printed("//hello:custom.says")).To(ContainSubstring("version=1.0.0;"))
	spec.Expect(built.outcomeOf("//managed:dotnet.compile")).To(Equal("passed"))
	delivered, err := os.ReadDir(into)
	spec.Expect(err).NotTo(HaveOccurred())
	spec.Expect(delivered).To(HaveLen(len(unit.GetArtifacts()) + 1))
	spec.Expect(filepath.Join(into, "checksums.txt")).To(BeARegularFile())
	var files []string
	for _, file := range unit.GetArtifacts() {
		files = append(files, file.GetEntity().GetName()+"/"+file.GetName())
		content, err := os.ReadFile(filepath.Join(into, file.GetName()))
		spec.Expect(err).NotTo(HaveOccurred())
		spec.Expect(content).To(Equal(built.left(file.GetLabel(), file.GetName())), file.GetName())
		spec.Expect(file.GetDigest().GetHash()).To(Equal(fmt.Sprintf("%x", sha256.Sum256(content))), file.GetName())
		spec.Expect(file.GetDigest().GetSizeBytes()).To(Equal(int64(len(content))))
	}
	spec.Expect(files).To(ConsistOf("hello/hello-linux-"+testgrid.Architecture(), "module/module.wasm", "managed/Managed.1.0.0.nupkg", "library/library.jar", "library/library.pom"))
}

func TestProductionShipsTheWheelsOfTheUvWorkspace(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	const label = "//:uv.package"
	built := spec.uvWorkspace("uv: {}", "uv", "uv").build(of(label), production())
	spec.Expect(built.outcome()).To(Equal("SUCCESS"), built.diagnostics())
	for _, name := range []string{"lib", "hlib"} {
		spec.Expect(bytes.HasPrefix(built.left(label, "/"+name+"-0.1.0-py3-none-any.whl"), []byte("PK"))).To(BeTrue())
	}
}

func TestAProductionCargoPackageShipsTheNativeBinary(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	const label = "//hello:cargo.package/native"
	built := spec.cargoWorkspace().build(of(label), production())
	spec.Expect(built.outcome()).To(Equal("SUCCESS"), built.diagnostics())
	spec.Expect(bytes.HasPrefix(built.left(label, "/hello"), []byte("\x7fELF"))).To(BeTrue())
}

func TestProductionPackagesOnlyTheFilesItsToolsDistribute(t *testing.T) {
	backstage := func(s *scenario) *Workspace { return s.yarnWorkspace("yarn: {}, backstage: {}", "backstage", "") }
	for _, example := range []struct {
		name, label, suffix, entry string
		workspace                  func(*scenario) *Workspace
	}{
		{"backstage-library", "//plugins/hello:backstage.package", "hello-common.tgz", "package/dist/index.cjs.js", backstage},
		{"backstage-frontend-plugin", "//plugins/hello-react:backstage.package", "hello-react.tgz", "package/dist/index.esm.js", backstage},
		{"backstage-backend-plugin", "//plugins/hello-backend:backstage.package", "hello-backend.tgz", "package/dist/index.cjs.js", backstage},
		{"vite", "//web:vite.package", "web-vite.tar", "index.html", func(s *scenario) *Workspace { return s.npmFixture("npm: {}, vite: {}, backstage: {}", "react", "vite") }},
		{"angular", "//web:angular.package/web", "web-angular.tar", "browser/index.html", func(s *scenario) *Workspace { return s.npmWorkspace("npm: {}, angular: {}, backstage: {}", "angular") }},
		{"storybook", "//web:storybook.package", "storybook-static.tar", "iframe.html", func(s *scenario) *Workspace {
			return s.npmWorkspace("npm: {}, storybook: {}, backstage: {}", "storybook")
		}},
		{"tsdown", "//web:tsdown.package", "web-tsdown.tar", "index.mjs", func(s *scenario) *Workspace { return s.npmWorkspace("npm: {}, tsdown: {}, backstage: {}", "tsdown") }},
		{"apko", "//app:apko.package/aarch64", "app-aarch64.tar", "oci-layout", (*scenario).apkoWorkspace},
		{"helm", "//web:helm.package", "web.tgz", "web/Chart.yaml", (*scenario).helmWorkspace},
	} {
		t.Run(example.name, func(t *testing.T) {
			t.Parallel()
			spec := newScenario(t)
			built := example.workspace(spec).build(of(example.label), production())
			spec.Expect(built.outcome()).To(Equal("SUCCESS"), built.diagnostics())
			var contents io.Reader = bytes.NewReader(built.left(example.label, example.suffix))
			if strings.HasSuffix(example.suffix, ".tgz") {
				gz, err := gzip.NewReader(contents)
				spec.Expect(err).NotTo(HaveOccurred())
				defer gz.Close()
				contents = gz
			}
			reader := tar.NewReader(contents)
			var manifest struct {
				Main, Types  string
				Dependencies map[string]string
			}
			var files []string
			for {
				header, err := reader.Next()
				if err == io.EOF {
					break
				}
				spec.Expect(err).NotTo(HaveOccurred())
				name := strings.TrimPrefix(header.Name, "./")
				spec.Expect("/" + name).NotTo(ContainSubstring("/node_modules/"))
				if header.Typeflag == tar.TypeReg && header.Size > 0 {
					files = append(files, name)
					if name == "package/package.json" {
						spec.Expect(json.NewDecoder(reader).Decode(&manifest)).To(Succeed())
					}
				}
			}
			spec.Expect(files).To(ContainElement(example.entry))
			if strings.HasPrefix(example.name, "backstage-") {
				spec.Expect("package/" + manifest.Main).To(Equal(example.entry))
				spec.Expect(manifest.Types).To(Equal("dist/index.d.ts"))
				spec.Expect(files).To(ContainElement("package/" + manifest.Types))
				spec.Expect(files).NotTo(ContainElement(HavePrefix("package/src/")))
				if strings.HasSuffix(example.name, "-plugin") {
					spec.Expect(manifest.Dependencies).To(HaveKeyWithValue("@hello/common", "^0.1.0"))
				}
			}
		})
	}
}

// A referenced project keeps its own version when only its consumer moves.
func TestANugetPackageNamesTheHeldLibraryAtItsLastRelease(t *testing.T) {
	spec := newScenario(t)
	source := spec.releasable()
	testpins.Dotnet(t, filepath.Join(source.Dir, "services"))
	source.lists("services", "dotnet")
	for _, name := range []string{"lib", "consumer"} {
		dependency, reference, lock := "", "", "{}"
		if name == "consumer" {
			dependency = "  dependsOn: [component:default/lib]\n"
			reference = `<ItemGroup><ProjectReference Include="../lib/lib.csproj" /></ItemGroup>`
			lock = `{"lib":{"type":"Project"}}`
		}
		source.says("services", name+"/catalog-info.yaml", "apiVersion: backstage.io/v1alpha1\nkind: Component\nmetadata:\n  name: "+name+"\nspec:\n  type: library\n  lifecycle: production\n  owner: team\n"+dependency)
		source.says("services", name+"/"+name+".csproj", `<Project Sdk="Microsoft.NET.Sdk"><PropertyGroup><TargetFramework>net10.0</TargetFramework><Version>0.1.0</Version></PropertyGroup>`+reference+`</Project>`)
		source.says("services", name+"/packages.lock.json", `{"version":1,"dependencies":{"net10.0":`+lock+`}}`)
		source.says("services", name+"/Answer.cs", "namespace Example."+name+"; public class Answer {}\n")
	}
	w := source.releaseWorkspace().onBranch("services", "release/1.0").released("services", "consumer/v1.0.0")
	w.appends("services/consumer/Answer.cs", "// next\n").commitsAll("services", "fix: change the consumer")
	w.released("services", "lib/v1.0.0")
	plan := w.plan(spec.releaseOf("consumer"))
	spec.Expect(plan.unit("lib").why()).To(Equal([]string{"released"}))
	shipped := plan.release()
	spec.Expect(shipped.state()).To(Equal("unpushed"), shipped.built().diagnostics())
	data := shipped.built().left("//services/consumer:dotnet.package", "consumer.1.0.1.nupkg")
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	spec.Expect(err).NotTo(HaveOccurred())
	file, err := archive.Open("consumer.nuspec")
	spec.Expect(err).NotTo(HaveOccurred())
	defer file.Close()
	manifest, err := io.ReadAll(file)
	spec.Expect(err).NotTo(HaveOccurred())
	spec.Expect(string(manifest)).To(ContainSubstring(`<dependency id="lib" version="1.0.0"`))
}

// The same requirement identifies the source and the version in a package.
func TestShippingUsesTheWorkspaceProviderAcrossRepositories(t *testing.T) {
	spec := newScenario(t)
	source := spec.releasable()
	source.says("platform", "gateway/catalog-info.yaml", `apiVersion: backstage.io/v1alpha1
kind: Component
metadata:
  name: gateway
spec:
  type: service
  lifecycle: production
  owner: team
  system: storefront
  dependsOn: [component:greet]
  frontseat:
    release:
      grouping: independent
    actions:
      versions:
        kind: package
        versioned: true
        command: [sh, -ec, 'echo "$1 $2" > versions.txt', versions, '{frontseat.version}', '{frontseat.version:go:example.com/greet}']
        outputs: [versions.txt]
`)
	w := source.releaseWorkspace().onBranch("services", "release/1.0").onBranch("platform", "release/1.0").released("services", "greet/v1.0.7")
	spec.Expect(w.requires("platform/gateway")).To(ContainElement(Requirement{what: "go:example.com/greet", saidAt: "platform/gateway/go.mod:6", at: "v0.0.0", providedBy: "services/greet"}))
	shipped := w.release(spec.releaseOf("gateway"))
	spec.Expect(shipped.state()).To(Equal("succeeded"), shipped.built().diagnostics())
	spec.Expect(string(shipped.built().left("//platform/gateway:custom.versions", "versions.txt"))).To(Equal("1.0.0 1.0.7\n"))
}
