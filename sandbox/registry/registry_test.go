package registry

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-containerregistry/pkg/name"
	served "github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"

	"github.com/frontseat-dev/frontseat/sandbox/testsupport/testregistry"
)

// configured is an image whose configuration says what it is started
// with, for an architecture, its environment padded by so many bytes.
func configured(t *testing.T, cmd, architecture string, padding int) v1.Image {
	t.Helper()
	return testregistry.Configured(t, func(file *v1.ConfigFile) {
		file.OS, file.Architecture = "linux", architecture
		file.Config.Entrypoint = []string{"/docker-entrypoint.sh"}
		file.Config.Cmd = []string{cmd}
		file.Config.Env = []string{"PATH=/usr/bin", "PGDATA=/var/lib/postgresql/data", "EMPTY="}
		if padding > 0 {
			file.Config.Env = append(file.Config.Env, "PADDING="+strings.Repeat("x", padding))
		}
	})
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
	mirror := testregistry.Serve(t)
	digest := testregistry.Push(t, mirror.Host()+"/dockerhub/library/postgres", configured(t, "postgres", runtime.GOARCH, 0))
	testregistry.Push(t, mirror.Host()+"/dockerhub/library/postgres:17", configured(t, "postgres", runtime.GOARCH, 0))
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

	registry := testregistry.Serve(t)
	other := testregistry.Push(t, registry.Host()+"/team/postgres", configured(t, "postgres", runtime.GOARCH, 0))
	asked := len(registry.Asked()) + len(mirror.Asked())
	_, err := r.Started(context.Background(), registry.Host()+"/team/postgres@"+other)
	if err == nil || !strings.Contains(err.Error(), "none is given for that registry") {
		t.Errorf("an image of a registry no mirror is given for: %v, want it refused by name", err)
	}
	if now := len(registry.Asked()) + len(mirror.Asked()); now != asked {
		t.Errorf("refusing an image of a registry no mirror is given for asked %d times", now-asked)
	}
	control := reader(t, map[string]string{registry.Host(): registry.URL})
	if got, err := control.Started(context.Background(), registry.Host()+"/team/postgres@"+other); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("the control, its registry's mirror given: %+v %v", got, err)
	}
}

// The volumes an image's configuration declares are said, in order,
// as postgres's declares its data directory. The control is an image
// that declares none, which is said to declare none.
func TestTheVolumesAnImageDeclaresAreSaid(t *testing.T) {
	mirror := testregistry.Serve(t)
	declaring := testregistry.Push(t, mirror.Host()+"/library/postgres", testregistry.Declaring(t, configured(t, "postgres", runtime.GOARCH, 0), "/var/lib/postgresql/data", "/backup"))
	r := reader(t, map[string]string{"docker.io": mirror.URL})
	got, err := r.Started(context.Background(), "docker.io/library/postgres@"+declaring)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"/backup", "/var/lib/postgresql/data"}; !slices.Equal(got.Volumes, want) {
		t.Errorf("the image declares volumes at %q, want %q", got.Volumes, want)
	}

	none := testregistry.Push(t, mirror.Host()+"/library/postgres", configured(t, "postgres", runtime.GOARCH, 0))
	if got, err := r.Started(context.Background(), "docker.io/library/postgres@"+none); err != nil || got.Volumes != nil {
		t.Errorf("the control, an image that declares none: %q %v", got.Volumes, err)
	}
}

// A mirror is asked over the scheme it is given: over https at a host
// the registry's client takes to be asked in the clear (localhost, an
// address of a private network), and never in the clear where it was
// given over https and its server speaks no TLS, though the client falls
// back to http then. The control is a mirror given over http, which
// stays in the clear: a server that speaks no TLS answers it.
func TestAMirrorIsAskedOverTheSchemeItIsGiven(t *testing.T) {
	handler := served.New(served.Logger(log.New(io.Discard, "", 0)))
	plain := testregistry.ServeWith(t, handler)
	secure := httptest.NewTLSServer(handler)
	t.Cleanup(secure.Close)
	digest := testregistry.Push(t, plain.Host()+"/library/postgres", configured(t, "postgres", runtime.GOARCH, 0))
	_, port, err := net.SplitHostPort(strings.TrimPrefix(secure.URL, "https://"))
	if err != nil {
		t.Fatal(err)
	}
	r := reader(t, map[string]string{"docker.io": "https://localhost:" + port})
	trusting := secure.Client().Transport.(*http.Transport).Clone()
	// The test server's certificate names 127.0.0.1, which localhost is.
	trusting.TLSClientConfig.ServerName = "127.0.0.1"
	r.base = trusting
	if got, err := r.Started(context.Background(), "docker.io/library/postgres@"+digest); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("a mirror given over https at localhost: %+v %v", got, err)
	}
	// Given over https where its server speaks no TLS, it is never asked
	// in the clear, though the registry's client falls back to it.
	asked := len(plain.Asked())
	if _, err := reader(t, map[string]string{"docker.io": "https://" + plain.Host()}).Started(context.Background(), "docker.io/library/postgres@"+digest); err == nil {
		t.Error("a mirror given over https was read in the clear")
	}
	if now := len(plain.Asked()); now != asked {
		t.Errorf("a mirror given over https was asked %d times in the clear", now-asked)
	}
	if _, err := reader(t, map[string]string{"docker.io": plain.URL}).Started(context.Background(), "docker.io/library/postgres@"+digest); err != nil {
		t.Errorf("the control, a mirror given over http: %v", err)
	}
}

