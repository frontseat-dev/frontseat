package build_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/internal/testing/testforge"
	"github.com/frontseat-dev/frontseat/internal/testing/testpins"
	. "github.com/onsi/gomega"
)

// A Jib build file, jib.yaml, describes a container image: what it starts
// from and the files each of its layers copies, as paths from the file's
// directory. gib builds it there, with the gib the repository pins, into a
// tarball named for the directory, which is what its project ships. It
// reads the build file, the tarball it starts from and what its layers
// copy, and reaches nothing: a base of a registry, named by its digest, is
// pulled by gib in a fetch, through the mirrors the worker's
// registries.conf names, and what another image leaves beside it is
// handed to it, built first.

// The fixture's action, and the Component's own action that prints the
// tarball's digest and what it holds, which reads what the package left.
const (
	gibPackage = "//app:gib.package"
	gibDigest  = "//app:custom.digest"
)

// Images built by gib / An image built twice of the same files is the same image, and one of another file is another.
func TestAnImageBuiltTwiceOfTheSameFilesIsTheSameImage(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.gibWorkspace()
	written := workspace.file("app/jib.yaml")
	// Each build is of a comment no build has had, so that the grid has
	// kept neither and both are run: the image holds no comment.
	comment := func(when string) string {
		return fmt.Sprintf("# %s, at %d\n%s", when, time.Now().UnixNano(), written)
	}
	workspace.write("app/jib.yaml", comment("built first"))
	first := workspace.build(of(gibDigest)).succeeded()
	spec.Expect(first.cameFrom(gibPackage)).To(Equal("executed"))
	workspace.write("app/jib.yaml", comment("built again"))
	again := workspace.build(of(gibDigest)).succeeded()
	spec.Expect(again.cameFrom(gibPackage)).To(Equal("executed"))
	spec.Expect(again.action(gibPackage)).NotTo(Equal(first.action(gibPackage)))
	spec.Expect(tarballDigest(again.printed(gibDigest))).To(Equal(tarballDigest(first.printed(gibDigest))))

	// The control: a file a layer copies that says something else is
	// another image.
	workspace.write("app/static/hello.txt", fmt.Sprintf("hello, at %d", time.Now().UnixNano()))
	otherwise := workspace.build(of(gibDigest)).succeeded()
	spec.Expect(otherwise.cameFrom(gibPackage)).To(Equal("executed"))
	spec.Expect(tarballDigest(otherwise.printed(gibDigest))).NotTo(Equal(tarballDigest(first.printed(gibDigest))))
}

// Images built by gib / An image is built again when what a layer copies changes, and not when a file it copies nothing of does.
func TestAnImageIsBuiltAgainWhenWhatALayerCopiesChangesAndNotOtherwise(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.gibWorkspace()
	workspace.write("app/static/hello.txt", fmt.Sprintf("hello, at %d", time.Now().UnixNano()))
	first := workspace.build(of(gibPackage)).succeeded()
	spec.Expect(first.cameFrom(gibPackage)).To(Equal("executed"))

	// A file of the directory that no layer copies is no part of the
	// image, nor of the action that builds it.
	workspace.write("app/notes.md", fmt.Sprintf("notes, at %d", time.Now().UnixNano()))
	unchanged := workspace.build(of(gibPackage)).succeeded()
	spec.Expect(unchanged.action(gibPackage)).To(Equal(first.action(gibPackage)))
	spec.Expect(unchanged.cameFrom(gibPackage)).NotTo(Equal("executed"))

	// The control: a file beneath the directory a layer copies, new to
	// it, is.
	workspace.write("app/static/more/again.txt", fmt.Sprintf("again, at %d", time.Now().UnixNano()))
	changed := workspace.build(of(gibPackage)).succeeded()
	spec.Expect(changed.action(gibPackage)).NotTo(Equal(first.action(gibPackage)))
	spec.Expect(changed.cameFrom(gibPackage)).To(Equal("executed"))
}

