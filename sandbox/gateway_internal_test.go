package sandbox

import (
	"testing"

	"github.com/frontseat-dev/frontseat/sandbox/driver"
	"github.com/frontseat-dev/frontseat/sandbox/driver/openshell"
)

// A gateway with no runtime to ask, as one over Kubernetes, reads an
// image's configuration from its registry, through the mirrors it is
// given, and gives host volumes from its node-local claim. Mirrors with
// a runtime, a mirror that is no URL, and a claim over another compute
// driver are refused as the driver is made. The control is the gateway
// over its runtime, as the control plane's, which binds as before.
func TestAGatewayOverKubernetesReadsImagesFromTheirRegistriesAndGivesItsClaim(t *testing.T) {
	claim := openshell.Claim{Node: "frontseat", Name: "frontseat-runner", Root: "/claim"}
	over, err := overGateway(Gateway{Address: "127.0.0.1:1", HostVolumes: true, Compute: "kubernetes", Claim: claim, Mirrors: map[string]string{"docker.io": "https://mirror.example/dockerhub"}})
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
}
