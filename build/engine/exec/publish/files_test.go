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
	run := func(action plan.Action) error { return runOwn(t, action) }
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

// What a file holds is not said of a publish that fails however its
// tool prints it: whole, line by line beneath words of its own, or so
// much of it that only its end is kept, cut within a line. The control:
// what it printed of its own is said.
func TestAPublishThatPrintedItsFilesIsSaidWithoutThem(t *testing.T) {
	const token = "s3cr3t-t0ken-0f-the-publish"
	long := strings.Repeat("<!-- a line that pads the settings out -->\n", 2000) + "<password>" + token + "</password>\n</settings>\n"
	for name, script := range map[string]string{
		"whole":             `cat "$1/settings.xml"; echo the end; exit 3`,
		"line by line":      `while IFS= read -r line; do echo "read: $line"; done < "$1/settings.xml"; echo the end; exit 3`,
		"its end cut short": `cat "$1/settings.xml" "$1/settings.xml"; echo the end; exit 3`,
	} {
		action := plan.Action{Repository: "x", Declared: &pluginv1.Action{
			Name:    "publish/maven",
			Kind:    &pluginv1.Action_Publish{Publish: &pluginv1.Publish{}},
			Files:   []*pluginv1.File{{Path: "settings.xml", Content: []byte(long)}},
			Command: &pluginv1.Command{Arguments: []string{"sh", "-c", script, "publish", "{frontseat.files}"}},
		}}
		failed := runOwn(t, action)
		if failed == nil || strings.Contains(failed.Error(), token) || strings.Contains(failed.Error(), "s3cr3t") || !strings.Contains(failed.Error(), "the end") {
			t.Errorf("%s: a publish that printed its file is said as %.300q", name, failed)
		}
	}
}

// Two files whose names the file system takes for one are refused, and
// neither replaces the other: where they are two, each holds its own.
func TestTwoFilesOfAPublishAreNeverOne(t *testing.T) {
	said := filepath.Join(t.TempDir(), "said")
	action := plan.Action{Repository: "x", Declared: &pluginv1.Action{
		Name: "publish/maven",
		Kind: &pluginv1.Action_Publish{Publish: &pluginv1.Publish{}},
		Files: []*pluginv1.File{
			{Path: "Settings.xml", Content: []byte("upper")},
			{Path: "settings.xml", Content: []byte("lower")},
		},
		Command: &pluginv1.Command{Arguments: []string{"sh", "-c", `{ cat "$1/Settings.xml"; echo; cat "$1/settings.xml"; } > "$0"`, said, "{frontseat.files}"}},
	}}
	err := runOwn(t, action)
	if err != nil {
		if !strings.Contains(err.Error(), "are one file where it runs") {
			t.Fatalf("two files that are one are refused as %v", err)
		}
		return
	}
	printed, err := os.ReadFile(said)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(printed)); got != "upper\nlower" {
		t.Errorf("two files that are two hold %q, want each its own", got)
	}
}

// runOwn runs a publish of a repository x of nothing but its mise.toml.
func runOwn(t *testing.T, action plan.Action) error {
	snapshot := sourcetest.Workspace(t, map[string]string{"x": "."}, map[string]string{"mise.toml": ""})
	grid := &toolstest.Configured{Said: map[string]string{}}
	return publish.Runner{Tools: &tools.Shared{Executor: grid}, Kept: t.TempDir()}.Run(t.Context(), snapshot, action, publish.Release{})
}