// Images built by gib / An image starts from a tarball the repository holds, its layers beneath the image's own, and another tarball is another image.
func TestAnImageStartsFromATarballTheRepositoryHolds(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.gibWorkspace()
	base, layer := dockerSave(spec, "base.txt", fmt.Sprintf("base, at %d", time.Now().UnixNano()))
	// Written as it is: a tarball is no text.
	spec.Expect(os.MkdirAll(filepath.Join(workspace.directory, "app", "base"), 0o755)).To(Succeed())
	spec.Expect(os.WriteFile(filepath.Join(workspace.directory, "app", "base", "base.tar"), base, 0o644)).To(Succeed())
	workspace.write("app/jib.yaml", strings.Replace(workspace.file("app/jib.yaml"), "image: scratch", "image: tar://base/base.tar", 1))
	built := workspace.build(of(gibDigest)).succeeded()
	spec.Expect(built.cameFrom(gibPackage)).To(Equal("executed"))
	// The base's layer, by its digest, and the image's own.
	held := built.printed(gibDigest)
	spec.Expect(held).To(ContainSubstring(layer + ".tar.gz"))
	spec.Expect(strings.Count(held, ".tar.gz")).To(Equal(2), held)

	// Another base is another image, built again.
	other, otherLayer := dockerSave(spec, "base.txt", fmt.Sprintf("another base, at %d", time.Now().UnixNano()))
	spec.Expect(os.WriteFile(filepath.Join(workspace.directory, "app", "base", "base.tar"), other, 0o644)).To(Succeed())
	again := workspace.build(of(gibDigest)).succeeded()
	spec.Expect(again.cameFrom(gibPackage)).To(Equal("executed"))
	spec.Expect(again.printed(gibDigest)).To(ContainSubstring(otherLayer + ".tar.gz"))
	spec.Expect(tarballDigest(again.printed(gibDigest))).NotTo(Equal(tarballDigest(held)))
}

// busybox is a public image of Docker Hub's, named by the digest of its
// index, and online is the sha256 of the tarball `gib build` writes of
// the fixture on it, run with the network on this machine (gib 0.5.0,
// 2026-12-01): what the grid builds offline is held to it.
const (
	busybox = "docker.io/library/busybox@sha256:a7dbc319b1438115a207e11930dc4bb3e643dcb3ec0bdd694bb36cd8fad289ec"
	online  = "1404aa75115e08b94a23850a5b9ea41954217d60ce055a0864411c6043992a31"
)

// Images built by gib / An image on a base of a registry, named by its digest, is the image gib builds online, built offline of what its fetch pulled.
func TestAnImageOnABaseOfARegistryIsBuiltOfflineOfWhatItsFetchPulled(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.gibWorkspace()
	workspace.write("app/jib.yaml", strings.Replace(workspace.file("app/jib.yaml"), "image: scratch", "image: "+busybox, 1))
	built := workspace.build(of(gibDigest)).succeeded()
	spec.Expect(built.needsOf(gibPackage)).To(ContainElement("//app:gib.fetch/base"))
	spec.Expect(tarballDigest(built.printed(gibDigest))).To(Equal(online))
}

// Images built by gib / A base image of a registry named by a tag is refused by name, with how to pin it, and one named by its digest is built.
func TestABaseImageNamedByATagIsRefusedByName(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.gibWorkspace()
	written := workspace.file("app/jib.yaml")
	workspace.write("app/jib.yaml", strings.Replace(written, "image: scratch", "image: docker.io/library/busybox:1.37", 1))
	_, finding := workspace.projectRefused("UNPINNED_BASE", "gib.plugins.frontseat.dev")
	spec.Expect(finding.GetSourceLocation().GetPath()).To(Equal("app/jib.yaml"))
	spec.Expect(finding.GetHelp()).To(ContainSubstring("<image>@sha256:<digest>"))
	spec.Expect(workspace.build().outcome()).To(Equal("BUILD_FAILURE"))

	// The control: the same image, named by its digest, is built.
	workspace.write("app/jib.yaml", strings.Replace(written, "image: scratch", "image: "+busybox, 1))
	workspace.build(of(gibPackage)).succeeded()
}

