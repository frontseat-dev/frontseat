package lifecycle

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	re "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"

	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/reapi"
	"github.com/frontseat-dev/frontseat/build/execution/reapi/reapitest"
)

func TestRemoteOutputsUseLocalStorageOnlyWhileReadable(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	remote := &reapitest.Keeping{Checking: true}
	address := remote.Serve(t)
	state := storageRoot(t)
	connect := func(instance string) *reapi.Grid {
		g, err := reapi.Dial(ctx, reapi.Config{Address: address, Instance: instance})
		if err != nil {
			t.Fatal(err)
		}
		g.CacheOutputs(func(ctx context.Context) (*grpc.ClientConn, error) {
			s, err := OpenStorage(ctx, state)
			if err != nil {
				return nil, err
			}
			return s.conn, nil
		})
		t.Cleanup(func() { g.Close() })
		return g
	}
	a := execution.Action{Root: t.TempDir(), Arguments: []string{"remote-only"}, Written: map[string]execution.Written{"input": {Content: []byte("input")}}}
	first := connect("one")
	ran, err := first.Execute(ctx, a)
	if err != nil {
		t.Fatal(err)
	}
	data := []byte("artifact from remote execution")
	out := remote.Holds(data)
	log := remote.Holds([]byte("printed"))
	remote.Keep("one", ran.Action.Hash, &re.ActionResult{StdoutDigest: log, OutputFiles: []*re.OutputFile{{Path: "result", Digest: out, IsExecutable: true}}})
	fetch := func(g *reapi.Grid, f execution.Held) error {
		into := filepath.Join(t.TempDir(), "result")
		if err := g.Materialize(ctx, f, into); err != nil {
			return err
		}
		if got, err := os.ReadFile(into); err != nil || string(got) != string(data) {
			t.Fatalf("file %q %v", got, err)
		}
		if info, err := os.Stat(into); err != nil || info.Mode()&0111 == 0 {
			t.Fatal("lost executable bit")
		}
		return nil
	}
	read := func(g *reapi.Grid, want int64) execution.Held {
		before := remote.Downloaded.Load()
		r, err := g.Execute(ctx, a)
		if err != nil || !r.Cached || string(r.Stdout) != "printed" {
			t.Fatalf("remote result %+v %v", r, err)
		}
		file := r.Outputs["result"]
		if err := fetch(g, file); err != nil {
			t.Fatal(err)
		}
		got := remote.Downloaded.Load() - before
		t.Logf("remote payload %d bytes", got)
		if got != want {
			t.Fatalf("remote payload %d want %d", got, want)
		}
		return file
	}
	read(first, int64(len(data))+log.SizeBytes)
	stop := func(g *reapi.Grid) {
		t.Helper()
		if err := g.Close(); err != nil {
			t.Fatal(err)
		}
		for Held(state) {
			select {
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			case <-time.After(20 * time.Millisecond):
			}
		}
	}
	stop(first)
	warm := connect("one")
	looked, _, _ := remote.Asked()
	file := read(warm, 2)
	if after, _, _ := remote.Asked(); len(after) <= len(looked) {
		t.Fatal("bypassed remote action lookup")
	}
	stop(warm)
	// Remove only the test CAS. Its action-cache references remain,
	// forcing completeness checks to detect the local eviction.
	if err := os.Rename(filepath.Join(state, "chunks"), filepath.Join(state, "evicted")); err != nil {
		t.Fatal(err)
	}
	warm = connect("one")
	read(warm, int64(len(data))+log.SizeBytes)
	read(warm, 2)
	before := remote.Downloaded.Load()
	if err := fetch(connect("two"), file); err != nil || remote.Downloaded.Load()-before != int64(len(data)) {
		t.Fatalf("another instance reused local bytes: %v", err)
	}
	unavailable, err := reapi.Dial(ctx, reapi.Config{Address: address, Instance: "one"})
	if err != nil {
		t.Fatal(err)
	}
	defer unavailable.Close()
	unavailable.CacheOutputs(func(context.Context) (*grpc.ClientConn, error) { return nil, errors.New("disk unavailable") })
	read(unavailable, int64(len(data))+log.SizeBytes)
	for _, wrong := range [][]byte{nil, []byte("!"), []byte("too much")} {
		remote.RangeResponse.Store(&wrong)
		if err := fetch(warm, file); err == nil {
			t.Fatalf("trusted range response %q for file", wrong)
		}
		if _, err := warm.Execute(ctx, a); err == nil {
			t.Fatalf("trusted range response %q for stdout", wrong)
		}
	}
	remote.RangeResponse.Store(nil)
	read(warm, 2)
	remote.LetGo(storageDigest([]byte("input")))
	a.Fresh = true
	if fresh, err := warm.Execute(ctx, a); err != nil || fresh.Cached {
		t.Fatalf("fresh after eviction: %+v %v", fresh, err)
	}
	if _, ran, skip := remote.Asked(); len(ran) != 2 || !skip[1] {
		t.Fatalf("remote execution %v %v", ran, skip)
	}
	remote.FailReading(out, codes.PermissionDenied)
	if err := fetch(warm, file); err == nil {
		t.Fatal("served a refused file")
	}
	remote.LetGo(out)
	if err := fetch(warm, file); !errors.Is(err, execution.ErrNotKept) {
		t.Fatalf("served an evicted file: %v", err)
	}
}
