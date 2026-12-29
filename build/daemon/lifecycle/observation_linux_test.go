//go:build frontseat_observation && (arm64 || amd64)

package lifecycle

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	re "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"google.golang.org/protobuf/types/known/structpb"
)

func TestLinuxRunnerObservations(t *testing.T) {
	ctx, grid, storage := embeddedExecutor(t)
	t.Run("staged and created paths", func(t *testing.T) {
		rec := tracetest.NewSpanRecorder()
		provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec))
		ctx, span := provider.Tracer("test").Start(ctx, "build")
		defer span.End()
		action := embeddedShell(t, `test ! -e new; cat "$PWD/./config" > new; cat new`, "config")
		for _, warm := range []bool{false, true} {
			rec.Reset()
			result, err := grid.Execute(ctx, action)
			if err != nil || result.Cached != warm || result.Observation != nil || string(result.Stdout) != "config" {
				t.Fatalf("warm=%t, result=%+v, err=%v", warm, result, err)
			}
			counts := map[string]int64{}
			for _, ended := range rec.Ended() {
				for _, attr := range ended.Attributes() {
					if strings.HasPrefix(string(attr.Key), "filesystem.") {
						counts[string(attr.Key)] = attr.Value.AsInt64()
					}
				}
			}
			if warm && len(counts) != 0 {
				t.Fatalf("cached result repeated diagnostics: %v", counts)
			}
			if !warm && (counts["filesystem.staged"] < 1 || counts["filesystem.unstaged"] < 1 || counts["filesystem.missing"] < 1) {
				t.Fatalf("incomplete diagnostics: %v", counts)
			}
		}
	})
	t.Run("independent reports", func(t *testing.T) {
		for _, name := range []string{"first", "second"} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				dir := "src-" + name
				file := dir + "/data"
				a := embeddedShell(t, fmt.Sprintf("test ! -e %s/optional; ls %s >/dev/null; cat %s; true", dir, dir, file), file)
				for _, warm := range []bool{false, true} {
					r, e := grid.Execute(ctx, a)
					if e != nil {
						t.Fatal(e)
					}
					if r.ExitCode != 0 || string(r.Stdout) != file || r.Cached != warm || r.Observation != nil {
						t.Fatalf("exit=%d stdout=%q stderr=%q cached=%t", r.ExitCode, r.Stdout, r.Stderr, r.Cached)
					}
					report := embeddedReport(t, ctx, storage, r.Action.Hash, r.Action.Size)
					for event, path := range map[string]string{"opened": file, "missing": dir + "/optional", "listed": dir} {
						found := false
						for _, v := range report.Fields[event].GetListValue().GetValues() {
							p := v.GetStringValue()
							if strings.HasPrefix(p, "src-") && !strings.HasPrefix(p, dir) {
								t.Fatalf("foreign action path %q", p)
							}
							found = found || p == path
						}
						if !found {
							t.Errorf("missing %s %q in %v", event, path, report)
						}
					}
				}
			})
		}
	})
	t.Run("failure", func(t *testing.T) {
		r, e := grid.Execute(ctx, embeddedShell(t, "exit 7", "failed"))
		if e != nil || r.ExitCode != 7 || r.Kept != nil {
			t.Fatalf("exit=%d kept=%v err=%v", r.ExitCode, r.Kept, e)
		}
	})
	t.Run("cancel", func(t *testing.T) {
		// A child keeps the write end open. EOF proves the child exited,
		// independently of what the parent returned on cancellation.
		name := filepath.Join(t.TempDir(), "child")
		if err := syscall.Mkfifo(name, 0600); err != nil {
			t.Fatal(err)
		}
		reader, err := os.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer reader.Close()
		short, stop := context.WithCancel(ctx)
		defer stop()
		a := embeddedShell(t, `(printf x; exec sleep 30) > "$CHILD" & wait`, "cancelled")
		a.Environment["CHILD"] = name
		done := make(chan error, 1)
		go func() {
			r, e := grid.Execute(short, a)
			if e == nil || short.Err() == nil || r.Kept != nil {
				done <- fmt.Errorf("cancelled: kept=%v err=%v", r.Kept, e)
				return
			}
			done <- nil
		}()
		until := time.Now().Add(5 * time.Second)
		var buf [1]byte
		for {
			if n, err := syscall.Read(int(reader.Fd()), buf[:]); n == 1 {
				break
			} else if err != nil && err != syscall.EAGAIN || time.Now().After(until) {
				t.Fatalf("child did not start: %v", err)
			}
			time.Sleep(10 * time.Millisecond)
		}
		stop()
		select {
		case e := <-done:
			if e != nil {
				t.Fatal(e)
			}
		case <-time.After(time.Until(until)):
			t.Fatal("command did not stop on cancellation")
		}
		for time.Now().Before(until) {
			n, err := syscall.Read(int(reader.Fd()), buf[:])
			if n == 0 && err == nil {
				return
			}
			if err != syscall.EAGAIN {
				t.Fatalf("child still holds pipe after cancellation: %v", err)
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("child still holds pipe after cancellation")
	})
}

func embeddedReport(t *testing.T, ctx context.Context, storage *Storage, hash string, size int64) *structpb.Struct {
	t.Helper()
	result, e := re.NewActionCacheClient(storage.conn).GetActionResult(ctx, &re.GetActionResultRequest{ActionDigest: &re.Digest{Hash: hash, SizeBytes: size}})
	if e != nil {
		t.Fatal(e)
	}
	var report *structpb.Struct
	for _, item := range result.GetExecutionMetadata().GetAuxiliaryMetadata() {
		var s structpb.Struct
		if item.MessageIs(&s) && item.UnmarshalTo(&s) == nil {
			report = s.Fields["frontseat.filesystem.v1"].GetStructValue()
		}
	}
	if report == nil {
		t.Fatal("no filesystem report")
	}
	return report
}
