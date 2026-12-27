package reapi_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/bazelbuild/remote-apis-sdks/go/pkg/digest"
	repb "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"
	"google.golang.org/protobuf/proto"

	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/build/execution/reapi"
	"github.com/frontseat-dev/frontseat/build/execution/reapi/reapitest"
)

// keptATool has the grid keep, under frontseat/p, an action that left a
// directory, as a tool's install does: a tree the grid holds of a root
// and a directory beneath it, which the grid holds separately
// as well as within the tree when direct is true. It returns the action, the tree, and that directory.
func keptATool(t *testing.T, grid *reapitest.Keeping, daemon *reapi.Grid, direct bool) (execution.Action, *repb.Digest, *repb.Digest) {
	t.Helper()
	install := anAction(t)
	install.StoreOutputDirectories = true
	ran := executed(t, daemon, install)
	beneath := &repb.Directory{Files: []*repb.FileNode{{Name: "go", Digest: grid.Holds([]byte("a tool"))}}}
	root := &repb.Directory{Directories: []*repb.DirectoryNode{{Name: "bin", Digest: digest.TestNewFromMessage(beneath).ToProto()}}}
	tree, err := proto.Marshal(&repb.Tree{Root: root, Children: []*repb.Directory{beneath}})
	if err != nil {
		t.Fatal(err)
	}
	held := grid.Holds(tree)
	output := &repb.OutputDirectory{Path: "tool", TreeDigest: held}
	if direct {
		put := func(d *repb.Directory) *repb.Digest {
			blob, err := proto.Marshal(d)
			if err != nil {
				t.Fatal(err)
			}
			return grid.Holds(blob)
		}
		put(beneath)
		output.RootDirectoryDigest = put(root)
	}
	grid.Keep("frontseat/p", ran.Action.Hash, &repb.ActionResult{OutputDirectories: []*repb.OutputDirectory{output}})
	return install, held, digest.TestNewFromMessage(beneath).ToProto()
}

func TestWorkerStoredDirectoriesSurviveRestartAndRecoverAfterEviction(t *testing.T) {
	grid := &reapitest.Keeping{}
	dial := served(t, grid)
	install, tree, beneath := keptATool(t, grid, dial("frontseat/p"), true)
	daemon := dial("frontseat/p")
	tool := executed(t, daemon, install).Outputs["tool"]
	if err := daemon.Materialize(t.Context(), tool, filepath.Join(t.TempDir(), "first")); err != nil {
		t.Fatal(err)
	}
	if got := grid.Reads(tree); got != 0 {
		t.Fatalf("read a tree already stored as directories %d times", got)
	}
	grid.LetGo(beneath)
	if err := daemon.Materialize(t.Context(), tool, filepath.Join(t.TempDir(), "gone")); !errors.Is(err, execution.ErrNotKept) {
		t.Fatal(err)
	}
	again := executed(t, daemon, install).Outputs["tool"]
	if again != tool || grid.Reads(tree) != 1 {
		t.Fatalf("after eviction got %v, tree reads %d", again, grid.Reads(tree))
	}
	if err := daemon.Materialize(t.Context(), again, filepath.Join(t.TempDir(), "restored")); err != nil {
		t.Fatal(err)
	}
}

func TestWorkerStoredDirectoriesOfAnotherInstanceAreRestoredFromTheTree(t *testing.T) {
	grid := &reapitest.Keeping{}
	dial := served(t, grid)
	install, _, beneath := keptATool(t, grid, dial("frontseat/p"), true)
	grid.LetGo(beneath)
	daemon := dial("frontseat/b", "frontseat/p")
	result := executed(t, daemon, install)
	if !result.Cached || result.Kept == nil || result.Kept.Instance != "frontseat/p" {
		t.Fatalf("expected the other instance's cached tool, got %v", result.Kept)
	}
	if err := daemon.Materialize(t.Context(), result.Outputs["tool"], filepath.Join(t.TempDir(), "tool")); err != nil {
		t.Fatal(err)
	}
}

