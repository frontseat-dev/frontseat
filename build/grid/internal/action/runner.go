// Package action manages process lifetimes for embedded execution.
package action

import (
	"context"
	"os/exec"
	"path/filepath"
	"syscall"

	pb "github.com/buildbarn/bb-remote-execution/pkg/proto/runner"
	"github.com/buildbarn/bb-remote-execution/pkg/runner"
	"github.com/buildbarn/bb-storage/pkg/filesystem"
	"github.com/buildbarn/bb-storage/pkg/filesystem/path"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/frontseat-dev/frontseat/common/confine"
)

// Directory holds the root for one or more isolated process groups.
type Directory struct {
	filesystem.DirectoryCloser
	root string
	path *path.Builder
}

// Open resolves the physical directory once, for readiness and execution.
func Open(root string) (*Directory, error) {
	p, walker := path.EmptyBuilder.Join(path.NewAbsoluteScopeWalker(path.VoidComponentWalker))
	if err := path.Resolve(path.LocalFormat.NewParser(root), walker); err != nil {
		return nil, err
	}
	dir, err := filesystem.NewLocalDirectory(p)
	if err != nil {
		return nil, err
	}
	return &Directory{DirectoryCloser: dir, root: root, path: p}, nil
}

// Runner creates one process group per action.
func (d *Directory) Runner() pb.RunnerClient {
	b := &bridge{scratch: d.root}
	b.RunnerServer = runner.NewLocalRunner(d.DirectoryCloser, d.path, b.groupCommand, true)
	return b
}

func (b *bridge) groupCommand(ctx context.Context, args []string, root *path.Builder, wd path.Parser, search string) (*exec.Cmd, error) {
	cmd, err := runner.NewPlainCommandCreator(&syscall.SysProcAttr{Setpgid: true})(ctx, args, root, wd, search)
	if err != nil {
		return nil, err
	}
	b.command = cmd
	cmd.Cancel = func() error { return confine.SignalGroup(cmd.Process.Pid, syscall.SIGKILL) }
	if b.inputRoot != "" {
		if err := b.attach(cmd); err != nil {
			return nil, err
		}
	}
	return cmd, nil
}

// bridge calls the provider's runner directly, without a runner socket.
type bridge struct {
	pb.RunnerServer
	scratch   string
	command   *exec.Cmd
	inputRoot string
	recording
}

func (b *bridge) Run(ctx context.Context, r *pb.RunRequest, _ ...grpc.CallOption) (*pb.RunResponse, error) {
	// A successful shell can leave children running too. Stop the
	// group before the executor collects outputs or removes the tree.
	defer func() {
		if cmd := b.command; cmd != nil && cmd.Process != nil {
			_ = cmd.Cancel()
		}
	}()
	b.inputRoot = filepath.Join(b.scratch, r.InputRootDirectory)
	res, err := b.RunnerServer.Run(ctx, r)
	defer b.closeRecording()
	if err != nil {
		return nil, err
	}
	if err := b.finish(ctx, res); err != nil {
		return nil, err
	}
	return res, nil
}
func (b *bridge) CheckReadiness(ctx context.Context, r *pb.CheckReadinessRequest, _ ...grpc.CallOption) (*emptypb.Empty, error) {
	return b.RunnerServer.CheckReadiness(ctx, r)
}
