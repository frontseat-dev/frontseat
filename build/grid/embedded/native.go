package embedded

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"

	pb "github.com/buildbarn/bb-remote-execution/pkg/proto/runner"
	"github.com/frontseat-dev/frontseat/build/grid/internal/action"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/emptypb"
)

// NativeRunnerProcess is the private worker entry point used by the grid launcher.
const NativeRunnerProcess = "frontseat:native-runner-v2"

// ServeNative connects the same per-attempt runner to bb_worker over its
// private Unix socket. Only trusted single-user workers should opt in.
func ServeNative(ctx context.Context) error {
	home, err := os.Getwd()
	if err != nil {
		return err
	}
	info, err := os.Stat(home)
	if err != nil {
		return err
	}
	if info.Mode().Perm()&0077 != 0 {
		return fmt.Errorf("native worker directory must be private")
	}
	root := filepath.Join(home, "native")
	dir, err := action.Open(root)
	if err != nil {
		return err
	}
	defer dir.Close()
	listener, err := net.Listen("unix", filepath.Join(home, "services.sock"))
	if err != nil {
		return err
	}
	defer listener.Close()
	server := grpc.NewServer(grpc.WaitForHandlers(true))
	pb.RegisterRunnerServer(server, &nativeWorker{dir: dir, root: root})
	stopped := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { server.Stop(); close(stopped) })
	defer func() {
		if stop() {
			server.Stop()
		} else {
			<-stopped
		}
	}()
	return server.Serve(listener)
}

type nativeWorker struct {
	pb.UnimplementedRunnerServer
	dir  *action.Directory
	root string
}

func nativeInput(root, name string) error {
	if !filepath.IsLocal(name) || filepath.Clean(name) != name || name == "." {
		return fmt.Errorf("invalid worker input directory")
	}
	for _, part := range strings.Split(name, "/") {
		root = filepath.Join(root, part)
		info, err := os.Lstat(root)
		if err != nil || !info.IsDir() {
			return fmt.Errorf("invalid worker input directory")
		}
	}
	return nil
}
func (w *nativeWorker) Run(ctx context.Context, r *pb.RunRequest) (*pb.RunResponse, error) {
	if err := nativeInput(w.root, r.InputRootDirectory); err != nil {
		return nil, err
	}
	s := serviceRunner{RunnerClient: w.dir.Runner(), root: w.root}
	return s.Run(ctx, r)
}
func (w *nativeWorker) CheckReadiness(ctx context.Context, r *pb.CheckReadinessRequest) (*emptypb.Empty, error) {
	return w.dir.Runner().CheckReadiness(ctx, r)
}
