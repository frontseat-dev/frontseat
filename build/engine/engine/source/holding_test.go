package source_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/build/engine/engine/source"
	"github.com/frontseat-dev/frontseat/testsupport/testfiles"
)

// heldTree is a repository of a listed file, a file beneath a directory
// whose name begins with a dot, read by its name, and a path a pattern
// names literally beneath one (.yarn/patches), settled; and a keeper
// that takes snapshots of it.
func heldTree(t *testing.T) (write func(name, content string), take func() *source.Snapshot, dir string) {
	t.Helper()
	dir = t.TempDir()
	write = func(name, content string) {
		t.Helper()
		testfiles.Tree(t, dir, map[string]string{name: content})
		// Past the moment a file's times are told in, so that what is
		// read of it holds (Keeper).
		time.Sleep(50 * time.Millisecond)
	}
	write("a.txt", "a")
	write(".cfg/x", "xx")
	write(".yarn/patches/p", "pp")
	keeper := &source.Keeper{}
	tree := source.Tree{Root: dir, Paths: map[string]string{"r": "."}}
	take = func() *source.Snapshot {
		t.Helper()
		s, err := keeper.Take(t.Context(), tree)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	return write, take, dir
}

// readAll reads of a snapshot what a run of heldTree reads: the listed
// file, the file read by name, one that is not there, and the path
// beneath the dot directory a pattern names.
func readAll(t *testing.T, s *source.Snapshot) {
	t.Helper()
	for _, name := range []string{"a.txt", ".cfg/x", ".cfg/absent"} {
		if _, _, err := s.Read(t.Context(), "r", name); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Within(t.Context(), "r", ".", []string{".yarn/patches/**"}); err != nil {
		t.Fatal(err)
	}
}

// A snapshot holds what an earlier one held where nothing that one
// listed or read is otherwise: each kind of change, of a listed file, of
// a file read by its name beneath a dot directory, of one asked for that
// was not there, of what is listed beneath a path a pattern names, and
// of the ignore file, makes it hold otherwise; the control of each is
// the change undone, which holds again.
func TestASnapshotHoldsWhatAnEarlierHeldUntilAnythingItReadChanges(t *testing.T) {
	write, take, dir := heldTree(t)
	first := take()
	readAll(t, first)
	held := first.Holding()
	if held == nil {
		t.Fatal("a snapshot of settled files that wrote nothing holds nothing")
	}
	holds := func(name string, want bool) {
		t.Helper()
		if got := take().Holds(t.Context(), held); got != want {
			t.Errorf("%s: holds %v, want %v", name, got, want)
		}
	}
	remove := func(name string) {
		t.Helper()
		if err := os.Remove(filepath.Join(dir, filepath.FromSlash(name))); err != nil {
			t.Fatal(err)
		}
	}
	holds("unchanged", true)
	// Taken where nothing is watched, it follows the same links and
	// lists the same, and says nothing of how each link looked itself.
	unwatched, err := (&source.Keeper{}).TakeUnwatched(t.Context(), source.Tree{Root: dir, Paths: map[string]string{"r": "."}})
	if err != nil {
		t.Fatal(err)
	}
	if !unwatched.Holds(t.Context(), held) {
		t.Error("a snapshot taken where nothing is watched holds otherwise than one that is, of the same files")
	}
	write(".cfg/x", "yy")
	holds("a file read by name, changed at its size", false)
	write(".cfg/x", "xx")
	holds("that file as it was", true)
	write(".cfg/absent", "now")
	holds("a file that was not there, made", false)
	remove(".cfg/absent")
	holds("that file gone again", true)
	write(".yarn/patches/q", "q")
	holds("a file made beneath a path a pattern names", false)
	remove(".yarn/patches/q")
	holds("that file gone again", true)
	write(source.IgnoreFile, "nothing\n")
	holds("an ignore file made", false)
	remove(source.IgnoreFile)
	holds("the ignore file gone again", true)
	write("a.txt", "b")
	holds("a listed file changed", false)
	if take().Holds(t.Context(), nil) {
		t.Error("a snapshot holds what nothing held")
	}
}

// What a snapshot read before it had settled, and a snapshot that has
// written, holds nothing a later one could be held to; and a snapshot
// that has written holds nothing an earlier one held, though it lists
// and reads what that one did: what it wrote is a file beneath a dot
// directory that one never asked for. The controls: the same files read
// settled are held, and held by a snapshot that wrote nothing.
func TestASnapshotThatReadWhatHadNotSettledOrWroteHoldsNothing(t *testing.T) {
	write, take, dir := heldTree(t)
	settled := take()
	readAll(t, settled)
	held := settled.Holding()
	if held == nil {
		t.Fatal("the control: settled files are held")
	}
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("c"), 0o644); err != nil {
		t.Fatal(err)
	}
	unsettled := take()
	readAll(t, unsettled)
	if unsettled.Holding() != nil {
		t.Error("a file read before it had settled is held")
	}
	write("a.txt", "a")
	now := take()
	readAll(t, now)
	if held = now.Holding(); held == nil {
		t.Fatal("the control: settled files are held")
	}
	if !take().Holds(t.Context(), held) {
		t.Fatal("the control: a snapshot that wrote nothing holds what one held of the same files")
	}
	wrote := take()
	if err := wrote.Apply("r", source.Change{Path: ".cfg/new", Kind: source.Create, Content: []byte("d")}); err != nil {
		t.Fatal(err)
	}
	if wrote.Holding() != nil {
		t.Error("a snapshot that wrote is held")
	}
	if wrote.Holds(t.Context(), held) {
		t.Error("a snapshot that wrote holds what an earlier one held")
	}
}
