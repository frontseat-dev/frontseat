// Package testregistry is a registry of images served in a test's own
// process, and the images a test puts in it: what reads an image from a
// registry (sandbox/registry) is tested against it, and reaches no
// registry of the network.
package testregistry

import (
	"archive/tar"
	"bytes"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-containerregistry/pkg/name"
	served "github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
)

// Registry is a registry served over http in this process, and every
// path it was asked for.
type Registry struct {
	*httptest.Server
	mu    sync.Mutex
	asked []string
}

// Serve serves a registry until the test ends.
func Serve(t testing.TB) *Registry {
	t.Helper()
	return ServeWith(t, served.New(served.Logger(log.New(io.Discard, "", 0))))
}

// ServeWith serves a handler as a registry is served, keeping what it is
// asked for, until the test ends.
func ServeWith(t testing.TB, handler http.Handler) *Registry {
	t.Helper()
	r := &Registry{}
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		r.mu.Lock()
		r.asked = append(r.asked, request.URL.Path)
		r.mu.Unlock()
		handler.ServeHTTP(w, request)
	}))
	t.Cleanup(r.Close)
	return r
}

// Host is the registry's host and port, as an image names a registry.
func (r *Registry) Host() string { return strings.TrimPrefix(r.URL, "http://") }

// Asked is every path the registry was asked for, in order.
func (r *Registry) Asked() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.asked...)
}

// Configured is an image of one random layer whose configuration is
// changed as change says.
func Configured(t testing.TB, change func(*v1.ConfigFile)) v1.Image {
	t.Helper()
	img, err := random.Image(64, 1)
	if err != nil {
		t.Fatal(err)
	}
	return Reconfigured(t, img, change)
}

// Reconfigured is an image whose configuration is changed as change
// says, its layers kept.
func Reconfigured(t testing.TB, img v1.Image, change func(*v1.ConfigFile)) v1.Image {
	t.Helper()
	file, err := img.ConfigFile()
	if err != nil {
		t.Fatal(err)
	}
	file = file.DeepCopy()
	change(file)
	img, err = mutate.ConfigFile(img, file)
	if err != nil {
		t.Fatal(err)
	}
	return img
}

// Declaring is an image whose configuration declares a volume at each
// of volumes, and no other, its layers kept.
func Declaring(t testing.TB, img v1.Image, volumes ...string) v1.Image {
	t.Helper()
	return Reconfigured(t, img, func(file *v1.ConfigFile) {
		file.Config.Volumes = map[string]struct{}{}
		for _, volume := range volumes {
			file.Config.Volumes[volume] = struct{}{}
		}
	})
}

// Entry is a file, a directory or a link of a layer; a whiteout is a
// file named as one.
type Entry struct {
	Name, Link string
	Directory  bool
}

// Layered is an image of layers, each of its entries.
func Layered(t testing.TB, layers ...[]Entry) v1.Image {
	t.Helper()
	img := empty.Image
	for _, entries := range layers {
		var b bytes.Buffer
		w := tar.NewWriter(&b)
		for _, e := range entries {
			h := &tar.Header{Name: e.Name, Mode: 0o644, Typeflag: tar.TypeReg}
			switch {
			case e.Directory:
				h.Typeflag, h.Mode = tar.TypeDir, 0o755
			case e.Link != "":
				h.Typeflag, h.Linkname = tar.TypeSymlink, e.Link
			}
			if err := w.WriteHeader(h); err != nil {
				t.Fatal(err)
			}
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		layer, err := tarball.LayerFromOpener(func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(b.Bytes())), nil })
		if err != nil {
			t.Fatal(err)
		}
		if img, err = mutate.AppendLayers(img, layer); err != nil {
			t.Fatal(err)
		}
	}
	return img
}

// Push puts an image in a registry at a reference (HOST/REPOSITORY,
// with a tag where it names one), and says its digest.
func Push(t testing.TB, at string, img v1.Image) string {
	t.Helper()
	ref, err := name.ParseReference(at)
	if err != nil {
		t.Fatal(err)
	}
	if err := remote.Write(ref, img); err != nil {
		t.Fatal(err)
	}
	digest, err := img.Digest()
	if err != nil {
		t.Fatal(err)
	}
	return digest.String()
}
