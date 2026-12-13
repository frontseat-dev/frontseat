package publish_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/engine/source/sourcetest"
	"github.com/frontseat-dev/frontseat/build/engine/exec/publish"
	"github.com/frontseat-dev/frontseat/build/engine/exec/tools"
	"github.com/frontseat-dev/frontseat/build/engine/exec/tools/toolstest"
	pluginv1 "github.com/frontseat-dev/frontseat/build/engine/pluginapi/frontseat/plugin/v1alpha1"
)

// What publishes is given its own files (Action.files) in a directory of
// their own, {frontseat.files}, beside the artifacts' it runs in and
// never among them, and that directory is gone once it has run. What a
// file holds is never said of a publish that fails, though its tool
// prints it. The control: what it runs beside holds none of them.
func TestAPublishIsGivenItsFilesInADirectoryOfTheirOwn(t *testing.T) {
	const settings = "<settings><servers><server><id>releases</id></server></servers></settings>"
	said := filepath.Join(t.TempDir(), "said")
	publishing := func(script string) plan.Action {
		return plan.Action{Repository: "x", Declared: &pluginv1.Action{
			Name:    "publish/maven",
			Kind:    &pluginv1.Action_Publish{Publish: &pluginv1.Publish{}},
			Files:   []*pluginv1.File{{Path: "conf/settings.xml", Content: []byte(settings)}},
			Command: &pluginv1.Command{Arguments: []string{"sh", "-c", script, said, "{frontseat.files}"}},
		}}
	}
	run := func(action plan.Action) error {
		snapshot := sourcetest.Workspace(t, map[string]string{"x": "."}, map[string]string{"mise.toml": ""})
		grid := &toolstest.Configured{Said: map[string]string{}}
		return publish.Runner{Tools: &tools.Shared{Executor: grid}, Kept: t.TempDir()}.Run(t.Context(), snapshot, action, publish.Release{})
	}
	// It prints the file, the directory it was named, and what it runs
	// beside.
	if err := run(publishing(`{ cat "$1/conf/settings.xml"; echo; echo "$1"; ls -A .; } > "$0"`)); err != nil {
		t.Fatal(err)
	}
	printed, err := os.ReadFile(said)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(printed)), "\n")
	if lines[0] != settings {
		t.Errorf("it read %q at {frontseat.files}/conf/settings.xml, want what it was given", lines[0])
	}
	if len(lines) != 2 {
		t.Errorf("what it runs beside holds %q, want nothing of its own files", lines[2:])
	}
	if _, err := os.Stat(lines[1]); !os.IsNotExist(err) {
		t.Errorf("its files' directory %s is there once it has run: %v", lines[1], err)
	}
	// One that fails, having printed the file, is said without it.
	failed := run(publishing(`cat "$1/conf/settings.xml"; echo; echo the end; exit 3`))
	if failed == nil || strings.Contains(failed.Error(), settings) || !strings.Contains(failed.Error(), "the end") {
		t.Errorf("a publish that printed its file is said as %v", failed)
	}
}
