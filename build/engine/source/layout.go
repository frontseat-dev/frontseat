package source

import (
	"context"
	"io/fs"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
)

// The main walk records immediate children before applying ignore rules.
// Equal names and types under the same rules imply the same sorted names
// and coverage. Symlinks require the normal walk to resolve their targets.
type layout struct {
	ignore   string
	dirs     map[string]directoryListing
	names    []string
	complete map[string]bool
}

type directoryListing struct {
	at       string
	info     fs.FileInfo
	children []child
}

type child struct {
	name string
	kind fs.FileMode
	// Only included files have a path and a unique slot in walk order.
	file  string
	index int
}

type observation struct {
	name string
	as   looked
}

func scanWorkers(items, procs int) int {
	// On APFS, concurrent opens dominate directory verification and
	// missing-path probes. Four workers beat sixteen on an M4 Max.
	if runtime.GOOS == "darwin" {
		return min(items, procs, 4)
	}
	return min(items, procs)
}

// Validate every directory from the previous walk independently.
// The workers share only immutable evidence and write disjoint slots.
// Publish no partial result on an error or a changed entry.
func (l *layout) refresh(ctx context.Context, t *taken) bool {
	dirs := make([]directoryListing, 0, len(l.dirs))
	for _, dir := range l.dirs {
		dirs = append(dirs, dir)
	}
	seen := make([]observation, len(l.names))
	workers := scanWorkers(len(dirs), runtime.GOMAXPROCS(0))
	valid := make([]bool, workers)
	var wg sync.WaitGroup
	for worker := range workers {
		wg.Go(func() {
			for i := worker; i < len(dirs); i += workers {
				dir := dirs[i]
				if ctx.Err() != nil || !verifyChildren(dir, seen) {
					return
				}
			}
			valid[worker] = true
		})
	}
	wg.Wait()
	for _, ok := range valid {
		if !ok {
			return false
		}
	}
	listed := make(map[string]looked, len(seen))
	for _, file := range seen {
		listed[file.name] = file.as
	}
	t.layout, t.complete, t.names, t.listed = l, l.complete, l.names, listed
	return true
}

func verifyChildren(dir directoryListing, seen []observation) bool {
	f, err := os.OpenFile(dir.at, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	// Verify the opened descriptor before enumerating any children.
	info, err := f.Stat()
	if err != nil || !os.SameFile(dir.info, info) {
		return false
	}
	return verifyEntries(f, dir.children, seen)
}

func verifyEntries(f *os.File, want []child, seen []observation) bool {
	// Readdir stats each child relative to the verified descriptor on Unix.
	// A lazy DirEntry.Info can instead reopen a replaced parent by name.
	entries, err := f.Readdir(-1)
	if err != nil || len(entries) != len(want) {
		return false
	}
	slices.SortFunc(entries, func(a, b fs.FileInfo) int { return strings.Compare(a.Name(), b.Name()) })
	for i, entry := range entries {
		old := want[i]
		if entry.Name() != old.name || entry.Mode().Type() != old.kind {
			return false
		}
		if old.file != "" {
			if !entry.Mode().IsRegular() {
				return false
			}
			seen[old.index] = observation{old.file, look(entry)}
		}
	}
	return true
}
