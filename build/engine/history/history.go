// Package history stores run events and output, and recovers durable records.
package history

import (
	"bufio"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/encoding/protodelim"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	"github.com/frontseat-dev/frontseat/core/lockfile"
	buildv1 "github.com/frontseat-dev/frontseat/sdk/go/api/frontseat/build/v1alpha1"
)

// Store is where a daemon's runs outlive it: a directory of the
// daemon's own, with a directory for each run, named by the run's id,
// which holds the run's record: the run as it was made and then each of
// its events as it happened. What the runs' actions printed is beside
// them, once for all of them, each under its digest (printedDir): a
// build with nothing to do prints what the one before it printed, and
// writes none of it again.
//
// A run is what its events say: the daemon that comes after reads the
// record and has the run. Nothing of it is kept anywhere else.
type Store struct {
	dir string
	// held is the directory's lock, held from Open until Release.
	held *lockfile.Lock
	// printed is the directory of what was printed, opened as a root
	// (os.Root): every file of it is written, read and removed through
	// it, so nothing it does is led outside it. It is not closed by
	// Release, since what a daemon kept is read after it has let the
	// directory go, and is closed with the store, by the collector.
	printed *os.Root

	// mu guards prints and runs.
	mu sync.Mutex
	// prints is what is kept of what was printed, by its digest's hash:
	// kept while a run names it, and removed once none does.
	prints map[string]*print
	// runs is, for each run, what it names of prints.
	runs map[string]map[string]*print
}

// print is something printed, kept once for every run that names it:
// one for each digest, from the first run that names it to the last,
// whether its file is there or not. The store's mu guards it.
type print struct {
	// names is how many runs name it.
	names int
	// absent is whether its file is not there: never written, not
	// written whole, or found gone. Whoever prints it next writes it.
	absent bool
	// writing is the write of its file under way, if one is.
	writing *pending
}

// pending is one write of a print's file: done is closed once it has
// ended, failed or not.
type pending struct {
	done   chan struct{}
	failed error
}

// A run's id names its directory: IDPrefix, then IDBytes random bytes
// in lowercase hex. Whoever makes a run names it so, and what is in the
// directory under another name is no run's.
const (
	IDPrefix = "build_"
	IDBytes  = 6
)

// lockFile is what a daemon holds while it keeps its runs in a
// directory.
const lockFile = "lock"

// Release lets the directory go, for the daemon that comes after.
func (h *Store) Release() {
	if h.held != nil {
		h.held.Close()
		h.held = nil
	}
}

const (
	recordFile = "record"
	printedDir = "printed"
	// writing begins the name of what an action printed while it is
	// being written, beside where it will be.
	writing = ".writing-"
)

// Open returns the runs kept in a directory, making it where it is
// not there, and takes the directory for one daemon until Release. Two
// daemons that kept their runs in one directory would each take the
// other's runs under way for runs a daemon died under, end them, and
// let them go. So a directory is one daemon's at a time, as Bazel's
// output base and Buck2's daemon directory are, and a daemon that is
// given another's says so and does not start.
func Open(dir string) (*Store, error) {
	if dir == "" {
		return nil, errors.New("the daemon was given no directory to keep its builds in (--state)")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("the builds' records: %w", err)
	}
	// A directory another let go of a moment ago is waited for
	// (lockfile.Take): one that ended without letting go is held until
	// a program it was starting executes.
	file, held, err := lockfile.Take(filepath.Join(dir, lockFile))
	if err != nil {
		return nil, fmt.Errorf("the builds' records: %w", err)
	}
	if held {
		return nil, fmt.Errorf("the directory %s is where another daemon keeps its builds: a directory is one daemon's at a time", dir)
	}
	printed, err := openPrinted(dir)
	if err != nil {
		file.Close()
		return nil, fmt.Errorf("the builds' records: %w", err)
	}
	return &Store{dir: dir, held: file, printed: printed, prints: map[string]*print{}, runs: map[string]map[string]*print{}}, nil
}

// openPrinted opens the directory of what was printed, making it where
// it is not there, as a root. The directory of the runs and it are each
// refused where they are a link or no directory: what the store writes
// and removes there is its own, and a link would lead it to what is not.
func openPrinted(dir string) (*os.Root, error) {
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("%s is a link or no directory: the builds are kept only in a directory itself", dir)
	}
	runs, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer runs.Close()
	if err := runs.Mkdir(printedDir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	if info, err := runs.Lstat(printedDir); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("%s is a link or no directory: what was printed is kept only in a directory itself", filepath.Join(dir, printedDir))
	}
	return runs.OpenRoot(printedDir)
}

