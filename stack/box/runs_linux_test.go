package box

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A runner is known by the file the system says a process runs, and
// never by what the process says of itself: a process an action
// started that names itself as a sandbox's runner is named (its
// arguments are its own to write) is said nothing of, so that no action
// brings a stack to be refused. The control, where the test may make
// /bb (root, in a container that has none), is a process that runs
// /bb/frontseat-runner whatever it says of itself: it is said, by the
// digest of what it runs, still when another file was installed over
// its name since.
func TestAProcessIsARunnerByTheFileItRunsAndNotByWhatItSaysOfItself(t *testing.T) {
	shell, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "serve"), []byte("read line\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A shell that names itself as the runner is named, reading the
	// file "serve" of its directory, which waits for a line.
	posing := &exec.Cmd{Path: shell, Args: []string{served, "serve", "--listen", "/slot/listen"}, Dir: dir}
	held, err := posing.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := posing.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { held.Close(); posing.Wait() })
	said := func() string {
		out, err := exec.Command(shell, "-c", asked).Output()
		if err != nil {
			t.Fatalf("asking what runs here: %v", err)
		}
		return string(out)
	}
	if now := said(); strings.Contains(now, fmt.Sprintf("running %d ", posing.Process.Pid)) {
		t.Fatalf("a process that only says it is a runner is taken for one:\n%s", now)
	}

	if _, err := os.Lstat("/bb"); os.Getuid() != 0 || err == nil {
		t.Log("the control was not run: the test may not make /bb here")
		return
	}
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Skip("no sleep")
	}
	holds, err := os.ReadFile(sleep)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir("/bb", 0o755); err != nil {
		t.Fatal(err)
	}
	// /bb is this test's own: there was none, and it made it just above.
	t.Cleanup(func() { os.RemoveAll("/bb") })
	if err := os.WriteFile(served, holds, 0o755); err != nil {
		t.Fatal(err)
	}
	real := &exec.Cmd{Path: served, Args: []string{"sleep", "1000"}}
	if err := real.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { real.Process.Kill(); real.Wait() })
	digest := sha256.Sum256(holds)
	want := fmt.Sprintf("running %d %s %s unread\n", real.Process.Pid, served, hex.EncodeToString(digest[:]))
	if now := said(); !strings.Contains(now, want) {
		t.Fatalf("the control: a process that runs %s is not said as\n%sin\n%s", served, want, now)
	}
	if err := os.WriteFile(served+".next", []byte("another"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(served+".next", served); err != nil {
		t.Fatal(err)
	}
	if now := said(); !strings.Contains(now, want) {
		t.Fatalf("a runner whose file another was installed over is not said by what it runs:\n%s", now)
	}
}
