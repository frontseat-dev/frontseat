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
	if err != nil || d.Application.Program == nil || d.Application.Program.Image != "" || result.Prepared[RuntimeDirectory+"/application"].Told == nil {
		t.Fatalf("application: %v %v", d, err)
	}
}
