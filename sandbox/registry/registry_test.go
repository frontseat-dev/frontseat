package registry

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-containerregistry/pkg/name"
	served "github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
)

// held is a registry served in this process, and every path it was
// asked for.
type held struct {
	*httptest.Server
	mu    sync.Mutex
	asked []string
}

func serve(t *testing.T) *held {
	t.Helper()
	return serveWith(t, served.New(served.Logger(log.New(io.Discard, "", 0))))
}

func serveWith(t *testing.T, handler http.Handler) *held {
	t.Helper()
	h := &held{}
	h.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		h.asked = append(h.asked, r.URL.Path)
		h.mu.Unlock()
		handler.ServeHTTP(w, r)
	}))
	t.Cleanup(h.Close)
	return h
}

func (h *held) host() string { return strings.TrimPrefix(h.URL, "http://") }

func (h *held) paths() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.asked...)
}

// configured is an image whose configuration says what it is started
// with, for an architecture, its environment padded by so many bytes.
func configured(t *testing.T, cmd, architecture string, padding int) v1.Image {
	t.Helper()
	img, err := random.Image(64, 1)
	if err != nil {
		t.Fatal(err)
	}
	file, err := img.ConfigFile()
	if err != nil {
		t.Fatal(err)
	}
	file = file.DeepCopy()
	file.OS, file.Architecture = "linux", architecture
	file.Config.Entrypoint = []string{"/docker-entrypoint.sh"}
	file.Config.Cmd = []string{cmd}
	file.Config.Env = []string{"PATH=/usr/bin", "PGDATA=/var/lib/postgresql/data", "EMPTY="}
	if padding > 0 {
		file.Config.Env = append(file.Config.Env, "PADDING="+strings.Repeat("x", padding))
	}
	img, err = mutate.ConfigFile(img, file)
	if err != nil {
		t.Fatal(err)
	}
	return img
}

