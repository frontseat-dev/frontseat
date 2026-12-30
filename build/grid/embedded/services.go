package embedded

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	pb "github.com/buildbarn/bb-remote-execution/pkg/proto/runner"
	"google.golang.org/grpc"

	"github.com/frontseat-dev/frontseat/common/confine"
)

// Buildbarn calls Run after staging and before collecting outputs. Closing
// stdin releases the service process even if this daemon exits without cancelling.
type serviceRunner struct {
	pb.RunnerClient
	root string
}

func (s *serviceRunner) Run(ctx context.Context, r *pb.RunRequest, opts ...grpc.CallOption) (*pb.RunResponse, error) {
	cmd, err := confine.Services()
	if err != nil {
		return nil, err
	}
	return s.run(ctx, r, cmd, opts...)
}

func (s *serviceRunner) run(ctx context.Context, r *pb.RunRequest, cmd *exec.Cmd, opts ...grpc.CallOption) (res *pb.RunResponse, err error) {
	cmd.Dir = filepath.Join(s.root, r.InputRootDirectory)
	cmd.Stderr = os.Stderr
	in, e := cmd.StdinPipe()
	if e != nil {
		return nil, e
	}
	defer in.Close()
	out, e := cmd.StdoutPipe()
	if e != nil {
		return nil, e
	}
	if e = cmd.Start(); e != nil {
		return nil, e
	}
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { in.Close() })
	defer stop()
	done := make(chan error, 1)
	ready := make(chan byte, 1)
	go func() {
		var b [1]byte
		_, _ = io.ReadFull(out, b[:])
		ready <- b[0]
		io.Copy(io.Discard, out)
		cancel()
		done <- cmd.Wait()
	}()
	defer func() {
		in.Close()
		select {
		case e := <-done:
			if e != nil {
				err = errors.Join(err, fmt.Errorf("test services: %w", e))
			}
		case <-time.After(time.Minute):
			cmd.Process.Kill()
			<-done
			err = errors.Join(err, errors.New("test service cleanup timed out"))
		}
	}()
	select {
	case status := <-ready:
		if status == confine.ApplicationFailed {
			return nil, errors.New("test.application could not start or become ready; see the daemon log")
		}
		if status == confine.ServiceDarwin {
			return nil, errors.New("macOS service executable cannot run in a Linux container: build the service for Linux or use a Linux worker")
		}
		if status != confine.ServiceReady {
			return nil, errors.New("container services did not become ready; see the daemon log")
		}
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	res, err = s.RunnerClient.Run(run, r, opts...)
	if run.Err() != nil && ctx.Err() == nil {
		return nil, errors.New("a test service ended during the test")
	}
	return res, err
}
