// frontseat-services owns the containers for one embedded Buildbarn Run.
// The daemon closes stdin to stop them. Only the ready byte goes to stdout.
package main

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/moby/moby/client"
	"google.golang.org/protobuf/proto"

	runnerv1 "github.com/frontseat-dev/frontseat/common/runner/runnerapi/frontseat/runner/v1alpha1"
	"github.com/frontseat-dev/frontseat/common/runner/testservice"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() { io.Copy(io.Discard, os.Stdin); stop() }()
	if err := run(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "frontseat-services:", err)
		os.Exit(1)
	}
}

func engine(ctx context.Context) (*client.Client, error) {
	host := os.Getenv("DOCKER_HOST")
	if host == "" || os.Getenv("DOCKER_CONTEXT") != "" {
		if tool, err := exec.LookPath("docker"); err == nil {
			cmd := exec.CommandContext(ctx, tool, "context", "inspect", "--format", "{{.Endpoints.docker.Host}}")
			cmd.Dir = "/"
			out, err := cmd.Output()
			if err != nil {
				return nil, fmt.Errorf("inspect current Docker context: %w", err)
			}
			host = strings.TrimSpace(string(out))
		} else if os.Getenv("DOCKER_CONTEXT") != "" {
			return nil, err
		}
	}
	if host == "" {
		host = client.DefaultDockerHost
	}
	if !strings.HasPrefix(host, "unix:///") {
		return nil, errors.New("embedded services require a local Unix socket")
	}
	return client.New(client.WithHost(host))
}

func run(ctx context.Context) (err error) {
	data, err := os.ReadFile(testservice.RunnerDescription)
	if err != nil {
		return err
	}
	var plan runnerv1.RunnerSandbox
	if err := proto.Unmarshal(data, &plan); err != nil {
		return err
	}
	if err := validate(&plan); err != nil {
		return err
	}
	if err := os.Remove(testservice.RunnerDescription); err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	bin, err := os.ReadFile(filepath.Clean(exe) + "-bridge")
	if err != nil {
		return err
	}
	archive, err := bridgeArchive(bin)
	if err != nil {
		return err
	}
	cli, err := engine(ctx)
	if err != nil {
		return err
	}
	defer cli.Close()
	s := session{cli: cli, archive: archive, services: map[string]instance{}}
	defer func() { err = errors.Join(err, s.close()) }()
	reserve, release := context.WithTimeout(ctx, time.Minute)
	err = s.reserve(reserve, plan.Routes)
	release()
	if err != nil {
		return err
	}
	for _, service := range plan.Services {
		if err := s.start(ctx, service); err != nil {
			return fmt.Errorf("start %s: %w", service.Name, err)
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s.listen(ctx, plan.Routes)
	if _, err := os.Stdout.Write([]byte{1}); err != nil {
		return err
	}
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-s.failed:
			return fmt.Errorf("service route: %w", err)
		case <-tick.C:
			for name, c := range s.services {
				state, err := cli.ContainerInspect(ctx, c.id, client.ContainerInspectOptions{})
				if ctx.Err() != nil {
					return nil
				}
				if err != nil {
					return err
				}
				if !state.Container.State.Running {
					return fmt.Errorf("service %s stopped", name)
				}
			}
		}
	}
}

func bridgeArchive(bin []byte) ([]byte, error) {
	var buf bytes.Buffer
	out := tar.NewWriter(&buf)
	for _, dir := range []string{"ready", "routes", "routes/out"} {
		if err := out.WriteHeader(&tar.Header{Name: dir, Typeflag: tar.TypeDir, Mode: 0777}); err != nil {
			return nil, err
		}
	}
	if err := out.WriteHeader(&tar.Header{Name: "bridge", Mode: 0555, Size: int64(len(bin))}); err != nil {
		return nil, err
	}
	if _, err := out.Write(bin); err != nil {
		return nil, err
	}
	err := out.Close()
	return buf.Bytes(), err
}