// Record is one run's place in the history, open to be added to.
type Record struct {
	dir   string
	id    string
	store *Store

	// The events are written through a buffer, which is written out a
	// moment after the first event it holds and when the run ends: an
	// Event at a time is a write for each, six thousand of them for a
	// build of three thousand actions with nothing to do. Bazel writes
	// its build's events to a file the same way, as often
	// (FileTransport, a quarter of a second).
	mu      sync.Mutex
	file    *os.File
	events  *eventWriter
	pending *time.Timer
	closed  bool
	// failed is the first error a write of the record had.
	failed error
}

// Only records receiving events need encoding and write buffers.
// A daemon can reopen its entire history without allocating either.
type eventWriter struct {
	*bufio.Writer
	scratch [512]byte
}

// settles is how long an event may be held before it is in the record.
const settles = 250 * time.Millisecond

// Begin makes a run's place and writes the run as it was made.
func (h *Store) Begin(made *buildv1.Build) (*Record, error) {
	dir := filepath.Join(h.dir, made.GetId())
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("keeping the build %s: %w", made.GetId(), err)
	}
	file, err := os.OpenFile(filepath.Join(dir, recordFile), os.O_WRONLY|os.O_CREATE|os.O_EXCL|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("keeping the build %s: %w", made.GetId(), err)
	}
	r := &Record{dir: dir, id: made.GetId(), store: h, file: file}
	// The run as it was made is in its record at once: a record without
	// it is no run.
	if _, err := protodelim.MarshalTo(file, made); err != nil {
		file.Close()
		return nil, fmt.Errorf("keeping the build %s: %w", made.GetId(), err)
	}
	return r, nil
}

// Event adds an event to the run's record. It is in the record a moment
// later, or when the run ends.
func (r *Record) Event(e *buildv1.BuildEvent) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return errors.New("the build's record is closed")
	}
	if r.failed != nil {
		return r.failed
	}
	// Same framing as protodelim.MarshalTo. Encode before writing the
	// length so a failed marshal leaves no partial record.
	if r.events == nil {
		r.events = &eventWriter{Writer: bufio.NewWriterSize(r.file, 64<<10)}
	}
	data, err := proto.MarshalOptions{}.MarshalAppend(r.events.scratch[:0], e)
	if err == nil {
		_, err = r.events.Write(protowire.AppendVarint(r.events.AvailableBuffer(), uint64(len(data))))
	}
	if err == nil {
		_, err = r.events.Write(data)
	}
	if err != nil {
		r.failed = err
		return err
	}
	if r.pending == nil {
		r.pending = time.AfterFunc(settles, r.settle)
	}
	return nil
}

// settle writes out the events held. What could not be written is
// said to whoever adds the next event, or asks whether the record is
// whole.
func (r *Record) settle() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pending = nil
	r.flushLocked()
}

func (r *Record) flushLocked() {
	if r.events != nil && r.failed == nil {
		r.failed = r.events.Flush()
	}
}

// Written writes out the events held, and returns the first error any
// write of the record has had: a run is told before it says how it
// ended whether what it did is kept.
func (r *Record) Written() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.flushLocked()
	return r.failed
}

// Close lets the record go: the run has had its last event, and every
// Event is in the record.
func (r *Record) Close() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil
	}
	r.closed = true
	if r.pending != nil {
		r.pending.Stop()
	}
	err := r.failed
	if r.events != nil {
		// Even if encoding failed, keep the complete events before it.
		if flushed := r.events.Flush(); err == nil {
			err = flushed
		}
		r.events = nil
	}
	if closed := r.file.Close(); err == nil {
		err = closed
	}
	return err
}

// Empty stdout and stderr share only the immutable hash string.
var emptyPrintHash = printHash(nil)

