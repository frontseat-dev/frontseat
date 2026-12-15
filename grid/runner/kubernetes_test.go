package runner

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"log"
	"net/http/httptest"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/go-containerregistry/pkg/name"
	served "github.com/google/go-containerregistry/pkg/registry"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/frontseat-dev/frontseat/common/runner/given"
	runnerv1 "github.com/frontseat-dev/frontseat/common/runner/runnerapi/frontseat/runner/v1alpha1"
	"github.com/frontseat-dev/frontseat/common/runner/testservice"
	sandboxv1 "github.com/frontseat-dev/frontseat/sandbox/api/frontseat/sandbox/v1alpha1"
	"github.com/frontseat-dev/frontseat/sandbox/registry"
)

// overKubernetes is what a runner over Kubernetes is told, its claim's
// root at /claim.
func overKubernetes() Config {
	return Config{Compute: "kubernetes", Claim: "frontseat-runner", Node: "frontseat", ClaimRoot: "/claim", Worker: "/claim/worker", BB: "/claim/bb",
		SandboxUser: 10001, Mirrors: map[string]string{"docker.io": "https://mirror.example/dockerhub"}}
}

// A runner over Kubernetes is told a node-local claim, whole, beneath
// whose root are the worker's directory (the runner's own, each
// attempt's, the action's) and the confiners', so that every directory
// it gives a sandbox is of the claim; the user its sandboxes run as; and
// the mirrors it reads images from, asking no runtime. Each other layout
// is refused when it starts, by the flag that says it. The control is
// the runner over the gateway's container runtime, which is told none of
// it and is told its runtime.
func TestARunnerOverKubernetesIsToldAClaimBeneathWhichIsEveryDirectoryItGives(t *testing.T) {
	control := overKubernetes()
	if err := control.told(); err != nil {
		t.Fatalf("a runner over Kubernetes told a claim: %v", err)
	}
	if control.Host != control.Worker {
		t.Errorf("the worker's directory as the runtime sees it is %q, want the runner's own %q", control.Host, control.Worker)
	}
	for name, c := range map[string]struct {
		change func(*Config)
		says   string
	}{
		"a worker outside the claim":           {func(c *Config) { c.Worker = "/var/lib/frontseat/worker" }, "--worker"},
		"a worker beside the claim":            {func(c *Config) { c.Worker = "/claim-other/worker" }, "--worker"},
		"a worker that is the claim":           {func(c *Config) { c.Worker = "/claim" }, "--worker"},
		"a worker that climbs out":             {func(c *Config) { c.Worker = "/claim/../worker" }, "--worker"},
		"confiners outside the claim":          {func(c *Config) { c.BB = "/bb" }, "--bb"},
		"no claim":                             {func(c *Config) { c.Claim = "" }, "--claim"},
		"no node":                              {func(c *Config) { c.Node = "" }, "--node"},
		"no root":                              {func(c *Config) { c.ClaimRoot = "" }, "--claim-root"},
		"a relative root":                      {func(c *Config) { c.ClaimRoot = "claim" }, "--claim-root"},
		"the worker seen elsewhere by runtime": {func(c *Config) { c.Host = "/var/lib/frontseat/worker" }, "--worker-host"},
		"a runtime":                            {func(c *Config) { c.Runtime = "podman" }, "--runtime"},
		"another compute driver":               {func(c *Config) { c.Compute = "docker" }, "--compute"},
		"no mirror":                            {func(c *Config) { c.Mirrors = nil }, "--registry-mirror"},
		"a proxy beside the mirrors":           {func(c *Config) { c.Registries = map[string]string{"docker.io": "localhost:8081/dockerhub"} }, "--registry"},
		"no sandbox user":                      {func(c *Config) { c.SandboxUser = 0 }, "--sandbox-user"},
		"an advertised image of no scheme":     {func(c *Config) { c.Advertised = "frontseat.dev/workers/v1" }, "--advertised-image"},
	} {
		told := overKubernetes()
		c.change(&told)
		if err := told.told(); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("%s: %v, want it refused by %s", name, err, c.says)
		}
	}
	// Refused as the runner starts, before anything is made.
	outside := overKubernetes()
	outside.Worker = "/var/lib/frontseat/worker"
	if err := Serve(context.Background(), outside); err == nil || !strings.Contains(err.Error(), "--worker") {
		t.Errorf("a runner told a worker outside its claim started: %v", err)
	}

	podman := Config{Runtime: "podman", Worker: "/var/lib/frontseat/worker", Host: "/srv/worker", BB: "/var/lib/frontseat/bb", Registries: map[string]string{"docker.io": "localhost:8081/dockerhub"}}
	if err := podman.told(); err != nil {
		t.Fatalf("the control, a runner over podman: %v", err)
	}
	if podman.Host != "/srv/worker" {
		t.Errorf("a runner over podman sees the worker as its runtime does at %q, want what it was told", podman.Host)
	}
	for name, change := range map[string]func(*Config){
		"no runtime":     func(c *Config) { c.Runtime = "" },
		"a claim":        func(c *Config) { c.Claim = "frontseat-runner" },
		"a node":         func(c *Config) { c.Node = "frontseat" },
		"a root":         func(c *Config) { c.ClaimRoot = "/var/lib/frontseat" },
		"a mirror":       func(c *Config) { c.Mirrors = map[string]string{"docker.io": "https://mirror.example"} },
		"a sandbox user": func(c *Config) { c.SandboxUser = 10001 },
	} {
		told := podman
		change(&told)
		if err := told.told(); err == nil {
			t.Errorf("a runner over podman told %s was taken", name)
		}
	}
}