// push puts an image in a registry, at a repository, and says its digest.
func push(t *testing.T, at string, img v1.Image) string {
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

func reader(t *testing.T, mirrors map[string]string) *Reader {
	t.Helper()
	r, err := New(mirrors)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

var want = Configuration{
	Entrypoint:  []string{"/docker-entrypoint.sh"},
	Command:     []string{"postgres"},
	Environment: map[string]string{"PATH": "/usr/bin", "PGDATA": "/var/lib/postgresql/data", "EMPTY": ""},
}

// An image of docker.io is read from the mirror given for docker.io,
// beneath the mirror's path, by its digest or its tag, and whichever of
// Docker Hub's names it is named by. An image of a registry no mirror is
// given for is refused by that registry's name before anything is asked:
// the control is the same image read by a reader given that registry's
// mirror.
func TestAnImageIsReadFromTheMirrorOfItsRegistryAlone(t *testing.T) {
	mirror := serve(t)
	digest := push(t, mirror.host()+"/dockerhub/library/postgres", configured(t, "postgres", runtime.GOARCH, 0))
	push(t, mirror.host()+"/dockerhub/library/postgres:17", configured(t, "postgres", runtime.GOARCH, 0))
	r := reader(t, map[string]string{"index.docker.io": mirror.URL + "/dockerhub"})
	for _, image := range []string{"docker.io/library/postgres@" + digest, "postgres:17@" + digest, "index.docker.io/library/postgres@" + digest, "docker.io/library/postgres:17"} {
		got, err := r.Started(context.Background(), image)
		if err != nil {
			t.Fatalf("%s: %v", image, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s is started with %+v, want %+v", image, got, want)
		}
	}

	registry := serve(t)
	other := push(t, registry.host()+"/team/postgres", configured(t, "postgres", runtime.GOARCH, 0))
	asked := len(registry.paths()) + len(mirror.paths())
	_, err := r.Started(context.Background(), registry.host()+"/team/postgres@"+other)
	if err == nil || !strings.Contains(err.Error(), "none is given for that registry") {
		t.Errorf("an image of a registry no mirror is given for: %v, want it refused by name", err)
	}
	if now := len(registry.paths()) + len(mirror.paths()); now != asked {
		t.Errorf("refusing an image of a registry no mirror is given for asked %d times", now-asked)
	}
	control := reader(t, map[string]string{registry.host(): registry.URL})
	if got, err := control.Started(context.Background(), registry.host()+"/team/postgres@"+other); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("the control, its registry's mirror given: %+v %v", got, err)
	}
}

// A mirror given over https is never asked in the clear, though the
// registry's client falls back to it for a host of a private network:
// the control is the same mirror given over http, which is read.
func TestAMirrorGivenOverHTTPSIsNeverAskedInTheClear(t *testing.T) {
	mirror := serve(t)
	digest := push(t, mirror.host()+"/library/postgres", configured(t, "postgres", runtime.GOARCH, 0))
	asked := len(mirror.paths())
	_, err := reader(t, map[string]string{"docker.io": "https://" + mirror.host()}).Started(context.Background(), "docker.io/library/postgres@"+digest)
	if err == nil {
		t.Fatal("a mirror given over https was read in the clear")
	}
	if now := len(mirror.paths()); now != asked {
		t.Errorf("a mirror given over https was asked %d times in the clear", now-asked)
	}
	if _, err := reader(t, map[string]string{"docker.io": mirror.URL}).Started(context.Background(), "docker.io/library/postgres@"+digest); err != nil {
		t.Errorf("the control, the mirror given over http: %v", err)
	}
}

// A configuration said to be larger than is read is refused before it
// is asked for: the control is one just under the bound, which is read.
func TestAConfigurationLargerThanIsReadIsNotAskedFor(t *testing.T) {
	mirror := serve(t)
	large := push(t, mirror.host()+"/library/large", configured(t, "postgres", runtime.GOARCH, most))
	small := push(t, mirror.host()+"/library/small", configured(t, "postgres", runtime.GOARCH, most-4096))
	r := reader(t, map[string]string{"docker.io": mirror.URL})
	asked := len(mirror.paths())
	if _, err := r.Started(context.Background(), "docker.io/library/large@"+large); err == nil || !strings.Contains(err.Error(), "larger") {
		t.Errorf("a configuration larger than is read: %v", err)
	}
	for _, p := range mirror.paths()[asked:] {
		if strings.Contains(p, "/blobs/") {
			t.Errorf("a configuration larger than is read was asked for: %s", p)
		}
	}
	if _, err := r.Started(context.Background(), "docker.io/library/small@"+small); err != nil {
		t.Errorf("the control, a configuration under the bound: %v", err)
	}
}

// An answer larger than is read is read no further than its bound,
// whether it says its length or not; the control is a manifest of its
// own size, which is read.
func TestAnAnswerIsReadNoFurtherThanItsBound(t *testing.T) {
	for name, says := range map[string]bool{"saying no length": false, "saying its length": true} {
		endless := serveWith(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v2/" {
				return
			}
			w.Header().Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
			if says {
				w.Header().Set("Content-Length", "8388608")
			}
			w.Write(bytes.Repeat([]byte(" "), 8<<20))
		}))
		_, err := reader(t, map[string]string{"docker.io": endless.URL}).Started(context.Background(), "docker.io/library/postgres:17")
		if err == nil || !strings.Contains(err.Error(), "larger than is read") {
			t.Errorf("a manifest %s, larger than is read: %v", name, err)
		}
	}
	mirror := serve(t)
	push(t, mirror.host()+"/library/postgres:17", configured(t, "postgres", runtime.GOARCH, 0))
	if _, err := reader(t, map[string]string{"docker.io": mirror.URL}).Started(context.Background(), "docker.io/library/postgres:17"); err != nil {
		t.Errorf("the control: %v", err)
	}
}

