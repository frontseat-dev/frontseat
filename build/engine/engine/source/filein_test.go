package source_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/source"
	"github.com/frontseat-dev/frontseat/testsupport/testfiles"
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
	run, err := (&source.Keeper{}).Take(t.Context(), source.Tree{Root: root, Paths: map[string]string{"app": "app"}})
	if err != nil {
		t.Fatal(err)
	}
	app := run.Directory("app")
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