// Images built by gib / An image reads the tarball another image leaves beside it, built first and again where that changes, and is refused by name where nothing leaves it.
func TestAnImageReadsTheTarballAnotherImageLeaves(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.gibWorkspace()
	workspace.write("base/base.txt", fmt.Sprintf("base, at %d", time.Now().UnixNano()))
	workspace.write("base/jib.yaml", "apiVersion: jib/v1alpha1\nkind: BuildFile\nlayers:\n  entries:\n    - name: base\n      files:\n        - src: base.txt\n          dest: /base.txt")
	written := workspace.file("app/jib.yaml")
	workspace.write("app/jib.yaml", strings.Replace(written, "image: scratch", "image: tar://../base/base.tar", 1))
	built := workspace.build(of(gibDigest)).succeeded()
	spec.Expect(built.needsOf(gibPackage)).To(ContainElement(ContainSubstring("base:gib.package")))
	// The base's layer and the image's own.
	spec.Expect(strings.Count(built.printed(gibDigest), ".tar.gz")).To(Equal(2), built.printed(gibDigest))

	// Another base is another image, built again.
	workspace.write("base/base.txt", fmt.Sprintf("another base, at %d", time.Now().UnixNano()))
	again := workspace.build(of(gibDigest)).succeeded()
	spec.Expect(again.cameFrom(gibPackage)).To(Equal("executed"))
	spec.Expect(tarballDigest(again.printed(gibDigest))).NotTo(Equal(tarballDigest(built.printed(gibDigest))))

	// The control: where no image leaves it, the base is refused by
	// name, before anything runs.
	workspace.remove("base/jib.yaml")
	failed := workspace.build(of(gibPackage))
	spec.Expect(failed.outcome()).To(Equal("BUILD_FAILURE"), failed.diagnostics())
	spec.Expect(failed.rules()).To(ContainElement(fileProvidedByNothing), failed.diagnostics())
	spec.Expect(failed.diagnostics()).To(ContainSubstring("base/base.tar"))
	spec.Expect(failed.actions()).NotTo(ContainElement(gibPackage))
}

// fileProvidedByNothing is the rule a build is refused by where a
// project reads a file that the checkout does not hold and no project of
// the workspace provides.
const fileProvidedByNothing = "graph/file-provided-by-nothing"

// Images built by gib / A layer that copies what is not there, and that no project leaves, fails the image: it is refused by name before anything runs.
func TestALayerThatCopiesWhatIsNotThereFailsTheImage(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.gibWorkspace()
	written := workspace.file("app/jib.yaml")
	workspace.write("app/jib.yaml", strings.Replace(written, "src: static", "src: missing", 1))
	failed := workspace.build(of(gibPackage))
	spec.Expect(failed.outcome()).To(Equal("BUILD_FAILURE"), failed.diagnostics())
	spec.Expect(failed.rules()).To(ContainElement(fileProvidedByNothing), failed.diagnostics())
	spec.Expect(failed.diagnostics()).To(ContainSubstring("app/missing"))
	spec.Expect(failed.actions()).NotTo(ContainElement(gibPackage))

	// The control: the layer that copies what is there is built.
	workspace.write("app/jib.yaml", written)
	workspace.build(of(gibPackage)).succeeded()
}

