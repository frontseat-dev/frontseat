package cache

import (
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"hash"
	"maps"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/frontseat-dev/frontseat/build/execution"
)

// Both cache lookups use the same encoding, including for nested actions.
func answerOptions(action execution.Action) [2]uint64 {
	var flags uint64
	if action.Observed {
		flags |= 1
	}
	if action.Changes {
		flags |= 2
	}
	return [2]uint64{flags, uint64(action.StdoutAtMost)}
}

// definition is what an action is known by before it is made ready
// (Preparing): everything it is made of, and of each file it is given
// what its files say it held (Action.Files), as the snapshot already
// knows it. Two actions of one definition are made ready as one action,
// with one key, so what was answered for the one is the other's answer,
// and a build in which nothing changed is answered without its actions'
// roots being built again.
//
// It is what Bazel's action cache keys an action by before a remote
// action is built (ActionCacheChecker.mustExecute: the action's key, its
// environment and its inputs' metadata, at 94776af), and Pants's process
// cache by the input digest its snapshot already holds
// (process_execution/src/cache.rs, at 511d4a7).
//
// It holds more than decides the key, never less: the directory the files
// are read from, each path as it is written, and what decides nothing of
// the key but may of the answer (Observed, Changes, StdoutAtMost). Where that
// makes two definitions of one key, the second is made ready and found
// by its key, as before.
type definition [sha256.Size]byte

// defining writes an action's definition. One that cannot be written,
// an action whose files are not said (Action.Files) or a file of which
// cannot be said, is none: the action is made ready to be known. What
// each file was said to hold is kept, to make the action ready as that
// and nothing read after (fixed). A definer is used by one action at a
// time, and handed back (done) once nothing it keeps is used: once its
// action is answered.
type defining struct {
	hash   hash.Hash
	buffer []byte
	// names is where the names of a map are sorted, for one map at a
	// time.
	names []string
	// Iterating providers must survive sorting the files within each provider.
	providers []string
	// files are what the action was handed of its files, as read for its
	// definition; those of a root prepared beneath it are made apart.
	files fixed
}

// definitionOf returns an action's definition, and false where it has
// none; and the action with its files, and those of each root prepared
// beneath it, answered from what was read for the definition (fixed).
// Each file is read once. The definer is handed back (done) once the
// action returned is no longer used.
func definitionOf(action execution.Action) (*defining, definition, execution.Action, bool) {
	d := definers.Get().(*defining)
	if action.Files == nil {
		return d, definition{}, action, false
	}
	d.hash.Reset()
	d.buffer = d.buffer[:0]
	d.text("frontseat: an action's definition, 1")
	made, ok := d.action(action, 0)
	if !ok {
		return d, definition{}, action, false
	}
	d.flush()
	// Summed into what is buffered, which the hash is handed as a slice
	// and so is kept on no stack.
	var out definition
	copy(out[:], d.hash.Sum(d.buffer[:0]))
	return d, out, made, true
}

// done hands a definer back, to be used for another action.
func (d *defining) done() {
	d.files.live = nil
	clear(d.files.read)
	d.files.read = d.files.read[:0]
	definers.Put(d)
}

// definers are what writes definitions, each used by one at a time.
var definers = sync.Pool{New: func() any {
	return &defining{hash: sha256.New(), buffer: make([]byte, 0, spilled+512)}
}}

// spilled is how much of a definition is gathered before it is hashed.
const spilled = 4096

