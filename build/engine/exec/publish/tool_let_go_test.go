package publish_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/engine/source/sourcetest"
	"github.com/frontseat-dev/frontseat/build/engine/exec"
	"github.com/frontseat-dev/frontseat/build/engine/exec/publish"
	"github.com/frontseat-dev/frontseat/build/engine/exec/tools"
	"github.com/frontseat-dev/frontseat/build/engine/exec/tools/toolstest"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
)

// A publish whose tool the grid let go of after the build that asked
// for it is asked for again, once, as a run starts over, and publishes:
// its tags are pushed already. Where the daemon kept where the tool is
// (Answers), the publish is handed what the build was, and asks the grid
// nothing for it; where the grid let it go since, bringing it says so,
// and the publish lets go of what the daemon kept and asks again. The
// control is the same publish with the tool held, which installs it
// once.
func TestAPublishWhoseToolTheGridLetGoOfAsksForItAgain(t *testing.T) {
	for _, kept := range []bool{false, true} {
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
			var answers *exec.Remembering
			if kept {
				answers = &exec.Remembering{Executor: grid}
			}
			shared := &tools.Shared{Executor: grid, Answers: answers, Platform: toolstest.Here()}
			if kept {
				// A build asked for the tool, and the daemon kept the
				// answer; the publish has a provisioner of its own.
				build := &tools.Shared{Executor: grid, Answers: answers, Platform: toolstest.Here()}
				grid.Asked(t, build.Current(), snapshot.Root, snapshot, let)
				build.Join()
			} else {
				// The build asked for the tool; the grid let it go since.
				grid.Asked(t, shared.Current(), snapshot.Root, snapshot, let)
			}
			err := (publish.Runner{Grid: grid, Tools: shared, Kept: t.TempDir()}).Run(t.Context(), snapshot, action, publish.Release{})
			shared.Join()
			if err != nil {
				t.Fatalf("kept %v, let go %v: the publish failed: %v", kept, let, err)
			}
			if ran, err := os.ReadFile(said); err != nil || string(ran) != "ran\n" {
				t.Errorf("kept %v, let go %v: the publish's tool wrote %q, %v; want it run", kept, let, ran, err)
			}
			if want := map[bool]int{false: 1, true: 2}[let]; grid.Installs() != want {
				t.Errorf("kept %v, let go %v: the tool was installed %d times, want %d", kept, let, grid.Installs(), want)
			}
		}
	}
}