// Images built by gib / An image layers a file of the checkout beside its directory, and is built again when that file changes and not when another does; a copy the checkout holds where another action leaves what it makes, in its directory or beside it, is refused by name.
func TestAnImageLayersAFileOfTheCheckoutBesideItsDirectory(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.gibWorkspace()
	config := fmt.Sprintf("config, at %d\n", time.Now().UnixNano())
	workspace.write("shared/config.yaml", config)
	workspace.write("shared/unread.txt", "unread\n")
	written := workspace.file("app/jib.yaml")
	workspace.write("app/jib.yaml", written+"\n    - name: shared\n      files:\n        - src: ../shared/config.yaml\n          dest: /etc/app/config.yaml\n")
	// What the image's layers hold at the file's destination.
	const inspect = "//app:custom.inspect"
	workspace.write("app/catalog-info.yaml", workspace.file("app/catalog-info.yaml")+"\n"+`      inspect:
        inputs: [":gib.package"]
        command:
          - sh
          - -ec
          - |
            for layer in $(tar -tf app.tar | grep -E '\.tar\.gz$'); do
              tar -xOf app.tar "$layer" | tar -xzO etc/app/config.yaml 2>/dev/null || true
            done
`)
	first := workspace.build(of(gibDigest, inspect)).succeeded()
	spec.Expect(first.cameFrom(gibPackage)).To(Equal("executed"))
	spec.Expect(first.printed(inspect)).To(ContainSubstring(config))

	// A sibling of the copied file must not invalidate the image.
	workspace.write("shared/unread.txt", fmt.Sprintf("unread, at %d\n", time.Now().UnixNano()))
	unchanged := workspace.build(of(gibDigest, inspect)).succeeded()
	unchanged.ranNothingSince(first)
	spec.Expect(unchanged.action(gibPackage)).To(Equal(first.action(gibPackage)))
	spec.Expect(tarballDigest(unchanged.printed(gibDigest))).To(Equal(tarballDigest(first.printed(gibDigest))))
	spec.Expect(unchanged.printed(inspect)).To(ContainSubstring(config))

	// The control: the file the layer copies, changed, is another image.
	changed := fmt.Sprintf("config, at %d\n", time.Now().UnixNano())
	workspace.write("shared/config.yaml", changed)
	again := workspace.build(of(gibDigest, inspect)).succeeded()
	spec.Expect(again.cameFrom(gibPackage)).To(Equal("executed"))
	spec.Expect(again.printed(inspect)).To(ContainSubstring(changed))
	spec.Expect(tarballDigest(again.printed(gibDigest))).NotTo(Equal(tarballDigest(first.printed(gibDigest))))

	// A file of a layer of its own directory where another action leaves
	// what it makes is refused before the image is built, naming both:
	// the build is given nothing of the
	// checkout there, and the file would drop out of the image.
	workspace.write("app/catalog-info.yaml", workspace.file("app/catalog-info.yaml")+"\n"+`      stamp:
        outputs: [static/stamp.txt]
        command: [sh, -c, 'mkdir -p static && date +%s > static/stamp.txt']
`)
	workspace.write("app/static/stamp.txt", "a copy the checkout holds\n")
	refused := workspace.build(of(gibPackage))
	spec.Expect(refused.outcome()).NotTo(Equal("SUCCESS"))
	spec.Expect(refused.says() + refused.diagnostics()).To(SatisfyAll(ContainSubstring("app/static/stamp.txt"), ContainSubstring("//app:custom.stamp")))
	// The control: without the copy, the image is built.
	workspace.remove("app/static/stamp.txt")
	workspace.build(of(gibPackage)).succeeded()

	// So is a file of a directory beside its own that a layer copies,
	// where another action leaves what it makes: the image says what it
	// reads of the repository (WholeRepository.reads). The control:
	// without the copy, the image is built of the file written by hand
	// beside it.
	workspace.write("shared/catalog-info.yaml", "apiVersion: backstage.io/v1alpha1\nkind: Component\nmetadata:\n  name: shared\nspec:\n  type: library\n  lifecycle: production\n  owner: team\n  frontseat:\n    actions:\n      stamp:\n        outputs: [made/stamp.txt]\n        command: [sh, -c, 'mkdir -p made && date +%s > made/stamp.txt']\n")
	workspace.write("app/jib.yaml", workspace.file("app/jib.yaml")+"\n    - name: made\n      files:\n        - src: ../shared/made\n          dest: /etc/app/made\n")
	workspace.write("shared/made/kept.txt", "written by hand\n")
	workspace.write("shared/made/stamp.txt", "a copy the checkout holds\n")
	beside := workspace.build(of(gibPackage))
	spec.Expect(beside.outcome()).NotTo(Equal("SUCCESS"))
	spec.Expect(beside.says() + beside.diagnostics()).To(SatisfyAll(ContainSubstring("shared/made/stamp.txt"), ContainSubstring("//shared:custom.stamp")))
	workspace.remove("shared/made/stamp.txt")
	workspace.build(of(gibPackage)).succeeded()
}

