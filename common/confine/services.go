package confine

import (
	"fmt"
	"os"
	"path/filepath"
)

// Services locates the optional companion next to the trusted CLI. The
// working directory and the test's PATH must never select a runner.
func Services() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return "", err
	}
	file := filepath.Join(filepath.Dir(exe), "frontseat-services")
	if info, err := os.Lstat(file); err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return "", fmt.Errorf("container services require frontseat-services beside frontseat")
	}
	return file, nil
}
