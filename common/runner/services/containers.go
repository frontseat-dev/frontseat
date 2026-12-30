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
	"github.com/frontseat-dev/frontseat/common/runner/testservice"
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
	id, volume string
	ports      map[string]int32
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

func loopback(port int32) string { return fmt.Sprintf("127.0.0.1:%d", port) }

func (s *session) start(ctx context.Context, r *runnerv1.RunnerService) error {
	spec := r.Service
	img, err := s.cli.ImageInspect(ctx, spec.Image)
	if err != nil {
		pull, err := s.cli.ImagePull(ctx, spec.Image, client.ImagePullOptions{})
		if err != nil {
			return err
		}
		if err = pull.Wait(ctx); err != nil {
			return err
		}
		img, err = s.cli.ImageInspect(ctx, spec.Image)
		if err != nil {
			return err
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
	cfg := &container.Config{Image: spec.Image, User: user, Entrypoint: []string{BridgePath}, Cmd: []string{"routes"}, Volumes: map[string]struct{}{"/frontseat": {}}, Healthcheck: &container.HealthConfig{Test: []string{"NONE"}}}
	for _, name := range slices.Sorted(maps.Keys(spec.Environment)) {
		cfg.Env = append(cfg.Env, name+"="+spec.Environment[name])
	}
	for _, name := range slices.Sorted(maps.Keys(spec.Ports)) {
		cfg.Cmd = append(cfg.Cmd, "unix", "/frontseat/routes/out/"+name, "tcp", loopback(spec.Ports[name]))
	}
	mounted := map[string]bool{}
	for _, route := range r.Routes {
		dir := "/frontseat/routes/in-" + route.Service
		if !mounted[dir] {
			hc.Mounts = append(hc.Mounts, mount.Mount{Type: mount.TypeVolume, Source: s.services[route.Service].volume, Target: dir, ReadOnly: true, VolumeOptions: &mount.VolumeOptions{NoCopy: true}})
			mounted[dir] = true
		}
		cfg.Cmd = append(cfg.Cmd, "tcp", loopback(route.LocalPort), "unix", dir+"/routes/out/"+route.Port)
	}
	command := spec.Arguments
	if img.Config == nil {
		return errors.New("service image has no configuration")
	}
	if len(command) == 0 {
		command = img.Config.Cmd
	}
	if len(command) == 0 && len(img.Config.Entrypoint) == 0 {
		return errors.New("service image has no command")
	}
	cfg.Cmd = append(cfg.Cmd, "--")
	cfg.Cmd = append(cfg.Cmd, img.Config.Entrypoint...)
	cfg.Cmd = append(cfg.Cmd, command...)
	// Once create is submitted, wait for its response even after cancellation.
	// A lost response can still have created an anonymous volume and container.
	if err := ctx.Err(); err != nil {
		return err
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
		return err
	}
	id := created.ID
	s.ids = append(s.ids, id)
	_, err = s.cli.CopyToContainer(ctx, id, client.CopyToContainerOptions{DestinationPath: "/frontseat", Content: bytes.NewReader(s.archive)})
	if err != nil {
		return err
	}
	if _, err := s.cli.ContainerStart(ctx, id, client.ContainerStartOptions{}); err != nil {
		return err
	}
	state, err := s.cli.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		return err
	}
	var volume string
	for _, m := range state.Container.Mounts {
		if m.Destination == "/frontseat" {
			volume = m.Name
		}
	}
	if volume == "" {
		return errors.New("missing service socket volume")
	}
	s.services[r.Name] = instance{id, volume, spec.Ports}
	ctx, cancel = context.WithTimeout(ctx, spec.Timeout.AsDuration())
	defer cancel()
	for _, check := range spec.Ready {
		cmd := check.GetCommand().GetArguments()
		if len(cmd) == 0 {
			h := check.GetHttp()
			path := h.GetPath()
			if h != nil && path == "" {
				path = "/"
			}
			cmd = []string{BridgePath, "probe", loopback(spec.Ports[testservice.PortOf(check)]), path, h.GetBody()}
		}
		for {
			ok, err := s.probe(ctx, id, cmd)
			if err != nil {
				return err
			}
			if ok {
				break
			}
			select {
			case <-ctx.Done():
				return fmt.Errorf("readiness: %w", ctx.Err())
			case <-time.After(150 * time.Millisecond):
			}
		}
	}
	return nil
}

func (s *session) probe(ctx context.Context, id string, cmd []string) (bool, error) {
	exec, err := s.cli.ExecCreate(ctx, id, client.ExecCreateOptions{Cmd: cmd, AttachStdout: true})
	if err != nil {
		return false, err
	}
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
	result, err := s.cli.ExecInspect(ctx, exec.ID, client.ExecInspectOptions{})
	return !result.Running && result.ExitCode == 0, err
}

// Reserve consumer ports in ascending order before starting providers.
// Concurrent tests using the same fixed endpoint wait instead of taking
// partial sets of listeners in conflicting orders.
func (s *session) reserve(ctx context.Context, routes []*runnerv1.RunnerRoute) error {
	slices.SortFunc(routes, func(a, b *runnerv1.RunnerRoute) int { return int(a.LocalPort - b.LocalPort) })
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