// Images built by gib / A layer of an image's own directory that copies a
// file of the checkout where another Component generates source is
// refused before the image is built, naming the file and the generator:
// the build is given nothing of the checkout
// there, and the file would drop out of the image. Without the copy, the
// image is built, a file written by hand beside the generated source in
// it.
func TestAnImageIsRefusedAFileOfTheCheckoutWhereSourceIsGenerated(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	dir := spec.TempDir()
	testforge.GeneratedElsewhere(spec.TB, dir)
	testpins.Gib(spec.TB, dir)
	spec.Expect(os.WriteFile(filepath.Join(dir, "frontseat.yaml"), []byte("plugins: {go: {}, buf: {}, gib: {}, backstage: {}}\n"), 0o644)).To(Succeed())
	workspace := spec.loading(dir, "buf", "gib")
	// The image selects a sibling file and its own generated source.
	const layers = "apiVersion: jib/v1alpha1\nkind: BuildFile\nfrom:\n  image: scratch\nlayers:\n  entries:\n    - name: own\n      files:\n        - src: lib.go\n          dest: /lib/lib.go\n    - name: proto\n      files:\n        - src: ../api/buf.yaml\n          dest: /api/buf.yaml\n"
	workspace.write("lib/jib.yaml", layers+"    - name: generated\n      files:\n        - src: gen\n          dest: /lib/gen\n")
	// A file written by hand beside the generated source, which the
	// image is given as the checkout holds it, and a copy of generated
	// source, which it is not.
	workspace.write("lib/gen/README.md", "written by hand\n")
	workspace.write("lib/gen/hello/v1/hello.pb.go", "package hello\n")
	const image = "//lib:gib.package"
	refused := workspace.build(of(image))
	spec.Expect(refused.outcome()).NotTo(Equal("SUCCESS"))
	spec.Expect(refused.says() + refused.diagnostics()).To(SatisfyAll(ContainSubstring("lib/gen/hello/v1/hello.pb.go"), ContainSubstring("//api:buf.generate/lib")))

	// The control: the same layer, without the copy, is built, the file
	// written by hand beside the generated source in it.
	workspace.remove("lib/gen/hello/v1/hello.pb.go")
	workspace.write("lib/catalog-info.yaml", workspace.file("lib/catalog-info.yaml")+"\n"+`    actions:
      inspect:
        inputs: [":gib.package"]
        command: [sh, -ec, 'for layer in $(tar -tf lib.tar | grep -E "\\.tar\\.gz$"); do tar -xOf lib.tar "$layer" | tar -xzO lib/gen/README.md 2>/dev/null || true; done']
`)
	built := workspace.build(of(image, "//lib:custom.inspect")).succeeded()
	spec.Expect(built.printed("//lib:custom.inspect")).To(ContainSubstring("written by hand"))
}

