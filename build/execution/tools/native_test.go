package tools

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeInstallRequiresAnExactHostPin(t *testing.T) {
	data := t.TempDir()
	t.Setenv("MISE_DATA_DIR", data)
	platform := strings.Replace(DaemonPlatform(), "darwin-", "macos-", 1)
	lock := func(version, os string) []byte {
		return []byte(fmt.Sprintf("[[tools.\"http:demo\"]]\nversion = %q\n[tools.\"http:demo\".\"platforms.%s\"]\nchecksum = 'sha256:test'\n", version, os))
	}
	installed := filepath.Join(data, "installs", "http-demo", "1.2.3")
	if err := os.MkdirAll(installed, 0o755); err != nil {
		t.Fatal(err)
	}
	got, relative, err := NativeInstall(lock("1.2.3", platform), "demo", "http-demo")
	if err != nil || got != installed || relative != filepath.Join("http-demo", "1.2.3") {
		t.Fatalf("locked host tool: %s %s %v", got, relative, err)
	}
	for _, l := range [][]byte{lock("1.2.3", "other"), lock("1.2.4", platform), lock("../1.2.3", platform), lock("..", platform)} {
		if _, _, err := NativeInstall(l, "demo", "http-demo"); err == nil {
			t.Fatalf("accepted %s", l)
		}
	}
	if err := os.Symlink(installed, filepath.Join(filepath.Dir(installed), "latest")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := NativeInstall(lock("latest", platform), "demo", "http-demo"); err == nil {
		t.Fatal("accepted a movable alias")
	}
}

func TestHostAndWorkerUseMiseLockPlatformNames(t *testing.T) {
	for _, tc := range []struct{ family, isa, want string }{
		{"darwin", "aarch64", "macos-arm64"}, {"darwin", "x86-64", "macos-x64"}, {"linux", "aarch64", "linux-arm64"}, {"linux", "x86-64", "linux-x64"},
	} {
		p := &Provisioner{Platform: map[string]string{"OSFamily": tc.family, "ISA": tc.isa}}
		if got := p.platformName(); got != tc.want {
			t.Errorf("got %s, want %s", got, tc.want)
		}
	}
}
