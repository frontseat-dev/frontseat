package source

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
)

// Holding records listing membership and settled reads for a retained plan.
// A listed file with new metadata must prove it still has the same content
// and executable bit. Without a prior read only identical metadata suffices.
type Holding struct {
	root         string
	repositories map[string]heldIn
}

// heldIn is what a snapshot held of one repository: its listing and the
// links it followed, by a digest of their names and looks; what it read
// by name, that no listing takes, the ignore file among them; what it
// asked for that was not there; and what it listed beneath a path its
// listing passed over, by the path.
type heldIn struct {
	at, directory string
	listed        *listedInputs
	named         map[string]held
	absent        []string
	listings      map[string]heldListing
}

// heldListing is a listing by a digest of its files' names and looks,
// and of its links, where it was watched (links).
type heldListing struct {
	files [sha256.Size]byte
	links *[sha256.Size]byte
}

// Once published a listing is immutable. A write replaces it on the
// next lookup, so no digest can outlive the listing it describes.
func (o *listing) evidence() heldListing {
	o.once.Do(func() {
		o.held = heldListing{files: digestOfListing(o.names, o.listed), links: digestOfLinks(o.links)}
	})
	return o.held
}

// holds says whether a listing is held to be what one was. The links it
// followed are held where both were watched: where either was not, the
// files a link leads to are listed by how they look, which a link led
// elsewhere changes, and the run reads by those.
func (h heldListing) holds(now heldListing) bool {
	return h.files == now.files && sameLinks(h.links, now.links)
}

func sameLinks(a, b *[sha256.Size]byte) bool {
	return a == nil || b == nil || *a == *b
}

// Holding is what the snapshot holds now, a *Holding, to be asked of a
// later snapshot (Holds); nil where it cannot be held to one: where the
// run has written, could not read a file, or read one before it had
// settled, which may hold otherwise looking the same.
func (s *Snapshot) Holding() any {
	if h := s.holding(); h != nil {
		return h
	}
	return nil
}

// holding is Holding, of its own type.
func (s *Snapshot) holding() *Holding {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.wrote {
		return nil
	}
	h := &Holding{root: s.Root, repositories: make(map[string]heldIn, len(s.repositories))}
	for repository, t := range s.repositories {
		if len(t.unread) > 0 {
			return nil
		}
		in := heldIn{at: t.at, directory: t.directory, listed: inputsOf(t), named: map[string]held{}}
		for name, known := range t.held {
			if !known.settled {
				return nil
			}
			if _, listed := t.listed[name]; !listed {
				in.named[name] = known.held
			}
		}
		for name := range t.absent {
			in.absent = append(in.absent, name)
		}
		slices.Sort(in.absent)
		if len(t.listings) > 0 {
			in.listings = make(map[string]heldListing, len(t.listings))
			for at, o := range t.listings {
				in.listings[at] = o.evidence()
			}
		}
		h.repositories[repository] = in
	}
	return h
}

// CoversLookups reports whether comparing against held would require
// any additional unlisted file lookups or hidden directory listings.
// InputChanges still checks their values.
func (s *Snapshot) CoversLookups(held any) bool {
	was, ok := held.(*Holding)
	if !ok || was == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for repo, in := range was.repositories {
		t := s.repositories[repo]
		if t == nil {
			return false
		}
		for name := range in.named {
			if _, ok := t.held[name]; !ok {
				return false
			}
		}
		for _, name := range in.absent {
			if !t.absent[name] {
				return false
			}
		}
		for at := range in.listings {
			if t.listings[at] == nil {
				return false
			}
		}
	}
	return true
}

// Holds reports whether the snapshot holds what one held once (Holding):
// of the same repositories where they were, it lists the same files,
// each with the same input value, and the same links; what was read by name
// holds what it held, and what was not there is not. A file the snapshot
// has not yet read by name is read, as any read of the run reads it. A
// snapshot that has written holds nothing it held before.
func (s *Snapshot) Holds(ctx context.Context, held any) bool {
	changes, ok := s.InputChanges(ctx, held)
	return ok && len(changes) == 0
}

