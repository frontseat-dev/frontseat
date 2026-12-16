package runner

import (
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/frontseat-dev/frontseat/common/runner/given"
	runnerv1 "github.com/frontseat-dev/frontseat/common/runner/runnerapi/frontseat/runner/v1alpha1"
	"github.com/frontseat-dev/frontseat/common/runner/testservice"
	sandboxv1 "github.com/frontseat-dev/frontseat/sandbox/api/frontseat/sandbox/v1alpha1"
	"github.com/frontseat-dev/frontseat/sandbox/registry"
	"github.com/frontseat-dev/frontseat/sandbox/testsupport/testregistry"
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

// pushed is an image of one layer of entries, put in a registry served
// in this process, as a service of docker.io names it.
func pushed(t *testing.T, mirror string, entries ...testregistry.Entry) string {
	t.Helper()
	return pushedAs(t, mirror, "postgres", entries...)
}

// pushedAs is an image of one layer of entries, put in a registry served
// in this process, as docker.io's library names it.
func pushedAs(t *testing.T, mirror, name string, entries ...testregistry.Entry) string {
	t.Helper()
	img := testregistry.Layered(t, entries)
	return "docker.io/library/" + name + "@" + testregistry.Push(t, mirror+"/library/"+name, img)
}

// mirror is a registry served in this process, given as docker.io's
// mirror to a reader, its host, and the test's image the runner is
// given, which the registry holds with an empty /tmp.
type mirror struct {
	images *registry.Reader
	host   string
	test   string
}

// mirrored is a mirror served in this process.
func mirrored(t *testing.T) *mirror {
	t.Helper()
	served := testregistry.Serve(t)
	images, err := registry.New(map[string]string{"docker.io": served.URL})
	if err != nil {
		t.Fatal(err)
	}
	m := &mirror{images: images, host: served.Host()}
	m.test = pushedAs(t, m.host, "test", testregistry.Entry{Name: "tmp/", Directory: true})
	return m
}

// postgresImage is an image as postgres's is where it writes: an empty
// data directory, and its socket's directory reached through a link.
func postgresImage(t *testing.T, mirror string) string {
	return pushed(t, mirror, testregistry.Entry{Name: "var/lib/postgresql/data/", Directory: true}, testregistry.Entry{Name: "run/postgresql/", Directory: true},
		testregistry.Entry{Name: "var/run", Link: "../run"}, testregistry.Entry{Name: "usr/bin/postgres"})
}

// handed are the paths a runner made the sandbox user's.
type handed struct {
	mu    sync.Mutex
	paths []string
}

func (h *handed) chown(root *os.Root, name string, user, group int) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if user != 10001 || group != 10001 {
		return os.ErrPermission
	}
	h.paths = append(h.paths, filepath.Join(root.Name(), name))
	return nil
}

