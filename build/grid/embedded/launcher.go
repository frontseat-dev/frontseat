package embedded

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"

	pb "github.com/buildbarn/bb-remote-execution/pkg/proto/runner"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/encoding/protodelim"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/frontseat-dev/frontseat/build/grid/internal/action"
	"github.com/frontseat-dev/frontseat/build/grid/internal/protocol"
)

// A child of the FUSE server can block in exec closing descriptors on
// the mount while vfork suspends the server. Start the launcher before
// opening any command files. Only the launcher touches the mount.
type launcher struct{ root string }

func (l launcher) CheckReadiness(context.Context, *pb.CheckReadinessRequest, ...grpc.CallOption) (*emptypb.Empty, error) {
	return &emptypb.Empty{}, nil
}

func (l launcher) Run(ctx context.Context, request *pb.RunRequest, _ ...grpc.CallOption) (*pb.RunResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	exe := "/proc/self/exe"
	if runtime.GOOS == "darwin" {
		path, err := os.Executable()
		if err != nil {
			return nil, err
		}
		exe = path
	}
	cmd := exec.Command(exe, "daemon", "action", "--directory", l.root)
	// The parent owns telemetry and the command environment comes from
	// the request. The helper needs no credentials or host configuration.
	cmd.Env = []string{"OTEL_SDK_DISABLED=true"}
	pipe, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	defer pipe.Close()
	var output, diagnostics bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &diagnostics
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	// EOF after the request cancels the action, including on daemon death.
	stop := context.AfterFunc(ctx, func() { pipe.Close() })
	defer stop()
	_, sendErr := protodelim.MarshalTo(pipe, request)
	if sendErr != nil {
		pipe.Close()
	}
	err = cmd.Wait()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, fmt.Errorf("embedded launcher: %w: %s", err, diagnostics.String())
	}
	if sendErr != nil {
		return nil, sendErr
	}
	reply := &pb.RunResponse{}
	if err := proto.Unmarshal(output.Bytes(), reply); err != nil {
		return nil, err
	}
	return reply, nil
}

// Launch runs one request for the daemon. Its output stream carries
// only the runner response. Command logs belong to the build directory.
func Launch(ctx context.Context, root string) error {
	in := bufio.NewReader(os.Stdin)
	req := &pb.RunRequest{}
	if err := (protodelim.UnmarshalOptions{MaxSize: protocol.MessageLimit}).UnmarshalFrom(in, req); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() { _, _ = in.ReadByte(); cancel() }()
	dir, err := action.Open(root)
	if err != nil {
		return err
	}
	defer dir.Close()
	reply, err := dir.Runner().Run(ctx, req)
	if err != nil {
		return err
	}
	raw, err := proto.Marshal(reply)
	if err != nil {
		return err
	}
	_, err = os.Stdout.Write(raw)
	return err
}
