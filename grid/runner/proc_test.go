package runner

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

// process writes a process into a table of processes at proc, as
// /proc says one: its parent, and its one thread in a state.
func process(t *testing.T, proc string, pid, parent int, state string) {
	t.Helper()
	line := []byte(strconv.Itoa(pid) + " (x) " + state + " " + strconv.Itoa(parent) + " 0\n")
	task := filepath.Join(proc, strconv.Itoa(pid), "task", strconv.Itoa(pid))
	if err := os.MkdirAll(task, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, at := range []string{filepath.Join(proc, strconv.Itoa(pid), "stat"), filepath.Join(task, "stat")} {
		if err := os.WriteFile(at, line, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// A process that is alive as a pass of the runner's ending finds it is
// counted alive, though it dies as it is killed: it may have started
// another after the table was read, which only a pass after finds. The
// control is a pass that finds none alive, which counts none.
func TestAProcessFoundAliveKeepsTheRunnerEndingThoughItDiesAsItIsKilled(t *testing.T) {
	proc := t.TempDir()
	process(t, proc, 2, 1, "S")
	killed := 0
	alive := pass(proc, 1, func(pid int) {
		killed++
		// It forked a child after the table was read, and died at once.
		process(t, proc, pid, 1, "Z")
		process(t, proc, 3, 1, "S")
	})
	if alive != 1 || killed != 1 {
		t.Errorf("a pass killed %d and counted %d alive, want the one found alive", killed, alive)
	}
	process(t, proc, 3, 1, "Z")
	if alive := pass(proc, 1, func(int) {}); alive != 0 {
		t.Errorf("the control: a pass that found none alive counted %d", alive)
	}
}
