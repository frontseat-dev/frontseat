// Package worker adapts the shared action runner to a worker socket.
package worker

import (
	"context"
	"os"
	"path/filepath"

	pb "github.com/buildbarn/bb-remote-execution/pkg/proto/runner"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/frontseat-dev/frontseat/build/grid/internal/action"
	"github.com/frontseat-dev/frontseat/common/confine"
)

// NewRunner delegates to Buildbarn with the same per-action
// environment as the embedded executor. Only the worker has the socket.
func NewRunner(root string) (pb.RunnerServer, error) {
	dir, err := action.Open(root)
	if err != nil {
		return nil, err
	}
	return &workerRunner{RunnerServer: dir.Readiness(), dir: dir, root: root}, nil
}

type workerRunner struct {
	pb.RunnerServer
	dir  *action.Directory
	root string
}

func (w *workerRunner) Run(ctx context.Context, r *pb.RunRequest) (*pb.RunResponse, error) {
	if !filepath.IsLocal(r.InputRootDirectory) || !filepath.IsLocal(r.StdoutPath) {
		return nil, status.Error(codes.InvalidArgument, "worker paths must be relative to the build directory")
	}
	at, err := os.OpenRoot(filepath.Join(w.root, r.InputRootDirectory))
	if err != nil {
		return nil, err
	}
	defer at.Close()
	setup, _, err := confine.ActionAt(at, ".")
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if setup.Root != "" {
		return nil, status.Error(codes.InvalidArgument, "this worker does not provide a fixed root")
	}
	// The bridge tracks a process group, so each concurrent action owns one.
	return w.dir.Runner(setup).Run(ctx, r)
}