// A reading is given a time, and one that takes longer ends saying so.
// The control is the same mirror answering at once.
func TestAReadingIsGivenATime(t *testing.T) {
	var slow atomic.Bool
	slow.Store(true)
	registry := served.New(served.Logger(log.New(io.Discard, "", 0)))
	mirror := serveWith(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if slow.Load() && strings.Contains(r.URL.Path, "/manifests/") && r.Method == http.MethodGet {
			select {
			case <-r.Context().Done():
			case <-time.After(10 * time.Second):
			}
			return
		}
		registry.ServeHTTP(w, r)
	}))
	slow.Store(false)
	push(t, mirror.host()+"/library/postgres:17", configured(t, "postgres", runtime.GOARCH, 0))
	slow.Store(true)
	r := reader(t, map[string]string{"docker.io": mirror.URL})
	r.within = 300 * time.Millisecond
	began := time.Now()
	if _, err := r.Started(context.Background(), "docker.io/library/postgres:17"); err == nil || !strings.Contains(err.Error(), "longer than it is given") {
		t.Errorf("a reading that takes too long: %v", err)
	}
	if waited := time.Since(began); waited > 5*time.Second {
		t.Errorf("a reading given 300ms took %s", waited)
	}
	slow.Store(false)
	if _, err := r.Started(context.Background(), "docker.io/library/postgres:17"); err != nil {
		t.Errorf("the control: %v", err)
	}
}

// What a mirror answers is not repeated, nor the image, nor where the
// mirror is: the control is that it says how the mirror answered.
func TestAFailureSaysWhatFailedAndNotWhatWasAnswered(t *testing.T) {
	mirror := serveWith(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2/" {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		io.WriteString(w, `{"errors":[{"code":"MANIFEST_UNKNOWN","message":"Secret answered"}]}`)
	}))
	_, err := reader(t, map[string]string{"docker.io": mirror.URL + "/hidden-path"}).Started(context.Background(), "docker.io/library/tokenimage:17")
	if err == nil {
		t.Fatal("an image the mirror does not hold was read")
	}
	for _, repeated := range []string{"Secret", "MANIFEST_UNKNOWN", "hidden-path", "tokenimage", mirror.host()} {
		if strings.Contains(err.Error(), repeated) {
			t.Errorf("the failure repeats %q: %v", repeated, err)
		}
	}
	if !strings.Contains(err.Error(), "404") {
		t.Errorf("the failure does not say how the mirror answered: %v", err)
	}
}

// Where a reference names an index of images for several platforms, the
// image for linux and this program's architecture is read, as the
// runtime beside it would run.
func TestAnIndexIsReadForThisArchitecture(t *testing.T) {
	mirror := serve(t)
	other := "arm64"
	if runtime.GOARCH == "arm64" {
		other = "amd64"
	}
	index := mutate.AppendManifests(empty.Index,
		mutate.IndexAddendum{Add: configured(t, "elsewhere", other, 0), Descriptor: v1.Descriptor{Platform: &v1.Platform{OS: "linux", Architecture: other}}},
		mutate.IndexAddendum{Add: configured(t, "postgres", runtime.GOARCH, 0), Descriptor: v1.Descriptor{Platform: &v1.Platform{OS: "linux", Architecture: runtime.GOARCH}}},
	)
	ref, err := name.ParseReference(mirror.host() + "/library/postgres:17")
	if err != nil {
		t.Fatal(err)
	}
	if err := remote.WriteIndex(ref, index); err != nil {
		t.Fatal(err)
	}
	got, err := reader(t, map[string]string{"docker.io": mirror.URL}).Started(context.Background(), "docker.io/library/postgres:17")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Command, []string{"postgres"}) {
		t.Errorf("the index gave %v, the image of another architecture", got.Command)
	}
}

