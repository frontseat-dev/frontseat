package services

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"testing"
	"time"

	runnerv1 "github.com/frontseat-dev/frontseat/common/runner/runnerapi/frontseat/runner/v1alpha1"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
	"google.golang.org/protobuf/types/known/durationpb"
)

func fixture() *runnerv1.RunnerSandbox {
	return &runnerv1.RunnerSandbox{Services: []*runnerv1.RunnerService{{Name: "app", Entity: "resource:default/app", Service: &typev1.Service{
		Image:     "docker.io/library/busybox:1.37@sha256:a7dbc319b1438115a207e11930dc4bb3e643dcb3ec0bdd694bb36cd8fad289ec",
		Arguments: []string{"sh", "-ec", "echo hello > /tmp/index.html; exec httpd -f -p 7000 -h /tmp"},
		Writable:  []string{"/tmp"}, Ports: map[string]int32{"http": 7000}, Timeout: durationpb.New(8 * time.Second),
		Ready: []*typev1.ServiceReady{{Check: &typev1.ServiceReady_Http{Http: &typev1.ServiceHttpReady{Port: "http", Path: "/", Body: "^hel+o"}}}},
	}}}, Routes: []*runnerv1.RunnerRoute{{Service: "app", Port: "http", LocalPort: 7000}}}
}
func TestValidationBeforeContainerCreation(t *testing.T) {
	p := fixture()
	if err := validate(p); err != nil {
		t.Fatal(err)
	}
	p.Services[0].Routes = p.Routes
	if validate(p) == nil {
		t.Fatal("service reached itself")
	}
	p.Services[0].Routes = nil
	p.Services[0].Service.Image = "busybox:latest"
	if validate(p) == nil {
		t.Fatal("mutable image accepted")
	}
}

func TestContainerResource(t *testing.T) { runFixture(t, fixture()) }
func runFixture(t *testing.T, p *runnerv1.RunnerSandbox) {
	if os.Getenv("TEST_CONTAINER_BRIDGE") == "" {
		t.Skip("set TEST_CONTAINER_BRIDGE to the static Linux bridge for a local engine")
	}
	bin, err := os.ReadFile(os.Getenv("TEST_CONTAINER_BRIDGE"))
	if err != nil {
		t.Fatal(err)
	}
	archive, err := bridgeArchive(bin)
	if err != nil {
		t.Fatal(err)
	}
	cli, err := engine(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()
	s := session{cli: cli, archive: archive, services: map[string]instance{}}
	defer func() {
		if err := s.close(); err != nil {
			t.Error(err)
		}
	}()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	for _, svc := range p.Services {
		if err := s.start(ctx, svc); err != nil {
			t.Fatal(err)
		}
	}
	port, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p.Routes[0].LocalPort = int32(port.Addr().(*net.TCPAddr).Port)
	port.Close()
	if err := s.reserve(ctx, p.Routes); err != nil {
		t.Fatal(err)
	}
	s.listen(ctx, p.Routes)
	c := http.Client{Timeout: 5 * time.Second}
	r, err := c.Get("http://" + loopback(p.Routes[0].LocalPort) + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	data, err := io.ReadAll(r.Body)
	if err != nil || string(data) != "hello\n" {
		t.Fatalf("%q %v", data, err)
	}
}

func TestOverlappingServicePortsWaitAndRelease(t *testing.T) {
	first, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	routes := fixture().Routes
	routes[0].LocalPort = int32(first.Addr().(*net.TCPAddr).Port)
	s := session{}
	defer s.close()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.reserve(ctx, routes); !errors.Is(err, context.Canceled) {
		t.Fatalf("occupied: %v", err)
	}
	first.Close()
	if err := s.reserve(t.Context(), routes); err != nil {
		t.Fatal(err)
	}
}

func TestEndpointSelection(t *testing.T) {
	t.Setenv("DOCKER_HOST", "unix:///tmp/example-podman.sock")
	t.Setenv("DOCKER_CONTEXT", "")
	c, err := engine(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if c.DaemonHost() != os.Getenv("DOCKER_HOST") {
		t.Fatal("ignored DOCKER_HOST")
	}
	t.Setenv("DOCKER_HOST", "tcp://other.example:2375")
	if _, err := engine(t.Context()); err == nil {
		t.Fatal("remote engine accepted")
	}
}

func TestTimedOutCommandCannotOverlapTheNextRound(t *testing.T) {
	p := fixture()
	r := p.Services[0]
	r.Readiness = &runnerv1.ProbePolicy{PeriodSeconds: 2, TimeoutSeconds: 1, FailureThreshold: 2}
	r.Service.Ready = []*typev1.ServiceReady{{Check: &typev1.ServiceReady_Command{Command: &typev1.ServiceCommandReady{Arguments: []string{"sh", "-ec", `if test -f /tmp/first; then ! kill -0 "$(cat /tmp/first)" 2>/dev/null; else echo $$ > /tmp/first; exec sleep 30; fi`}}}}}
	runFixture(t, p)
}
