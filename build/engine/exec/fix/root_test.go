package fix_test

import (
	"context"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/engine/source/sourcetest"
	"github.com/frontseat-dev/frontseat/build/engine/exec"
	"github.com/frontseat-dev/frontseat/build/engine/exec/fix"
	"github.com/frontseat-dev/frontseat/build/engine/exec/tools"
	"github.com/frontseat-dev/frontseat/build/engine/model"
	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
)

// A fix runs where the daemon is, where no root is fixed: one whose
// command names the grid's root is refused, naming it. The control is
// the same fix naming none, which runs.
func TestAFixThatNamesTheGridsRootIsRefused(t *testing.T) {
	fixed := func(arguments ...string) error {
		snapshot := sourcetest.Taken(t, map[string]string{"app/f.txt": "before\n"})
		action := plan.Action{
			Label:       model.Label{Path: "app", Plugin: "custom", Name: "own"},
			ProjectRoot: "app",
			Sources:     []pattern.Group{{Directory: "app", Patterns: []string{"f.txt"}}},
			Declared:    &pluginv1.Action{Name: "own", Kind: &pluginv1.Action_Check{Check: &pluginv1.Check{Fix: &pluginv1.Command{Arguments: arguments}, Rewrites: []string{"f.txt"}}}, Command: &pluginv1.Command{Arguments: []string{"true"}}},
		}
		_, err := fix.Runner{Tools: &tools.Provisioner{Root: exec.HeldRoot}, Kept: t.TempDir()}.Run(context.Background(), snapshot, action)
		return err
	}
	if err := fixed("sh", "-c", "echo "+exec.HeldRoot+" > f.txt"); err == nil || !strings.Contains(err.Error(), exec.HeldRoot) {
		t.Errorf("a fix naming the grid's root: %v, want it refused naming the root", err)
	}
	if err := fixed("sh", "-c", "echo after > f.txt"); err != nil {
		t.Errorf("the control: a fix naming no root: %v", err)
	}
}
