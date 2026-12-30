package source

import (
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"syscall"
	"testing"
	"time"
)

func TestScanWorkersRespectDirectoryAndProcessorLimits(t *testing.T) {
	limit := 16
	if runtime.GOOS == "darwin" {
		limit = 4
	}
	for _, tc := range []struct{ dirs, procs, want int }{
		{0, 16, 0}, {2, 16, 2}, {1000, 2, 2}, {1000, 16, limit},
	} {
		if got := scanWorkers(tc.dirs, tc.procs); got != tc.want {
			t.Errorf("%d directories on %d processors got %d workers, want %d", tc.dirs, tc.procs, got, tc.want)
		}
	}
}

func TestLayoutReadsMetadataFromOpenedDirectory(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "dir")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "file"), []byte("a"), 0600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := os.Rename(dir, filepath.Join(root, "original")); err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	if err := os.WriteFile(filepath.Join(other, "file"), []byte("different"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, dir); err != nil {
		t.Fatal(err)
	}
	seen := make([]observation, 1)
	if !verifyEntries(f, []child{{name: "file", file: "dir/file"}}, seen) || seen[0].as.size != 1 {
		t.Fatalf("read from replacement: %v", seen)
	}
}

func TestLayoutReuseMatchesFreshWalk(t *testing.T) {
	root := t.TempDir()
	tree := Tree{Root: root, Paths: map[string]string{"": "."}}
	k := &Keeper{now: later}
	at := func(name string) string { return filepath.Join(root, name) }
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	write := func(name, body string) { t.Helper(); must(os.WriteFile(at(name), []byte(body), 0600)) }
	must(os.Mkdir(at("src"), 0755))
	write("src/a", "old")
	var previous *layout
	check := func(reuse bool) {
		t.Helper()
		s, err := k.Take(t.Context(), tree)
		must(err)
		fresh, err := new(Keeper).Take(t.Context(), tree)
		must(err)
		got, want := s.repositories[""], fresh.repositories[""]
		if !slices.Equal(got.names, want.names) || !maps.Equal(got.listed, want.listed) || !maps.Equal(got.complete, want.complete) || !maps.Equal(got.links, want.links) {
			t.Fatalf("warm %v, fresh %v", got.names, want.names)
		}
		if (got.layout != nil && got.layout == previous) != reuse {
			t.Fatalf("layout reuse, want %v", reuse)
		}
		previous = got.layout
	}
	check(false)
	check(true)
	write("src/a", "new contents")
	check(true)
	must(os.Chmod(at("src/a"), 0755))
	check(true)
	write("src/b", "added")
	check(false)
	info, err := os.Stat(at("src"))
	must(err)
	must(os.Rename(at("src/b"), at("src/c")))
	must(os.Chtimes(at("src"), time.Now(), info.ModTime()))
	check(false)
	must(os.Remove(at("src/c")))
	check(false)
	write(IgnoreFile, "src/a\n")
	check(false)
	write(IgnoreFile, "src/b\n")
	check(false)
	must(os.Mkdir(at("src/.hidden"), 0755))
	check(false)
	check(true)
	must(os.Symlink("a", at("src/link")))
	check(false)
	check(false)
}

func TestDirectoryTimeDoesNotDetermineMembership(t *testing.T) {
	root := t.TempDir()
	tree := Tree{Root: root, Paths: map[string]string{"": "."}}
	k := &Keeper{now: func() time.Time { return time.Unix(1, 0) }}
	take := func() *taken {
		s, err := k.Take(t.Context(), tree)
		if err != nil {
			t.Fatal(err)
		}
		return s.repositories[""]
	}
	before := take()
	if before.layout == nil {
		t.Fatal("missing layout")
	}
	info, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(root, time.Now(), time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if take().layout != before.layout {
		t.Fatal("directory timestamp invalidated unchanged membership")
	}
	if err := os.WriteFile(filepath.Join(root, "new"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(root, time.Now(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if _, ok := take().listed["new"]; !ok {
		t.Fatal("new file hidden by restored directory time")
	}
}

func TestLayoutRejectsDirectoryReplacedByPipe(t *testing.T) {
	dir := t.TempDir()
	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}

	pipe := filepath.Join(dir, "pipe")
	if err := syscall.Mkfifo(pipe, 0600); err != nil {
		t.Fatal(err)
	}
	done := make(chan bool, 1)
	go func() { done <- verifyChildren(directoryListing{at: pipe, info: info}, nil) }()
	select {
	case ok := <-done:
		if ok {
			t.Fatal("accepted pipe")
		}
	case <-time.After(time.Second):
		f, _ := os.OpenFile(pipe, os.O_RDWR|syscall.O_NONBLOCK, 0)
		if f != nil {
			f.Close()
		}
		t.Fatal("blocked on pipe")
	}
}

func TestLayoutRejectsReplacedDirectoryWithSameChildren(t *testing.T) {
	root := t.TempDir()
	tree := Tree{Root: root, Paths: map[string]string{"": "."}}
	k := new(Keeper)
	dir := filepath.Join(root, "sub")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	before, err := k.Take(t.Context(), tree)
	if err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(t.TempDir(), "moved")
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}

	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	after, err := k.Take(t.Context(), tree)
	if err != nil {
		t.Fatal(err)
	}
	if before.repositories[""].layout == after.repositories[""].layout {
		t.Fatal("trusted replacement")
	}
}
