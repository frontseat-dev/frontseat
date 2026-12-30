package stage

import (
	runnerv1 "github.com/frontseat-dev/frontseat/common/runner/runnerapi/frontseat/runner/v1alpha1"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/common/confine"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

func TestAServiceProgramCanRunAtItsRepositoryRoot(t *testing.T) {
	encoded, err := confine.Encode(confine.Action{Home: ".frontseat/home", Temporary: ".frontseat/tmp"})
	if err != nil {
		t.Fatal(err)
	}
	d := &runnerv1.RunnerSandbox{Services: []*runnerv1.RunnerService{{Name: "service-0", Service: &typev1.Service{}}}}
	program := execution.Action{Root: t.TempDir(), Platform: map[string]string{"container-image": "docker://docker.io/library/busybox@sha256:" + strings.Repeat("a", 64)}, Arguments: []string{"probe"}, Told: encoded}
	_, err = Runtimes(execution.Action{Written: map[string]execution.Written{}}, d, map[string]execution.Action{"service-0": program})
	if err != nil {
		t.Fatal(err)
	}
	if d.Services[0].Program.Directory != "." {
		t.Fatalf("repository root was not a valid runtime directory: %q", d.Services[0].Program.Directory)
	}
}

func TestNativeApplicationHasItsOwnRootWithoutAnImage(t *testing.T) {
	setup, err := confine.Encode(confine.Action{Home: "home", Temporary: "tmp"})
	if err != nil {
		t.Fatal(err)
	}
	d := &runnerv1.RunnerSandbox{Application: &runnerv1.RunnerService{Name: "application", Service: &typev1.Service{}}}
	programs := map[string]execution.Action{"application": {Arguments: []string{"bin/app"}, Told: setup}}
	result, err := Runtimes(execution.Action{}, d, programs)
	if result.Platform[execution.RunnerProperty] != "native-v1" {
		t.Fatal("an old worker can silently ignore test.application")
	}
	if err != nil || d.Application.Program == nil || d.Application.Program.Image != "" || result.Prepared[RuntimeDirectory+"/application"].Told == nil {
		t.Fatalf("application: %v %v", d, err)
	}
}

func TestDarwinServiceUsesNativeQueue(t *testing.T) {
	for _, os := range []string{"linux", "darwin"} {
		a := execution.Action{Platform: map[string]string{"OSFamily": os, execution.RunnerProperty: execution.RunnerSandboxes}}
		r, err := Runtimes(a, &runnerv1.RunnerSandbox{Services: []*runnerv1.RunnerService{{Name: "backend"}}}, nil)
		if err != nil || (r.Platform[execution.RunnerProperty] == execution.RunnerNative) != (os == "darwin") {
			t.Errorf("%s: %v %v", os, r.Platform, err)
		}
	}
}

func TestSetupRequiresCapableWorker(t *testing.T) {
	d := &runnerv1.RunnerSandbox{Services: []*runnerv1.RunnerService{{Name: "db", Setup: &runnerv1.RunnerSetup{Command: []string{"seed"}}}}}
	for _, os := range []string{"darwin", "linux"} {
		result, err := Runtimes(execution.Action{Platform: map[string]string{"OSFamily": os}}, d, nil)
		if err != nil || result.Platform[execution.RunnerProperty] != "native-v2" {
			t.Fatalf("%s: %v %v", os, result.Platform, err)
		}
	}
}
