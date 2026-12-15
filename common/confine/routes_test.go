package confine

import (
	"os"
	"path/filepath"
	"testing"
)

// A route's Unix socket is one any user may connect to: the sandbox that
// reaches it may run as another user than the one that listens, as each
// pod of a node-local claim does over Kubernetes (measured on tenant
// zero: a socket of one pod reached from another, as another user, where
// it is 0666). The directory it is in holds who reaches it. Without its
// chmod, a socket is as the umask leaves it (0755 under 022), and this
// fails.
func TestARoutesSocketIsOneAnyUserMayConnectTo(t *testing.T) {
	// A socket's path is short: macOS takes 104 bytes.
	dir, err := os.MkdirTemp("", "route")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	at := filepath.Join(dir, "socket")
	listener, err := listen("unix", at)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	info, err := os.Stat(at)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Type() != os.ModeSocket || info.Mode().Perm() != 0o666 {
		t.Errorf("a route's socket is %v, want a socket of 0666", info.Mode())
	}
	// A loopback port has no mode, and is listened on as it is.
	tcp, err := listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tcp.Close()
}