// foreign is a listener of another host than the mirror's, and how many
// connections reached it.
func foreign(t *testing.T) (string, *atomic.Int32) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	var reached atomic.Int32
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			reached.Add(1)
			conn.Close()
		}
	}()
	// Named localhost: the registry's client refuses a foreign layer's
	// and a realm's address of 127.0.0.1 itself, and not this name.
	return "localhost:" + strconv.Itoa(listener.Addr().(*net.TCPAddr).Port), &reached
}

// No request reaches another host than the mirror's, whatever names it:
// a layer's urls in a manifest, where the mirror does not hold the layer;
// a redirect of the mirror's; or the realm of a token it asks for. The
// control is the mirror itself, read.
func TestNothingButTheMirrorIsAsked(t *testing.T) {
	handler := served.New(served.Logger(log.New(io.Discard, "", 0)))
	img := testregistry.Layered(t, []testregistry.Entry{{Name: "data/file"}})
	layers, err := img.Layers()
	if err != nil {
		t.Fatal(err)
	}
	layer, err := layers[0].Digest()
	if err != nil {
		t.Fatal(err)
	}
	for name, mirrored := range map[string]func(elsewhere string) (v1.Image, http.Handler){
		"a layer's urls": func(elsewhere string) (v1.Image, http.Handler) {
			listed, err := mutate.Append(empty.Image, mutate.Addendum{Layer: layers[0], URLs: []string{"https://" + elsewhere + "/layer"}})
			if err != nil {
				t.Fatal(err)
			}
			return listed, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/blobs/"+layer.String()) {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				handler.ServeHTTP(w, r)
			})
		},
		"a redirect": func(elsewhere string) (v1.Image, http.Handler) {
			return img, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.Contains(r.URL.Path, "/blobs/") {
					http.Redirect(w, r, "http://"+elsewhere+r.URL.Path, http.StatusTemporaryRedirect)
					return
				}
				handler.ServeHTTP(w, r)
			})
		},
		"a token's realm": func(elsewhere string) (v1.Image, http.Handler) {
			return img, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") == "" {
					w.Header().Set("WWW-Authenticate", `Bearer realm="http://`+elsewhere+`/token",service="mirror"`)
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				handler.ServeHTTP(w, r)
			})
		},
	} {
		elsewhere, reached := foreign(t)
		image, mirror := mirrored(elsewhere)
		pushed := testregistry.ServeWith(t, handler)
		digest := testregistry.Push(t, pushed.Host()+"/library/postgres", image)
		asked := testregistry.ServeWith(t, mirror)
		_, err := reader(t, map[string]string{"docker.io": asked.URL}).Holding(context.Background(), "docker.io/library/postgres@"+digest, []string{"/data"})
		if err == nil {
			t.Errorf("%s: read", name)
		}
		if n := reached.Load(); n != 0 {
			t.Errorf("%s: %d connections reached another host than the mirror's", name, n)
		}
	}
	mirror := testregistry.ServeWith(t, handler)
	digest := testregistry.Push(t, mirror.Host()+"/library/postgres", img)
	if held, err := reader(t, map[string]string{"docker.io": mirror.URL}).Holding(context.Background(), "docker.io/library/postgres@"+digest, []string{"/data"}); err != nil || content(held) != 0 {
		at := content(held)
		t.Errorf("the control, the mirror itself: %d %v", at, err)
	}
}

