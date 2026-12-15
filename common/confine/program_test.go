package confine

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A service's program, told so by the services runner (Program), is
// what was prepared for it alone: a tool it names is one of its declared
// installs, and a path is beneath its prepared inputs. The controls are
// a prepared tool, which is run, and the same command told as no
// program, which runs what the image holds; and a program whose root
// says nothing of it is refused.
func TestAServiceProgramComesFromItsPreparedInputs(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, ".frontseat/mise/installs/probe/1/bin")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "probe"), []byte("#!/bin/sh\nprintf prepared"), 0755); err != nil {
		t.Fatal(err)
	}
	action := valid()
	action.Environment = []Variable{{Name: "PATH", Parts: []string{"", "/.frontseat/mise/installs/probe/1/bin:/usr/bin:/bin"}}}
	toldIn(t, root, encoded(t, action))
	for _, item := range []struct {
		word, want string
		allowed    bool
	}{{"probe", "probe", true}, {"env", "prepared tool", false}, {"/usr/bin/env", "prepared input", false}} {
		t.Run(item.word, func(t *testing.T) {
			t.Chdir(root)
			real, err := filepath.EvalSymlinks(root)
			if err != nil {
				t.Fatal(err)
			}
			a, err := prepare(told{root: real, up: ".", program: true, command: []string{item.word}})
			if item.allowed {
				if err != nil || filepath.Base(a.program) != item.want {
					t.Fatalf("prepared control: %q %v", a.program, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), item.want) {
				t.Fatalf("ambient program was not refused: %q %v", a.program, err)
			}
		})
	}
	t.Chdir(root)
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := prepare(told{root: real, up: ".", command: []string{"/usr/bin/env"}}); err != nil {
		t.Errorf("the control: a command told as no program was refused what the image holds: %v", err)
	}
	bare, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(bare)
	if _, err := prepare(told{root: bare, up: ".", program: true, command: []string{"probe"}}); err == nil || !strings.Contains(err.Error(), "says nothing") {
		t.Errorf("a program whose root says nothing of it was prepared: %v", err)
	}
}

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
