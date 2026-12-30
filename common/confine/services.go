package confine

import (
	"os"
	"os/exec"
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
	ServiceReady  byte = 1
	ServiceDarwin byte = 2
)
