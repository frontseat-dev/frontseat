package services

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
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
func fixtureSession(t *testing.T) *session {
	t.Helper()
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
	t.Cleanup(func() { cli.Close() })
	s := session{cli: cli, archive: archive, services: map[string]instance{}}
	t.Cleanup(func() {
		if err := s.close(); err != nil {
			t.Error(err)
		}
	})
	return &s
}
func runFixture(t *testing.T, p *runnerv1.RunnerSandbox) {
	s := fixtureSession(t)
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

func TestOneTimeSetup(t *testing.T) {
	for _, mode := range []string{"command", "container"} {
		t.Run(mode, func(t *testing.T) {
			p := fixture()
			r := p.Services[0]
			r.Setup = &runnerv1.RunnerSetup{TimeoutSeconds: 10}
			if mode == "command" {
				r.Service.Arguments[2] = "echo before > /tmp/index.html; exec httpd -f -p 7000 -h /tmp"
				r.Service.Ready[0].GetHttp().Body = "before"
				r.Setup.Command = []string{"sh", "-ec", `test "$(cat /tmp/index.html)" = before && echo hello > /tmp/index.html`}
			} else {
				r.Service.Ports["hidden"] = 7001
				r.Service.Arguments[2] = "echo hello > /tmp/index.html; httpd -p 7001 -h /tmp; exec httpd -f -p 7000 -h /tmp"
				r.Setup.Image = r.Service.Image
				r.Setup.Ports = []string{"http"}
				r.Setup.Arguments = []string{"sh", "-ec", `test "$(wget -qO- http://127.0.0.1:7000)" = hello && ! wget -qO- http://127.0.0.1:7001`}
			}
			runFixture(t, p)
		})
	}
}

func TestInvalidSetupIsRejectedBeforeLaunch(t *testing.T) {
	p := fixture()
	r := p.Services[0]
	r.Setup = &runnerv1.RunnerSetup{Image: r.Service.Image, Ports: []string{"http"}, TimeoutSeconds: 5}
	if err := validate(p); err != nil {
		t.Fatal(err)
	}
	r.Setup.Ports = []string{"admin"}
	if validate(p) == nil {
		t.Fatal("unknown setup port accepted")
	}
}

func TestFailedSetupBlocksConsumers(t *testing.T) {
	for _, mode := range []string{"command", "container", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			s := fixtureSession(t)
			r := fixture().Services[0]
			r.Setup = &runnerv1.RunnerSetup{TimeoutSeconds: 10, Command: []string{"sh", "-c", "echo sensitive; exit 12"}}
			if mode != "command" {
				r.Setup.Image = r.Service.Image
				r.Setup.Ports = []string{"http"}
				r.Setup.Arguments, r.Setup.Command = r.Setup.Command, nil
			}
			want := "failed"
			if mode == "timeout" {
				r.Setup.Arguments = []string{"sleep", "30"}
				r.Setup.TimeoutSeconds = 1
				want = "timed out"
			}
			err := s.start(t.Context(), r)
			var failure probeFailure
			if !errors.As(err, &failure) || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "sensitive") {
				t.Fatalf("unexpected setup result %v", err)
			}
		})
	}
}

func TestCancelledSetupRetainsCleanupOwnership(t *testing.T) {
	s := fixtureSession(t)
	r := fixture().Services[0]
	if err := s.start(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	r.Setup = &runnerv1.RunnerSetup{Image: r.Service.Image, Ports: []string{"http"}, Arguments: []string{"sleep", "30"}, TimeoutSeconds: 20}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	err := s.setup(ctx, r, s.services[r.Name].id)
	if !errors.Is(err, context.DeadlineExceeded) || len(s.ids) != 2 {
		t.Fatalf("setup result %v, tracked containers %d", err, len(s.ids))
	}
}
