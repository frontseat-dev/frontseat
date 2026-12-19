package source_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/frontseat-dev/frontseat/build/engine/engine/source"
	"github.com/frontseat-dev/frontseat/build/engine/engine/source/sourcetest"
)

// A link is written and removed as a link: written over a link that
// leads where the change says, and removed only where it still leads
// there, never the file it leads to. The control: a removal worked out
// from a link that leads elsewhere now is refused.
func TestALinkIsWrittenAndRemovedAsALink(t *testing.T) {
	snapshot := sourcetest.Taken(t, map[string]string{"a.txt": "a\n", "b.txt": "b\n"})
	at := filepath.Join(snapshot.Root, "latest")
	if err := snapshot.Apply("", source.Change{Path: "latest", Kind: source.Link, Target: "a.txt"}); err != nil {
		t.Fatal(err)
	}
	if to, err := os.Readlink(at); err != nil || to != "a.txt" {
		t.Fatalf("the link leads to %q, %v; want a.txt", to, err)
	}
	if err := snapshot.Apply("", source.Change{Path: "latest", Kind: source.Link, Target: "b.txt", From: source.LinkFrom("a.txt")}); err != nil {
		t.Fatal(err)
	}
	if err := snapshot.Apply("", source.Change{Path: "latest", Kind: source.Delete, From: source.LinkFrom("a.txt")}); err == nil {
		t.Error("a removal of a link that leads elsewhere now was made")
	}
	if err := snapshot.Apply("", source.Change{Path: "latest", Kind: source.Delete, From: source.LinkFrom("b.txt")}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(at); !os.IsNotExist(err) {
		t.Errorf("the link is still there: %v", err)
	}
	if content, err := os.ReadFile(filepath.Join(snapshot.Root, "b.txt")); err != nil || string(content) != "b\n" {
		t.Errorf("what the link led to is %q, %v; want it untouched", content, err)
	}
}
