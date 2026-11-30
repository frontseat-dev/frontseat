package fix_test

import (
	"context"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/source/sourcetest"
	"github.com/frontseat-dev/frontseat/build/engine/exec"
	"github.com/frontseat-dev/frontseat/build/engine/exec/fix"
	"github.com/frontseat-dev/frontseat/build/engine/exec/tools"
)

// A fix runs where the daemon is, where no root is fixed: one whose
// command names the grid's root is refused, naming it. The control is
// the same fix naming none, which runs.
func TestAFixThatNamesTheGridsRootIsRefused(t *testing.T) {
	fixed := func(arguments ...string) error {
		snapshot := sourcetest.Taken(t, map[string]string{"app/f.txt": "before\n"})
		_, err := fix.Runner{Tools: &tools.Provisioner{Root: exec.HeldRoot}, Kept: t.TempDir()}.Run(context.Background(), snapshot, appFix(arguments...))
		return err
	}
	if err := fixed("sh", "-c", "echo "+exec.HeldRoot+" > f.txt"); err == nil || !strings.Contains(err.Error(), exec.HeldRoot) {
		t.Errorf("a fix naming the grid's root: %v, want it refused naming the root", err)
	}
	if err := fixed("sh", "-c", "echo after > f.txt"); err != nil {
		t.Errorf("the control: a fix naming no root: %v", err)
	}
}
