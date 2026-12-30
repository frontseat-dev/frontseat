package source_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/frontseat-dev/frontseat/build/engine/source"
	"github.com/frontseat-dev/frontseat/internal/testing/testfiles"
)

// heldTree is a repository of a listed file, a file beneath a directory
// whose name begins with a dot, read by its name, and a path a pattern
// names literally beneath one (.yarn/patches), settled; and a keeper
// that takes snapshots of it.
func heldTree(t *testing.T) (write func(name, content string), take func() *source.Snapshot, dir string) {
	source.UseDatedStorage(t)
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
	keeper := source.OnDatedStorage(new(source.Keeper))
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

// An unlisted file read before it had settled, and a snapshot that has
// written, holds nothing a later one could be held to; and a snapshot
// that has written holds nothing an earlier one held, though it lists
// and reads what that one did: what it wrote is a file beneath a dot
// directory that one never asked for. The controls: the same files read
// settled are held, and held by a snapshot that wrote nothing.
func TestUnsettledUnlistedReadsAndWritesPreventHolding(t *testing.T) {
	write, take, dir := heldTree(t)
	settled := take()
	readAll(t, settled)
	held := settled.Holding()
	if held == nil {
		t.Fatal("the control: settled files are held")
	}
	if err := os.WriteFile(filepath.Join(dir, ".cfg/x"), []byte("cc"), 0o644); err != nil {
		t.Fatal(err)
	}
	unsettled := take()
	readAll(t, unsettled)
	if unsettled.Holding() != nil {
		t.Error("a file read before it had settled is held")
	}
	write(".cfg/x", "xx")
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

func TestListedInputRewrittenWithTheSameValueKeepsPlanning(t *testing.T) {
	write, take, dir := heldTree(t)
	write("other", "b")
	first := take()
	readAll(t, first)
	if _, _, err := first.Read(t.Context(), "r", "other"); err != nil {
		t.Fatal(err)
	}
	held := first.Holding()
	check := func(want bool) {
		t.Helper()
		if got := take().Holds(t.Context(), held); got != want {
			t.Fatalf("holds %v, want %v", got, want)
		}
	}
	check(true)
	write("a.txt", "a")
	check(true)
	check(true)
	write("other", "c")
	check(false)
	check(false)
	write("a.txt", "z")
	write("other", "b")
	check(false)
	write("a.txt", "a")
	check(true)
	if err := os.Chmod(filepath.Join(dir, "a.txt"), 0755); err != nil {
		t.Fatal(err)
	}
	check(false)
}

func TestListedInputWithoutAReadNeedsTheSameMetadata(t *testing.T) {
	write, take, _ := heldTree(t)
	held := take().Holding()
	if !take().Holds(t.Context(), held) {
		t.Fatal("unchanged listing rejected")
	}
	write("a.txt", "a")
	if take().Holds(t.Context(), held) {
		t.Fatal("accepted a changed file without a prior digest")
	}
}

func TestListedInputLocalizesUnreadEditsAlongsideReadInputs(t *testing.T) {
	write, take, _ := heldTree(t)
	write("other", "original")
	first := take()
	if _, ok, err := first.Digest(t.Context(), "r", "a.txt"); !ok || err != nil {
		t.Fatal(err)
	}
	held := first.Holding()
	check := func(previous any, want ...string) {
		t.Helper()
		now := take()
		delta, ok := now.InputChanges(t.Context(), previous)
		got := delta["r"]
		slices.Sort(got)
		if !ok || !slices.Equal(got, want) {
			t.Fatalf("changes %v, complete %v, want %v", delta, ok, want)
		}
	}
	write("other", "edited")
	check(held, "other")
	next := take()
	if _, ok := next.InputChanges(t.Context(), held); !ok || next.Hashed() != 0 {
		t.Fatal("localizing an unread edit should require no content reads")
	}
	refreshed := next.Holding()
	check(refreshed)
	write("a.txt", "new")
	check(held, "a.txt", "other")
	check(refreshed, "a.txt")
	write("a.txt", "a")
	check(held, "other")
	check(refreshed)
}

func TestListedInputValidationRetriesFailedReads(t *testing.T) {
	write, take, dir := heldTree(t)
	first := take()
	readAll(t, first)
	held := first.Holding()
	write("a.txt", "a")
	stale := take()
	write("a.txt", "different")
	if stale.Holds(t.Context(), held) || take().Holds(t.Context(), held) {
		t.Fatal("reused a plan after its input changed during validation")
	}
	write("a.txt", "a")
	fresh := take()
	if !fresh.Holds(t.Context(), held) {
		t.Fatal("restoring the input did not recover the plan")
	}
	if err := os.Rename(filepath.Join(dir, "a.txt"), filepath.Join(dir, "moved")); err != nil {
		t.Fatal(err)
	}
	if take().Holds(t.Context(), held) {
		t.Fatal("rename with identical bytes reused the plan")
	}
}

func TestListedInputValidationIsSharedAcrossSnapshots(t *testing.T) {
	write, take, _ := heldTree(t)
	first := take()
	if _, ok, err := first.Digest(t.Context(), "r", "a.txt"); err != nil || !ok {
		t.Fatal(err)
	}
	held := first.Holding()
	write("a.txt", "a")
	results := make(chan bool, 8)
	for range cap(results) {
		s := take()
		go func() { results <- s.Holds(t.Context(), held) }()
	}
	for range cap(results) {
		if !<-results {
			t.Error("concurrent validation rejected identical bytes")
		}
	}
	if s := take(); !s.Holds(t.Context(), held) || s.Hashed() != 0 {
		t.Error("settled input was not reused")
	}
}

func BenchmarkHoldingListedFiles(b *testing.B) {
	tree := source.Tree{Root: thousandFiles(b), Paths: map[string]string{"": "."}}
	keeper := new(source.Keeper)
	time.Sleep(50 * time.Millisecond)
	s, err := keeper.Take(b.Context(), tree)
	if err != nil {
		b.Fatal(err)
	}
	names, err := s.Glob(b.Context(), "", []string{"**"})
	if err != nil || len(names) != 1000 {
		b.Fatalf("listing: %d, %v", len(names), err)
	}
	for _, n := range []int{0, len(names)} {
		for _, name := range names[:n] {
			if _, ok, err := s.Digest(b.Context(), "", name); !ok || err != nil {
				b.Fatal(name, err)
			}
		}
		b.Run(fmt.Sprintf("%d-read", n), func(b *testing.B) {
			for b.Loop() {
				if s.Holding() == nil {
					b.Fatal("no holding")
				}
			}
		})
	}
}

func TestListedInputChangesRemainRelativeToEachPlan(t *testing.T) {
	write, take, _ := heldTree(t)
	write("other", "b")
	read := func() any {
		s := take()
		for _, file := range []string{"a.txt", "other"} {
			if _, ok, err := s.Digest(t.Context(), "r", file); !ok || err != nil {
				t.Fatal(err)
			}
		}
		return s.Holding()
	}
	check := func(s *source.Snapshot, held any, want ...string) {
		t.Helper()
		delta, ok := s.InputChanges(t.Context(), held)
		got := delta["r"]
		slices.Sort(got)
		if !ok || !slices.Equal(got, want) {
			t.Fatalf("got %v, complete %v, want %v", delta, ok, want)
		}
	}
	first := read()
	write("a.txt", "x")
	s := take()
	check(s, first, "a.txt")
	second := s.Holding()
	check(take(), first, "a.txt")
	write("other", "y")
	check(take(), first, "a.txt", "other")
	check(take(), second, "other")
	write("a.txt", "a")
	check(take(), first, "other")
	check(take(), second, "a.txt", "other")
	write("new", "file")
	if _, ok := take().InputChanges(t.Context(), second); ok {
		t.Fatal("new path reported as a content edit")
	}
}

func TestListedInputRefreshKeepsVerifiedRewrites(t *testing.T) {
	write, take, _ := heldTree(t)
	write("other", "b")
	first := take()
	for _, file := range []string{"a.txt", "other"} {
		if _, ok, err := first.Digest(t.Context(), "r", file); !ok || err != nil {
			t.Fatal(err)
		}
	}
	held := first.Holding()
	write("a.txt", "a")
	if !take().Holds(t.Context(), held) {
		t.Fatal("identical rewrite")
	}
	write("other", "c")
	s := take()
	if _, ok := s.InputChanges(t.Context(), held); !ok {
		t.Fatal("sibling edit")
	}
	next := s.Holding()
	write("a.txt", "x")
	got, ok := take().InputChanges(t.Context(), next)
	if !ok || !slices.Equal(got["r"], []string{"a.txt"}) {
		t.Fatalf("lost verified input: %v %v", got, ok)
	}
}

func TestCrossSelectionLookupsRequireCurrentEvidence(t *testing.T) {
	_, take, _ := heldTree(t)
	old := take()
	readAll(t, old)
	held := old.Holding()
	now := take()
	check := func(want bool) {
		t.Helper()
		if now.CoversLookups(held) != want {
			t.Fatalf("expected coverage %v", want)
		}
	}
	check(false)
	for _, name := range []string{".cfg/x", ".cfg/absent"} {
		if _, _, err := now.Read(t.Context(), "r", name); err != nil {
			t.Fatal(err)
		}
		check(false)
	}
	if _, err := now.Within(t.Context(), "r", ".", []string{".yarn/patches/**"}); err != nil {
		t.Fatal(err)
	}
	check(true)
	if !now.Holds(t.Context(), held) {
		t.Fatal("covered inputs differ")
	}
}
