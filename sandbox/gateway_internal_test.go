package sandbox

import (
	"context"
	"io"
	"log"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/google/go-containerregistry/pkg/name"
	served "github.com/google/go-containerregistry/pkg/registry"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/remote"

	"github.com/frontseat-dev/frontseat/sandbox/driver"
	"github.com/frontseat-dev/frontseat/sandbox/driver/openshell"
)

// A gateway with no runtime to ask, as one over Kubernetes, reads what an
// image is started with from the mirror of its registry: here a registry
// served in this process, which no runtime could be asked of. The
// control is the same gateway given a runtime of no such program, which
// it asks, and fails.
func TestAGatewayWithMirrorsReadsWhatAnImageIsStartedWithFromItsMirror(t *testing.T) {
	mirror := httptest.NewServer(served.New(served.Logger(log.New(io.Discard, "", 0))))
	defer mirror.Close()
	host := strings.TrimPrefix(mirror.URL, "http://")
	img, err := random.Image(64, 1)
	if err != nil {
		t.Fatal(err)
	}
	file, err := img.ConfigFile()
	if err != nil {
		t.Fatal(err)
	}
	file = file.DeepCopy()
	file.Config.Entrypoint, file.Config.Cmd, file.Config.Env = []string{"/entry"}, []string{"serve"}, []string{"A=1"}
	if img, err = mutate.ConfigFile(img, file); err != nil {
		t.Fatal(err)
	}
	ref, err := name.ParseReference(host + "/library/service:1")
	if err != nil {
		t.Fatal(err)
	}
	if err := remote.Write(ref, img); err != nil {
		t.Fatal(err)
	}
	started, err := startedOf(Gateway{Mirrors: map[string]string{"docker.io": mirror.URL}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := started(context.Background(), "docker.io/library/service:1")
	if err != nil {
		t.Fatal(err)
	}
	if want := (openshell.Started{Entrypoint: []string{"/entry"}, Command: []string{"serve"}, Environment: map[string]string{"A": "1"}}); !reflect.DeepEqual(got, want) {
		t.Errorf("read %+v, want %+v", got, want)
	}
	control, err := startedOf(Gateway{Runtime: "frontseat-no-such-runtime"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := control(context.Background(), "docker.io/library/service:1"); err == nil {
		t.Error("the control: a runtime of no such program was asked, and answered")
	}
}

// A gateway over Kubernetes gives host volumes from its node-local claim,
// and the control, over podman, binds as before. Mirrors with a runtime,
// a mirror that is no URL, and a claim over another compute driver are
// refused as the driver is made; and a gateway given neither a runtime
// nor mirrors is made as before, its runtime of no name failing when it
// is asked.
func TestAGatewayOverKubernetesGivesItsClaimAndIsGivenWhatItReadsOnce(t *testing.T) {
	claim := openshell.Claim{Node: "frontseat", Name: "frontseat-runner", Root: "/claim"}
	over, err := overGateway(Gateway{Address: "127.0.0.1:1", HostVolumes: true, Compute: openshell.Kubernetes, Claim: claim, Mirrors: map[string]string{"docker.io": "https://mirror.example/dockerhub"}})
	if err != nil {
		t.Fatalf("a gateway over Kubernetes: %v", err)
	}
	defer over.Close()
	if got := over.Capabilities().Volumes; len(got) != 1 || got[0] != driver.Host {
		t.Errorf("a gateway over Kubernetes with a claim gives %v, want host volumes", got)
	}
	control, err := overGateway(Gateway{Address: "127.0.0.1:1", HostVolumes: true, Runtime: "podman"})
	if err != nil {
		t.Fatalf("the control, a gateway over podman: %v", err)
	}
	defer control.Close()
	if got := control.Capabilities().Volumes; len(got) != 1 || got[0] != driver.Host {
		t.Errorf("the control gives %v, want host volumes", got)
	}
	for name, g := range map[string]Gateway{
		"mirrors beside a runtime": {Address: "127.0.0.1:1", Runtime: "podman", Mirrors: map[string]string{"docker.io": "https://mirror.example"}},
		"a mirror that is no URL":  {Address: "127.0.0.1:1", Mirrors: map[string]string{"docker.io": "mirror.example"}},
		"a claim over podman":      {Address: "127.0.0.1:1", HostVolumes: true, Runtime: "podman", Claim: claim},
	} {
		if d, err := overGateway(g); err == nil {
			d.Close()
			t.Errorf("%s was taken", name)
		}
	}
	neither, err := startedOf(Gateway{})
	if err != nil {
		t.Fatalf("a gateway given neither a runtime nor mirrors: %v", err)
	}
	if _, err := neither(context.Background(), "docker.io/library/service:1"); err == nil {
		t.Error("a gateway given neither a runtime nor mirrors read an image")
	}
}
