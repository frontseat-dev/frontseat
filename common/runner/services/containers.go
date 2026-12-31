package services

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/client"

	runnerv1 "github.com/frontseat-dev/frontseat/common/runner/runnerapi/frontseat/runner/v1alpha1"
	typev1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/type/v1alpha1"
)

const BridgePath = "/frontseat/bridge"

type session struct {
	cli       *client.Client
	archive   []byte
	services  map[string]instance
	ids       []string
	listeners []net.Listener
	workers   sync.WaitGroup
	failed    chan error
}
type instance struct {
	id      string
	volumes map[string]string
	ports   map[string]int32
}

func (s *session) close() error {
	for _, l := range s.listeners {
		l.Close()
	}
	s.workers.Wait()
	var err error
	for _, id := range slices.Backward(s.ids) {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second/time.Duration(len(s.ids)))
		_, e := s.cli.ContainerRemove(ctx, id, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true})
		cancel()
		err = errors.Join(err, e)
	}
	return err
}

// Never mount an entire provider's sockets for a single API grant.
func socketDirectory(port int32) string { return fmt.Sprintf("/frontseat/routes/out-%d", port) }

func loopback(port int32) string { return fmt.Sprintf("127.0.0.1:%d", port) }

func (s *session) launch(ctx context.Context, r *runnerv1.RunnerService) (string, error) {
	spec := r.Service
	image := spec.Image
	if r.Program != nil {
		image = r.Program.Image
	}
	img, err := s.cli.ImageInspect(ctx, image)
	if err != nil {
		pull, err := s.cli.ImagePull(ctx, image, client.ImagePullOptions{})
		if err != nil {
			return "", err
		}
		if err = pull.Wait(ctx); err != nil {
			return "", err
		}
		img, err = s.cli.ImageInspect(ctx, image)
		if err != nil {
			return "", err
		}
	}
	// Isolate each service. Only declared dependencies have their socket
	// volume mounted, and no image sees the engine socket or a host path.
	hc := &container.HostConfig{NetworkMode: "none", ReadonlyRootfs: true, CapDrop: []string{"ALL"}, SecurityOpt: []string{"no-new-privileges"}, Tmpfs: map[string]string{}}
	for _, path := range spec.Writable {
		hc.Tmpfs[path] = "rw,nosuid,nodev,mode=1777"
	}
	user := spec.User
	if user == "" {
		user = "10001:10001"
	}
	cfg := &container.Config{Image: image, User: user, Entrypoint: []string{BridgePath}, Cmd: []string{"routes"}, Volumes: map[string]struct{}{"/frontseat": {}}, Healthcheck: &container.HealthConfig{Test: []string{"NONE"}}}
	for _, name := range slices.Sorted(maps.Keys(spec.Environment)) {
		cfg.Env = append(cfg.Env, name+"="+spec.Environment[name])
	}
	ports := slices.Compact(slices.Sorted(maps.Values(spec.Ports)))
	for _, port := range ports {
		dir := socketDirectory(port)
		cfg.Volumes[dir] = struct{}{}
		cfg.Cmd = append(cfg.Cmd, "unix", dir+"/socket/out", "tcp", loopback(port))
	}
	for _, route := range r.Routes {
		dir := fmt.Sprintf("/frontseat/routes/in-%d", route.LocalPort)
		source := s.services[route.Service].volumes[route.Port]
		if source == "" {
			return "", fmt.Errorf("missing socket volume for %s/%s", route.Service, route.Port)
		}
		hc.Mounts = append(hc.Mounts, mount.Mount{Type: mount.TypeVolume, Source: source, Target: dir, ReadOnly: true, VolumeOptions: &mount.VolumeOptions{NoCopy: true}})
		cfg.Cmd = append(cfg.Cmd, "tcp", loopback(route.LocalPort), "unix", dir+"/socket/out")
	}
	cfg.Cmd = append(cfg.Cmd, "--")
	if r.Program != nil {
		cfg.Volumes["/runtime"] = struct{}{}
		cfg.Cmd = append(cfg.Cmd, programCommand(r.Program, r.Program.Arguments, true)...)
	} else {
		command := spec.Arguments
		if img.Config == nil {
			return "", errors.New("service image has no configuration")
		}
		if len(command) == 0 {
			command = img.Config.Cmd
		}
		if len(command) == 0 && len(img.Config.Entrypoint) == 0 {
			return "", errors.New("service image has no command")
		}

		cfg.Cmd = append(cfg.Cmd, img.Config.Entrypoint...)
		cfg.Cmd = append(cfg.Cmd, command...)
	}
	// Once create is submitted, wait for its response even after cancellation.
	// A lost response can still have created an anonymous volume and container.
	if err := ctx.Err(); err != nil {
		return "", err
	}
	name := "frontseat-" + rand.Text()
	cfg.Labels = map[string]string{"dev.frontseat.attempt": name}
	attempt, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	created, err := s.cli.ContainerCreate(attempt, client.ContainerCreateOptions{Name: name, Config: cfg, HostConfig: hc})
	cancel()
	if err != nil {
		lookup, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		found, e := s.cli.ContainerInspect(lookup, name, client.ContainerInspectOptions{})
		if e == nil && found.Container.Config != nil && found.Container.Config.Labels["dev.frontseat.attempt"] == name {
			s.ids = append(s.ids, found.Container.ID)
		}
		return "", err
	}
	id := created.ID
	s.ids = append(s.ids, id)
	_, err = s.cli.CopyToContainer(ctx, id, client.CopyToContainerOptions{DestinationPath: "/frontseat", Content: bytes.NewReader(s.archive)})
	if err != nil {
		return "", err
	}
	if r.Program != nil {
		if err := s.upload(ctx, id, r.Program); err != nil {
			return "", err
		}
	}
	socketArchive, err := bridgeArchive(nil)
	if err != nil {
		return "", err
	}
	for _, port := range ports {
		_, err = s.cli.CopyToContainer(ctx, id, client.CopyToContainerOptions{DestinationPath: socketDirectory(port), Content: bytes.NewReader(socketArchive)})
		if err != nil {
			return "", err
		}
	}
	if _, err := s.cli.ContainerStart(ctx, id, client.ContainerStartOptions{}); err != nil {
		return "", err
	}
	return id, nil
}

