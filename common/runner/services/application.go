package services

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"syscall"
	"time"

	"github.com/frontseat-dev/frontseat/common/confine"
	runnerv1 "github.com/frontseat-dev/frontseat/common/runner/runnerapi/frontseat/runner/v1alpha1"
	"github.com/frontseat-dev/frontseat/common/runner/servicebridge"
	"github.com/frontseat-dev/frontseat/common/runner/testservice"
	"github.com/frontseat-dev/frontseat/core/lockfile"
)

// The application is a peer of the test. Its prepared root lives beside
// the test's input root and is released after the whole process group.
type application struct {
	dir    string
	cmd    *exec.Cmd
	done   chan struct{}
	result error
}

func (a *application) close() error {
	if a.dir == "" {
		return nil
	}
	var err error
	if a.cmd != nil {
		err = confine.SignalGroup(a.cmd.Process.Pid, syscall.SIGKILL)
		<-a.done
	}
	err = errors.Join(err, os.RemoveAll(a.dir))
	a.dir = ""
	return err
}

func (a *application) exited() error {
	if a.result != nil {
		return fmt.Errorf("test application exited: %w", a.result)
	}
	return errors.New("test application exited before the test finished")
}

func startApplication(ctx context.Context, r *runnerv1.RunnerService) (*application, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p := r.Program
	if err := checkDirectories(".frontseat", testservice.RuntimeDirectory, p.Root); err != nil {
		return nil, err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	cwd, err = filepath.EvalSymlinks(cwd)
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp(filepath.Dir(cwd), "application-")
	if err != nil {
		return nil, err
	}
	a := &application{dir: dir, done: make(chan struct{})}
	root := filepath.Join(dir, "root")
	if err := os.Rename(p.Root, root); err != nil {
		return a, err
	}
	cmd, err := confine.NativeApplication(root, p.Directory, p.Arguments)
	if err != nil {
		return a, err
	}
	// Never mistake a process already listening for the application.
	for _, port := range slices.Sorted(maps.Values(r.Service.Ports)) {
		l, err := net.Listen("tcp4", loopback(port))
		if err != nil {
			return a, fmt.Errorf("test application port %d unavailable: %w", port, err)
		}
		l.Close()
	}
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return a, err
	}
	a.cmd = cmd
	go func() { a.result = cmd.Wait(); close(a.done) }()
	ready, cancel := context.WithTimeout(ctx, r.Service.Timeout.AsDuration())
	defer cancel()
	for _, check := range r.Service.Ready {
		http := check.GetHttp()
		path := http.GetPath()
		if http != nil && path == "" {
			path = "/"
		}
		addr := loopback(r.Service.Ports[testservice.PortOf(check)])
		for !servicebridge.Probe(ready, addr, path, http.GetBody()) {
			select {
			case <-a.done:
				return a, a.exited()
			case <-ready.Done():
				return a, fmt.Errorf("test application readiness at %s: %w", addr, ready.Err())
			case <-time.After(100 * time.Millisecond):
			}
		}
	}
	select {
	case <-a.done:
		return a, a.exited()
	default:
		return a, ctx.Err()
	}
}

// Listeners belong to the application itself, so a socket probe alone
// cannot reserve its ports between checking and starting the process.
// Take the same locks for routed ports, in numeric order across workers.
func holdPorts(ctx context.Context, dir string, d *runnerv1.RunnerSandbox) (func(), error) {
	ports := slices.Collect(maps.Values(d.GetApplication().GetService().GetPorts()))
	for _, route := range d.Routes {
		ports = append(ports, route.LocalPort)
	}
	slices.Sort(ports)
	var held []*lockfile.Lock
	release := func() {
		for _, l := range held {
			l.Close()
		}
		held = nil
	}
	for _, port := range slices.Compact(ports) {
		file := filepath.Join(dir, strconv.Itoa(int(port)))
		for {
			lock, busy, err := lockfile.Try(file)
			if err != nil {
				release()
				return nil, err
			}
			if !busy {
				held = append(held, lock)
				break
			}
			select {
			case <-ctx.Done():
				release()
				return nil, fmt.Errorf("reserve local test port %d: %w", port, ctx.Err())
			case <-time.After(75 * time.Millisecond):
			}
		}
	}
	return release, nil
}
