package confine

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

// ServiceProcess is the private argv[0] of the worker's child. It shares
// the daemon's executable and is never looked up on PATH.
const ServiceProcess = "frontseat:services"

// Services starts from the same program whose content keys the test.
func Services() (*exec.Cmd, error) {
	path, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(path)
	cmd.Args[0] = ServiceProcess
	return cmd, nil
}

// A service child writes one status byte before the test starts.
const (
	ServiceReady      byte = 1
	ServiceDarwin     byte = 2
	ApplicationFailed byte = 3
	ProbeFailed       byte = 4
)

// NativeApplication resolves the same prepared program the Linux confiner
// would start, without changing the service process's directory or environment.
func NativeApplication(root, dir string, args []string) (*exec.Cmd, error) {
	if len(args) == 0 || !filepath.IsLocal(dir) {
		return nil, fmt.Errorf("invalid application program")
	}
	here, err := filepath.EvalSymlinks(filepath.Join(root, dir))
	if err != nil {
		return nil, err
	}
	rel, err := filepath.Rel(root, here)
	if err != nil || !filepath.IsLocal(rel) {
		return nil, fmt.Errorf("application directory leaves its prepared root")
	}
	up, err := filepath.Rel(here, root)
	if err != nil {
		return nil, err
	}
	a, err := prepareAt(told{root: root, up: up, program: true, command: args}, here)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(a.program, a.command[1:]...)
	cmd.Args[0] = a.command[0]
	cmd.Dir = here
	cmd.Env = a.environment
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return cmd, nil
}
