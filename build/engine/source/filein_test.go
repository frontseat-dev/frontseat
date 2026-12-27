package source_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/source"
	"github.com/frontseat-dev/frontseat/internal/testing/testfiles"
)

// What a run's source says of a file by the directory it is in and its
// path there is what it says of the two joined: of a repository's own
// directory, of a directory within it, which is joined, and of a file
// that is not there or is ignored, which fails alike.
func TestAFileAskedForInADirectoryIsTheFileOfTheTwoJoined(t *testing.T) {
	root := t.TempDir()
	testfiles.Tree(t, root, map[string]string{
		"app/main.go":     "package main\n",
		"app/lib/lib.go":  "package lib\n",
		"app/.gitignore":  "ignored.txt\n",
		"app/ignored.txt": "ignored\n",
	})
	run, app := takenApp(t, root)
	for _, each := range []struct{ directory, name string }{
		{app, "main.go"},
		{app, "lib/lib.go"},
		{filepath.Join(app, "lib"), "lib.go"},
		{app, "gone.go"},
		{app, "ignored.txt"},
	} {
		hash, size, executable, err := run.FileIn(each.directory, each.name)
		wantHash, wantSize, wantExecutable, wantErr := run.File(filepath.Join(each.directory, each.name))
		if hash != wantHash || size != wantSize || executable != wantExecutable || (err == nil) != (wantErr == nil) {
			t.Errorf("%s in %s is %s, %d, %v, %v; want what the two joined are, %s, %d, %v, %v", each.name, each.directory, hash, size, executable, err, wantHash, wantSize, wantExecutable, wantErr)
		}
		if each.name == "main.go" && (err != nil || hash == "") {
			t.Errorf("a file of the repository was not found: %v", err)
		}
	}
	// A file changed since the run began fails alike.
	if err := os.WriteFile(filepath.Join(app, "main.go"), []byte("package main // changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := run.FileIn(app, "main.go"); err == nil {
		t.Error("a file changed since the run began was answered")
	}
}

// What the run holds of a file it has asked about, settled, is known
// without the file being looked at again: what an action's definition is
// made of, so that a hundred actions given the whole repository look at
// each of its files once. It is known exactly as FileIn said it, and
// nothing is known of a file the run has not asked about. A file changed
// since is known as the run held it, while FileIn, which an action that
// is sent asks, refuses it. Once the run has written a file, nothing is
// known without looking again: a link may name the file written, and
// what it leads to is no longer what the run held of it.
func TestWhatTheRunHoldsOfAFileIsKnownWithoutLookingAgain(t *testing.T) {
	root := t.TempDir()
	testfiles.Tree(t, root, map[string]string{
		"app/main.go":   "package main\n",
		"app/other.go":  "package main // other\n",
		"app/target.go": "package main // target\n",
	})
	if err := os.Symlink("target.go", filepath.Join(root, "app", "alias.go")); err != nil {
		t.Fatal(err)
	}
	settled()
	run, app := takenApp(t, root)
	if _, _, _, known := run.Known(app, "main.go"); known {
		t.Error("a file the run has not asked about is known")
	}
	hash, size, executable, err := run.FileIn(app, "main.go")
	if err != nil {
		t.Fatal(err)
	}
	knownHash, knownSize, knownExecutable, known := run.Known(app, "main.go")
	if !known || knownHash != hash || knownSize != size || knownExecutable != executable {
		t.Errorf("known %v as %s, %d, %v; want it known as FileIn said it, %s, %d, %v", known, knownHash, knownSize, knownExecutable, hash, size, executable)
	}
	if _, _, _, known := run.Known(app, "other.go"); known {
		t.Error("the control: another file the run has not asked about is known")
	}
	if err := os.WriteFile(filepath.Join(app, "main.go"), []byte("package main // changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if again, _, _, known := run.Known(app, "main.go"); !known || again != hash {
		t.Errorf("a file changed since is known %v as %s; want it known as the run held it, %s", known, again, hash)
	}
	if _, _, _, err := run.FileIn(app, "main.go"); err == nil {
		t.Error("a file changed since the run began was answered by FileIn")
	}

	alias, _, _, err := run.FileIn(app, "alias.go")
	if err != nil {
		t.Fatal(err)
	}
	from, _, _, err := run.FileIn(app, "target.go")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, known := run.Known(app, "alias.go"); !known {
		t.Fatal("the control: a link the run asked about, and has written nothing since, is not known")
	}
	if err := run.Apply("app", source.Change{Path: "target.go", Kind: source.Replace, Content: []byte("package main // rewritten\n"), From: from}); err != nil {
		t.Fatal(err)
	}
	if was, _, _, known := run.Known(app, "alias.go"); known {
		t.Errorf("a link to a file the run wrote is known as %s, what it held before (%s)", was, alias)
	}
}

// takenApp takes a run of a tree whose one repository, app, is the
// directory of that name, and returns the run and the repository's
// directory as the run names it.
func takenApp(t *testing.T, root string) (*source.Snapshot, string) {
	t.Helper()
	run, err := (&source.Keeper{}).Take(t.Context(), source.Tree{Root: root, Paths: map[string]string{"app": "app"}})
	if err != nil {
		t.Fatal(err)
	}
	return run, run.Directory("app")
}

func TestKnownInProject(t *testing.T) {
	root := t.TempDir()
	testfiles.Tree(t, root, map[string]string{"app/lib/main.go": "package lib", "app/main.go": "package main"})
	settled()
	run, app := takenApp(t, root)
	lib := filepath.Join(app, "lib")
	hash, size, exec, err := run.FileIn(app, "lib/main.go")
	if err != nil {
		t.Fatal(err)
	}
	if h, n, x, ok := run.Known(lib, "main.go"); !ok || h != hash || size != n || exec != x {
		t.Errorf("project lookup returned %q, %d, %t, %t", h, n, x, ok)
	}
	if _, _, _, ok := run.Known(app, "main.go"); ok {
		t.Error("unread namesake is known")
	}
	if _, _, _, ok := run.Known(lib, "../lib/main.go"); ok {
		t.Error("non-local name is known")
	}
	if err := os.WriteFile(filepath.Join(lib, "main.go"), []byte("package changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := run.FileIn(lib, "main.go"); err == nil {
		t.Error("live read accepted changed input")
	}
}