func (s *session) start(ctx context.Context, r *runnerv1.RunnerService) error {
	id, err := s.launch(ctx, r)
	if err != nil {
		return err
	}
	spec := r.Service
	state, err := s.cli.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		return err
	}
	volumes := map[string]string{}
	for name, port := range spec.Ports {
		for _, m := range state.Container.Mounts {
			if m.Destination == socketDirectory(port) {
				volumes[name] = m.Name
			}
		}
		if volumes[name] == "" {
			return errors.New("missing service socket volume")
		}
	}
	s.services[r.Name] = instance{id, volumes, spec.Ports}
	if err := awaitReady(ctx, r, s.containerProbe(r, id)); err != nil {
		return err
	}
	if r.Setup == nil {
		return nil
	}
	return s.setup(ctx, r, id)
}
func (s *session) containerProbe(r *runnerv1.RunnerService, id string) probe {
	var previous string
	return func(ctx context.Context, check *typev1.ServiceReady) (bool, error) {
		if previous != "" {
			state, err := s.cli.ExecInspect(ctx, previous, client.ExecInspectOptions{})
			if err != nil || state.Running {
				return false, err
			}
			previous = ""
		}
		deadline, _ := ctx.Deadline()
		limit := time.Until(deadline).String()
		cmd := check.GetCommand().GetArguments()
		if len(cmd) > 0 && r.Program != nil {
			cmd = programCommand(r.Program, cmd, false)
		}
		if len(cmd) == 0 {
			addr, path, body := endpoint(r, check)
			cmd = []string{BridgePath, "probe", addr, path, body, limit}
		} else {
			cmd = append([]string{BridgePath, "bounded", limit}, cmd...)
		}
		return s.probe(ctx, id, cmd, &previous)
	}
}

func (s *session) probe(ctx context.Context, id string, cmd []string, previous *string) (bool, error) {
	exec, err := s.cli.ExecCreate(ctx, id, client.ExecCreateOptions{Cmd: cmd, AttachStdout: true})
	if err != nil {
		return false, err
	}
	*previous = exec.ID
	conn, err := s.cli.ExecAttach(ctx, exec.ID, client.ExecAttachOptions{})
	if err != nil {
		return false, err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	if _, err := io.Copy(io.Discard, conn.Reader); err != nil {
		return false, err
	}
	// An attached stream may end before the engine publishes the exit
	// status. Wait for the same exec ID, never replay a setup command.
	for {
		result, err := s.cli.ExecInspect(ctx, exec.ID, client.ExecInspectOptions{})
		if err != nil {
			return false, err
		}
		if !result.Running {
			*previous = ""
			return result.ExitCode == 0, nil
		}
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
}

// Reserve consumer ports in ascending order before starting providers.
// Concurrent tests using the same fixed endpoint wait instead of taking
// partial sets of listeners in conflicting orders.
func (s *session) reserve(ctx context.Context, routes []*runnerv1.RunnerRoute) error {

	for _, r := range routes {
		for {
			l, err := net.Listen("tcp4", loopback(r.LocalPort))
			if err == nil {
				s.listeners = append(s.listeners, l)
				break
			}
			if !errors.Is(err, syscall.EADDRINUSE) {
				return err
			}
			select {
			case <-ctx.Done():
				return fmt.Errorf("reserve service port %d: %w", r.LocalPort, ctx.Err())
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
	return nil
}

func (s *session) listen(ctx context.Context, routes []*runnerv1.RunnerRoute) {
	s.failed = make(chan error, 1)
	slots := make(chan struct{}, 256)
	for i, r := range routes {
		l := s.listeners[i]
		svc := s.services[r.Service]
		s.workers.Go(func() {
			for {
				c, err := l.Accept()
				if err != nil {
					select {
					case s.failed <- err:
					default:
					}
					return
				}
				select {
				case slots <- struct{}{}:
				case <-ctx.Done():
					c.Close()
					return
				}
				s.workers.Go(func() {
					defer func() { <-slots }()
					s.forward(ctx, c, svc.id, loopback(svc.ports[r.Port]))
				})
			}
		})
	}
}

func (s *session) forward(ctx context.Context, c net.Conn, id, addr string) {
	defer c.Close()
	ex, err := s.cli.ExecCreate(ctx, id, client.ExecCreateOptions{AttachStdin: true, AttachStdout: true, Cmd: []string{BridgePath, "connect", addr}})
	if err != nil {
		return
	}
	stream, err := s.cli.ExecAttach(ctx, ex.ID, client.ExecAttachOptions{})
	if err != nil {
		return
	}
	defer stream.Close()
	stop := context.AfterFunc(ctx, func() { stream.Close(); c.Close() })
	defer stop()
	sent := make(chan struct{})
	go func() { defer close(sent); io.Copy(stream.Conn, c); stream.CloseWrite() }()
	stdcopy.StdCopy(c, io.Discard, stream.Reader)
	c.Close()
	stream.Close()
	<-sent
}
