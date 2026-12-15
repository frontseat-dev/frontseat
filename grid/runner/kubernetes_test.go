package runner

import (
	"context"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	runnerv1 "github.com/frontseat-dev/frontseat/common/runner/runnerapi/frontseat/runner/v1alpha1"
	"github.com/frontseat-dev/frontseat/common/runner/testservice"
	sandboxv1 "github.com/frontseat-dev/frontseat/sandbox/api/frontseat/sandbox/v1alpha1"
)

// overKubernetes is what a runner over Kubernetes is told, its claim's
// root at /claim.
func overKubernetes() Config {
	return Config{Compute: "kubernetes", Claim: "frontseat-runner", Node: "frontseat", ClaimRoot: "/claim", Worker: "/claim/worker", BB: "/claim/bb"}
}

// A runner over Kubernetes is told a node-local claim, whole, beneath
// whose root are the worker's directory (the runner's own, each
// attempt's, the action's) and the confiners', so that every directory
// it gives a sandbox is of the claim; and it is asked no runtime, an
// image being read from its registry. Each other layout is refused when
// it starts, by the flag that says it. The control is the runner over
// the gateway's container runtime, which is told none of it and is told
// its runtime.
func TestARunnerOverKubernetesIsToldAClaimBeneathWhichIsEveryDirectoryItGives(t *testing.T) {
	control := overKubernetes()
	if err := control.told(); err != nil {
		t.Fatalf("a runner over Kubernetes told a claim: %v", err)
	}
	if control.Host != control.Worker {
		t.Errorf("the worker's directory as the runtime sees it is %q, want the runner's own %q", control.Host, control.Worker)
	}
	withMirror := overKubernetes()
	withMirror.Mirrors = map[string]string{"docker.io": "https://mirror.example/dockerhub"}
	if err := withMirror.told(); err != nil {
		t.Errorf("a runner over Kubernetes told a mirror: %v", err)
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

	podman := Config{Runtime: "podman", Worker: "/var/lib/frontseat/worker", Host: "/srv/worker", BB: "/var/lib/frontseat/bb"}
	if err := podman.told(); err != nil {
		t.Fatalf("the control, a runner over podman: %v", err)
	}
	if podman.Host != "/srv/worker" {
		t.Errorf("a runner over podman sees the worker as its runtime does at %q, want what it was told", podman.Host)
	}
	for name, change := range map[string]func(*Config){
		"no runtime": func(c *Config) { c.Runtime = "" },
		"a claim":    func(c *Config) { c.Claim = "frontseat-runner" },
		"a node":     func(c *Config) { c.Node = "frontseat" },
		"a root":     func(c *Config) { c.ClaimRoot = "/var/lib/frontseat" },
		"a mirror":   func(c *Config) { c.Mirrors = map[string]string{"docker.io": "https://mirror.example"} },
	} {
		told := podman
		change(&told)
		if err := told.told(); err == nil {
			t.Errorf("a runner over podman told %s was taken", name)
		}
	}
}

// specsOf are the specs a runner makes for an action whose root holds a
// service, in a worker's directory beneath a claim's root.
func specsOf(t *testing.T, claimed bool, s *runnerv1.RunnerService) (root string, specs []*sandboxv1.SandboxSpec) {
	t.Helper()
	root = t.TempDir()
	worker := filepath.Join(root, "worker")
	action := "a1/root"
	if err := os.MkdirAll(filepath.Join(worker, "build", action, testservice.RuntimeDirectory), 0o755); err != nil {
		t.Fatal(err)
	}
	own := filepath.Join(worker, "runner")
	r := &runner{worker: worker, host: worker, bb: filepath.Join(root, "bb"), image: busybox, own: own, claimed: claimed}
	a := &attempt{r: r, id: "0123", mine: filepath.Join(own, "0123"), hostPath: path.Join("runner", "0123"), paths: paths{directory: "a1", root: action},
		description: &runnerv1.RunnerSandbox{Services: []*runnerv1.RunnerService{s}, Routes: []*runnerv1.RunnerRoute{{Service: s.Name, Port: "sql", LocalPort: 5432}}}}
	if err := os.MkdirAll(a.mine, 0o711); err != nil {
		t.Fatal(err)
	}
	specs, err := a.specs()
	if err != nil {
		t.Fatal(err)
	}
	return root, specs
}

// postgres is a service that says it runs as its image's postgres user
// and writes its data and its socket's directory.
func postgres() *runnerv1.RunnerService {
	return service(func(s *runnerv1.RunnerService) {
		s.Service.User = "70"
		s.Service.Writable = []string{"/var/lib/postgresql/data", "/var/run/postgresql"}
	})
}

// Over Kubernetes, a sandbox's workload runs as the sandbox's own user
// with every capability dropped, and that OpenShell makes it another is
// not proven: a service is asked for as no user, and writes what it
// names in directories of the claim, which any user writes. Every
// directory a sandbox is given is of the claim: beneath its root, as the
// driver maps it. The control is the runner over podman, which asks for
// the service's own user and lets it write its image's directories.
func TestAServiceOverKubernetesRunsAsTheSandboxsUserAndWritesDirectoriesOfTheClaim(t *testing.T) {
	root, specs := specsOf(t, true, postgres())
	db := specs[0]
	if db.GetUserId() != 0 || len(db.GetWritable()) != 0 {
		t.Errorf("a service over Kubernetes is asked for as user %d writing its image's %v, want no user and none of its image's", db.GetUserId(), db.GetWritable())
	}
	for _, at := range postgres().Service.Writable {
		i := slices.IndexFunc(db.GetVolumes(), func(v *sandboxv1.Volume) bool { return v.GetPath() == at })
		if i < 0 {
			t.Errorf("%s is no directory of the claim the service is given", at)
			continue
		}
		v := db.GetVolumes()[i]
		if v.GetReadOnly() || v.GetKind() != sandboxv1.Volume_KIND_HOST {
			t.Errorf("%s is given as %v", at, v)
		}
		info, err := os.Stat(filepath.Join(v.GetSource(), v.GetSubpath()))
		if err != nil || info.Mode().Perm() != 0o777 {
			t.Errorf("%s is a directory of the claim that is %v (%v), want one any user writes", at, info.Mode(), err)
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

	_, control := specsOf(t, false, postgres())
	if control[0].GetUserId() != 70 || !slices.Equal(control[0].GetWritable(), postgres().Service.Writable) {
		t.Errorf("the control, over podman: user %d writing %v", control[0].GetUserId(), control[0].GetWritable())
	}
	for _, v := range control[0].GetVolumes() {
		if strings.HasPrefix(v.GetSubpath(), "runner/0123/writable") {
			t.Errorf("the control, over podman, is given %s of its own", v.GetPath())
		}
	}
}
