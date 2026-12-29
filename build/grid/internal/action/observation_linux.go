//go:build frontseat_observation && (amd64 || arm64)

package action

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"syscall"

	pb "github.com/buildbarn/bb-remote-execution/pkg/proto/runner"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/structpb"
)

// This experimental recorder only produces diagnostics. It does not establish
// complete input coverage and must never supply a cache observation.
const (
	reportKey   = "frontseat.filesystem.v1"
	helperName  = "frontseat-observe-child"
	reportLimit = 64 << 10
)

// Use a separate parent per invocation. Its wait loop cannot reap another
// action's children, and Buildbarn retains ownership of the command's Wait.
func init() {
	if os.Args[0] != helperName {
		return
	}
	if len(os.Args) < 4 {
		os.Exit(125)
	}
	fd := 3
	syscall.CloseOnExec(fd)
	code, report, err := trace(os.Args[1], os.Args[2], os.Args[3:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "frontseat recorder:", err)
		os.Exit(125)
	}
	// A normal command exit must have its own acknowledgement, even
	// when the report was too large. Recorder errors send nothing.
	packet := []byte{byte(code)}
	if code == 0 && report != nil {
		if data, err := proto.Marshal(report); err == nil && len(data) <= reportLimit {
			packet = append(packet, data...)
		}
	}
	if n, err := syscall.Write(fd, packet); err != nil || n != len(packet) {
		os.Exit(125)
	}
	os.Exit(code)
}

type recording struct {
	reader, writer *os.File
}

func (b *bridge) attach(cmd *exec.Cmd) error {
	if len(cmd.ExtraFiles) != 0 {
		return fmt.Errorf("cannot record a command with inherited descriptors")
	}
	pair, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_DGRAM|syscall.SOCK_NONBLOCK|syscall.SOCK_CLOEXEC, 0)
	if err != nil {
		return err
	}
	b.reader = os.NewFile(uintptr(pair[0]), "observation reader")
	b.writer = os.NewFile(uintptr(pair[1]), "observation writer")
	cmd.ExtraFiles = []*os.File{b.writer}
	cmd.Args = append([]string{helperName, b.inputRoot, cmd.Path}, cmd.Args...)
	cmd.Path = "/proc/self/exe"
	return nil
}

func (r *recording) closeRecording() {
	if r.reader != nil {
		r.reader.Close()
		r.writer.Close()
	}
}

func (r *recording) finish(ctx context.Context, res *pb.RunResponse) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// Read a single bounded datagram without waiting for a failed helper.
	buf := make([]byte, reportLimit+2)
	if r.reader == nil {
		return fmt.Errorf("missing recorder channel")
	}
	n, _, err := syscall.Recvfrom(int(r.reader.Fd()), buf, syscall.MSG_DONTWAIT)
	if err != nil || n < 1 || n > reportLimit+1 || int64(buf[0]) != res.ExitCode {
		return fmt.Errorf("recorder did not confirm a normal command exit (status %d)", res.ExitCode)
	}
	if n == 1 || res.ExitCode != 0 {
		return nil
	}
	var report structpb.Struct
	if proto.Unmarshal(buf[1:n], &report) != nil || report.Fields[reportKey].GetStructValue() == nil {
		return fmt.Errorf("invalid filesystem report")
	}
	item, err := anypb.New(&report)
	if err != nil {
		return err
	}
	res.ResourceUsage = append(res.ResourceUsage, item)
	return nil
}
