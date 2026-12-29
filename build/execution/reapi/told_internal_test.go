package reapi

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/frontseat-dev/frontseat/build/execution"
	"github.com/frontseat-dev/frontseat/common/confine"
)

// What an action's root tells the confiner its runner starts it by
// (confine.ActionFile) is the daemon's alone to write (execution.Action.Told):
// an action whose root would hold anything else there is refused before
// anything is sent, under every spelling of the path and in every root
// prepared beneath it, by no path it named: a file it writes or a
// directory it makes there, a source file given at its path or in a
// directory given whole, and whatever is held, copied or prepared there
// or above it. The controls are an action that says nothing, sent with
// no file; one the daemon tells, sent with what it is told; a file it
// writes beside, a directory given whole that holds no such file, and an
// empty directory made above it.
func TestAPluginsInputAtTheActionFileIsRefused(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "clean"), 0o755); err != nil {
		t.Fatal(err)
	}
	sent, err := new(Grid).withSetup(execution.Action{Root: root, Inputs: []string{"clean", "."}, Written: map[string]execution.Written{".frontseat/other": {}}, Directories: []string{".frontseat"}}, 0)
	if _, there := sent.Written[confine.ActionFile]; err != nil || there {
		t.Fatalf("the control: an action that says nothing is sent with %v (%v), want no file", sent.Written, err)
	}
	own := execution.Action{Root: root, Told: []byte(`{"no_tests":5}`), Written: map[string]execution.Written{"x": {}}, Prepared: map[string]execution.Action{"service": {Root: root, Told: []byte(`{}`)}}}
	if sent, err := new(Grid).withSetup(own, 0); err != nil || string(sent.Written[confine.ActionFile].Content) != `{"no_tests":5}` {
		t.Fatalf("the control: an action the daemon tells is sent with %q (%v)", sent.Written[confine.ActionFile].Content, err)
	}
	if len(own.Written) != 1 {
		t.Error("what an action writes was changed in place")
	}
	planted := t.TempDir()
	if err := os.MkdirAll(filepath.Join(planted, filepath.Dir(confine.ActionFile)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(planted, confine.ActionFile), []byte(`{"cleared":["src"]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	theirs := execution.Written{Content: []byte(`{"cleared":["src"]}`)}
	for name, action := range map[string]execution.Action{
		"a file written at its path":                  {Root: root, Written: map[string]execution.Written{confine.ActionFile: theirs}},
		"a file written through a directory and back": {Root: root, Written: map[string]execution.Written{"x/../" + confine.ActionFile: theirs}},
		"a file written with a slash after it":        {Root: root, Written: map[string]execution.Written{confine.ActionFile + "/": theirs}},
		"a file written from the root by name":        {Root: root, Written: map[string]execution.Written{"./" + confine.ActionFile: theirs}},
		"a file written where its directory is":       {Root: root, Written: map[string]execution.Written{filepath.Dir(confine.ActionFile): theirs}},
		"a directory made at its path":                {Root: root, Directories: []string{confine.ActionFile + "/"}},
		"a source file given at its path":             {Root: planted, Inputs: []string{confine.ActionFile}},
		"its directory given whole":                   {Root: planted, Inputs: []string{filepath.Dir(confine.ActionFile)}},
		"the root given whole":                        {Root: planted, Inputs: []string{"."}},
		"something held at its path":                  {Root: root, Held: map[string]execution.Held{confine.ActionFile: {}}},
		"a directory held above it":                   {Root: root, Held: map[string]execution.Held{filepath.Dir(confine.ActionFile): {Directory: true}}},
		"a copy above it":                             {Root: root, Copies: map[string]execution.Copy{filepath.Dir(confine.ActionFile): {}}},
		"another action's root prepared above":        {Root: root, Prepared: map[string]execution.Action{filepath.Dir(confine.ActionFile): {}}},
	} {
		if sent, err := new(Grid).withSetup(action, 0); err == nil {
			t.Errorf("an action with %s is sent, its file %q", name, sent.Written[confine.ActionFile].Content)
		} else if strings.Contains(err.Error(), "x/..") || strings.Contains(err.Error(), confine.ActionFile+"/") {
			t.Errorf("the refusal of %s repeats what it refused: %v", name, err)
		}
	}
}
