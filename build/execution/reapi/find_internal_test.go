package reapi

import (
	"context"
	"maps"
	"testing"

	"github.com/bazelbuild/remote-apis-sdks/go/pkg/digest"
	repb "github.com/bazelbuild/remote-apis/build/bazel/remote/execution/v2"

	"github.com/frontseat-dev/frontseat/build/execution"
)

// What is found at a path of a directory the grid holds is the file
// there, reached through directories alone, and only the directories on
// the way are read: a link, at the path or on the way, a directory, a
// file on the way and nothing there are not found, and what is beside
// them, a link among it, is read by no one. The control: the files at
// the paths asked, each found.
func TestAFileIsFoundThroughDirectoriesAloneAndNothingElseIsRead(t *testing.T) {
	h := heldDirectories{}
	child := h.child
	beside := child("beside", &repb.Directory{Symlinks: []*repb.SymlinkNode{{Name: "away", Target: "../../etc"}}})
	css := child("css", &repb.Directory{Files: []*repb.FileNode{file("b.css", "b", false)}})
	root := h.put(&repb.Directory{
		Files:       []*repb.FileNode{file("a.js", "a", true)},
		Directories: []*repb.DirectoryNode{beside, css},
		Symlinks:    []*repb.SymlinkNode{{Name: "link.js", Target: "a.js"}, {Name: "through", Target: "css"}},
	})
	read := map[digest.Digest]bool{}
	store := h.store()
	counted := directoriesOf{read: func(ctx context.Context, at digest.Digest) (*repb.Directory, error) {
		read[at] = true
		return store.read(ctx, at)
	}}
	found, err := find(t.Context(), counted, root, []string{"a.js", "css/b.css", "link.js", "through/b.css", "css", "a.js/x", "gone.js", "css/gone.css"})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]execution.Held{
		"a.js":      {Digest: execution.Digest{Hash: digest.NewFromBlob([]byte("a")).Hash, Size: 1}, Executable: true},
		"css/b.css": {Digest: execution.Digest{Hash: digest.NewFromBlob([]byte("b")).Hash, Size: 1}},
	}
	if !maps.Equal(found, want) {
		t.Errorf("found %v, want %v", found, want)
	}
	if besideAt, _ := digest.NewFromProto(beside.GetDigest()); read[besideAt] {
		t.Error("a directory on the way to no path asked was read")
	}
}