// Images built by gib / Each image ships the binary Go built for its platform.
func TestAnImageShipsTheGoBinaryOfItsPlatform(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)
	workspace := spec.gibWorkspace()
	testpins.Go(spec.TB, workspace.directory)
	testpins.Gib(spec.TB, workspace.directory)
	workspace.write("frontseat.yaml", "plugins:\n  go: {}\n  gib: {}\n  backstage: {}\n")
	workspace.write("app/go.mod", "module example.com/hello\n\ngo 1.27\n\nrequire example.com/greeting v0.0.0\n")
	workspace.write("greeting/go.mod", "module example.com/greeting\n\ngo 1.27\n")
	workspace.write("greeting/greeting.go", "package greeting\nconst Message = \"hello\"\n")
	workspace.write("app/main.go", "package main\nimport \"example.com/greeting\"\nfunc main() { println(greeting.Message) }\n")
	workspace.write("app/jib.yaml", `apiVersion: jib/v1alpha1
kind: BuildFile
from:
  image: scratch
layers:
  entries:
    - name: program
      files:
        - src: _package/hello-${os}-${arch}
          dest: /hello
`)
	catalog := `apiVersion: backstage.io/v1alpha1
kind: Component
metadata:
  name: app
spec:
  type: service
  lifecycle: production
  owner: team
  frontseat:
    platforms: [linux/amd64, linux/arm64]
    actions:
`
	for _, arch := range []string{"amd64", "arm64"} {
		catalog += fmt.Sprintf(`      inspect-%[1]s:
        inputs: [":gib.package/linux-%[1]s", ":go.package/hello-linux-%[1]s"]
        command:
          - sh
          - -ec
          - |
            image=app-linux-%[1]s.tar
            layer=$(tar -tf "$image" | grep -E '\.tar\.gz$')
            tar -xOf "$image" "$layer" > layer.tar.gz
            tar -xzOf layer.tar.gz hello > hello
            cmp hello _package/hello-linux-%[1]s
            od -An -tu1 -j18 -N2 hello
`, arch)
	}
	workspace.write("app/catalog-info.yaml", catalog)
	for _, platform := range []struct{ arch, machine string }{{"amd64", "62"}, {"arm64", "183"}} {
		inspect := "//app:custom.inspect-" + platform.arch
		image := "//app:gib.package/linux-" + platform.arch
		for _, request := range [][]asking{{of(inspect)}, {of(inspect), production()}} {
			built := workspace.build(request...).succeeded()
			spec.Expect(built.needsOf(image)).To(ContainElement("//app:go.package/hello-linux-" + platform.arch))
			// The binary is built over what its module is built
			// with of its workspace, compiled for the image's
			// platform, and that over what it is built with from
			// outside, compiled for it too.
			workspaced := "//app:go.compile-workspace-linux-" + platform.arch
			spec.Expect(built.needsOf("//app:go.package/hello-linux-" + platform.arch)).To(ContainElement(workspaced))
			spec.Expect(built.needsOf(workspaced)).To(ContainElement(packagedWithOf("//app", "linux", platform.arch)))
			spec.Expect(strings.Fields(built.printed(inspect))).To(Equal([]string{platform.machine, "0"}))
		}
	}
	// A change to the program's source packages it again, and compiles
	// nothing it is built with again.
	workspace.write("app/main.go", fmt.Sprintf("package main\nimport \"example.com/greeting\"\nfunc main() { println(greeting.Message, %q) }\n", time.Now().Format(time.RFC3339Nano)))
	for _, arch := range []string{"amd64", "arm64"} {
		packaged := "//app:go.package/hello-linux-" + arch
		changed := workspace.build(of(packaged)).succeeded()
		spec.Expect(changed.cameFrom(packaged)).To(Equal("executed"))
		spec.Expect(changed.cameFrom(packagedWithOf("//app", "linux", arch))).NotTo(Equal("executed"))
		spec.Expect(changed.cameFrom("//app:go.compile-workspace-linux-" + arch)).NotTo(Equal("executed"))
	}
	const shadow = "app/_package/hello-linux-amd64"
	for _, at := range []string{shadow, shadow + "/stale"} {
		workspace.write(at, "stale checkout contents")
		collision := workspace.build(of("//app:gib.package/linux-amd64"), production()).ended()
		spec.Expect(collision.outcome()).To(Equal("BUILD_FAILURE"))
		spec.Expect(collision.diagnostics() + collision.says()).To(ContainSubstring("the checkout holds " + shadow))
		workspace.remove(at)
	}
	// A program the module does not build is provided by nothing, and an
	// image of it is refused by name, before anything runs; the program
	// it builds, above, is the control.
	workspace.write("app/jib.yaml", strings.Replace(workspace.file("app/jib.yaml"), "_package/hello-", "_package/goodbye-", 1))
	unprovided := workspace.build(of("//app:gib.package/linux-amd64"))
	spec.Expect(unprovided.outcome()).To(Equal("BUILD_FAILURE"), unprovided.diagnostics())
	spec.Expect(unprovided.rules()).To(ContainElement(fileProvidedByNothing), unprovided.diagnostics())
	spec.Expect(unprovided.diagnostics()).To(ContainSubstring("app/_package/goodbye-linux-amd64"))
}

// gibWorkspace is the gib plugin's fixture workspace, pinned to gib alone:
// app is an image from scratch of one layer, static/. It is also a
// component with an action of its own, which reads the tarball and prints
// its sha256 and what it holds, so that a spec sees what the build left
// through the API.
func (spec *scenario) gibWorkspace() *Workspace {
	spec.Helper()
	workspace := spec.fixtureWorkspace("gib", "plugins:\n  gib: {}\n  backstage: {}\n", nil)
	// gib needs none of this repository's pins.
	workspace.remove("mise.toml").remove("mise.lock")
	// gib pulls a base of a registry itself: no crane is pinned.
	testpins.Gib(spec.TB, workspace.directory)
	return workspace.write("app/catalog-info.yaml", "apiVersion: backstage.io/v1alpha1\nkind: Component\nmetadata:\n  name: app\nspec:\n  type: service\n  lifecycle: production\n  owner: team\n  frontseat:\n    actions:\n      digest:\n        command: [sh, -c, 'sha256sum app.tar && tar -tf app.tar']\n        inputs: [\":gib.package\"]\n")
}