// A mirror is given for a registry's name, at a URL of http or https of
// a host and a path of a repository's characters, once for a registry,
// and what is refused is not repeated. The control is a mirror so given,
// which is taken.
func TestAMirrorIsAURLOfARegistrysName(t *testing.T) {
	if _, err := New(map[string]string{"docker.io": "https://mirror.example/dockerhub/v-2"}); err != nil {
		t.Errorf("the control: %v", err)
	}
	for name, mirrors := range map[string]map[string]string{
		"no scheme":                  {"docker.io": "mirror.example"},
		"another scheme":             {"docker.io": "ftp://mirror.example"},
		"a user":                     {"docker.io": "https://user:Secret@mirror.example"},
		"a query":                    {"docker.io": "https://mirror.example/?token=Secret"},
		"a path of other characters": {"docker.io": "https://mirror.example/Secret%20"},
		"a path in capitals":         {"docker.io": "https://mirror.example/Secret"},
		"no registry":                {"": "https://mirror.example"},
		"a registry's capital":       {"Docker.io": "https://mirror.example"},
		"Docker Hub twice":           {"docker.io": "https://mirror.example", "registry-1.docker.io": "https://other.example"},
	} {
		_, err := New(mirrors)
		if err == nil {
			t.Errorf("%s: taken", name)
		} else if strings.Contains(err.Error(), "Secret") {
			t.Errorf("%s: its refusal repeats it: %v", name, err)
		}
	}
	if _, err := reader(t, nil).Started(context.Background(), "--Secret@sha256:00"); err == nil || strings.Contains(err.Error(), "Secret") {
		t.Errorf("what is no reference: %v", err)
	}
}

// entry is a file, a directory or a link of a layer; a whiteout is a
// file named so.
type entry struct {
	name, link string
	dir        bool
}

func layer(t *testing.T, entries ...entry) v1.Layer {
	t.Helper()
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	for _, e := range entries {
		h := &tar.Header{Name: e.name, Mode: 0o644, Typeflag: tar.TypeReg}
		switch {
		case e.dir:
			h.Typeflag, h.Mode = tar.TypeDir, 0o755
		case e.link != "":
			h.Typeflag, h.Linkname = tar.TypeSymlink, e.link
		}
		if err := w.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	l, err := tarball.LayerFromOpener(func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(b.Bytes())), nil })
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// Whether an image holds anything beneath a directory is read from its
// layers as a container sees them: an empty directory holds nothing, a
// link on the way is followed, what a later layer whites out, or empties
// a directory of, is gone, and what it adds after is there.
func TestWhatAnImageHoldsBeneathADirectoryIsWhatAContainerSees(t *testing.T) {
	mirror := serve(t)
	img, err := mutate.AppendLayers(empty.Image,
		layer(t, entry{name: "var/lib/postgresql/data/", dir: true}, entry{name: "run/postgresql/", dir: true}, entry{name: "var/run", link: "../run"},
			entry{name: "etc/conf/", dir: true}, entry{name: "etc/conf/file"}, entry{name: "run/shipped/", dir: true}, entry{name: "run/shipped/file"},
			entry{name: "opt/emptied/old"}, entry{name: "srv/gone/file"}),
		layer(t, entry{name: "etc/conf/.wh.file"}, entry{name: "opt/emptied/.wh..wh..opq"}, entry{name: "opt/emptied/new"}, entry{name: "srv/.wh.gone"}),
	)
	if err != nil {
		t.Fatal(err)
	}
	digest := push(t, mirror.host()+"/library/postgres", img)
	r := reader(t, map[string]string{"docker.io": mirror.URL})
	for dirs, want := range map[string]int{
		"/var/lib/postgresql/data /var/run/postgresql": -1,
		"/etc/conf /srv/gone":                          -1,
		"/var/run/shipped":                             0,
		"/var/lib/postgresql/data /opt/emptied":        1,
		"/var":                                         0,
	} {
		got, err := r.Holding(context.Background(), "docker.io/library/postgres@"+digest, strings.Fields(dirs))
		if err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("%s: the first holding something is %d, want %d", dirs, got, want)
		}
	}
	// What it found is kept: asked again, no layer is read.
	asked := len(mirror.paths())
	if _, err := r.Holding(context.Background(), "docker.io/library/postgres@"+digest, []string{"/var/run/shipped"}); err != nil {
		t.Fatal(err)
	}
	for _, p := range mirror.paths()[asked:] {
		if strings.Contains(p, "/blobs/") {
			t.Errorf("what was found was read again: %s", p)
		}
	}
}
