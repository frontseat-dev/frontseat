package lifecycle

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	re "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"
	"google.golang.org/genproto/googleapis/bytestream"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/frontseat-dev/frontseat/build/grid/storage"
)

// Exercise the same process boundary as the CLI, with small data files.
func TestMain(m *testing.M) {
	if len(os.Args) == 5 && os.Args[1] == "daemon" && os.Args[2] == "action" && os.Args[3] == "--directory" {
		if err := LaunchAction(context.Background(), os.Args[4]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 5 && os.Args[1] == "daemon" && os.Args[2] == "storage" && os.Args[3] == "--state" {
		syscall.Umask(0002) // A group-writable default must still allow a restart.
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
		defer stop()
		if err := serveStorage(ctx, os.Args[4], 400*time.Millisecond, smallStorage); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	os.Exit(m.Run())
}

var smallStorage = storage.Size{Content: 24 << 20, Actions: 4 << 20, ContentIndex: 1 << 20, ActionIndex: 1 << 20}

func storageRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "store")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		deadline := time.Now().Add(10 * time.Second)
		for Held(dir) {
			if time.Now().After(deadline) {
				t.Errorf("storage still holds %s", dir)
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	return dir
}

func TestStorageRefusesAPublicDirectoryOrLink(t *testing.T) {
	root := storageRoot(t)
	public, link := filepath.Join(root, "public"), filepath.Join(root, "link")
	if err := os.Mkdir(public, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(public, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(root, link); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{public, link} {
		if err := privateStorage(dir); err == nil {
			t.Errorf("accepted %s", dir)
		}
	}
	if err := privateStorage(root); err != nil {
		t.Fatal(err)
	}
}

// Only the upgrade job supplies a base revision test binary. It must
// own the first cache and exit cleanly before this revision reopens it.
func TestCheckoutsShareStorageUntilTheLastDisconnectAndAcrossRestart(t *testing.T) {
	root := storageRoot(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	open := func() *Storage {
		t.Helper()
		client, err := OpenStorage(ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { client.Close() })
		return client
	}
	type opened struct {
		storage *Storage
		err     error
	}
	ready := make(chan opened, 1)
	go func() {
		client, err := OpenStorage(ctx, root)
		ready <- opened{client, err}
	}()
	first := open()
	other := <-ready
	if other.err != nil {
		t.Fatal(other.err)
	}
	second := other.storage
	t.Cleanup(func() { second.Close() })
	if err := serveStorage(ctx, root, time.Second, smallStorage); err == nil || !strings.Contains(err.Error(), "another") {
		t.Fatalf("duplicate owner: %v", err)
	}
	// Cross the chunking threshold so a restart also needs the mapping.
	blob := bytes.Repeat([]byte("compiled"), 128<<10)
	digest := storageDigest(blob)
	action := storageDigest([]byte("compile"))
	output := &re.ActionResult{OutputFiles: []*re.OutputFile{{Path: "output", Digest: digest}}}
	put := func() {
		t.Helper()
		if _, err := first.Actions.UpdateActionResult(ctx, &re.UpdateActionResultRequest{ActionDigest: action, ActionResult: output}); err != nil {
			t.Fatal(err)
		}
	}
	put()
	if _, err := second.Actions.GetActionResult(ctx, &re.GetActionResultRequest{ActionDigest: action}); status.Code(err) != codes.NotFound {
		t.Fatalf("missing artifact accepted: %v", err)
	}
	written, err := first.Content.BatchUpdateBlobs(ctx, &re.BatchUpdateBlobsRequest{Requests: []*re.BatchUpdateBlobsRequest_Request{{Digest: digest, Data: blob}}})
	if err != nil || len(written.Responses) != 1 || written.Responses[0].Status.GetCode() != 0 {
		t.Fatalf("write: %v %v", written, err)
	}
	put()
	read := func(client *Storage) {
		t.Helper()
		got, err := client.Actions.GetActionResult(ctx, &re.GetActionResultRequest{ActionDigest: action})
		if err != nil || len(got.OutputFiles) != 1 || !proto.Equal(got.OutputFiles[0], output.OutputFiles[0]) {
			t.Fatalf("action: %v %v", got, err)
		}
		files, err := client.Content.BatchReadBlobs(ctx, &re.BatchReadBlobsRequest{Digests: []*re.Digest{digest}})
		if err != nil || len(files.Responses) != 1 || !bytes.Equal(files.Responses[0].Data, blob) {
			t.Fatalf("content mismatch (%d responses): %v", len(files.GetResponses()), err)
		}
	}
	compressed, err := second.Streams.Read(ctx, &bytestream.ReadRequest{ResourceName: fmt.Sprintf("compressed-blobs/zstd/%s/%d", digest.Hash, digest.SizeBytes)})
	if err != nil {
		t.Fatal(err)
	}
	if part, err := compressed.Recv(); err != nil || len(part.GetData()) == 0 {
		t.Fatalf("compressed read: %v, %v", part, err)
	}
	first.Close()
	time.Sleep(700 * time.Millisecond)
	if !Held(root) {
		t.Fatal("owner exited while a checkout was connected")
	}
	read(second)
	second.Close()
	for Held(root) {
		select {
		case <-ctx.Done():
			t.Fatal("storage did not shut down")
		case <-time.After(20 * time.Millisecond):
		}
	}
	for _, name := range []string{"chunks/blocks", "chunks/index", "chunks/state", "mappings/blocks", "mappings/index", "mappings/state", "actions/blocks", "actions/index", "actions/state"} {
		info, err := os.Stat(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm()&0077 != 0 {
			t.Fatalf("%s is not private: %v", name, info.Mode())
		}
	}
	read(open())
}

func storageDigest(data []byte) *re.Digest {
	return &re.Digest{Hash: fmt.Sprintf("%x", sha256.Sum256(data)), SizeBytes: int64(len(data))}
}

func TestStorageNeverResizesALinkedFile(t *testing.T) {
	for _, link := range []struct {
		name string
		make func(string, string) error
	}{{"symlink", os.Symlink}, {"hardlink", os.Link}} {
		t.Run(link.name, func(t *testing.T) {
			root := storageRoot(t)
			original := filepath.Join(root, "other")
			if err := os.WriteFile(original, []byte("keep"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(filepath.Join(root, "chunks"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := link.make(original, filepath.Join(root, "chunks", "blocks")); err != nil {
				t.Fatal(err)
			}
			if err := serveStorage(t.Context(), root, time.Millisecond, smallStorage); err == nil {
				t.Fatal("accepted linked blocks")
			}
			if info, err := os.Stat(original); err != nil || info.Size() != 4 {
				t.Fatal("changed the original file")
			}
		})
	}
}

func TestStorageStopsWithAnUnfinishedUpload(t *testing.T) {
	root := storageRoot(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	child := exec.CommandContext(ctx, self, "daemon", "storage", "--state", root)
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- child.Wait() }()
	for !Held(root) {
		select {
		case err := <-ended:
			t.Fatalf("owner exited during startup: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
	client, err := OpenStorage(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	upload, err := client.Streams.Write(ctx)
	if err != nil {
		t.Fatal(err)
	}
	digest := storageDigest([]byte("whole"))
	name := fmt.Sprintf("uploads/4f5b821d-a70a-4d7e-91cb-5128a3b7cb75/blobs/%s/%d", digest.Hash, digest.SizeBytes)
	if err := upload.Send(&bytestream.WriteRequest{ResourceName: name, Data: []byte("wh")}); err != nil {
		t.Fatal(err)
	}
	// A completed unary RPC on this connection follows the stream's headers.
	if _, err := client.Content.FindMissingBlobs(ctx, &re.FindMissingBlobsRequest{BlobDigests: []*re.Digest{digest}}); err != nil {
		t.Fatal(err)
	}
	if err := child.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-ended:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("unfinished upload blocked shutdown")
	}
	if Held(root) {
		t.Fatal("owner left the directory locked")
	}
}

func TestStorageExplainsLongSocketPaths(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	_, err := OpenStorage(ctx, filepath.Join(t.TempDir(), strings.Repeat("x", 110)))
	if err == nil || !strings.Contains(err.Error(), "socket path") {
		t.Fatalf("want socket path diagnostic, got %v", err)
	}
}
