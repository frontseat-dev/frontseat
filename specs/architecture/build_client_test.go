package architecture

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func productionImports(t *testing.T, target string) []string {
	t.Helper()
	cmd := exec.Command("go", "list", "-deps", target)
	cmd.Dir = repositoryRoot(t)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("list %s dependencies: %v\n%s", target, err, out)
	}
	return strings.Fields(string(out))
}

func TestBuildClientIsIndependentOfManagedWorkspaces(t *testing.T) {
	var builds bool
	for _, path := range productionImports(t, "./sdk/go/buildclient") {
		local := strings.TrimPrefix(path, module+"/")
		if beneath(local, "sdk/go/api/frontseat/build") {
			builds = true
		}
		if local == "sdk/go" {
			t.Error("build client imports the control plane SDK")
		}
		for _, forbidden := range []string{"sdk/go/api/frontseat/workspace", "sdk/go/api/frontseat/credential", "workspace", "sandbox", "stack", "core/ports"} {
			if beneath(local, forbidden) {
				t.Errorf("build client imports %s", path)
				break
			}
		}
	}
	if !builds {
		t.Error("build client must use the build API")
	}
}

func TestWorkerIsIndependentOfEmbeddedExecutionAndStorage(t *testing.T) {
	root := repositoryRoot(t)
	compose, err := os.ReadFile(filepath.Join(root, "grid/buildbarn/compose.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(compose), "ghcr.io/buildbarn/bb-runner-installer:") || !strings.Contains(string(compose), "/bb/bb_runner") {
		t.Fatal("the grid must install and run the upstream Buildbarn runner")
	}
	dockerfile, err := os.ReadFile(filepath.Join(root, "grid/buildbarn/Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(dockerfile), "go build") || strings.Contains(string(dockerfile), "build/grid") {
		t.Fatal("the toolchain image must be independent of Frontseat code")
	}
}

func TestEmbeddedExecutionUsesBuildbarnRunner(t *testing.T) {
	for _, path := range productionImports(t, "./build/grid/embedded") {
		if path == "github.com/buildbarn/bb-remote-execution/pkg/runner" {
			return
		}
	}
	t.Fatal("embedded execution must use the upstream Buildbarn runner")
}

func TestBuildPackageBoundaries(t *testing.T) {
	for _, tc := range []struct{ target, required, forbidden string }{
		{"build/daemon/service", "build/daemon/directory", "build/grid/worker"},
		{"build/daemon/directory", "common/record", "cli"},
		{"build/engine/evaluate", "build/engine/plan", "build/execution"},
		{"build/execution/cache", "build/execution", "build/execution/reapi"},
		{"build/execution/reapi", "build/execution", "build/execution/cache"},
	} {
		t.Run(tc.target, func(t *testing.T) {
			var found bool
			for _, dep := range productionImports(t, "./"+tc.target) {
				if dep == module+"/"+tc.required {
					found = true
				}
				if beneath(dep, module+"/"+tc.forbidden) {
					t.Errorf("%s imports %s", tc.target, dep)
				}
			}
			if !found {
				t.Errorf("%s must use %s", tc.target, tc.required)
			}
		})
	}
}
