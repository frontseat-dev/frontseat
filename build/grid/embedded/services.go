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
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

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
	type result struct {
		exit   error
		detail string
	}
	done := make(chan result, 1)
	ready := make(chan byte, 1)
	go func() {
		var b [1]byte
		_, _ = io.ReadFull(out, b[:])
		ready <- b[0]
		// The helper signals a failed probe before tearing down its containers.
		// Cancel the test immediately even when removal takes a while.
		n, _ := out.Read(b[:])
		cancel()
		detail, _ := io.ReadAll(io.LimitReader(out, 4095))
		done <- result{cmd.Wait(), string(b[:n]) + string(detail)}
	}()
	defer func() {
		in.Close()
		select {
		case e := <-done:
			if e.detail != "" {
				// Unknown is retryable in the REAPI client. A failed probe
				// already exhausted its policy and must not rerun the test.
				err = status.Error(codes.FailedPrecondition, e.detail)
			} else if e.exit != nil {
				err = errors.Join(err, fmt.Errorf("test services: %w", e.exit))
			}
		case <-time.After(time.Minute):
			cmd.Process.Kill()
			<-done
			err = errors.Join(err, errors.New("test service cleanup timed out"))
		}
	}()
	select {
	case status := <-ready:
		if status == confine.ProbeFailed {
			return nil, errors.New("service readiness failed")
		}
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
