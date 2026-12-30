package embedded

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	pb "github.com/buildbarn/bb-remote-execution/pkg/proto/runner"
	"google.golang.org/grpc"
)

type testWorker struct {
	pb.RunnerClient
	started bool
	stop    context.CancelFunc
}

func (w *testWorker) Run(ctx context.Context, _ *pb.RunRequest, _ ...grpc.CallOption) (*pb.RunResponse, error) {
	w.started = true
	if w.stop != nil {
		w.stop()
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return &pb.RunResponse{ExitCode: 3}, nil
}

func TestServiceRunnerFollowsBuildbarnRun(t *testing.T) {
	for _, tt := range []struct {
		name, script          string
		started, fail, cancel bool
	}{
		{"finished", `printf '\001'; cat >/dev/null; touch removed`, true, false, false},
		{"cancelled", `printf '\001'; cat >/dev/null; touch removed`, true, true, true},
		{"setup failed", `touch removed; exit 1`, false, true, false},
		{"cleanup failed", `printf '\001'; cat >/dev/null; touch removed; exit 1`, true, true, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			w := &testWorker{}
			if tt.cancel {
				w.stop = cancel
			}
			root := t.TempDir()
			s := serviceRunner{RunnerClient: w, root: root}
			got, err := s.run(ctx, &pb.RunRequest{}, exec.Command("/bin/sh", "-c", tt.script))
			if (err != nil) != tt.fail || w.started != tt.started || (!tt.fail && got.GetExitCode() != 3) {
				t.Fatalf("started=%v result=%v err=%v", w.started, got, err)
			}
			if _, err := os.Stat(filepath.Join(root, "removed")); err != nil {
				t.Fatal(err)
			}
		})
	}
}