// attemptOf is an attempt of a runner for an action whose root holds a
// service, in a worker's directory beneath a claim's root, over
// Kubernetes where claimed.
func attemptOf(t *testing.T, claimed bool, m *mirror, s *runnerv1.RunnerService) (string, *attempt, *handed) {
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
	r := &runner{worker: worker, host: worker, bb: filepath.Join(root, "bb"), image: busybox, own: own, claimed: claimed, chown: h.chown}
	if m != nil {
		r.image, r.images = m.test, m.images
	}
	if claimed {
		r.sandboxUser, r.sandboxGroup = 10001, 10001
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

// postgresWritingItsHome is a service of an image that writes
// /var/lib/postgresql, as the Postgres plugin's does, and its socket's
// directory.
func postgresWritingItsHome(image string) *runnerv1.RunnerService {
	return service(func(s *runnerv1.RunnerService) {
		s.Service.Image = image
		s.Service.Writable = []string{"/var/lib/postgresql", "/var/run/postgresql"}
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
	m := mirrored(t)
	image := postgresImage(t, m.host)
	root, a, h := attemptOf(t, true, m, postgres(image))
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
	m := mirrored(t)
	shipped := pushed(t, m.host, testregistry.Entry{Name: "var/lib/postgresql/data/", Directory: true}, testregistry.Entry{Name: "var/run/postgresql/", Directory: true},
		testregistry.Entry{Name: "var/run/postgresql/ship.conf"})
	_, a, _ := attemptOf(t, true, m, postgres(shipped))
	_, err := a.specs(context.Background())
	if status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), "entry 1") || strings.Contains(err.Error(), "/var/run") {
		t.Errorf("a service whose image ships what it writes: %v, want it refused, naming entry 1 alone", err)
	}
	_, control, _ := attemptOf(t, true, m, postgres(postgresImage(t, m.host)))
	if _, err := control.specs(context.Background()); err != nil {
		t.Errorf("the control, an image whose directories are empty: %v", err)
	}
}

// A directory a service writes whose image holds directories alone
// beneath it, as postgres's image holds its empty data directory beneath
// /var/lib/postgresql, is given over Kubernetes holding those
// directories, at any depth, each made the sandbox user's: the service
// finds the tree its image has. The control is the same tree with a file
// in its deepest directory, which is content, refused by the entry's
// place.
func TestAServiceWhoseImageHoldsDirectoriesAloneWhereItWritesIsGivenThemOverKubernetes(t *testing.T) {
	m := mirrored(t)
	tree := []testregistry.Entry{{Name: "var/lib/postgresql/data/", Directory: true}, {Name: "var/lib/postgresql/data/a/b/", Directory: true},
		{Name: "run/postgresql/", Directory: true}, {Name: "var/run", Link: "../run"}, {Name: "usr/bin/postgres"}}
	_, a, h := attemptOf(t, true, m, postgresWritingItsHome(pushed(t, m.host, tree...)))
	specs, err := a.specs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(specs[0].GetVolumes(), func(v *sandboxv1.Volume) bool { return v.GetPath() == "/var/lib/postgresql" })
	if i < 0 {
		t.Fatal("/var/lib/postgresql is no directory the service is given")
	}
	v := specs[0].GetVolumes()[i]
	given := filepath.Join(v.GetSource(), v.GetSubpath())
	for _, beneath := range []string{"data", "data/a", "data/a/b"} {
		at := filepath.Join(given, beneath)
		if info, err := os.Lstat(at); err != nil || !info.IsDir() {
			t.Errorf("%s of the image is not made where the service writes: %v", beneath, err)
		}
		if !slices.Contains(h.paths, at) {
			t.Errorf("%s is not made the sandbox user's: %v", beneath, h.paths)
		}
	}

	_, control, _ := attemptOf(t, true, m, postgresWritingItsHome(pushed(t, m.host, append(tree, testregistry.Entry{Name: "var/lib/postgresql/data/a/b/file"})...)))
	if _, err := control.specs(context.Background()); status.Code(err) != codes.FailedPrecondition || !strings.Contains(err.Error(), "entry 0") {
		t.Errorf("the control, a file in the deepest directory: %v, want it refused naming entry 0", err)
	}
}

// Over Kubernetes, the test's /tmp, an empty directory of the attempt's
// mounted over its image's, holds each directory its image holds beneath
// /tmp, the sandbox user's, as the buildbarn-runner image holds
// /tmp/mise, its TMPDIR, beneath which OpenShell makes its sandbox's
// first files; a file beside them is not made. The control is an image
// whose /tmp is empty, which makes nothing there.
func TestATestsTemporariesHoldTheDirectoriesItsImageHoldsThereOverKubernetes(t *testing.T) {
	m := mirrored(t)
	image := postgresImage(t, m.host)
	_, control, _ := attemptOf(t, true, m, postgres(image))
	if _, err := control.specs(context.Background()); err != nil {
		t.Fatal(err)
	}
	if made, err := os.ReadDir(filepath.Join(control.mine, "temporaries")); err != nil || len(made) != 0 {
		t.Errorf("the control, an image whose /tmp is empty: %v made there, %v", made, err)
	}
	_, a, h := attemptOf(t, true, m, postgres(image))
	a.r.image = pushedAs(t, m.host, "test", testregistry.Entry{Name: "tmp/mise/cache/", Directory: true}, testregistry.Entry{Name: "tmp/file"})
	if _, err := a.specs(context.Background()); err != nil {
		t.Fatal(err)
	}
	for _, beneath := range []string{"mise", "mise/cache"} {
		at := filepath.Join(a.mine, "temporaries", beneath)
		if info, err := os.Lstat(at); err != nil || !info.IsDir() {
			t.Errorf("/tmp/%s of the test's image is not made in its /tmp: %v", beneath, err)
		}
		if !slices.Contains(h.paths, at) {
			t.Errorf("/tmp/%s is not made the sandbox user's: %v", beneath, h.paths)
		}
	}
	if _, err := os.Lstat(filepath.Join(a.mine, "temporaries", "file")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a file of the image's /tmp is made: %v", err)
	}
}

// declaring is an image of one layer of entries whose configuration
// declares volumes, put in a registry served in this process, as a
// service of docker.io names it.
func declaring(t *testing.T, mirror string, volumes []string, entries ...testregistry.Entry) string {
	t.Helper()
	img := testregistry.Declaring(t, testregistry.Layered(t, entries), volumes...)
	return "docker.io/library/postgres@" + testregistry.Push(t, mirror+"/library/postgres", img)
}

// A volume a service's image declares beneath a directory it writes, as
// postgres's declares /var/lib/postgresql/data beneath
// /var/lib/postgresql, is given over Kubernetes a mount of its own, of
// the claim's directory for it, the sandbox user's, after the
// directory's: the runtime makes no directory of its own there, of the
// image's owner, over what the service writes. The control is a volume
// it declares outside every directory the service writes, and one at a
// directory it writes, which are given no mount of their own.
func TestAVolumeAnImageDeclaresBeneathWhatAServiceWritesIsTheClaimsOverKubernetes(t *testing.T) {
	m := mirrored(t)
	image := declaring(t, m.host, []string{"/var/lib/postgresql/data", "/var/run/postgresql", "/srv/backup"},
		testregistry.Entry{Name: "var/lib/postgresql/data/", Directory: true}, testregistry.Entry{Name: "usr/bin/postgres"})
	_, a, h := attemptOf(t, true, m, postgresWritingItsHome(image))
	specs, err := a.specs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	volumes := specs[0].GetVolumes()
	at := func(p string) int {
		return slices.IndexFunc(volumes, func(v *sandboxv1.Volume) bool { return v.GetPath() == p })
	}
	parent, data := at("/var/lib/postgresql"), at("/var/lib/postgresql/data")
	if parent < 0 || data < 0 {
		t.Fatalf("/var/lib/postgresql and its volume are not each given: %v", volumes)
	}
	if data < parent {
		t.Errorf("the volume beneath /var/lib/postgresql is mounted before it")
	}
	if got, want := volumes[data].GetSubpath(), path.Join(volumes[parent].GetSubpath(), "data"); got != want {
		t.Errorf("the volume is given from %s, want the claim's directory for it, %s", got, want)
	}
	given := filepath.Join(volumes[data].GetSource(), volumes[data].GetSubpath())
	if info, err := os.Lstat(given); err != nil || !info.IsDir() {
		t.Errorf("the claim's directory for the volume is not made: %v", err)
	}
	if !slices.Contains(h.paths, given) {
		t.Errorf("the claim's directory for the volume is not made the sandbox user's: %v", h.paths)
	}
	for _, control := range []string{"/srv/backup", "/var/run/postgresql"} {
		if n := len(slices.DeleteFunc(slices.Clone(volumes), func(v *sandboxv1.Volume) bool { return v.GetPath() != control })); n > 1 || (control == "/srv/backup" && n != 0) {
			t.Errorf("the control, a volume declared at %s, is given %d mounts", control, n)
		}
	}
}

// A volume an image declares that is no absolute path, or climbs out of
// one, is refused by name over Kubernetes, and nothing of it is
// repeated: what an image says is from outside. The control is the same
// volume written clean.
func TestAVolumeAnImageDeclaresThatIsNoCleanPathIsRefusedOverKubernetes(t *testing.T) {
	m := mirrored(t)
	for _, volume := range []string{"var/lib/postgresql/data", "/var/lib/postgresql/x/../data"} {
		_, a, _ := attemptOf(t, true, m, postgresWritingItsHome(declaring(t, m.host, []string{volume})))
		if _, err := a.specs(context.Background()); status.Code(err) != codes.FailedPrecondition || strings.Contains(err.Error(), "postgresql") {
			t.Errorf("an image declaring a volume at %q: %v, want it refused by name, saying nothing of it", volume, err)
		}
	}
	_, control, _ := attemptOf(t, true, m, postgresWritingItsHome(declaring(t, m.host, []string{"/var/lib/postgresql/data/"})))
	if _, err := control.specs(context.Background()); err != nil {
		t.Errorf("the control, a volume at a clean path: %v", err)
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

// changed is when a path's status last changed, a link's own: a chown
// changes it, whatever it sets.
func changed(t *testing.T, at string) unix.Timespec {
	t.Helper()
	var st unix.Stat_t
	if err := unix.Lstat(at, &st); err != nil {
		t.Fatal(err)
	}
	return st.Ctim
}

// The action's directories are handed over through the build
// directory's root, as the root has them: each directory of the action's
// is chowned (its status changes, chowned to this test's own user), and
// neither a file, nor a link to a directory, nor what is reached through
// one, inside the build directory or outside the action's. A failure to
// hand one over is the runner's, Internal. The control is a plain
// directory of the action's, which is chowned.
func TestTheActionsDirectoriesAreHandedOverThroughNoLink(t *testing.T) {
	build := t.TempDir()
	for _, dir := range []string{"a1/root/pkg", "outside/sub"} {
		if err := os.MkdirAll(filepath.Join(build, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(build, "a1", "root", "file"), nil, 0o444); err != nil {
		t.Fatal(err)
	}
	for link, to := range map[string]string{"a1/out": "../outside", "a1/root/via": "pkg", "a1/root/far": "../../outside/sub"} {
		if err := os.Symlink(to, filepath.Join(build, link)); err != nil {
			t.Fatal(err)
		}
	}
	all := []string{"a1", "a1/root", "a1/root/pkg", "a1/root/file", "a1/out", "a1/root/via", "a1/root/far", "outside", "outside/sub"}
	before := map[string]unix.Timespec{}
	for _, at := range all {
		before[at] = changed(t, filepath.Join(build, at))
	}
	time.Sleep(20 * time.Millisecond)
	root, err := os.OpenRoot(build)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	a := &attempt{r: &runner{claimed: true, sandboxUser: os.Getuid(), sandboxGroup: os.Getgid()}, paths: paths{directory: "a1", root: "a1/root"}}
	if err := a.handOver(root); err != nil {
		t.Fatal(err)
	}
	for _, at := range all {
		handed := before[at] != changed(t, filepath.Join(build, at))
		want := at == "a1" || at == "a1/root" || at == "a1/root/pkg"
		if handed != want {
			t.Errorf("%s handed over: %v, want %v", at, handed, want)
		}
	}
	a.r.sandboxUser = os.Getuid() + 1
	if os.Getuid() != 0 {
		if err := a.handOver(root); status.Code(err) != codes.Internal {
			t.Errorf("handing over to another user, unprivileged: %v, want Internal", err)
		}
	}
}

// What the runner could not read of a service's image is refused as what
// asking again would not mend where the reader refused it (an image of a
// registry no mirror is given for), FAILED_PRECONDITION, and as what may
// be mended otherwise (a mirror not reached), UNAVAILABLE.
func TestWhatCannotBeReadOfAServicesImageIsRefusedAsWhatItIs(t *testing.T) {
	m := mirrored(t)
	image := postgresImage(t, m.host)
	unmirrored := "quay.io/" + strings.TrimPrefix(image, "docker.io/")
	_, a, _ := attemptOf(t, true, m, postgres(unmirrored))
	if _, err := a.specs(context.Background()); status.Code(err) != codes.FailedPrecondition {
		t.Errorf("an image of a registry no mirror is given for: %v, want FAILED_PRECONDITION", err)
	}
	gone := testregistry.Serve(t)
	gone.Close()
	unreached, err := registry.New(map[string]string{"docker.io": gone.URL})
	if err != nil {
		t.Fatal(err)
	}
	_, b, _ := attemptOf(t, true, &mirror{images: unreached, test: m.test}, postgres(image))
	if _, err := b.specs(context.Background()); status.Code(err) != codes.Unavailable {
		t.Errorf("a mirror not reached: %v, want UNAVAILABLE", err)
	}
}
