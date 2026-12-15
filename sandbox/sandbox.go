package sandbox

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/frontseat-dev/frontseat/core/image"
	"github.com/frontseat-dev/frontseat/sandbox/driver"
	"github.com/frontseat-dev/frontseat/sandbox/driver/openshell"
	"github.com/frontseat-dev/frontseat/sandbox/registry"
)

// Options are what a sandbox service is made with: where its clients
// reach it, where it keeps its records, and what makes its sandboxes,
// which is a driver or an OpenShell gateway, one of the two.
type Options struct {
	// PublicURL is the address clients reach the service at: a
	// sandbox's ports are served beneath it, at
	// PublicURL/sandboxes/<id>/ports/<port>/ over HTTP and
	// PublicURL/sandboxes/<id>/tunnels/<port> as a WebSocket.
	PublicURL string
	// State is a directory of the service's own, where it records each
	// sandbox it makes: a service made again over the same directory
	// takes up what the one before it made.
	State string
	// Driver makes the sandboxes, where the service is made over a
	// driver of the caller's.
	Driver driver.Driver
	// Gateway makes the sandboxes, where the service is made over an
	// OpenShell gateway.
	Gateway *Gateway
}

// Gateway is an OpenShell gateway a service makes its sandboxes with.
type Gateway struct {
	// Address is the gateway's, as host:port or a URL.
	Address string
	// Identity is the directory holding what the gateway is known by and
	// knows this server by: ca.crt, tls.crt and tls.key. A gateway that
	// does not answer this server is an error when the service is made,
	// and nothing is served over it.
	Identity string
	// Runtime is the command line of the container runtime the gateway
	// makes its sandboxes with (docker, podman), which is asked what an
	// image is started with. Empty, as over Kubernetes, where there is no
	// runtime to ask, an image's configuration is read from the mirror of
	// its registry, where Mirrors are given.
	Runtime string
	// Mirrors are, by the registry an image is named by (docker.io),
	// where its configuration is read, as a URL
	// (https://mirror.example/dockerhub), where Runtime is not given: an
	// image of a registry none is given for is not read.
	Mirrors map[string]string
	// Compute is the compute driver the gateway makes its sandboxes
	// with, where it is not Runtime: kubernetes, which gives a host
	// volume from Claim alone.
	Compute string
	// Claim is, over kubernetes, the node-local claim a sandbox is given
	// its host volumes from (openshell.Claim).
	Claim openshell.Claim
	// Writable are the directories what runs in a sandbox may write,
	// beside its temporary directory, and nowhere else.
	Writable []string
	// ReadAll is whether what runs in a sandbox may read all its image
	// holds, not only the system's directories, as a service's image
	// keeps what it runs where it likes.
	ReadAll bool
	// HostVolumes is whether a sandbox may be given a directory of the
	// gateway's host (a host volume), bound by Runtime, or of Claim over
	// kubernetes: the gateway must then be let bind them
	// (enable_bind_mounts).
	HostVolumes bool
}

// startedOf is how a gateway's driver learns what an image is started
// with: its runtime is asked, where one is given; where none is and
// mirrors are, the image's configuration is read from the mirror of its
// registry; with neither, the runtime of no name is asked, and fails, as
// it did before mirrors were read. A reference that is no image's is
// refused first.
func startedOf(gateway Gateway) (func(context.Context, string) (openshell.Started, error), error) {
	started := func(ctx context.Context, ref string) (openshell.Started, error) {
		entrypoint, command, environment, err := image.Started(ctx, gateway.Runtime, ref)
		return openshell.Started{Entrypoint: entrypoint, Command: command, Environment: environment}, err
	}
	switch {
	case gateway.Runtime != "" && len(gateway.Mirrors) > 0:
		return nil, errors.New("sandbox: mirrors are read where no runtime is asked what an image is started with, and this gateway is given both")
	case len(gateway.Mirrors) > 0:
		read, err := registry.New(gateway.Mirrors)
		if err != nil {
			return nil, err
		}
		started = func(ctx context.Context, ref string) (openshell.Started, error) {
			told, err := read.Started(ctx, ref)
			return openshell.Started{Entrypoint: told.Entrypoint, Command: told.Command, Environment: told.Environment}, err
		}
	}
	return func(ctx context.Context, ref string) (openshell.Started, error) {
		if err := imageOf(ref); err != nil {
			return openshell.Started{}, err
		}
		return started(ctx, ref)
	}, nil
}

// answering is a driver that can say, before anything is served over
// it, whether its provider answers this server.
type answering interface {
	Answers(ctx context.Context) error
}

// New makes the sandbox service over what Options says makes its
// sandboxes, holding the sandboxes its state records. A driver that can
// say whether its provider answers, as a gateway's can, is asked first,
// and one that does not is an error.
//
// The service owns its driver from here: Close lets go of it, and New
// lets go of it where it fails.
func New(options Options) (*Server, error) {
	d := options.Driver
	switch {
	case d != nil && options.Gateway != nil:
		return nil, errors.New("sandbox: a service is made over a driver or a gateway, and not both")
	case options.Gateway != nil:
		made, err := overGateway(*options.Gateway)
		if err != nil {
			return nil, err
		}
		d = made
	case d == nil:
		return nil, errors.New("sandbox: a service is made over a driver or a gateway, and this one is given neither")
	}
	s, err := made(d, options)
	if err != nil {
		if closer, ok := d.(io.Closer); ok {
			_ = closer.Close()
		}
		return nil, err
	}
	return s, nil
}

// made is the service over a driver, once the driver has answered.
func made(d driver.Driver, options Options) (*Server, error) {
	if asked, ok := d.(answering); ok {
		asking, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := asked.Answers(asking); err != nil {
			return nil, err
		}
	}
	files, err := open(options.State)
	if err != nil {
		return nil, err
	}
	s := &Server{driver: d, publicURL: options.PublicURL, kept: files, records: map[string]*record{}, asked: map[string]*asking{}}
	s.making, s.stopMaking = context.WithCancel(context.Background())
	if err := s.recover(context.Background()); err != nil {
		s.stopMaking()
		s.makings.Wait()
		return nil, err
	}
	return s, nil
}

// overGateway is the driver of an OpenShell gateway, asking the
// container runtime the gateway makes its sandboxes with what an image
// is started with.
func overGateway(gateway Gateway) (*openshell.Driver, error) {
	config := openshell.Config{Address: gateway.Address, Identity: gateway.Identity, Writable: gateway.Writable, ReadAll: gateway.ReadAll, Claim: gateway.Claim}
	if gateway.HostVolumes {
		config.Compute = gateway.Runtime
		if gateway.Compute != "" {
			config.Compute = gateway.Compute
		}
	}
	started, err := startedOf(gateway)
	if err != nil {
		return nil, err
	}
	config.Image = started
	return openshell.New(config)
}
