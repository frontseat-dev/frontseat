package source

import (
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Keeper is what a daemon keeps of its workspace's files from one run
// to the next: what each file held, for as long as the file looks as it
// did then. A run that begins is told, and reads only the files that
// look different or that no run has read.
//
// How a file looks is its size, when it was written, when anything of
// it last changed, which file of the disk it is, and what may be done
// with it. Reading every file for every command is what a build of any
// size cannot afford, and Bazel and Buck2 go by the same.
//
// A file written again within the moment its times are told in looks
// as it did, where its size is the same: Linux before 6.13 tells them
// in the kernel's ticks, a few milliseconds. So what a file held is
// gone by its look only where it was read once the file had settled:
// twenty milliseconds after it was last written or changed, or two
// seconds where its times are told in whole seconds. What was read
// sooner is not kept for the run after, which reads the file again,
// and the run that read it reads it again whenever it is asked, until
// it has settled: by then a change to it shows. Git holds its index to
// the same ("racily clean" entries), and
// Bazel waits the moment out at the end of a build
// (TimestampGranularityMonitor).
//
// A keeper opened from a file (OpenKeeper) is saved there when its
// daemon ends (Save), and the daemon started after it knows what it
// knew, as far as that says there.
type Keeper struct {
	// now is the time; time.Now unless a test says otherwise.
	now func() time.Time
	// file is where it is saved, so that what it knew outlives the
	// daemon, and program the program that saves it there; no file, it
	// is not saved.
	file, program string
	// fileSystem is the file system a directory is on and whether it is
	// known to date a file's changes itself; the system's own answer
	// (fileSystemOf) unless a test says otherwise.
	fileSystem func(directory string) (string, bool)

	mu    sync.Mutex
	files map[string]kept
	// Immutable directory evidence from the last successful listing, by
	// resolved repository root. Never saved across daemon restarts.
	layouts map[string]*layout
	// Only Content requests retain bytes. Ordinary plugin and source
	// reads leave just their metadata. This map is never persisted.
	content      map[string]cachedBytes
	contentBytes int
	// before is what the daemon before this one saved, until the first
	// run begins and says what directory it is asked of.
	before *saved
	// root and places are the directory the run that began last was of,
	// and where each of its repositories was; no places, no run has
	// begun.
	root   string
	places map[string]place
	// dates is whether each place a run of a keeper that is saved held a
	// repository at is on a file system known to date a file's changes
	// itself, and untold those that are not, until the daemon has been
	// told of them (Unkept).
	dates  map[place]bool
	untold []Unkept
}

// clock is the time.
func (k *Keeper) clock() time.Time {
	if k.now != nil {
		return k.now()
	}
	return time.Now()
}

// settles is how long after a file was last written or changed what it
// held is not kept: longer than the moment its times are told in.
func settles(as looked) time.Duration {
	if newest(as)%int64(time.Second) == 0 {
		return 2 * time.Second
	}
	return 20 * time.Millisecond
}

// newest is when a file was last written or changed, in nanoseconds.
func newest(as looked) int64 { return max(as.written, as.changed) }

// Take lists the files of each repository as they are now: the source
// of a run that begins now. How each link it follows looked is kept
// with it, for whoever waits for what the run read to change
// (Snapshot.Looks).
func (k *Keeper) Take(ctx context.Context, tree Tree) (*Snapshot, error) {
	return k.take(ctx, tree, true)
}

// TakeUnwatched is Take for whoever reads the files and never waits for
// them to change, a graph request: how the links looked is not kept,
// nor looked at.
func (k *Keeper) TakeUnwatched(ctx context.Context, tree Tree) (*Snapshot, error) {
	return k.take(ctx, tree, false)
}

// take is Take, keeping how the links looked where it is watched.
func (k *Keeper) take(ctx context.Context, tree Tree, watched bool) (*Snapshot, error) {
	// The workspace is named in full: a file is known by where it is,
	// whatever directory the daemon is in.
	root, err := filepath.Abs(tree.Root)
	if err != nil {
		return nil, err
	}
	tree.Root = root
	if err := tree.apart(); err != nil {
		return nil, err
	}
	s := &Snapshot{Tree: tree, keeper: k, at: k.clock().UnixNano(), repositories: map[string]*taken{}}
	places := make(map[string]place, len(tree.Paths))
	k.mu.Lock()
	previous := k.layouts
	k.mu.Unlock()
	next := make(map[string]*layout, len(tree.Paths))
	for _, repository := range tree.Repositories() {
		t, err := tree.list(ctx, repository, watched, previous, true)
		if err != nil {
			return nil, err
		}
		// The ignore file was read as the run began: it had settled
		// where it had by then.
		if read, there := t.held[IgnoreFile]; there {
			read.settled = settledBy(read.looked, s.at)
			t.held[IgnoreFile] = read
		}
		s.repositories[repository] = t
		if t.layout != nil {
			next[t.directory] = t.layout
		}
		if at, known := placed(t.directory); known {
			places[repository] = at
		}
	}
	k.mu.Lock()
	k.layouts = next
	k.mu.Unlock()
	// What the daemon before this one saved is taken up before what is
	// no longer listed is let go, so that nothing saved outlives its
	// file.
	k.begin(root, places, s.repositories)
	for _, t := range s.repositories {
		k.only(t)
	}
	return s, nil
}

// kept returns what a file held when it looked a certain way, if that
// is known.
func (k *Keeper) kept(at string, as looked) (kept, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	known, there := k.files[at]
	if !there || known.looked != as {
		return kept{}, false
	}
	return known, true
}

// Bound both payload and map overhead, including for tiny inputs.
const (
	maxContentBytes   = 4 << 20
	maxContentEntries = 256
)

type cachedBytes struct {
	hash, data string
}

func (k *Keeper) cachedContent(at string, as looked) (cachedBytes, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	data, ok := k.content[at]
	known := k.files[at]
	return data, ok && known.settled && known.looked == as && known.held.hash == data.hash
}

func (k *Keeper) rememberContent(at, hash string, data []byte) {
	if len(data) > maxContentBytes {
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if known := k.files[at]; !known.settled || known.held.hash != hash {
		return
	}
	if old, ok := k.content[at]; ok {
		if old.hash == hash {
			return
		}
		k.dropContent(at)
	}
	if k.content == nil || len(k.content) >= maxContentEntries || k.contentBytes+len(data) > maxContentBytes {
		k.content = make(map[string]cachedBytes)
		k.contentBytes = 0
	}
	k.content[at] = cachedBytes{hash, string(data)}
	k.contentBytes += len(data)
}

// Called with k.mu held.
func (k *Keeper) dropContent(at string) {
	k.contentBytes -= len(k.content[at].data)
	delete(k.content, at)
}

// settled reports whether a file that looks so has settled by now: the
// moment its times are told in has passed since it was last written or
// changed, so that a write from now on shows in how it looks.
//
// A file said to be written at a time still to come is gone by when it
// last changed: that time is set only by changing the file, which the
// disk dates itself, so it would otherwise be read for every ask until
// the day it names. Not held: the daemon's clock is held against the
// disk's, and a disk whose clock runs behind the daemon's by more than
// the moment (a remote one) has a file settle too soon.
func (k *Keeper) settled(as looked) bool { return settledBy(as, k.clock().UnixNano()) }

// settledBy reports whether a file that looks so had settled by a time,
// in nanoseconds.
func settledBy(as looked, at int64) bool {
	return at-lastBy(as, at) >= int64(settles(as))
}

// lastBy is when a file that looks so was last written or changed, as
// it is gone by at a time, in nanoseconds: one said to be written at a
// time still to come by when it last changed (settled).
func lastBy(as looked, at int64) int64 {
	if as.written > at && as.changed <= at {
		return as.changed
	}
	return newest(as)
}

// keep records what a file held, and how it looked; or lets go of what
// was known of it, where it was read before it had settled, which
// whoever read it says: it is so of the moment before the read.
func (k *Keeper) keep(at string, found kept) {
	if !found.settled {
		k.forget(at)
		return
	}
	k.record(at, found)
}

// A metadata-only record supports MayHaveChanged but never authorizes reuse.
func (k *Keeper) record(at string, found kept) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.files == nil {
		k.files = map[string]kept{}
	}
	if old, ok := k.content[at]; ok && old.hash != found.held.hash {
		k.dropContent(at)
	}
	k.files[at] = found
}

// forget lets go of what was known of a file.
func (k *Keeper) forget(at string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	delete(k.files, at)
	k.dropContent(at)
}

// only lets go of what was known of the files of a repository that are
// not listed in it now, so that what is kept is no more than what is
// there.
func (k *Keeper) only(t *taken) {
	k.mu.Lock()
	defer k.mu.Unlock()
	beneath := t.directory + string(filepath.Separator)
	for at := range k.files {
		rel, within := strings.CutPrefix(at, beneath)
		if !within {
			continue
		}
		if _, listed := t.listed[filepath.ToSlash(rel)]; !listed {
			delete(k.files, at)
			k.dropContent(at)
		}
	}
}

// looked is how a file looked without its content being read.
type looked struct {
	size int64
	// written and changed are when its content was last written and when
	// anything of it last changed, in nanoseconds.
	written, changed int64
	// file is which file of the disk it is.
	device, file uint64
	mode         fs.FileMode
}

// look returns how a file looks.
func look(info fs.FileInfo) looked {
	device, file, changed := identity(info)
	return looked{size: info.Size(), written: info.ModTime().UnixNano(), changed: changed, device: device, file: file, mode: info.Mode()}
}

// unlooked is how a file looks that could not be looked at: unlike any
// file, and unlike one that is not there, so that whatever it becomes
// looks otherwise.
var unlooked = looked{size: -1}

// noFile is how what is no file looks, a directory or a pipe: by what
// it is and nothing else of it, unlike any file, unlike one that is not
// there and unlike what could not be looked at.
func noFile(info fs.FileInfo) looked { return looked{size: -1, mode: info.Mode().Type()} }

// named is how a file asked for by its name looks, as the file system
// answers a look at it: how it looks, where it is a file; what it is,
// where it is no file; that it could not be looked at, where it could
// not; and whether it is there at all. The one answer for a run and for
// whoever waits for what the run read to change.
func named(info fs.FileInfo, err error) (as looked, there bool) {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return looked{}, false
	case err != nil:
		return unlooked, true
	case !info.Mode().IsRegular():
		return noFile(info), true
	}
	return look(info), true
}
