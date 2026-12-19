package source

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"maps"
	"slices"
)

// Holding is what a snapshot held of its repositories at one moment:
// how every file it listed looked, and what each file it read held. A
// later snapshot holds the same (Snapshot.Holds) where it lists the same
// files looking the same, each read file settled when it was read, and
// holds what was read by name. This is the evidence a run goes by what a
// file holds by, without reading it (the keeper's: a file that looks as
// it did once it had settled holds what it held), taken of a whole
// workspace at once: what reads nothing but these files reads the same
// of either. Bazel answers a build in which nothing changed so, its
// file system's values found unchanged (FilesystemValueChecker), and
// Buck2 by DICE, told nothing changed.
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
	listed        heldListing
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

// listedAs is what a listing is held by.
func listedAs(names []string, listed, links map[string]looked) heldListing {
	return heldListing{files: digestOfListing(names, listed), links: digestOfLinks(links)}
}

// holds says whether a listing is held to be what one was. The links it
// followed are held where both were watched: where either was not, the
// files a link leads to are listed by how they look, which a link led
// elsewhere changes, and the run reads by those.
func (h heldListing) holds(now heldListing) bool {
	return h.files == now.files && (h.links == nil || now.links == nil || *h.links == *now.links)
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
		in := heldIn{at: t.at, directory: t.directory, listed: listedAs(t.names, t.listed, t.links), named: map[string]held{}}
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
				in.listings[at] = listedAs(o.names, o.listed, o.links)
			}
		}
		h.repositories[repository] = in
	}
	return h
}

// Holds reports whether the snapshot holds what one held once (Holding):
// of the same repositories where they were, it lists the same files,
// each looking as it did, and the same links; what was read by name
// holds what it held, and what was not there is not. A file the snapshot
// has not yet read by name is read, as any read of the run reads it. A
// snapshot that has written holds nothing it held before.
func (s *Snapshot) Holds(ctx context.Context, held any) bool {
	was, is := held.(*Holding)
	if !is || was == nil || was.root != s.Root {
		return false
	}
	s.mu.Lock()
	wrote := s.wrote
	s.mu.Unlock()
	if wrote || len(was.repositories) != len(s.repositories) {
		return false
	}
	for repository, in := range was.repositories {
		t := s.repositories[repository]
		if t == nil || t.at != in.at || t.directory != in.directory {
			return false
		}
		s.mu.Lock()
		listed := listedAs(t.names, t.listed, t.links)
		s.mu.Unlock()
		if !in.listed.holds(listed) {
			return false
		}
		for name, known := range in.named {
			now, found, err := s.ask(repository, name, nil)
			if err != nil || !found || now != known {
				return false
			}
		}
		for _, name := range in.absent {
			if _, found, err := s.ask(repository, name, nil); err != nil || found {
				return false
			}
		}
		for at, was := range in.listings {
			o, err := s.listAt(ctx, t, at)
			if err != nil || !was.holds(listedAs(o.names, o.listed, o.links)) {
				return false
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.wrote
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
	buffer = binary.AppendUvarint(buffer, as.file)
	return binary.AppendUvarint(buffer, uint64(as.mode))
}
