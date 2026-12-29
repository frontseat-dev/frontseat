package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	re "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"
	"google.golang.org/genproto/googleapis/bytestream"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"github.com/frontseat-dev/frontseat/build/daemon/service"
)

// LaunchAction is the private daemon action entry point.
func LaunchAction(ctx context.Context, directory string) error {
	return service.LaunchAction(ctx, directory)
}

// Storage holds a connection for the lifetime of one checkout daemon.
// The owner serves local storage only. It has no execution endpoint.
type Storage struct {
	Content re.ContentAddressableStorageClient
	Actions re.ActionCacheClient
	Streams bytestream.ByteStreamClient
	conn    *grpc.ClientConn
}

func (s *Storage) Close() error { return s.conn.Close() }

// OpenStorage connects to the storage owner, starting the same program
// when necessary. The caller supplies a private, layout-specific path
// outside the checkout, shared by daemons in the same trust boundary.
func OpenStorage(ctx context.Context, state string) (*Storage, error) {
	if len(filepath.Join(state, storageSocket)) >= len(syscall.RawSockaddrUnix{}.Path) {
		return nil, fmt.Errorf("local cache socket path is too long under %s, use a shorter XDG_CONFIG_HOME", state)
	}
	if err := privateStorage(state); err != nil {
		return nil, err
	}
	conn, err := grpc.NewClient("passthrough:///storage",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithIdleTimeout(0),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			return connectStorage(ctx, state)
		}))
	if err != nil {
		return nil, err
	}
	storage := &Storage{Content: re.NewContentAddressableStorageClient(conn), Actions: re.NewActionCacheClient(conn), Streams: bytestream.NewByteStreamClient(conn), conn: conn}
	ready, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	// A server that began idle shutdown just as we connected may
	// accept the connection and close it before replying to our probe.
	for {
		_, err := storage.Content.FindMissingBlobs(ready, &re.FindMissingBlobsRequest{DigestFunction: re.DigestFunction_SHA256}, grpc.WaitForReady(true))
		if err == nil {
			return storage, nil
		}
		if status.Code(err) == codes.Unavailable && ready.Err() == nil {
			select {
			case <-time.After(20 * time.Millisecond):
				continue
			case <-ready.Done():
				err = ready.Err()
			}
		}
		conn.Close()
		return nil, fmt.Errorf("open local storage at %s: %w", state, err)
	}
}

func connectStorage(ctx context.Context, state string) (net.Conn, error) {
	path := filepath.Join(state, storageSocket)
	var dial net.Dialer
	var ended <-chan error
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if Held(state) {
			conn, err := dial.DialContext(ctx, "unix", path)
			if err == nil {
				return conn, nil
			}
			if !errors.Is(err, syscall.ENOENT) && !errors.Is(err, syscall.ECONNREFUSED) {
				return nil, err
			}
		} else if ended == nil {
			self, err := os.Executable()
			if err != nil {
				return nil, err
			}
			child := exec.Command(self, "daemon", "storage", "--state", state)
			child.Dir = state
			child.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
			if err := child.Start(); err != nil {
				return nil, err
			}
			done := make(chan error, 1)
			go func() { done <- child.Wait() }()
			ended = done
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case err := <-ended:
			// Another checkout may have won the race to take the lock.
			if err != nil && !Held(state) {
				return nil, fmt.Errorf("start local storage: %w", err)
			}
			ended = nil
		case <-time.After(20 * time.Millisecond):
		}
	}
}