// InputChanges reports all differing listed inputs relative to the original
// holding, by repository. False means the changes cannot be localized.
func (s *Snapshot) InputChanges(ctx context.Context, held any) (map[string][]string, bool) {
	var changes map[string][]string

	was, is := held.(*Holding)
	if ctx.Err() != nil || !is || was == nil || was.root != s.Root {
		return nil, false
	}
	s.mu.Lock()
	wrote := s.wrote
	s.mu.Unlock()
	if wrote || len(was.repositories) != len(s.repositories) {
		return nil, false
	}
	for repository, in := range was.repositories {
		t := s.repositories[repository]
		if t == nil || t.at != in.at || t.directory != in.directory {
			return nil, false
		}
		files, ok := in.listed.matches(ctx, s, repository, t)
		if len(files) > 0 {
			if changes == nil {
				changes = make(map[string][]string)
			}
			changes[repository] = files
		}
		if !ok {
			return nil, false
		}
		for name, known := range in.named {
			now, found, err := s.askContext(ctx, repository, name, nil)
			if err != nil || !found || now != known {
				return nil, false
			}
		}
		if !s.stillAbsent(ctx, repository, t, in.absent) {
			return nil, false
		}
		for at, was := range in.listings {
			o, err := s.listAt(ctx, t, at)
			if err != nil || !was.holds(o.evidence()) {
				return nil, false
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return changes, !s.wrote && ctx.Err() == nil
}

// Check previously missing paths once per snapshot. Publish observations
// in order so a failed comparison never expands the watch set past it.
func (s *Snapshot) stillAbsent(ctx context.Context, repository string, t *taken, names []string) bool {
	if len(names) == 0 {
		return true
	}
	var pending []string
	s.mu.Lock()
	for _, name := range names {
		if !t.absent[name] {
			if pending == nil {
				pending = make([]string, 0, len(names))
			}
			pending = append(pending, name)
		}
	}
	s.mu.Unlock()
	missing := t.probeMissing(ctx, pending)
	for i, name := range pending {
		if ctx.Err() != nil {
			return false
		}
		// keep requires the path to be unlisted and still unobserved.
		// Use the ordinary reader for any other state or lookup result.
		if missing != nil && missing[i] && s.keep(t, name, knew{}, nil) {
			continue
		}
		if _, found, err := s.askContext(ctx, repository, name, nil); err != nil || found {
			return false
		}
	}
	return true
}

// probeMissing shares a confined root across the batch. Only ENOENT
// proves absence. In particular a link or a directory is not a miss.
func (t *taken) probeMissing(ctx context.Context, names []string) []bool {
	if len(names) < 2 {
		return nil
	}
	root, err := os.OpenRoot(t.directory)
	if err != nil {
		return nil
	}
	defer root.Close()
	missing := make([]bool, len(names))
	var wg sync.WaitGroup
	workers := min(runtime.GOMAXPROCS(0), len(names))
	for worker := range workers {
		wg.Go(func() {
			for i := worker; i < len(names) && ctx.Err() == nil; i += workers {
				if t.ignores.ignored(names[i], false) {
					continue
				}
				_, err := root.Lstat(filepath.FromSlash(names[i]))
				missing[i] = errors.Is(err, fs.ErrNotExist)
			}
		})
	}
	wg.Wait()
	return missing
}

// digestOfListing is a digest of a listing's names, sorted, and how each
// looked.
func digestOfListing(names []string, listed map[string]looked) [sha256.Size]byte {
	hash := sha256.New()
	buffer := binary.AppendUvarint(nil, uint64(len(names)))
	hash.Write(buffer)
	for _, name := range names {
		buffer = appendLook(buffer[:0], name, listed[name])
		hash.Write(buffer)
	}
	var out [sha256.Size]byte
	hash.Sum(out[:0])
	return out
}

// digestOfLinks is a digest of each link a listing followed and how it
// looked itself; nil where the listing was not watched.
func digestOfLinks(links map[string]looked) *[sha256.Size]byte {
	if links == nil {
		return nil
	}
	hash := sha256.New()
	var buffer []byte
	for _, name := range slices.Sorted(maps.Keys(links)) {
		buffer = appendLook(buffer[:0], name, links[name])
		hash.Write(buffer)
	}
	var out [sha256.Size]byte
	hash.Sum(out[:0])
	return &out
}

// appendLook appends a name and how it looked.
func appendLook(buffer []byte, name string, as looked) []byte {
	buffer = binary.AppendUvarint(buffer, uint64(len(name)))
	buffer = append(buffer, name...)
	buffer = binary.AppendVarint(buffer, as.size)
	buffer = binary.AppendVarint(buffer, as.written)
	buffer = binary.AppendVarint(buffer, as.changed)
	buffer = binary.AppendUvarint(buffer, as.device)
	buffer = binary.AppendUvarint(buffer, as.file)
	return binary.AppendUvarint(buffer, uint64(as.mode))
}