// A tree an action left that the daemon has stored each directory of
// once is not read nor sent again when the action is answered again, as
// a tool installed for every build is: the grid is asked for the
// action's result, and nothing of its tree. The control is a daemon that
// has not seen it, which reads it and asks the grid for its directories.
func TestATreeTheGridWasSeenToHoldIsNotReadNorSentAgain(t *testing.T) {
	grid := &reapitest.Keeping{}
	dial := served(t, grid)
	daemon := dial("frontseat/p")
	install, tree, beneath := keptATool(t, grid, daemon, false)

	first := executed(t, daemon, install)
	for range 2 {
		if again := executed(t, daemon, install); again.Outputs["tool"] != first.Outputs["tool"] {
			t.Fatalf("answered again, the tool is %v, want %v", again.Outputs["tool"], first.Outputs["tool"])
		}
	}
	if read, sought := grid.Reads(tree), grid.Sought(beneath); read != 1 || sought != 1 {
		t.Errorf("answered three times, the tree was read %d times and its directory asked after %d times; want each once", read, sought)
	}

	// The control: another daemon reads it and stores it once of its own.
	if other := executed(t, dial("frontseat/p"), install); other.Outputs["tool"] != first.Outputs["tool"] {
		t.Fatalf("the control: the tool is %v, want %v", other.Outputs["tool"], first.Outputs["tool"])
	}
	if read, sought := grid.Reads(tree), grid.Sought(beneath); read != 2 || sought != 2 {
		t.Errorf("the control: a daemon that had not seen it: the tree was read %d times and its directory asked after %d times in all; want each twice", read, sought)
	}
}

// A tree the daemon saw the grid hold, a directory of which the grid
// let go of since, is stored again once the daemon finds that out: the
// run that starts over is answered with a tool its actions can be handed.
func TestATreeTheGridLetGoOfIsSentAgain(t *testing.T) {
	grid := &reapitest.Keeping{}
	daemon := served(t, grid)("frontseat/p")
	install, tree, beneath := keptATool(t, grid, daemon, false)
	tool := executed(t, daemon, install).Outputs["tool"]

	grid.LetGo(beneath)
	if err := daemon.Materialize(t.Context(), tool, filepath.Join(t.TempDir(), "tool")); !errors.Is(err, execution.ErrNotKept) {
		t.Fatalf("a tool a directory of which the grid let go of, brought: %v; want it not kept", err)
	}
	if again := executed(t, daemon, install); again.Outputs["tool"] != tool {
		t.Fatalf("answered again, the tool is %v, want %v", again.Outputs["tool"], tool)
	}
	if read, sought := grid.Reads(tree), grid.Sought(beneath); read != 2 || sought != 2 {
		t.Errorf("once the grid was found to have let go: the tree was read %d times and its directory asked after %d times; want each twice", read, sought)
	}
	into := filepath.Join(t.TempDir(), "tool")
	if err := daemon.Materialize(t.Context(), tool, into); err != nil {
		t.Fatalf("the tool, stored again, brought: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(into, "bin", "go")); err != nil || string(got) != "a tool" {
		t.Errorf("the tool brought holds %q, %v; want %q", got, err, "a tool")
	}
}

// An action handed a tree the daemon saw the grid hold, a directory of
// which the grid let go of since, is refused by a grid that says so in
// the call itself, before any operation: that is the grid letting
// something go (execution.ErrNotKept), and the tree, answered again, is
// stored again, and the action runs. The control is an action handed
// the tree while the grid holds it all, which runs.
func TestAnActionTheGridRefusesInTheCallForWhatItLetGoOfFindsItGone(t *testing.T) {
	grid := &reapitest.Keeping{Checking: true}
	daemon := served(t, grid)("frontseat/p")
	install, _, beneath := keptATool(t, grid, daemon, false)
	tool := executed(t, daemon, install).Outputs["tool"]
	using := func(what string) execution.Action {
		return execution.Action{Label: "//test:" + what, Root: t.TempDir(), Inputs: []string{"."}, Held: map[string]execution.Held{"tool": tool}, Arguments: []string{what}}
	}
	executed(t, daemon, using("control"))

	grid.LetGo(beneath)
	if _, err := daemon.Execute(t.Context(), using("use")); !errors.Is(err, execution.ErrNotKept) {
		t.Fatalf("an action handed a directory the grid let go of, refused in the call: %v; want it not kept", err)
	}
	if again := executed(t, daemon, install); again.Outputs["tool"] != tool {
		t.Fatalf("answered again, the tool is %v, want %v", again.Outputs["tool"], tool)
	}
	executed(t, daemon, using("use"))
}
