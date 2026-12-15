package given

import (
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"

	"github.com/frontseat-dev/frontseat/common/confine"
)

// The test binary is, where a test runs it so, the confiner a runner
// starts around an action's command, or a parent that keeps what its
// command left beneath it and waits on its command alone, as the
// confiner once did.
func TestMain(m *testing.M) {
	switch os.Getenv("FRONTSEAT_GIVEN_AS") {
	case "confiner":
		os.Clearenv()
		confine.Run()
	case "waiting on its command alone":
		os.Exit(waitingOnItsCommandAlone(os.Args[1:]))
	}
	os.Exit(m.Run())
}

// waitingOnItsCommandAlone runs a command beneath it, a subreaper, and
// waits on it alone: what falls to it is reaped by no one meanwhile.
func waitingOnItsCommandAlone(command []string) int {
	if _, _, e := syscall.RawSyscall(syscall.SYS_PRCTL, 36, 1, 0); e != 0 { // PR_SET_CHILD_SUBREAPER
		return 125
	}
	child, err := syscall.ForkExec(command[0], command, &syscall.ProcAttr{Env: []string{"PATH=/usr/bin:/bin"}, Files: []uintptr{0, 1, 2}})
	if err != nil {
		return 126
	}
	var status syscall.WaitStatus
	for {
		if _, err := syscall.Wait4(child, &status, 0, nil); err != syscall.EINTR {
			return status.ExitStatus()
		}
	}
}

// The probe's step Reaped tells what reaps an orphan as it ends from
// what does not: run by the confiner, which does, it says so. The
// control is the same step beneath a parent that waits on its command
// alone, a subreaper as the confiner is, which it says keeps the orphan
// until the action ends.
func TestTheProbeTellsAnOrphanReapedAsItEndsFromOneThatStays(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	for as, want := range map[string]string{
		"confiner":                     "an orphan is reaped as it ends",
		"waiting on its command alone": "an orphan stays until the action ends",
	} {
		command := Reaped.Command
		if as == "confiner" {
			command = confine.Command(self, root, ".", map[string]string{"PATH": "/usr/bin:/bin"}, Reaped.Command)
		} else {
			command = append([]string{self}, command...)
		}
		run := exec.Command(command[0], command[1:]...)
		run.Dir = root
		run.Env = []string{"FRONTSEAT_GIVEN_AS=" + as}
		out, err := run.CombinedOutput()
		if got := strings.TrimSpace(string(out)); err != nil || got != want {
			t.Errorf("the step run %s said %q (%v), want %q", as, got, err, want)
		}
	}
}
