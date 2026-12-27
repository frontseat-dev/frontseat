// Package action configures Buildbarn processes for both execution modes.
package action

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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

// Readiness uses the same root as actions and requires no action environment.
func (d *Directory) Readiness() pb.RunnerServer {
	return runner.NewLocalRunner(d.DirectoryCloser, d.path, runner.NewPlainCommandCreator(nil), true)
}

// Runner creates one process group per action.
func (d *Directory) Runner(setup confine.Action) pb.RunnerClient {
	b := &bridge{scratch: d.root, setup: setup}
	b.RunnerServer = runner.NewLocalRunner(d.DirectoryCloser, d.path, b.groupCommand, setup.Home == "")
	return b
}

func (b *bridge) groupCommand(ctx context.Context, args []string, root *path.Builder, wd path.Parser, search string) (*exec.Cmd, error) {
	cmd, err := runner.NewPlainCommandCreator(&syscall.SysProcAttr{Setpgid: true})(ctx, args, root, wd, search)
	if err != nil {
		return nil, err
	}
	b.command = cmd
	cmd.Cancel = func() error { return confine.SignalGroup(cmd.Process.Pid, syscall.SIGKILL) }
	return cmd, nil
}

// bridge calls the provider's runner directly, without a runner socket.
type bridge struct {
	pb.RunnerServer
	scratch string
	setup   confine.Action
	command *exec.Cmd
}

func (b *bridge) Run(ctx context.Context, r *pb.RunRequest, _ ...grpc.CallOption) (*pb.RunResponse, error) {
	// A successful shell can leave children running too. Stop the
	// group before the executor collects outputs or removes the tree.
	defer func() {
		if cmd := b.command; cmd != nil && cmd.Process != nil {
			_ = cmd.Cancel()
		}
	}()
	a := b.setup
	if a.Home == "" {
		return b.RunnerServer.Run(ctx, r)
	}
	root := filepath.Join(b.scratch, r.InputRootDirectory)
	at, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer at.Close()
	if err := a.ClearReports(root); err != nil {
		return nil, err
	}
	for _, dir := range []string{a.Home, a.Temporary} {
		if err := at.MkdirAll(dir, 0700); err != nil {
			return nil, err
		}
	}
	env := r.EnvironmentVariables
	if env == nil {
		env = map[string]*pb.StringTemplate{}
		r.EnvironmentVariables = env
	}
	env["HOME"] = runner.NewPlainStringTemplate(filepath.Join(root, a.Home))
	env["TMPDIR"] = runner.NewPlainStringTemplate(filepath.Join(root, a.Temporary))
	for _, v := range a.Environment {
		if v.Parts == nil {
			delete(env, v.Name)
		} else {
			env[v.Name] = runner.NewPlainStringTemplate(strings.Join(v.Parts, root))
		}
	}
	env["PWD"] = runner.NewPlainStringTemplate(filepath.Join(root, r.WorkingDirectory))
	res, err := b.RunnerServer.Run(ctx, r)
	if err != nil {
		return nil, err
	}
	if a.SayRoot {
		log := filepath.Join(b.scratch, r.StdoutPath)
		out, err := os.ReadFile(log)
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(log, append([]byte(root+"\n"), out...), 0600); err != nil {
			return nil, err
		}
	}
	res.ExitCode = int64(a.MarkNoTests(root, int(res.ExitCode)))
	return res, nil
}
func (b *bridge) CheckReadiness(ctx context.Context, r *pb.CheckReadinessRequest, _ ...grpc.CallOption) (*emptypb.Empty, error) {
	return b.RunnerServer.CheckReadiness(ctx, r)
}
