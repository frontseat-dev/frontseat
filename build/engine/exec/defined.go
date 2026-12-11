package exec

import (
	"crypto/sha256"
	"encoding/binary"
	"hash"
	"path/filepath"
	"slices"
	"sync/atomic"
)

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
// the key but may of the answer (Observed, StdoutAtMost). Where that
// makes two definitions of one key, the second is made ready and found
// by its key, as before.
type definition [sha256.Size]byte

// defining writes an action's definition. One that cannot be written,
// an action whose files are not said (Action.Files) or a file of which
// cannot be said, is none: the action is made ready to be known. Where
// fixed is given, what each file was said to hold is kept in it, to make
// the action ready as that and nothing read after (fixed).
type defining struct {
	hash   hash.Hash
	buffer []byte
}

// definitionOf returns an action's definition, and false where it has
// none. With fixed, the action returned has its files, and those of each
// root prepared beneath it, answered from what was read here.
func definitionOf(action Action, fix bool) (definition, Action, bool) {
	if action.Files == nil {
		return definition{}, action, false
	}
	d := defining{hash: sha256.New(), buffer: make([]byte, 0, 512)}
	d.text("frontseat: an action's definition, 1")
	made, ok := d.action(action, fix, 0)
	if !ok {
		return definition{}, action, false
	}
	d.flush()
	var out definition
	d.hash.Sum(out[:0])
	return out, made, true
}

// action writes an action, beneath another at a depth.
func (d *defining) action(action Action, fix bool, depth int) (Action, bool) {
	if action.Files == nil || depth > 8 {
		return action, false
	}
	var files *fixed
	if fix {
		files = &fixed{live: action.Files, said: make(map[string]said, len(action.Inputs))}
	}
	d.text(action.Root)
	d.number(uint64(len(action.Inputs)))
	for _, input := range action.Inputs {
		d.text(input)
		if !d.file(action.Files, files, filepath.Join(action.Root, input)) {
			return action, false
		}
	}
	d.texts(action.Directories)
	d.number(uint64(len(action.Written)))
	for _, at := range sortedKeys(action.Written) {
		written := action.Written[at]
		d.text(at)
		sum := sha256.Sum256(written.Content)
		d.bytes(sum[:])
		d.number(uint64(len(written.Content)))
		d.flag(written.Executable)
	}
	d.number(uint64(len(action.Held)))
	for _, at := range sortedKeys(action.Held) {
		held := action.Held[at]
		d.text(at)
		d.text(held.Digest.Hash)
		d.number(uint64(held.Digest.Size))
		d.flag(held.Directory)
		d.flag(held.Executable)
	}
	d.number(uint64(len(action.Copies)))
	for _, at := range sortedKeys(action.Copies) {
		copied := action.Copies[at]
		d.text(at)
		d.text(copied.From)
		d.number(uint64(len(copied.Files)))
		for _, file := range copied.Files {
			d.text(file)
			if !d.file(action.Files, files, filepath.Join(copied.From, file)) {
				return action, false
			}
		}
	}
	d.number(uint64(len(action.Prepared)))
	var prepared map[string]Action
	if fix && len(action.Prepared) > 0 {
		prepared = make(map[string]Action, len(action.Prepared))
	}
	for _, at := range sortedKeys(action.Prepared) {
		d.text(at)
		beneath, ok := d.action(action.Prepared[at], fix, depth+1)
		if !ok {
			return action, false
		}
		if prepared != nil {
			prepared[at] = beneath
		}
	}
	d.text(action.WorkingDirectory)
	d.texts(action.Arguments)
	d.pairs(action.Environment)
	d.texts(action.Outputs)
	d.pairs(action.Platform)
	d.flag(action.Observed)
	d.number(uint64(action.StdoutAtMost))
	if fix {
		action.Files = files
		if prepared != nil {
			action.Prepared = prepared
		}
	}
	return action, true
}

// file writes what a file was said to hold, keeping it where it is to be
// fixed; false where it could not be said.
func (d *defining) file(files Files, into *fixed, at string) bool {
	hash, size, executable, err := files.File(at)
	if err != nil {
		return false
	}
	d.text(hash)
	d.number(uint64(size))
	d.flag(executable)
	if into != nil {
		into.said[at] = said{hash: hash, size: size, executable: executable}
	}
	return true
}

func (d *defining) text(s string) {
	d.number(uint64(len(s)))
	d.buffer = append(d.buffer, s...)
	d.spill()
}

func (d *defining) bytes(b []byte) {
	d.number(uint64(len(b)))
	d.buffer = append(d.buffer, b...)
	d.spill()
}

func (d *defining) texts(all []string) {
	d.number(uint64(len(all)))
	for _, each := range all {
		d.text(each)
	}
}

func (d *defining) pairs(values map[string]string) {
	d.number(uint64(len(values)))
	for _, name := range sortedKeys(values) {
		d.text(name)
		d.text(values[name])
	}
}

func (d *defining) number(n uint64) { d.buffer = binary.AppendUvarint(d.buffer, n) }

func (d *defining) flag(b bool) {
	if b {
		d.buffer = append(d.buffer, 1)
	} else {
		d.buffer = append(d.buffer, 0)
	}
}

// spill hashes what is buffered once there is enough of it.
func (d *defining) spill() {
	if len(d.buffer) >= 4096 {
		d.flush()
	}
}

func (d *defining) flush() {
	d.hash.Write(d.buffer)
	d.buffer = d.buffer[:0]
}

// sortedKeys is a map's keys, sorted.
func sortedKeys[V any](m map[string]V) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for key := range m {
		out = append(out, key)
	}
	slices.Sort(out)
	return out
}

// said is what a file was said to hold.
type said struct {
	hash       string
	size       int64
	executable bool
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
	live   Files
	said   map[string]said
	sealed atomic.Bool
	stray  atomic.Bool
}

var _ Files = (*fixed)(nil)

// File implements Files.
func (f *fixed) File(at string) (string, int64, bool, error) {
	if !f.sealed.Load() {
		if known, there := f.said[at]; there {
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

// sealAll seals an action's fixed files, and those of each root prepared
// beneath it, and says whether each was made ready with what its
// definition read alone.
func sealAll(action Action) bool {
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
