package tools

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/frontseat-dev/frontseat/build/engine/exec"
	"github.com/frontseat-dev/frontseat/build/engine/pins"
)

// NativeInstall selects only the locked version of an already installed
// host tool. Never ask a shell, shim or the daemon's PATH to resolve it.
func NativeInstall(lock []byte, tool, installed string) (string, string, error) {
	platform := strings.Replace(DaemonPlatform(), "darwin-", "macos-", 1)
	if err := pins.Locked(lock, tool, platform); err != nil {
		return "", "", err
	}
	versions, err := pins.Resolved(lock)
	if err != nil {
		return "", "", err
	}
	_, plain, ok := strings.Cut(tool, ":")
	if !ok {
		plain = tool
	}
	version := versions[plain]
	for _, part := range []string{installed, version} {
		if !filepath.IsLocal(part) || part == "." || filepath.Base(part) != part {
			return "", "", fmt.Errorf("mise.lock must pin one local version of %s", tool)
		}
	}
	data := os.Getenv("MISE_DATA_DIR")
	if data == "" {
		base := os.Getenv("XDG_DATA_HOME")
		if base == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				return "", "", err
			}
			base = filepath.Join(home, ".local", "share")
		}
		data = filepath.Join(base, "mise")
	}
	if !filepath.IsAbs(data) {
		return "", "", fmt.Errorf("mise's data directory must be absolute")
	}
	relative := filepath.Join(installed, version)
	tree := filepath.Join(data, "installs", relative)
	info, err := os.Lstat(tree)
	if err != nil || !info.IsDir() {
		return "", "", fmt.Errorf("run needs %s %s for %s at %s: run mise install in the repository", tool, version, platform, tree)
	}
	if _, err := exec.Within(filepath.Join(data, "installs"), tree); err != nil {
		return "", "", err
	}
	return tree, relative, nil
}