// dockerSave is an image of one layer, which holds one file, as `docker
// save` writes it, and the hex sha256 of its layer.
func dockerSave(spec *scenario, name, content string) ([]byte, string) {
	spec.Helper()
	archived := func(entries ...[2]string) []byte {
		var out bytes.Buffer
		archive := tar.NewWriter(&out)
		for _, entry := range entries {
			spec.Expect(archive.WriteHeader(&tar.Header{Name: entry[0], Mode: 0o644, Size: int64(len(entry[1])), ModTime: time.Unix(0, 0)})).To(Succeed())
			_, err := archive.Write([]byte(entry[1]))
			spec.Expect(err).NotTo(HaveOccurred())
		}
		spec.Expect(archive.Close()).To(Succeed())
		return out.Bytes()
	}
	plain := archived([2]string{name, content})
	var layer bytes.Buffer
	zipped := gzip.NewWriter(&layer)
	_, err := zipped.Write(plain)
	spec.Expect(err).NotTo(HaveOccurred())
	spec.Expect(zipped.Close()).To(Succeed())
	hexOf := func(content []byte) string {
		sum := sha256.Sum256(content)
		return hex.EncodeToString(sum[:])
	}
	digest := hexOf(layer.Bytes())
	config, err := json.Marshal(map[string]any{
		"architecture": "amd64",
		"os":           "linux",
		"config":       map[string]any{},
		"rootfs":       map[string]any{"type": "layers", "diff_ids": []string{"sha256:" + hexOf(plain)}},
	})
	spec.Expect(err).NotTo(HaveOccurred())
	manifest, err := json.Marshal([]map[string]any{{"Config": "config.json", "RepoTags": []string{"base:latest"}, "Layers": []string{digest + ".tar.gz"}}})
	spec.Expect(err).NotTo(HaveOccurred())
	return archived([2]string{digest + ".tar.gz", layer.String()}, [2]string{"config.json", string(config)}, [2]string{"manifest.json", string(manifest)}), digest
}

// tarballDigest is the sha256 the digest action printed of the tarball,
// first, before what the tarball holds.
func tarballDigest(printed string) string {
	line, _, _ := strings.Cut(printed, "\n")
	digest, _, _ := strings.Cut(line, " ")
	return digest
}

// Images built by gib / A parameter of a build file is filled as gib fills it, and one gib cannot fill is refused by name.
func TestAParameterOfABuildFileIsFilledAsGibFillsIt(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.gibWorkspace()
	written := workspace.file("app/jib.yaml")
	plain := workspace.build(of(gibDigest)).succeeded()
	// The comment is one no build has had, so that the grid has kept no
	// package of it and this one is run.
	workspace.write("app/jib.yaml", strings.Replace(written, "src: static", "src: ${layer:-static} # $${not a parameter} "+nonce(spec), 1))
	filled := workspace.build(of(gibDigest)).succeeded()
	spec.Expect(filled.cameFrom(gibPackage)).To(Equal("executed"))
	spec.Expect(tarballDigest(filled.printed(gibDigest))).To(Equal(tarballDigest(plain.printed(gibDigest))))

	// The control: a parameter of no default, which gib cannot fill, a
	// build giving it none.
	workspace.write("app/jib.yaml", strings.Replace(written, "src: static", "src: ${layer}", 1))
	_, finding := workspace.projectRefused("UNFILLED_PARAMETER", "gib.plugins.frontseat.dev")
	spec.Expect(finding.GetMessage()).To(ContainSubstring("a parameter of no default"))
	// What gib says of it repeats the file's text, and is not said.
	spec.Expect(finding.GetMessage()).NotTo(ContainSubstring("layer"))
}