// A blob is named by a registry's path whose last but one segment is
// blobs, and by no other that holds the word.
func TestABlobIsNamedByItsPathsSegments(t *testing.T) {
	for at, want := range map[string]bool{
		"/v2/library/postgres/blobs/sha256:00":    true,
		"/v2/blobs/manifests/sha256:00":           false,
		"/v2/library/blobs-cache/manifests/17":    false,
		"/v2/library/postgres/manifests/blobs":    false,
		"/v2/team/blobs/postgres/blobs/sha256:00": true,
	} {
		if blob(at) != want {
			t.Errorf("%s is a blob: %v, want %v", at, !want, want)
		}
	}
}

// A configuration said to be larger than is read is refused before it
// is asked for: the control is one just under the bound, which is read.
func TestAConfigurationLargerThanIsReadIsNotAskedFor(t *testing.T) {
	mirror := testregistry.Serve(t)
	large := testregistry.Push(t, mirror.Host()+"/library/large", configured(t, "postgres", runtime.GOARCH, most))
	small := testregistry.Push(t, mirror.Host()+"/library/small", configured(t, "postgres", runtime.GOARCH, most-4096))
	r := reader(t, map[string]string{"docker.io": mirror.URL})
	asked := len(mirror.Asked())
	if _, err := r.Started(context.Background(), "docker.io/library/large@"+large); err == nil || !strings.Contains(err.Error(), "larger") {
		t.Errorf("a configuration larger than is read: %v", err)
	}
	for _, p := range mirror.Asked()[asked:] {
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
		endless := testregistry.ServeWith(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	mirror := testregistry.Serve(t)
	testregistry.Push(t, mirror.Host()+"/library/postgres:17", configured(t, "postgres", runtime.GOARCH, 0))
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
	mirror := testregistry.ServeWith(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	testregistry.Push(t, mirror.Host()+"/library/postgres:17", configured(t, "postgres", runtime.GOARCH, 0))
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
	mirror := testregistry.ServeWith(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	for _, repeated := range []string{"Secret", "MANIFEST_UNKNOWN", "hidden-path", "tokenimage", mirror.Host()} {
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
	mirror := testregistry.Serve(t)
	other := "arm64"
	if runtime.GOARCH == "arm64" {
		other = "amd64"
	}
	index := mutate.AppendManifests(empty.Index,
		mutate.IndexAddendum{Add: configured(t, "elsewhere", other, 0), Descriptor: v1.Descriptor{Platform: &v1.Platform{OS: "linux", Architecture: other}}},
		mutate.IndexAddendum{Add: configured(t, "postgres", runtime.GOARCH, 0), Descriptor: v1.Descriptor{Platform: &v1.Platform{OS: "linux", Architecture: runtime.GOARCH}}},
	)
	ref, err := name.ParseReference(mirror.Host() + "/library/postgres:17")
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

// content is the index of the first of what Holding found that holds
// content, or -1 where none does.
func content(held []Held) int {
	return slices.IndexFunc(held, func(each Held) bool { return each.Content })
}

// Whether an image holds content beneath a directory is read from its
// layers as a container sees them: an empty directory holds none, a
// link on the way is followed, what a later layer whites out, or empties
// a directory of, is gone, and what it adds after is there.
func TestWhatAnImageHoldsBeneathADirectoryIsWhatAContainerSees(t *testing.T) {
	mirror := testregistry.Serve(t)
	img := testregistry.Layered(t,
		[]testregistry.Entry{{Name: "var/lib/postgresql/data/", Directory: true}, {Name: "run/postgresql/", Directory: true}, {Name: "var/run", Link: "../run"},
			{Name: "etc/conf/", Directory: true}, {Name: "etc/conf/file"}, {Name: "run/shipped/", Directory: true}, {Name: "run/shipped/file"},
			{Name: "opt/emptied/old"}, {Name: "srv/gone/file"}},
		[]testregistry.Entry{{Name: "etc/conf/.wh.file"}, {Name: "opt/emptied/.wh..wh..opq"}, {Name: "opt/emptied/new"}, {Name: "srv/.wh.gone"}},
	)
	digest := testregistry.Push(t, mirror.Host()+"/library/postgres", img)
	r := reader(t, map[string]string{"docker.io": mirror.URL})
	for dirs, want := range map[string]int{
		"/var/lib/postgresql/data /var/run/postgresql": -1,
		"/etc/conf /srv/gone":                          -1,
		"/var/run/shipped":                             0,
		"/var/lib/postgresql/data /opt/emptied":        1,
		"/var":                                         0,
	} {
		held, err := r.Holding(context.Background(), "docker.io/library/postgres@"+digest, strings.Fields(dirs))
		if err != nil {
			t.Fatal(err)
		}
		if got := content(held); got != want {
			t.Errorf("%s: the first holding something is %d, want %d", dirs, got, want)
		}
	}
	// What it found is kept: asked again, no layer is read.
	asked := len(mirror.Asked())
	if _, err := r.Holding(context.Background(), "docker.io/library/postgres@"+digest, []string{"/var/run/shipped"}); err != nil {
		t.Fatal(err)
	}
	for _, p := range mirror.Asked()[asked:] {
		if strings.Contains(p, "/blobs/") {
			t.Errorf("what was found was read again: %s", p)
		}
	}
}

// Directories alone beneath a directory are no content: they are said,
// each as a path from it, before those beneath it, at any depth, as a
// container sees them, so that whoever gives the directory empty can
// make them there. What a later layer whites out, or empties a directory
// of, is not said. The control is a file, or a link, beneath a directory
// of the same shape, which is content, beside the directories said all
// the same; and what was found is answered again alike, and a copy of
// its own.
func TestDirectoriesAloneBeneathADirectoryAreSaidAndAreNoContent(t *testing.T) {
	mirror := testregistry.Serve(t)
	img := testregistry.Layered(t,
		[]testregistry.Entry{{Name: "var/lib/postgresql/data/", Directory: true}, {Name: "var/lib/postgresql/data/a/b/", Directory: true}, {Name: "var/lib/postgresql/x/", Directory: true},
			{Name: "run/postgresql/deep/", Directory: true}, {Name: "var/run", Link: "../run"},
			{Name: "srv/gone/sub/", Directory: true}, {Name: "opt/emptied/old/", Directory: true},
			{Name: "etc/held/d/file"}, {Name: "etc/held/e/", Directory: true}, {Name: "etc/linked/d/", Directory: true}, {Name: "etc/linked/d/l", Link: "../.."}},
		[]testregistry.Entry{{Name: "srv/gone/.wh.sub"}, {Name: "opt/emptied/.wh..wh..opq"}},
	)
	digest := testregistry.Push(t, mirror.Host()+"/library/postgres", img)
	r := reader(t, map[string]string{"docker.io": mirror.URL})
	dirs := []string{"/var/lib/postgresql", "/var/run/postgresql", "/srv/gone", "/opt/emptied", "/etc/held", "/etc/linked", "/nowhere"}
	want := []Held{
		{Directories: []string{"data", "data/a", "data/a/b", "x"}},
		{Directories: []string{"deep"}},
		{}, {},
		{Content: true, Directories: []string{"d", "e"}}, {Content: true, Directories: []string{"d"}},
		{},
	}
	for range 2 {
		held, err := r.Holding(context.Background(), "docker.io/library/postgres@"+digest, dirs)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(held, want) {
			t.Errorf("what is beneath %v is %#v, want %#v", dirs, held, want)
		}
		if len(held) > 0 && len(held[0].Directories) > 0 {
			held[0].Directories[0] = "changed"
		}
	}
}

// Every directory beneath a directory is said, at any depth, whether or
// not content is beside it, and the directory then holds content: as an
// image holds /tmp/mise, a test's TMPDIR, beside root's files in /tmp,
// so that whoever gives /tmp empty can make its directories there. The
// control is the same directories with no file beside them, which are
// said as no content.
func TestDirectoriesBesideContentAreSaidAndTheDirectoryHoldsContent(t *testing.T) {
	mirror := testregistry.Serve(t)
	r := reader(t, map[string]string{"docker.io": mirror.URL})
	dirs := []testregistry.Entry{{Name: "tmp/mise/cache/", Directory: true}, {Name: "tmp/x/", Directory: true}}
	for _, each := range []struct {
		entries []testregistry.Entry
		want    Held
	}{
		{dirs, Held{Directories: []string{"mise", "mise/cache", "x"}}},
		{append(slices.Clone(dirs), testregistry.Entry{Name: "tmp/file"}, testregistry.Entry{Name: "tmp/mise/lock"}), Held{Content: true, Directories: []string{"mise", "mise/cache", "x"}}},
	} {
		digest := testregistry.Push(t, mirror.Host()+"/library/runner", testregistry.Layered(t, each.entries))
		held, err := r.Holding(context.Background(), "docker.io/library/runner@"+digest, []string{"/tmp"})
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(held, []Held{each.want}) {
			t.Errorf("what is beneath /tmp is %#v, want %#v", held, each.want)
		}
	}
}

// Whiteouts of a lower layer's entries are laid in time of what they
// remove, and not of everything the tree holds: the shape of a probe that
// took 15 seconds, 40000 files then a layer that whites each out, laid
// in memory, where the time a mirror takes to serve them is none of it.
// The control is the same files with nothing over them, which are there;
// and the same shape read through a mirror is laid as it is in memory.
func TestManyWhiteoutsAreLaidInTimeOfWhatTheyRemove(t *testing.T) {
	var files []added
	var whiteouts []string
	for i := range 40000 {
		files = append(files, added{at: fmt.Sprintf("/d/f%d", i)})
		whiteouts = append(whiteouts, fmt.Sprintf("/d/f%d", i))
	}
	laid := &tree{root: &node{children: map[string]*node{}}}
	laid.apply(nil, nil, files)
	if !laid.beneath("/d").Content {
		t.Fatal("the control: 40000 files laid are not there")
	}
	began := time.Now()
	laid.apply(nil, whiteouts, nil)
	if took := time.Since(began); took > 2*time.Second {
		t.Errorf("40000 whiteouts were laid in %s", took)
	}
	if laid.beneath("/d").Content {
		t.Error("40000 files whited out are still there")
	}

	mirror := testregistry.Serve(t)
	var entries, wh []testregistry.Entry
	for i := range 2000 {
		entries = append(entries, testregistry.Entry{Name: fmt.Sprintf("d/f%d", i)})
		wh = append(wh, testregistry.Entry{Name: fmt.Sprintf("d/.wh.f%d", i)})
	}
	gone := testregistry.Push(t, mirror.Host()+"/library/gone", testregistry.Layered(t, entries, wh))
	there := testregistry.Push(t, mirror.Host()+"/library/there", testregistry.Layered(t, entries))
	r := reader(t, map[string]string{"docker.io": mirror.URL})
	if held, err := r.Holding(context.Background(), "docker.io/library/gone@"+gone, []string{"/d"}); err != nil || content(held) != -1 {
		t.Errorf("files whited out through a mirror: %d %v, want none held", content(held), err)
	}
	if held, err := r.Holding(context.Background(), "docker.io/library/there@"+there, []string{"/d"}); err != nil || content(held) != 0 {
		t.Errorf("the control, the files left there: %d %v", content(held), err)
	}
}

// A reading looks at the time it is given between two entries of a
// layer, and ends once it is out: the control is the same reading given
// the time.
func TestALayerIsReadInTheTimeGiven(t *testing.T) {
	var entries []testregistry.Entry
	for i := range 2000 {
		entries = append(entries, testregistry.Entry{Name: fmt.Sprintf("d/f%d", i)})
	}
	layers, err := testregistry.Layered(t, entries).Layers()
	if err != nil {
		t.Fatal(err)
	}
	ended, cancel := context.WithCancel(context.Background())
	cancel()
	laid := &tree{root: &node{children: map[string]*node{}}, unpacked: mostUnpacked, entries: mostEntries}
	if err := laid.lay(ended, layers[0]); err == nil {
		t.Error("a layer was read out of its time")
	}
	if laid.beneath("/d").Content {
		t.Error("what a layer read out of its time holds was laid")
	}
	control := &tree{root: &node{children: map[string]*node{}}, unpacked: mostUnpacked, entries: mostEntries}
	if err := control.lay(context.Background(), layers[0]); err != nil || !control.beneath("/d").Content {
		t.Errorf("the control, in its time: %v", err)
	}
}

// An image whose layers hold more entries than are read is refused, as
// what asking again would not mend; the control is one that holds as
// many as are read.
func TestLayersOfMoreEntriesThanAreReadAreRefused(t *testing.T) {
	mirror := testregistry.Serve(t)
	var files []testregistry.Entry
	for i := range 200 {
		files = append(files, testregistry.Entry{Name: fmt.Sprintf("d/f%d", i)})
	}
	digest := testregistry.Push(t, mirror.Host()+"/library/many", testregistry.Layered(t, files))
	r := reader(t, map[string]string{"docker.io": mirror.URL})
	r.entries = 100
	if _, err := r.Holding(context.Background(), "docker.io/library/many@"+digest, []string{"/d"}); !errors.Is(err, ErrRefused) {
		t.Errorf("200 entries where 100 are read: %v, want it refused", err)
	}
	r.entries = 200
	if _, err := r.Holding(context.Background(), "docker.io/library/many@"+digest, []string{"/d"}); err != nil {
		t.Errorf("the control, 200 entries where 200 are read: %v", err)
	}
}

// A layer is read whole, so that its digest is checked: a mirror that
// answers other bytes for it is not believed. The control is the mirror
// answering its bytes.
func TestALayerOfOtherBytesThanItsDigestIsRefused(t *testing.T) {
	handler := served.New(served.Logger(log.New(io.Discard, "", 0)))
	img := testregistry.Layered(t, []testregistry.Entry{{Name: "data/file"}})
	other := testregistry.Layered(t, []testregistry.Entry{{Name: "elsewhere/file"}})
	layers, err := img.Layers()
	if err != nil {
		t.Fatal(err)
	}
	digest, err := layers[0].Digest()
	if err != nil {
		t.Fatal(err)
	}
	others, err := other.Layers()
	if err != nil {
		t.Fatal(err)
	}
	var lying atomic.Bool
	mirror := testregistry.ServeWith(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if lying.Load() && strings.HasSuffix(r.URL.Path, "/blobs/"+digest.String()) && r.Method == http.MethodGet {
			stored, err := others[0].Compressed()
			if err != nil {
				t.Error(err)
				return
			}
			defer stored.Close()
			io.Copy(w, stored)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	at := testregistry.Push(t, mirror.Host()+"/library/postgres", img)
	lying.Store(true)
	if _, err := reader(t, map[string]string{"docker.io": mirror.URL}).Holding(context.Background(), "docker.io/library/postgres@"+at, []string{"/data"}); err == nil {
		t.Error("a layer of other bytes than its digest was believed")
	}
	lying.Store(false)
	if held, err := reader(t, map[string]string{"docker.io": mirror.URL}).Holding(context.Background(), "docker.io/library/postgres@"+at, []string{"/data"}); err != nil || content(held) != 0 {
		t.Errorf("the control, the layer's own bytes: %v %v", held, err)
	}
}

// What a later layer writes through a link of a lower one is where the
// link leads: var/run/x, var/run leading to ../run, is /run/x, and so
// seen at either. The control is the same write where var/run is a
// directory, which /run does not hold.
func TestAWriteThroughALinkOfALowerLayerIsWhereTheLinkLeads(t *testing.T) {
	mirror := testregistry.Serve(t)
	linked := testregistry.Push(t, mirror.Host()+"/library/linked", testregistry.Layered(t,
		[]testregistry.Entry{{Name: "run/", Directory: true}, {Name: "var/run", Link: "../run"}},
		[]testregistry.Entry{{Name: "var/run/x"}}))
	plain := testregistry.Push(t, mirror.Host()+"/library/plain", testregistry.Layered(t,
		[]testregistry.Entry{{Name: "run/", Directory: true}, {Name: "var/run/", Directory: true}},
		[]testregistry.Entry{{Name: "var/run/x"}}))
	r := reader(t, map[string]string{"docker.io": mirror.URL})
	if held, err := r.Holding(context.Background(), "docker.io/library/linked@"+linked, []string{"/run", "/var/run"}); err != nil || content(held) != 0 {
		t.Errorf("a write through a link: %d %v, want /run to hold it", content(held), err)
	}
	if held, err := r.Holding(context.Background(), "docker.io/library/plain@"+plain, []string{"/run"}); err != nil || content(held) != -1 {
		t.Errorf("the control, var/run a directory: %d %v, want /run empty", content(held), err)
	}
}

// What Holding found is kept for so many images, the one asked after
// longest ago forgotten first.
func TestWhatWasFoundIsKeptForTheImagesLastAskedAfter(t *testing.T) {
	r := reader(t, nil)
	for i := range remembered + 1 {
		r.remember(fmt.Sprint(i), map[string]Held{"/d": {Content: true}})
		if i == 1 {
			// The first is asked after again, and kept.
			if _, ok := r.known("0", []string{"/d"}); !ok {
				t.Fatal("what was just found is not known")
			}
		}
	}
	if _, ok := r.known("1", []string{"/d"}); ok {
		t.Error("the image asked after longest ago is still kept")
	}
	if _, ok := r.known("0", []string{"/d"}); !ok {
		t.Error("an image asked after again was forgotten")
	}
	if len(r.held) != remembered {
		t.Errorf("%d images are kept, want %d", len(r.held), remembered)
	}
}