// action writes an action, beneath another at a depth.
func (d *defining) action(action execution.Action, depth int) (execution.Action, bool) {
	if action.Files == nil || depth > 8 {
		return action, false
	}
	// The action's own files are kept in the definer; those of a root
	// prepared beneath it, which few actions have, apart.
	files := &d.files
	if depth > 0 {
		files = &fixed{}
	}
	files.live, files.read = action.Files, files.read[:0]
	files.sealed.Store(false)
	files.stray.Store(false)
	d.text(action.Root)
	d.number(uint64(len(action.Inputs)))
	for _, input := range action.Inputs {
		d.text(input)
		if !d.file(files, action.Root, input) {
			return action, false
		}
	}
	d.texts(action.Directories)
	d.written(action.Written)
	d.number(uint64(len(action.Held)))
	for _, at := range d.sorted(keysOf(d.names, action.Held)) {
		held := action.Held[at]
		d.text(at)
		d.text(held.Digest.Hash)
		d.number(uint64(held.Digest.Size))
		d.flag(held.Directory)
		d.flag(held.Executable)
	}
	d.number(uint64(len(action.Copies)))
	d.providers = keysOf(d.providers, action.Copies)
	slices.Sort(d.providers)
	for _, at := range d.providers {
		copied := action.Copies[at]
		d.text(at)
		d.text(copied.From)
		d.written(copied.Written)
		d.number(uint64(len(copied.Files)))
		for _, file := range copied.Files {
			d.text(file)
			if !d.file(files, copied.From, file) {
				return action, false
			}
		}
	}
	d.number(uint64(len(action.Prepared)))
	var prepared map[string]execution.Action
	if len(action.Prepared) > 0 {
		prepared = make(map[string]execution.Action, len(action.Prepared))
	}
	var beneath []string
	if len(action.Prepared) > 0 {
		beneath = slices.Sorted(maps.Keys(action.Prepared))
	}
	for _, at := range beneath {
		d.text(at)
		made, ok := d.action(action.Prepared[at], depth+1)
		if !ok {
			return action, false
		}
		prepared[at] = made
	}
	d.text(action.WorkingDirectory)
	d.texts(action.Arguments)
	d.number(uint64(len(action.ActionIDArguments)))
	for _, i := range action.ActionIDArguments {
		d.number(uint64(i))
	}
	d.flag(action.Told != nil)
	d.bytes(action.Told)
	d.pairs(action.Environment)
	d.texts(action.Outputs)
	d.flag(action.StoreOutputDirectories)
	d.pairs(action.Platform)
	for _, option := range answerOptions(action) {
		d.number(option)
	}
	action.Files = files
	if prepared != nil {
		action.Prepared = prepared
	}
	return action, true
}

// file writes what a file of a directory was said to hold, as the files
// of the run say it of the directory and the file's path joined, keeping
// it to be fixed; false where it could not be said.
func (d *defining) file(into *fixed, directory, name string) bool {
	each := read{directory: directory, name: name}
	var err error
	plain := joinsPlainly(directory, name)
	known := false
	if knowing, can := into.live.(Knowing); can && plain {
		each.hash, each.size, each.executable, known = knowing.Known(directory, name)
	}
	in, can := into.live.(FilesIn)
	switch {
	case known:
	case can && plain:
		each.hash, each.size, each.executable, err = in.FileIn(directory, name)
	default:
		each.directory, each.name = "", filepath.Join(directory, name)
		each.hash, each.size, each.executable, err = into.live.File(each.name)
	}
	if err != nil {
		return false
	}
	d.text(each.hash)
	d.number(uint64(each.size))
	d.flag(each.executable)
	into.read = append(into.read, each)
	return true
}

// joinsPlainly says whether a directory and a path within it are, joined
// by filepath.Join, the two with a separator between: the directory
// absolute and clean, not the root, and the path clean and local.
func joinsPlainly(directory, name string) bool {
	return filepath.IsAbs(directory) && filepath.Clean(directory) == directory && directory != string(filepath.Separator) &&
		filepath.IsLocal(name) && filepath.Clean(name) == name
}

func (d *defining) written(files map[string]execution.Written) {
	d.number(uint64(len(files)))
	for _, at := range d.sorted(keysOf(d.names, files)) {
		written := files[at]
		d.text(at)
		d.bytes(written.Content)
		d.flag(written.Executable)
	}
}

func (d *defining) text(s string) {
	d.number(uint64(len(s)))
	for len(s) > 0 {
		n := min(len(s), cap(d.buffer)-len(d.buffer))
		d.buffer = append(d.buffer, s[:n]...)
		s = s[n:]
		d.spill()
	}
}

func (d *defining) bytes(b []byte) {
	d.number(uint64(len(b)))
	d.hash.Write(d.buffer)
	d.buffer = d.buffer[:0]
	d.hash.Write(b)
}

func (d *defining) texts(all []string) {
	d.number(uint64(len(all)))
	for _, each := range all {
		d.text(each)
	}
}

func (d *defining) pairs(values map[string]string) {
	d.number(uint64(len(values)))
	for _, name := range d.sorted(keysOf(d.names, values)) {
		d.text(name)
		d.text(values[name])
	}
}

func (d *defining) number(n uint64) {
	d.buffer = binary.AppendUvarint(d.buffer, n)
	d.spill()
}

func (d *defining) flag(b bool) {
	if b {
		d.buffer = append(d.buffer, 1)
	} else {
		d.buffer = append(d.buffer, 0)
	}
}

// spill hashes what is buffered once there is enough of it, so that
// what is buffered never grows.
func (d *defining) spill() {
	if len(d.buffer) >= spilled {
		d.flush()
	}
}

func (d *defining) flush() {
	d.hash.Write(d.buffer)
	d.buffer = d.buffer[:0]
}

