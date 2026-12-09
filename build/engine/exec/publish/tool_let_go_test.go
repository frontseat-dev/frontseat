package publish_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/engine/source/sourcetest"
	"github.com/frontseat-dev/frontseat/build/engine/exec/publish"
	"github.com/frontseat-dev/frontseat/build/engine/exec/tools"
	"github.com/frontseat-dev/frontseat/build/engine/exec/tools/toolstest"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
)

// A publish whose tool the grid let go of after the build that asked
// for it is asked for again, once, as a run starts over, and publishes:
// its tags are pushed already. The control is the same publish with
// the tool held, which installs it once.
func TestAPublishWhoseToolTheGridLetGoOfAsksForItAgain(t *testing.T) {
	for _, let := range []bool{false, true} {
		said := filepath.Join(t.TempDir(), "said")
		action := plan.Action{Repository: "x", Declared: &pluginv1.Action{
			Name:    "release",
			Kind:    &pluginv1.Action_Publish{Publish: &pluginv1.Publish{}},
			Tools:   []string{"thing"},
			Command: &pluginv1.Command{Arguments: []string{"thing", said}},
		}}
		snapshot := sourcetest.Workspace(t, map[string]string{"x": "."}, toolstest.Pins(".", "thing", tools.DaemonPlatform()))
		grid := &toolstest.Letting{Tool: "thing"}
		shared := &tools.Shared{Executor: grid, Platform: toolstest.Here()}
		// The build asked for the tool; the grid let it go since.
		grid.Asked(t, shared.Current(), snapshot.Root, snapshot, let)
		err := (publish.Runner{Grid: grid, Tools: shared, Kept: t.TempDir()}).Run(t.Context(), snapshot, action, publish.Release{})
		shared.Join()
		if err != nil {
			t.Fatalf("let go %v: the publish failed: %v", let, err)
		}
		if ran, err := os.ReadFile(said); err != nil || string(ran) != "ran\n" {
			t.Errorf("let go %v: the publish's tool wrote %q, %v; want it run", let, ran, err)
		}
		if want := map[bool]int{false: 1, true: 2}[let]; grid.Installs() != want {
			t.Errorf("let go %v: the tool was installed %d times, want %d", let, grid.Installs(), want)
		}
	}
}
