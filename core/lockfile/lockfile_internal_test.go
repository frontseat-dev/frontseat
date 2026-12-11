package lockfile

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// A lock let go of is free at once, though a program this process
// started still has its file open, as one forked while it was held has
// until it executes. The program is handed the lock's own open file
// (ExtraFiles) and keeps it, so that the moment between fork and exec
// lasts as long as the test needs. Control: the same program beside the
// lock while it is still held, which is refused.
func TestALockLetGoOfIsFreeThoughAProgramStartedHasItsFileOpen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lock")
	lock, held, err := Try(path)
	if err != nil || held {
		t.Fatalf("a lock no one holds: held %v, %v", held, err)
	}
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Fatal(err)
	}
	program := exec.Command(sleep, "60")
	program.ExtraFiles = []*os.File{lock.file}
	if err := program.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		_ = program.Wait()
	}()
	t.Cleanup(func() {
		_ = program.Process.Kill()
		<-ended
	})
	if _, held, err := Try(path); err != nil || !held {
		t.Fatalf("the control: a lock still held, beside a program that has its file open: held %v, %v", held, err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	again, held, err := Try(path)
	if err != nil || held {
		t.Fatalf("a lock let go of, beside a program that has its file open: held %v, %v; want it free", held, err)
	}
	again.Close()
	// The program had the file open throughout: it is running still.
	select {
	case <-ended:
		t.Fatal("the program that has the lock's file open ended before the lock was taken again")
	default:
	}
}