// keysOf is a map's names, put where names are, which is given back.
func keysOf[V any](names []string, m map[string]V) []string {
	names = names[:0]
	for name := range m {
		names = append(names, name)
	}
	return names
}

// sorted sorts names and keeps where they are for the next map: what is
// returned is read before another map's names are asked for.
func (d *defining) sorted(names []string) []string {
	slices.Sort(names)
	d.names = names
	return names
}

// read is a file the definition read and what it was said to hold: by
// the directory it is in and its path there, which filepath.Join joins
// to the path the files of the run are asked by, the two with a
// separator between; or, where they do not join so, by that path alone
// (name), with no directory.
type read struct {
	directory, name string
	hash            string
	size            int64
	executable      bool
}

// parts are the path a file was read by, in parts to be read as one.
func (r read) parts() [3]string {
	if r.directory == "" {
		return [3]string{r.name}
	}
	return [3]string{r.directory, string(filepath.Separator), r.name}
}

// compare compares the path a file was read by with another, as
// strings.Compare compares the path whole.
func (r read) compare(at string) int { return compareParts(r.parts(), [3]string{at}) }

// before orders two files read by the paths they were read by.
func before(a, b read) int { return compareParts(a.parts(), b.parts()) }

// compareParts compares two strings, each given in parts, as
// strings.Compare compares them whole, joining nothing.
func compareParts(x, y [3]string) int {
	i, j, xi, yj := 0, 0, 0, 0
	for {
		for i < 3 && xi == len(x[i]) {
			i, xi = i+1, 0
		}
		for j < 3 && yj == len(y[j]) {
			j, yj = j+1, 0
		}
		switch {
		case i == 3 && j == 3:
			return 0
		case i == 3:
			return -1
		case j == 3:
			return 1
		}
		if c := cmp.Compare(x[i][xi], y[j][yj]); c != 0 {
			return c
		}
		xi, yj = xi+1, yj+1
	}
}

// FilesIn is files that can say what a file held by the directory it is
// in and its path there, exactly as File says it of the two joined by
// filepath.Join, without joining them: the source of a run, asked about
// every file of every action.
type FilesIn interface {
	FileIn(directory, name string) (hash string, size int64, executable bool, err error)
}

// Knowing is files that can say, as FileIn does, what the run already
// holds of a file it has asked about, without looking at the file again:
// what an action's definition is made of. Where it holds nothing settled
// of the file, known is false, and the file is asked about. Only a file
// asked for again once its action is made ready is looked at again,
// so that one changed since is found where the action is sent.
type Knowing interface {
	Known(directory, name string) (hash string, size int64, executable bool, known bool)
}

// fixed is an action's files as its definition read them: what it is
// made ready with (Preparing.Prepare) is what its definition was written
// of, file for file, and so its key is the key of that definition and
// of nothing read before or after. Once it is made ready (seal), every
// file is asked of the files the run reads (live) again, so that a file
// the run rewrote since is found so where the action is sent
// (ErrRewritten). A file asked for that the definition did not read is
// asked of the live files too, and the definition is not taken for the
// key then (strayed).
type fixed struct {
	live execution.Files
	// read are the files the definition read, sorted by their paths
	// before any is asked for (sortAll).
	read   []read
	sealed atomic.Bool
	stray  atomic.Bool
}

var _ execution.Files = (*fixed)(nil)

// File implements Files.
func (f *fixed) File(at string) (string, int64, bool, error) {
	if !f.sealed.Load() {
		if i, there := slices.BinarySearchFunc(f.read, at, read.compare); there {
			known := f.read[i]
			return known.hash, known.size, known.executable, nil
		}
		f.stray.Store(true)
	}
	return f.live.File(at)
}

// Content implements Files: content is read for whoever must know it,
// of the run's files.
func (f *fixed) Content(at string) ([]byte, error) { return f.live.Content(at) }

// seal has every file asked of the run's files from now on.
func (f *fixed) seal() { f.sealed.Store(true) }

// sortAll sorts what was read of an action's files, and of those of
// each root prepared beneath it, by path, before it is made ready and
// any is asked for.
func sortAll(action execution.Action) {
	files, is := action.Files.(*fixed)
	if !is {
		return
	}
	slices.SortFunc(files.read, before)
	for _, beneath := range action.Prepared {
		sortAll(beneath)
	}
}

// sealAll seals an action's fixed files, and those of each root prepared
// beneath it, and says whether each was made ready with what its
// definition read alone.
func sealAll(action execution.Action) bool {
	files, is := action.Files.(*fixed)
	if !is {
		return false
	}
	files.seal()
	alone := !files.stray.Load()
	for _, beneath := range action.Prepared {
		alone = sealAll(beneath) && alone
	}
	return alone
}