func printHash(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

// Print keeps what an action printed and returns its digest. It is
// kept once, for every run that names it: what was printed before, by
// this run or another the store keeps, is not written again. The file is
// whole or it is not there: it is written beside and moved into place.
// It is not held back until the disk has it, which costs two
// milliseconds a file and is for a machine that loses power: a record
// is kept for the daemon that comes after one that died, and what a
// daemon wrote the machine still has.
func (r *Record) Print(content []byte) (*buildv1.Digest, error) {
	if len(content) == 0 {
		return &buildv1.Digest{Hash: emptyPrintHash}, nil
	}
	digest := &buildv1.Digest{Hash: printHash(content), SizeBytes: int64(len(content))}
	h, hash := r.store, digest.GetHash()
	h.mu.Lock()
	kept := h.prints[hash]
	if kept == nil {
		kept = &print{absent: true}
		h.prints[hash] = kept
	}
	h.named(r.id, hash, kept)
	under, write := kept.writing, kept.writing == nil && kept.absent
	if write {
		under = &pending{done: make(chan struct{})}
		kept.writing = under
	}
	h.mu.Unlock()
	switch {
	case write:
		under.failed = h.write(hash, content)
		h.mu.Lock()
		kept.absent, kept.writing = under.failed != nil, nil
		h.mu.Unlock()
		close(under.done)
	case under != nil:
		<-under.done
	default:
		return digest, nil
	}
	return digest, under.failed
}

// named says a run names a print, which the caller keeps (prints): once
// for each run, however often the run names it. The caller holds mu.
func (h *Store) named(id, hash string, kept *print) {
	names := h.runs[id]
	if names == nil {
		names = map[string]*print{}
		h.runs[id] = names
	}
	if _, named := names[hash]; named {
		return
	}
	names[hash] = kept
	kept.names++
}

// isDigest says whether a hash is a digest as the store names what was
// printed: a SHA-256 in lower-case hex, and nothing else, so that it
// names one file of printedDir and nothing beyond it.
func isDigest(hash string) bool {
	if len(hash) != 2*sha256.Size {
		return false
	}
	for _, c := range hash {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// write puts what was printed in its file, whole.
func (h *Store) write(hash string, content []byte) error {
	var random [8]byte
	_, _ = rand.Read(random[:])
	beside := writing + hex.EncodeToString(random[:])
	file, err := h.printed.OpenFile(beside, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = file.Write(content)
	if closed := file.Close(); err == nil {
		err = closed
	}
	if err == nil {
		err = h.printed.Rename(beside, hash)
	}
	if err != nil {
		h.printed.Remove(beside)
	}
	return err
}

// Printed opens what an action printed, by its digest; nothing, where it
// printed nothing.
func (r *Record) Printed(digest *buildv1.Digest) (io.ReadCloser, error) {
	if digest.GetSizeBytes() == 0 {
		return nil, nil
	}
	// A digest is a name here, and is held to being one.
	if !isDigest(digest.GetHash()) {
		return nil, fmt.Errorf("%q is no digest", digest.GetHash())
	}
	return r.store.printed.Open(digest.GetHash())
}

// Drop lets a run go, with all that was kept of it: its record, and
// what it printed that no other run the store keeps names. What it
// printed is the store's own to delete: it wrote it, under its digest,
// in its own directory, and counts who names it.
func (h *Store) Drop(id string) error {
	// Its record first: what it names is let go of only once nothing
	// names it any more. A record that could not be removed still does,
	// and is let go of by the daemon that finds it next.
	if err := os.RemoveAll(filepath.Join(h.dir, id)); err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	var err error
	for hash, kept := range h.runs[id] {
		// One still being written, for a run that has not ended, is
		// left: the daemon after this one removes it, as no run names it.
		if kept.names--; kept.names > 0 || kept.writing != nil {
			continue
		}
		delete(h.prints, hash)
		if gone := h.printed.Remove(hash); err == nil && gone != nil && !errors.Is(gone, fs.ErrNotExist) {
			err = gone
		}
	}
	delete(h.runs, id)
	return err
}

// Read is a run as its record holds it.
type Read struct {
	Made   *buildv1.Build
	Events []*buildv1.BuildEvent
	Record *Record
}

// All returns the runs kept, oldest first, each with its record open to
// be added to. A record's last event may be cut short, where the daemon
// that wrote it died writing: it is taken off the record, and the run
// is the events before it. A run whose record does not hold the run as
// it was made was never made, and is let go.
func (h *Store) All() ([]Read, error) {
	entries, err := os.ReadDir(h.dir)
	if err != nil {
		return nil, err
	}
	var out []Read
	for _, entry := range entries {
		// What is here and is not a run's is not the daemon's, and is
		// left as it is.
		if !entry.IsDir() || !isID(entry.Name()) {
			continue
		}
		one, err := h.one(entry.Name())
		if err != nil {
			return nil, fmt.Errorf("the build %s: %w", entry.Name(), err)
		}
		if one.Made == nil {
			if err := h.Drop(entry.Name()); err != nil {
				return nil, err
			}
			continue
		}
		out = append(out, one)
	}
	if err := h.sweep(out); err != nil {
		return nil, err
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].Made.GetCreateTime().AsTime().Before(out[j].Made.GetCreateTime().AsTime())
	})
	return out, nil
}

// one reads a run's record.
func (h *Store) one(id string) (Read, error) {
	dir := filepath.Join(h.dir, id)
	file, err := os.OpenFile(filepath.Join(dir, recordFile), os.O_RDWR|os.O_APPEND, 0o600)
	if errors.Is(err, fs.ErrNotExist) {
		return Read{}, nil
	}
	if err != nil {
		return Read{}, err
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return Read{}, err
	}
	// A message is as large as its run made it, a plan of twenty
	// thousand actions among them: it is held to the size of the file,
	// which no message in it is larger than, and to nothing less.
	sized := protodelim.UnmarshalOptions{MaxSize: max(info.Size(), 1)}
	whole := &counted{from: bufio.NewReader(file)}
	made := &buildv1.Build{}
	if err := sized.UnmarshalFrom(whole, made); err != nil || made.GetId() != id {
		file.Close()
		return Read{}, nil
	}
	// A run that says nothing of what it counts or costs counts and
	// costs nothing yet.
	if made.GetCounts() == nil {
		made.Counts = &buildv1.Counts{}
	}
	if made.GetCost() == nil {
		made.Cost = &buildv1.Cost{}
	}
	out := Read{Made: made, Record: &Record{dir: dir, id: id, store: h, file: file}}
	good := whole.read
	for {
		event := &buildv1.BuildEvent{}
		err := sized.UnmarshalFrom(whole, event)
		if errors.Is(err, io.EOF) {
			break
		}
		// An event that ends a run says how the run ended, and is this
		// run's or no event of it: what a record names is not gone by to
		// find the run, or to let it go.
		if ended := event.GetFinished().GetBuild(); err == nil && event.GetFinished() != nil && ended.GetId() != id {
			err = errors.New("the event ends another build")
		}
		// What follows the last whole event is what was being written
		// when its writer died.
		if err != nil || event.GetSequence() != int64(len(out.Events)+1) {
			if err := file.Truncate(good); err != nil {
				file.Close()
				return Read{}, err
			}
			break
		}
		out.Events = append(out.Events, event)
		good = whole.read
	}
	return out, nil
}

// sweep takes up what the runs a daemon before kept name of what was
// printed, and removes what none of them names: what a daemon was
// writing when it died, and what it wrote for a run whose event naming
// it it never wrote. What a run names that is not there is named all
// the same, and written by whoever prints it next.
func (h *Store) sweep(runs []Read) error {
	entries, err := fs.ReadDir(h.printed.FS(), ".")
	if err != nil {
		return err
	}
	there := make(map[string]bool, len(entries))
	for _, entry := range entries {
		there[entry.Name()] = entry.Type().IsRegular()
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, run := range runs {
		for _, event := range run.Events {
			result := event.GetActionFinished().GetResult()
			named := []*buildv1.Digest{result.GetStdout(), result.GetStderr()}
			for _, rewrite := range result.GetRewrites() {
				named = append(named, rewrite.GetContent())
			}
			for _, digest := range named {
				// What a record names is checked before it names a file:
				// what is no digest is not counted, and nothing is
				// deleted by it.
				if digest.GetSizeBytes() == 0 || !isDigest(digest.GetHash()) {
					continue
				}
				kept := h.prints[digest.GetHash()]
				if kept == nil {
					kept = &print{absent: !there[digest.GetHash()]}
					h.prints[digest.GetHash()] = kept
				}
				h.named(run.Made.GetId(), digest.GetHash(), kept)
			}
		}
	}
	for name := range there {
		if _, named := h.prints[name]; named {
			continue
		}
		// Through the root, which removes a link and not what it leads to.
		if err := h.printed.RemoveAll(name); err != nil {
			return err
		}
	}
	return nil
}

// counted reads, and knows how much it has read.
type counted struct {
	from *bufio.Reader
	read int64
}

func (c *counted) Read(p []byte) (int, error) {
	n, err := c.from.Read(p)
	c.read += int64(n)
	return n, err
}

func (c *counted) ReadByte() (byte, error) {
	b, err := c.from.ReadByte()
	if err == nil {
		c.read++
	}
	return b, err
}

// isID is whether a name is one a build is given.
func isID(name string) bool {
	rest, is := strings.CutPrefix(name, IDPrefix)
	raw, err := hex.DecodeString(rest)
	return is && err == nil && len(raw) == IDBytes && rest == strings.ToLower(rest)
}
