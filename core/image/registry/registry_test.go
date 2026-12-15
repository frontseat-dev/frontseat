package registry

import (
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"reflect"
	"runtime"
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
)

// held is a registry served in this process, and every host it was
// asked for.
type held struct {
	*httptest.Server
	mu    sync.Mutex
	asked int
}

func serve(t *testing.T) *held {
	t.Helper()
	h := &held{}
	registry := served.New(served.Logger(log.New(io.Discard, "", 0)))
	h.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		h.asked++
		h.mu.Unlock()
		registry.ServeHTTP(w, r)
	}))
	t.Cleanup(h.Close)
	return h
}

func (h *held) host() string { return strings.TrimPrefix(h.URL, "http://") }

func (h *held) times() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.asked
}

// configured is an image whose configuration says what it is started
// with, for an architecture.
func configured(t *testing.T, cmd string, architecture string) v1.Image {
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
	file.Config.User = "70"
	file.Config.WorkingDir = "/srv"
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

// only is a transport that asks the registries served in this process,
// and refuses any other host: no test reaches a registry of the network.
type only struct{ hosts map[string]bool }

func (o only) RoundTrip(r *http.Request) (*http.Response, error) {
	if !o.hosts[r.URL.Host] {
		return nil, errors.New("this test reaches no other host than its own registries: " + r.URL.Host)
	}
	return http.DefaultTransport.RoundTrip(r)
}

func reader(t *testing.T, mirrors map[string]string, hosts ...*held) *Reader {
	t.Helper()
	r, err := New(mirrors)
	if err != nil {
		t.Fatal(err)
	}
	o := only{hosts: map[string]bool{}}
	for _, h := range hosts {
		o.hosts[h.host()] = true
	}
	r.transport = o
	return r
}

var want = Configuration{
	Entrypoint:  []string{"/docker-entrypoint.sh"},
	Command:     []string{"postgres"},
	Environment: map[string]string{"PATH": "/usr/bin", "PGDATA": "/var/lib/postgresql/data", "EMPTY": ""},
	User:        "70", WorkingDirectory: "/srv",
}

// An image of docker.io is read from the mirror given for docker.io,
// beneath the mirror's path, and the configuration it holds says what it
// is started with. The control is the same reader asked for an image of
// a registry no mirror is given for, which is read from that registry,
// and its mirror asked nothing.
func TestAnImagesConfigurationIsReadThroughTheMirrorOfItsRegistry(t *testing.T) {
	mirror, registry := serve(t), serve(t)
	digest := push(t, mirror.host()+"/dockerhub/library/postgres", configured(t, "postgres", runtime.GOARCH))
	r := reader(t, map[string]string{"docker.io": mirror.URL + "/dockerhub"}, mirror, registry)
	for _, image := range []string{"docker.io/library/postgres@" + digest, "postgres:17@" + digest} {
		got, err := r.Started(context.Background(), image)
		if err != nil {
			t.Fatalf("%s: %v", image, err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s is started with %+v, want %+v", image, got, want)
		}
	}
	// By its tag too.
	push(t, mirror.host()+"/dockerhub/library/postgres:17", configured(t, "postgres", runtime.GOARCH))
	if got, err := r.Started(context.Background(), "docker.io/library/postgres:17"); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("by its tag: %+v %v", got, err)
	}

	asked := mirror.times()
	other := push(t, registry.host()+"/library/postgres", configured(t, "postgres", runtime.GOARCH))
	if got, err := r.Started(context.Background(), registry.host()+"/library/postgres@"+other); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("an image of a registry no mirror is given for: %+v %v", got, err)
	}
	if mirror.times() != asked {
		t.Error("the mirror of docker.io was asked for an image of another registry")
	}
	// And where the mirror does not hold it, it is not read from
	// anywhere else.
	if _, err := r.Started(context.Background(), "docker.io/library/redis@"+digest); err == nil {
		t.Error("an image the mirror does not hold was read")
	}
}

// Where a reference names an index of images for several platforms, the
// image for linux and this program's architecture is read, as the
// runtime beside it would run.
func TestAnIndexIsReadForThisArchitecture(t *testing.T) {
	registry := serve(t)
	other := "arm64"
	if runtime.GOARCH == "arm64" {
		other = "amd64"
	}
	index := mutate.AppendManifests(empty.Index,
		mutate.IndexAddendum{Add: configured(t, "elsewhere", other), Descriptor: v1.Descriptor{Platform: &v1.Platform{OS: "linux", Architecture: other}}},
		mutate.IndexAddendum{Add: configured(t, "postgres", runtime.GOARCH), Descriptor: v1.Descriptor{Platform: &v1.Platform{OS: "linux", Architecture: runtime.GOARCH}}},
	)
	ref, err := name.ParseReference(registry.host() + "/library/postgres:17")
	if err != nil {
		t.Fatal(err)
	}
	if err := remote.WriteIndex(ref, index); err != nil {
		t.Fatal(err)
	}
	got, err := reader(t, nil, registry).Started(context.Background(), registry.host()+"/library/postgres:17")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Command, []string{"postgres"}) {
		t.Errorf("the index gave %v, the image of another architecture", got.Command)
	}
}

// A mirror is given for a registry's name, at a URL of http or https of
// a host and a path alone, and what is refused is not repeated. The
// control is a mirror so given, which is taken.
func TestAMirrorIsAURLOfARegistrysName(t *testing.T) {
	if _, err := New(map[string]string{"docker.io": "https://mirror.example/dockerhub"}); err != nil {
		t.Errorf("the control: %v", err)
	}
	for name, mirrors := range map[string]map[string]string{
		"no scheme":            {"docker.io": "mirror.example"},
		"another scheme":       {"docker.io": "ftp://mirror.example"},
		"a user":               {"docker.io": "https://user:Secret@mirror.example"},
		"a query":              {"docker.io": "https://mirror.example/?token=Secret"},
		"no registry":          {"": "https://mirror.example"},
		"a registry's capital": {"Docker.io": "https://mirror.example"},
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