// node is a file, a directory or a link of a layer.
type node struct {
	name, link string
	dir        bool
}

// pushed is an image of one layer of nodes, put in a registry served in
// this process, as a service of docker.io names it.
func pushed(t *testing.T, mirror string, nodes ...node) string {
	t.Helper()
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	for _, n := range nodes {
		h := &tar.Header{Name: n.name, Mode: 0o644, Typeflag: tar.TypeReg}
		switch {
		case n.dir:
			h.Typeflag, h.Mode = tar.TypeDir, 0o755
		case n.link != "":
			h.Typeflag, h.Linkname = tar.TypeSymlink, n.link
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
	img, err := mutate.AppendLayers(empty.Image, l)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := img.Digest()
	if err != nil {
		t.Fatal(err)
	}
	ref, err := name.ParseReference(mirror + "/library/postgres@" + digest.String())
	if err != nil {
		t.Fatal(err)
	}
	if err := remote.Write(ref, img); err != nil {
		t.Fatal(err)
	}
	return "docker.io/library/postgres@" + digest.String()
}

// mirrored is a registry served in this process, given as docker.io's
// mirror to a reader, and its host.
func mirrored(t *testing.T) (*registry.Reader, string) {
	t.Helper()
	server := httptest.NewServer(served.New(served.Logger(log.New(io.Discard, "", 0))))
	t.Cleanup(server.Close)
	images, err := registry.New(map[string]string{"docker.io": server.URL})
	if err != nil {
		t.Fatal(err)
	}
	return images, strings.TrimPrefix(server.URL, "http://")
}

// postgresImage is an image as postgres's is where it writes: an empty
// data directory, and its socket's directory reached through a link.
func postgresImage(t *testing.T, mirror string) string {
	return pushed(t, mirror, node{name: "var/lib/postgresql/data/", dir: true}, node{name: "run/postgresql/", dir: true}, node{name: "var/run", link: "../run"}, node{name: "usr/bin/postgres"})
}

// handed are the paths a runner made the sandbox user's.
type handed struct {
	mu    sync.Mutex
	paths []string
}

func (h *handed) chown(at string, user int) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if user != 10001 {
		return os.ErrPermission
	}
	h.paths = append(h.paths, at)
	return nil
}

// attemptOf is an attempt of a runner for an action whose root holds a
// service, in a worker's directory beneath a claim's root, over
// Kubernetes where claimed.
func attemptOf(t *testing.T, claimed bool, images *registry.Reader, s *runnerv1.RunnerService) (string, *attempt, *handed) {
	t.Helper()
	root := t.TempDir()
	worker := filepath.Join(root, "worker")
	action := "a1/root"
	for _, dir := range []string{path.Join(action, testservice.RuntimeDirectory), path.Join(action, "pkg")} {
		if err := os.MkdirAll(filepath.Join(worker, "build", dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(worker, "build", action, "pkg", "input.go"), nil, 0o444); err != nil {
		t.Fatal(err)
	}
	own := filepath.Join(worker, "runner")
	h := &handed{}
	r := &runner{worker: worker, host: worker, bb: filepath.Join(root, "bb"), image: busybox, own: own, claimed: claimed, images: images, chown: h.chown}
	if claimed {
		r.sandboxUser = 10001
	}
	a := &attempt{r: r, id: "0123", mine: filepath.Join(own, "0123"), hostPath: path.Join("runner", "0123"), paths: paths{directory: "a1", root: action},
		description: &runnerv1.RunnerSandbox{Services: []*runnerv1.RunnerService{s}, Routes: []*runnerv1.RunnerRoute{{Service: s.Name, Port: "sql", LocalPort: 5432}}}}
	if err := os.MkdirAll(a.mine, 0o711); err != nil {
		t.Fatal(err)
	}
	return root, a, h
}

// postgres is a service of an image that says it runs as its image's
// postgres user and writes its data and its socket's directory.
func postgres(image string) *runnerv1.RunnerService {
	return service(func(s *runnerv1.RunnerService) {
		s.Service.Image = image
		s.Service.User = "70"
		s.Service.Writable = []string{"/var/lib/postgresql/data", "/var/run/postgresql"}
	})
}

// Over Kubernetes, a sandbox's workload runs as the sandbox's own user
// with every capability dropped, and that OpenShell makes it another is
// not proven: a service is asked for as no user, and writes what it
// names in directories of the claim that are the sandbox user's, as is
// every directory the runner makes for a sandbox and each directory of
// the action's, though none of its files. Every directory a sandbox is
// given is of the claim. The control is the runner over podman, which
// asks for the service's own user, lets it write its image's
// directories, and hands nothing over.
func TestAServiceOverKubernetesRunsAsTheSandboxsUserAndWritesDirectoriesOfTheClaimItOwns(t *testing.T) {
	images, mirror := mirrored(t)
	image := postgresImage(t, mirror)
	root, a, h := attemptOf(t, true, images, postgres(image))
	specs, err := a.specs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	db := specs[0]
	if db.GetUserId() != 0 || len(db.GetWritable()) != 0 {
		t.Errorf("a service over Kubernetes is asked for as user %d writing its image's %v, want no user and none of its image's", db.GetUserId(), db.GetWritable())
	}
	for _, at := range postgres(image).Service.Writable {
		i := slices.IndexFunc(db.GetVolumes(), func(v *sandboxv1.Volume) bool { return v.GetPath() == at })
		if i < 0 {
			t.Errorf("%s is no directory of the claim the service is given", at)
			continue
		}
		v := db.GetVolumes()[i]
		dir := filepath.Join(v.GetSource(), v.GetSubpath())
		if v.GetReadOnly() || !slices.Contains(h.paths, dir) {
			t.Errorf("%s is given as %v, the sandbox user's: %v", at, v, slices.Contains(h.paths, dir))
		}
	}
	action := filepath.Join(a.r.worker, "build", "a1")
	for _, dir := range []string{action, filepath.Join(action, "root", "pkg"), filepath.Join(a.mine, "test"), filepath.Join(a.mine, "routes", "db", "5432")} {
		if !slices.Contains(h.paths, dir) {
			t.Errorf("%s is not made the sandbox user's: %v", dir, h.paths)
		}
	}
	for _, p := range h.paths {
		if strings.HasSuffix(p, "input.go") {
			t.Errorf("a file of the action's, %s, was made the sandbox user's", p)
		}
	}
	for _, spec := range specs {
		for _, v := range spec.GetVolumes() {
			within, err := filepath.Rel(root, filepath.Join(v.GetSource(), v.GetSubpath()))
			if err != nil || !filepath.IsLocal(within) {
				t.Errorf("%s of a sandbox is given from %s, outside the claim's root", v.GetPath(), v.GetSource())
			}
		}
	}

	_, control, handedOver := attemptOf(t, false, nil, postgres(image))
	specs, err = control.specs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if specs[0].GetUserId() != 70 || !slices.Equal(specs[0].GetWritable(), postgres(image).Service.Writable) {
		t.Errorf("the control, over podman: user %d writing %v", specs[0].GetUserId(), specs[0].GetWritable())
	}
	if len(handedOver.paths) != 0 {
		t.Errorf("the control, over podman, handed %v over", handedOver.paths)
	}
}

// A directory a service writes that its image ships something in is
// refused by name over Kubernetes, where what it writes starts empty: it
// would find what it ships over a runtime and not here. The entry is
// named by its place, and not by what was written. The control is an
// image whose directories are empty.
func TestAServiceWhoseImageShipsWhatItWritesIsRefusedOverKubernetes(t *testing.T) {
	images, mirror := mirrored(t)
	shipped := pushed(t, mirror, node{name: "var/lib/postgresql/data/", dir: true}, node{name: "var/run/postgresql/", dir: true}, node{name: "var/run/postgresql/ship.conf"})
	_, a, _ := attemptOf(t, true, images, postgres(shipped))
	_, err := a.specs(context.Background())
	if status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), "entry 1") || strings.Contains(err.Error(), "/var/run") {
		t.Errorf("a service whose image ships what it writes: %v, want it refused, naming entry 1 alone", err)
	}
	_, control, _ := attemptOf(t, true, images, postgres(postgresImage(t, mirror)))
	if _, err := control.specs(context.Background()); err != nil {
		t.Errorf("the control, an image whose directories are empty: %v", err)
	}
}

// A program is prepared under the container-image its workers advertise,
// where that is a name and no image (docker://frontseat.dev/workers/v1),
// and runs in the runner's image all the same (specs). The control is
// the runner told no such name, which takes a program prepared under its
// image's own name, as before, and refuses one prepared under the
// advertised.
func TestAProgramPreparedUnderTheAdvertisedNameIsTaken(t *testing.T) {
	const advertised = "docker://frontseat.dev/workers/v1"
	under := func(prepared string) *runnerv1.RunnerSandbox {
		d := apiDescription(t)
		d.Services[0].Program.Image = strings.TrimPrefix(prepared, "docker://")
		d.Services[0].Program.Platform["container-image"] = prepared
		return d
	}
	r := &runner{image: busybox, given: given.Value(), advertised: advertised}
	if err := r.checkDescription(under(advertised)); err != nil {
		t.Errorf("a program prepared under the advertised name: %v", err)
	}
	if err := r.checkDescription(under("docker://" + busybox)); err == nil {
		t.Error("a program prepared under another name than the advertised was taken")
	}
	plain := &runner{image: busybox, given: given.Value()}
	if err := plain.checkDescription(under("docker://" + busybox)); err != nil {
		t.Errorf("the control, a program prepared under the runner's image: %v", err)
	}
	if err := plain.checkDescription(under(advertised)); err == nil {
		t.Error("the control, told no advertised name, took a program prepared under one")
	}
}
