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

	"github.com/frontseat-dev/frontseat/testsupport/testpins"
	. "github.com/onsi/gomega"
	"google.golang.org/grpc/codes"
)

// A Jib build file, jib.yaml, describes a container image: what it starts
// from and the files each of its layers copies, as paths from the file's
// directory. gib builds it there, with the gib the repository pins, into a
// tarball named for the directory, which is what its project ships. It
// reads the build file, the tarball it starts from and what its layers
// copy, and reaches nothing: an image from a registry's base is refused by
// name, since nothing fetches one yet.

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

// Images built by gib / A base image from a registry is refused by name, and one from scratch is built.
func TestABaseImageFromARegistryIsRefusedByName(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.gibWorkspace()
	written := workspace.file("app/jib.yaml")
	workspace.write("app/jib.yaml", strings.Replace(written, "image: scratch", "image: docker.io/library/busybox@sha256:a7dbc319b1438115a207e11930dc4bb3e643dcb3ec0bdd694bb36cd8fad289ec", 1))
	_, finding := workspace.projectRefusedAs(codes.Unimplemented, "REGISTRY_BASE_NOT_SERVED", "gib.plugins.frontseat.dev")
	spec.Expect(finding.GetSourceLocation().GetPath()).To(Equal("app/jib.yaml"))
	spec.Expect(workspace.build().outcome()).To(Equal("BUILD_FAILURE"))

	// The control: the same file, from scratch, is built.
	workspace.write("app/jib.yaml", written)
	workspace.build(of(gibPackage)).succeeded()
}

// Images built by gib / A layer that copies what is not there fails the image, as gib fails it.
func TestALayerThatCopiesWhatIsNotThereFailsTheImage(t *testing.T) {
	t.Parallel()
	spec := newScenario(t)

	workspace := spec.gibWorkspace()
	written := workspace.file("app/jib.yaml")
	workspace.write("app/jib.yaml", strings.Replace(written, "src: static", "src: missing", 1))
	failed := workspace.build(of(gibPackage))
	spec.Expect(failed.outcomeOf(gibPackage)).To(Equal("failed"))
	// gib's own refusal, and not the host's.
	spec.Expect(failed.printed(gibPackage)).To(ContainSubstring("cannot create FileLayers from non-file, non-directory"))

	// The control: the layer that copies what is there is built.
	workspace.write("app/jib.yaml", written)
	workspace.build(of(gibPackage)).succeeded()
}

// gibWorkspace is the gib plugin's fixture workspace, pinned to gib alone:
// app is an image from scratch of one layer, static/. It is also a
// component with an action of its own, which reads the tarball and prints
// its sha256 and what it holds, so that a spec sees what the build left
// through the API.
func (spec *scenario) gibWorkspace() *Workspace {
	spec.Helper()
	workspace := spec.fixtureWorkspace("gib", "plugins:\n  gib: {}\n  backstage: {}\n")
	// gib's pins name where it comes from in a table this repository's
	// pins have already, and it needs none of them.
	workspace.remove("mise.toml").remove("mise.lock")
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
