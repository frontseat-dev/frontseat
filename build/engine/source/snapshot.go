package source

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"

	"github.com/google/renameio/v2"

	"github.com/frontseat-dev/frontseat/build/engine/pattern"
)

// Snapshot is the repositories of a workspace as they were when a run
// began: the one source everything the run does reads, from what its
// plugins are told to what its actions are sent.
//
// The files there are, and how each looks, are taken once, when the run
// begins. What a file holds is taken the first time the run asks, and is
// what the file is for as long as the run lasts. A file that is found to
// be other than it was, by how it looks or by its content, fails
// whatever reads it, with the file named: a run is never of files from
// two moments.
//
// What is in a directory whose name begins with a dot is not listed,
// and is read where it is named; beneath a path of one that a pattern
// names literally (pattern.Opened), it is listed where it is first
// asked for, as the rest was (Within). What the repository's own ignore file
// names (IgnoreFile) is not part of the repository to the run: neither
// listed nor read where it is named.
type Snapshot struct {
	Tree

	keeper *Keeper
	// at is when the run began to list the files, in nanoseconds: each
	// was looked at after it.
	at int64
	// hashed counts the files read for what they held: those nothing was
	// known of, and those known of but read again, not having settled.
	hashed atomic.Int64

	mu           sync.Mutex
	repositories map[string]*taken
	// wrote is whether the run has written, or begun to write, any file
	// (Apply): a file written through a link is the file the link leads
	// to as well, by another name, and from then on nothing is known of
	// any file without looking at it again (Known).
	wrote bool
	// A read contradicted this snapshot even though the build did not
	// write the file. Existing validation readers must stop sharing.
	contradicted bool
}

func (s *Snapshot) reusableLocked() bool { return !s.wrote && !s.contradicted }

// taken is one repository of a snapshot. What is listed, what is held
// and the names change as the run reads and rewrites, under the
// snapshot's lock. A change gives the names a new slice and never writes
// over the old one, so a reader that took the names under the lock reads
// them after it without it (names).
type taken struct {
	// On filesystems without reliable change times, only reads from
	// this snapshot can satisfy another request without hashing.
	device  uint64
	trusted bool

	// at is the repository's directory as the workspace names it, and
	// directory the same with any link on the way to it followed: where
	// its files are read.
	at, directory string
	layout        *layout
	// complete records directories the initial walk covered even for
	// pattern.All. Skipping a hidden subtree disqualifies every ancestor.
	complete map[string]bool
	// names are the files listed, sorted.
	names []string
	// listed is how each file listed looked when the run began, or when
	// the run last wrote it.
	listed map[string]looked
	// Shared by holdings only after an exact comparison under Snapshot.mu.
	revision *listingRevision
	// hashing tracks the first metadata-only read of each listed file.
	hashing map[string]chan struct{}
	// links is how each link the listing followed looked itself when it
	// was listed; nil where nothing waits for the run's files to change.
	links map[string]looked
	// prior is immutable, sorted evidence from the plan checked against
	// this scan. Only identical settled metadata can carry a read forward.
	prior     []listedInput
	rechecked map[int]checkedInput
	// held is what the run knows each file it has asked about held.
	held map[string]kept
	// absent are the files that are not listed, that the run asked for
	// and that were not there: to the run they stay so.
	absent map[string]bool
	// unread are the files that are not listed, that the run asked for
	// and could not read, each with how it looked when it was asked for
	// (named): what it was, where it was no file, and unlooked where it
	// could not be looked at.
	unread map[string]looked
	// ignores is what the repository's ignore file names.
	ignores ignores
	// listings are what the run listed beneath each path its listing
	// passed over that a pattern named literally (pattern.Opened), by
	// the path.
	listings map[string]*listing
	// A write may change a listing through a link, even at another path.
	writes uint64
}

// held is what a file held.
type held struct {
	hash       string
	size       int64
	executable bool
}

// kept is what a file held, and how it looked when it held it.
type kept struct {
	looked looked
	held   held
	// settled is whether the file had settled when what it held was
	// read: the moment its times are told in had passed, so that any
	// write since shows in how it looks. What was read sooner is held to
	// by reading again, and never by the look alone.
	settled bool
}

// Changed is a file that is not what it was when the run began, or not
// what the run read of it.
type Changed struct {
	// Repository is the workspace's name for the repository.
	Repository string
	// Path is the file, relative to the repository.
	Path string
}

func (c *Changed) Error() string {
	return fmt.Sprintf("%s changed while the run was under way: a run is of the files as they were when it began", path.Join(c.Repository, c.Path))
}

// list lists the files under a directory. A link is the file it leads
// to where that is a file under the directory, and nothing where it is
// not.
//
// Watched, it says how each link it followed looked itself
// (taken.links): a link led elsewhere and back leaves its file looking
// as it did, and itself otherwise. A directory is not looked at: what a
// run lists of it is its files, and a file made or removed in it is
// named by the listing.
func list(ctx context.Context, at, directory string, watched bool, previous *layout, retain bool) (*taken, error) {
	t := &taken{at: at, directory: directory, listed: map[string]looked{}, held: map[string]kept{}, absent: map[string]bool{}, unread: map[string]looked{}}
	if watched {
		t.links = map[string]looked{}
	}
	root, err := os.OpenRoot(directory)
	if errors.Is(err, fs.ErrNotExist) {
		return t, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	// The ignore file is what the run lists by: read by its name, as a
	// file the run reads by name is, whether the listing takes it or
	// not (one may ignore itself), and so waited on.
	var ignoreFile *kept
	if t.ignores, ignoreFile, err = readIgnores(root); err != nil {
		return nil, err
	}
	if ignoreFile != nil {
		t.held[IgnoreFile] = *ignoreFile
	} else {
		t.absent[IgnoreFile] = true
	}
	if retain {
		ignore := t.held[IgnoreFile].held.hash
		if previous != nil && previous.ignore == ignore && previous.refresh(ctx, t) {
			return t, nil
		}
		t.layout = &layout{ignore: ignore, dirs: make(map[string]directoryListing)}
	}
	t.complete = make(map[string]bool)
	err = t.walk(ctx, root, ".", false, t.complete, func(name string, as looked) {
		t.names = append(t.names, name)
		t.listed[name] = as
	}, t.links)
	sort.Strings(t.names)
	if t.layout != nil {
		t.layout.names, t.layout.complete = t.names, t.complete
	}
	return t, err
}

// walk lists the files beneath a directory of the repository, from,
// and from itself where it is a file, as a run lists them: a link is the
// file it leads to where that is a file of the repository, and nothing
// where it is not or where it is closed (taken.closed); neither a
// directory whose name begins with a dot, from itself aside, nor what
// the ignore file names, nor what is closed, is entered or listed;
// where all, a directory whose name begins with a dot is entered as any
// is (pattern.All). Each file is given to add with how it looked, and each link
// followed is said in links where links is not nil (itself).
func (t *taken) walk(ctx context.Context, root *os.Root, from string, all bool, complete map[string]bool, add func(name string, as looked), links map[string]looked) error {
	start := filepath.Join(t.directory, filepath.FromSlash(from))
	return filepath.WalkDir(start, func(at string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(t.directory, at)
		if err != nil {
			return err
		}
		name := filepath.ToSlash(rel)
		var recorded *child
		if complete != nil && t.layout != nil && at != start {
			parent := path.Dir(name)
			dir := t.layout.dirs[parent]
			if dir.children == nil {
				dir.children = make([]child, 0, 4)
			}
			dir.children = append(dir.children, child{name: entry.Name(), kind: entry.Type()})
			t.layout.dirs[parent] = dir
			recorded = &dir.children[len(dir.children)-1]
		}
		// What is closed (pattern.Closed) is neither entered nor listed,
		// however it came to be asked for: a repository's version
		// control, its gitfile among it, and the host's own places.
		if pattern.Closed(name) {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			// Not entered: what is beneath is never looked at, as git
			// never looks beneath a directory it ignores.
			if at != start && !all && strings.HasPrefix(entry.Name(), ".") {
				for parent := path.Dir(name); complete[parent]; parent = path.Dir(parent) {
					complete[parent] = false
				}
				return filepath.SkipDir
			}
			if at != start && t.ignores.ignored(name, true) {
				return filepath.SkipDir
			}
			if complete != nil {
				complete[name] = true
				if t.layout != nil {
					info, err := entry.Info()
					if err != nil || !info.IsDir() {
						t.layout = nil
					} else {
						t.layout.dirs[name] = directoryListing{at: at, info: info}
					}
				}
			}
			return ctx.Err()
		}
		if t.ignores.ignored(name, false) {
			return nil
		}
		var info fs.FileInfo
		switch {
		case entry.Type()&fs.ModeSymlink != 0:
			if complete != nil {
				t.layout = nil
			}
			// Through the root, so that a link out of the repository leads
			// nowhere.
			if err := itself(links, name, entry); err != nil {
				return err
			}
			// A link that leads into what is closed is nothing.
			if t.closed(name) {
				return nil
			}
			if info, err = root.Stat(rel); err != nil {
				return nil
			}
		case entry.Type().IsRegular():
			if info, err = entry.Info(); errors.Is(err, fs.ErrNotExist) {
				if complete != nil {
					t.layout = nil
				}
				return nil
			}
			if err != nil {
				return err
			}
		default:
			return nil
		}
		if !info.Mode().IsRegular() {
			if complete != nil {
				t.layout = nil
			}
			return nil
		}
		if recorded != nil {
			recorded.file = name
			recorded.index = len(t.names)
		}
		add(name, look(info))
		return nil
	})
}

// listing is what a run lists beneath a path its listing passed over,
// one a pattern names literally (pattern.Opened): the files there,
// sorted, and how each looked, and each link the listing followed.
type listing struct {
	once   sync.Once
	held   heldListing
	writes uint64
	names  []string
	listed map[string]looked
	links  map[string]looked
}

// listAt lists what is beneath a path the listing passed over, as walk
// lists, and links is not nil where a run is watched (taken.links). A
// path that is not there, that is no directory nor file, or that is
// reached through a link, holds nothing: the run reads by the names the
// repository holds them by.
func (t *taken) listAt(ctx context.Context, place string, watched, reuse bool) (*listing, error) {
	at, all := pattern.Place(place)
	// The regular selector already matches All against the main listing.
	// Keep an empty supplement so Holds and Looks still check this place
	// when a later scan encounters a new hidden directory.
	o := &listing{}
	if watched {
		o.links = map[string]looked{}
	}
	complete, visited := t.complete[at]
	supplement := reuse && all && visited
	if supplement && complete {
		return o, nil
	}
	o.listed = map[string]looked{}
	root, err := os.OpenRoot(t.directory)
	if errors.Is(err, fs.ErrNotExist) {
		return o, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	for on := path.Dir(at); on != "."; on = path.Dir(on) {
		info, err := root.Lstat(filepath.FromSlash(on))
		if err != nil || !info.IsDir() {
			return o, nil
		}
	}
	if _, err := root.Lstat(filepath.FromSlash(at)); err != nil {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			return o, nil
		}
		return nil, err
	}
	err = t.walk(ctx, root, at, all, nil, func(name string, as looked) {
		if supplement && !hidden(name) {
			return
		}
		o.names = append(o.names, name)
		o.listed[name] = as
	}, o.links)
	if supplement {
		for name := range o.links {
			if !hidden(name) {
				delete(o.links, name)
			}
		}
	}
	sort.Strings(o.names)
	return o, err
}

// itself says how a link looked itself, by its name; one that is gone
// since it was listed says nothing, and where nothing is watched (links
// is nil), nothing is looked at.
func itself(links map[string]looked, name string, entry fs.DirEntry) error {
	if links == nil {
		return nil
	}
	info, err := entry.Info()
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	links[name] = look(info)
	return nil
}

// closed reports whether a name of the repository is in a place no run
// lists, reads or writes (pattern.Closed): by its own spelling, or by
// where a link on its way leads, followed as far as there is something
// to follow. It is the one boundary of what is closed: the listing asks
// it of each link, and a read by name of a file it did not list that is
// there; a write asks pattern.Closed, since it replaces only what was
// read and creates through no link. Links are followed only so, which
// keeps their cost off every read of a file listed or not there.
func (t *taken) closed(key string) bool {
	if pattern.Closed(key) {
		return true
	}
	at, rest := filepath.Join(t.directory, filepath.FromSlash(key)), ""
	for len(at) > len(t.directory) {
		if real, err := filepath.EvalSymlinks(at); err == nil {
			rel, err := filepath.Rel(t.directory, real)
			return err == nil && pattern.Closed(path.Join(filepath.ToSlash(rel), rest))
		}
		at, rest = filepath.Dir(at), path.Join(filepath.Base(at), rest)
	}
	return false
}

// Hashed returns how many files the run has read to know what they held:
// with nothing known of it, not by the run and not by the daemon of the
// file as it looked, or known only from before the file had settled. A
// file read for its content, where what it holds is known, is not
// counted.
func (s *Snapshot) Hashed() int { return int(s.hashed.Load()) }

// Read returns a file of a repository, and whether it is there for
// the run. The path is whatever asked for it wrote, a plugin among
// them, so it is held to the repository: one that leaves it, by its own
// spelling or through a link, is an error and not a file that is not
// there.
func (s *Snapshot) Read(_ context.Context, repository, name string) ([]byte, bool, error) {
	var content []byte
	_, found, err := s.ask(repository, name, reading(&content))
	if err != nil || !found {
		return nil, found, err
	}
	return content, true, nil
}

// reading reads an opened file whole into content, and says the hash
// and the size of what it read: how Read reads a file, for ask to
// record.
func reading(content *[]byte) func(*os.File) (string, int64, error) {
	return func(file *os.File) (hash string, size int64, err error) {
		if *content, err = io.ReadAll(file); err != nil {
			return "", 0, err
		}
		sum := sha256.Sum256(*content)
		return hex.EncodeToString(sum[:]), int64(len(*content)), nil
	}
}

// Digest returns the hash of what a file of a repository held, and
// whether the file is there for the run. The file is read only where
// nothing is known of it as it looks.
func (s *Snapshot) Digest(ctx context.Context, repository, name string) (string, bool, error) {
	was, found, err := s.askContext(ctx, repository, name, nil, false)
	return was.hash, found, err
}

// Glob returns the files of a repository that match patterns, sorted:
// of those that were there when the run began.
func (s *Snapshot) Glob(ctx context.Context, repository string, patterns []string) ([]string, error) {
	names := s.names(repository)
	// The names are sorted, so those beneath a directory are together:
	// only the directories the patterns are written beneath are looked
	// in, each from its first name to its last, and a file of a
	// directory's own name with them, which "a/**" selects too. They are
	// taken in the order their names come in, which is not the order of
	// the directories' own names, and none is looked at twice.
	directories, anywhere := pattern.Under(patterns)
	spans := [][2]int{{0, len(names)}}
	if !anywhere {
		spans = spans[:0]
		for _, directory := range directories {
			if i := sort.SearchStrings(names, directory); i < len(names) && names[i] == directory {
				spans = append(spans, [2]int{i, i + 1})
			}
			spans = append(spans, beneath(names, directory))
		}
		sort.Slice(spans, func(i, j int) bool { return spans[i][0] < spans[j][0] })
	}
	var out []string
	from := 0
	selector := pattern.NewSelector(patterns)
	for _, span := range spans {
		for i := max(span[0], from); i < span[1]; i++ {
			if selector.Select(names[i]) {
				out = append(out, names[i])
			}
		}
		from = max(from, span[1])
	}
	more, err := s.passedOver(ctx, repository, "", patterns)
	if err != nil || len(more) == 0 {
		return out, err
	}
	return joined(more, out), nil
}

// names returns the files of a repository listed now, sorted. What it
// returns is never written over: a change replaces the names.
func (s *Snapshot) names(repository string) []string {
	t := s.repositories[repository]
	if t == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return t.names
}

// beneath returns where the names beneath a directory are among sorted
// names: from the first of them to after the last.
func beneath(names []string, directory string) [2]int {
	// "/" is followed by "0": every name beneath the directory is
	// between the two.
	return [2]int{sort.SearchStrings(names, directory+"/"), sort.SearchStrings(names, directory+"0")}
}

// Within returns the files beneath a directory of a repository that
// patterns select, the patterns being written from the directory:
// what a project's actions name of the project's own files. The
// directory is a name and no pattern, whatever characters it holds.
func (s *Snapshot) Within(ctx context.Context, repository, directory string, patterns []string) ([]string, error) {
	names := s.names(repository)
	directory = path.Clean(directory)
	span, cut := [2]int{0, len(names)}, 0
	if directory != "." {
		span, cut = beneath(names, directory), len(directory)+1
	}
	out := selected(names[span[0]:span[1]], cut, patterns)
	more, err := s.passedOver(ctx, repository, directory, patterns)
	if err != nil || len(more) == 0 {
		return out, err
	}
	return joined(more, out), nil
}

// selected returns the names patterns select, each read from where cut
// says. It returns nothing else, so that the compiler makes what it
// returns once.
func selected(names []string, cut int, patterns []string) []string {
	var out []string
	selector := pattern.NewSelector(patterns)
	for _, name := range names {
		if selector.Select(name[cut:]) {
			out = append(out, name)
		}
	}
	return out
}

// passedOver returns what patterns written from a directory select
// beneath each path the listing passed over that one of them names
// literally (pattern.Opened): ".yarn/patches" of ".yarn/patches/**".
// What is there is listed the first time it is asked for, and is the
// run's from then on. What a listing selected is kept apart from it, so
// that where nothing was passed over it is returned as it was made.
func (s *Snapshot) passedOver(ctx context.Context, repository, directory string, patterns []string) ([]string, error) {
	at := pattern.Opened(directory, patterns)
	t := s.repositories[repository]
	if len(at) == 0 || t == nil {
		return nil, nil
	}
	var out []string
	for _, each := range at {
		o, err := s.listAt(ctx, t, each)
		if err != nil {
			return nil, fmt.Errorf("listing %s of the repository: %w", each, err)
		}
		// Beneath a place All's pattern opened, what no pattern of the
		// listing's would reach is selected by All's alone.
		_, all := pattern.Place(each)
		for _, name := range o.names {
			if all && pattern.WithinAll(directory, name, patterns) || !all && pattern.Within(directory, name, patterns) {
				out = append(out, name)
			}
		}
	}
	return out, nil
}

// joined returns, sorted and each once, what passedOver returned and
// what a listing selected, in what passedOver returned: what a listing
// selected is only read, so that where nothing was passed over it is
// returned as it was made, which the compiler then makes once.
func joined(more, listed []string) []string {
	more = append(more, listed...)
	slices.Sort(more)
	return slices.Compact(more)
}

// listAt is what the run listed beneath a path its listing passed
// over, listed the first time it is asked for (taken.listAt).
func (s *Snapshot) listAt(ctx context.Context, t *taken, at string) (*listing, error) {
	for {
		s.mu.Lock()
		writes := t.writes
		was := t.listings[at]
		s.mu.Unlock()
		if was != nil && was.writes == writes {
			return was, nil
		}
		o, err := t.listAt(ctx, at, t.links != nil, writes == 0)
		s.mu.Lock()
		if writes != t.writes {
			s.mu.Unlock()
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			continue
		}
		if err != nil {
			s.mu.Unlock()
			return nil, err
		}
		if current := t.listings[at]; current != nil && current.writes == writes {
			s.mu.Unlock()
			return current, nil
		}
		if t.listings == nil {
			t.listings = map[string]*listing{}
		}
		o.writes = writes
		t.listings[at] = o
		s.mu.Unlock()
		return o, nil
	}
}

// Select returns the union of scoped source groups, once per file, in order.
// Keeping each literal directory apart from its patterns prevents directory
// names containing glob characters from selecting a neighbour's files.
func (s *Snapshot) Select(ctx context.Context, repository string, groups []pattern.Group) ([]string, error) {
	if len(groups) == 1 {
		return s.Within(ctx, repository, groups[0].Directory, groups[0].Patterns)
	}
	var out []string
	for _, group := range groups {
		files, err := s.Within(ctx, repository, group.Directory, group.Patterns)
		if err != nil {
			return nil, err
		}
		out = append(out, files...)
	}
	if len(groups) > 1 {
		slices.Sort(out)
		out = slices.Compact(out)
	}
	return out, nil
}

// File returns what the file at a path held: its content's hash and
// size, and whether it may be run. The path is one where the daemon
// runs, and is a file of one of the repositories; the content is not
// kept, so what is sent of the file later is held to the hash by
// whoever takes it.
func (s *Snapshot) File(at string) (hash string, size int64, executable bool, err error) {
	repository, name, err := s.within(at)
	if err != nil {
		return "", 0, false, err
	}
	return s.fileValue(context.Background(), repository, name)
}

func (s *Snapshot) fileValue(ctx context.Context, repository, name string) (string, int64, bool, error) {
	was, found, err := s.askContext(ctx, repository, name, nil, false)
	if err != nil {
		return "", 0, false, err
	}
	if !found {
		return "", 0, false, fmt.Errorf("%s: %w", path.Join(repository, name), fs.ErrNotExist)
	}
	return was.hash, was.size, was.executable, nil
}

// FileIn returns what File returns of a directory and a path within it
// joined by filepath.Join, joining them only where the directory is not
// itself a repository's, at which the path is written beneath no deeper
// one: what is asked about every file of every action, by the directory
// of its repository (exec.FilesIn). The path is clean and local.
func (s *Snapshot) FileIn(directory, name string) (hash string, size int64, executable bool, err error) {
	return s.FileInContext(context.Background(), directory, name)
}

// FileInContext allows a cancelled request to leave a shared hash wait
// or stop its own hash between reads.
func (s *Snapshot) FileInContext(ctx context.Context, directory, name string) (string, int64, bool, error) {
	repository, own := s.own(directory, name)
	if !own {
		var err error
		repository, name, err = s.within(filepath.Join(directory, name))
		if err != nil {
			return "", 0, false, err
		}
	}
	return s.fileValue(ctx, repository, filepath.ToSlash(name))
}

// Known returns what the run already holds of a file it listed and has
// asked about, as FileIn returns it, without looking at the file again:
// what an action's definition is made of (exec.Knowing). It holds
// nothing where the run has not asked about the file, where what it read
// had not settled, or where FileIn would not find it; and nothing of any
// file once the run has written one, which may be another's name for it
// through a link. A file asked for by FileIn is looked at again, so that an
// action sent is held to the files as they were when the run began.
func (s *Snapshot) Known(directory, name string) (hash string, size int64, executable bool, known bool) {
	repository, own := s.own(directory, name)
	if !own {
		// Project-relative inputs refer to the same snapshot entry as
		// FileIn's joined path. Resolve only within the listing here.
		if !filepath.IsLocal(name) {
			return "", 0, false, false
		}
		repository, name, own = s.beneath(filepath.Join(directory, name))
		if !own {
			return "", 0, false, false
		}
	}
	t := s.repositories[repository]
	key := path.Clean(filepath.ToSlash(name))
	if t == nil || t.ignores.ignored(key, false) || pattern.Closed(key) {
		return "", 0, false, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	found, asked := t.held[key]
	was, listed := t.listed[key]
	if s.wrote || !asked || !listed || t.absent[key] || !found.settled || found.looked != was {
		return "", 0, false, false
	}
	return found.held.hash, found.held.size, found.held.executable, true
}

// own returns the repository whose directory, as the workspace names it
// or with its links followed, is the directory given, where the path
// within it is beneath no repository deeper: the repository beneath
// would return of the two joined.
func (s *Snapshot) own(directory, name string) (repository string, found bool) {
	if !filepath.IsLocal(name) {
		return "", false
	}
	for each, t := range s.repositories {
		for _, at := range [2]string{t.at, t.directory} {
			switch {
			case at == directory:
				if !found {
					repository, found = each, true
				}
			case len(at) > len(directory) && at[len(directory)] == filepath.Separator && strings.HasPrefix(at, directory):
				// A repository beneath the directory, which the path may
				// be within.
				rest := at[len(directory)+1:]
				if len(name) > len(rest) && name[len(rest)] == filepath.Separator && strings.HasPrefix(name, rest) {
					return "", false
				}
			}
		}
	}
	return repository, found
}

// Content returns what the file at a path held, the path being one
// where the daemon runs, as File's is.
func (s *Snapshot) Content(at string) ([]byte, error) {
	repository, name, err := s.within(at)
	if err != nil {
		return nil, err
	}
	// Always open through the repository root, even on a hit. An ancestor
	// may have become a link outside without changing the file itself.
	t := s.repositories[repository]
	at = filepath.Join(t.directory, filepath.FromSlash(name))
	var content []byte
	var cacheable bool
	got, found, err := s.ask(repository, name, func(file *os.File) (string, int64, error) {
		info, err := file.Stat()
		if err != nil {
			return "", 0, err
		}
		as := look(info)
		cacheable = !t.verify(as)
		if !cacheable {
			return reading(&content)(file)
		}
		if cached, ok := s.keeper.cachedContent(at, as); ok {
			content = []byte(cached.data)
			return cached.hash, int64(len(content)), nil
		}
		return reading(&content)(file)
	})
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, fmt.Errorf("%s: %w", path.Join(repository, name), fs.ErrNotExist)
	}
	if cacheable {
		s.keeper.rememberContent(at, got.hash, content)
	}
	return content, nil
}

// Change is a change to one file of a repository, worked out from the
// file as the run read it, to be applied over that and nothing else.
type Change struct {
	// Path is the file, relative to the repository.
	Path string
	// Kind is what the change is.
	Kind Kind
	// Content is the file's bytes after the change; nothing for a delete.
	Content []byte
	// Executable is whether the file may be run after the change.
	Executable bool
	// From is the hash of the file as the run read it, which the change
	// was worked out from; empty for a create. A link is written over a
	// link that leads where LinkFrom says, a file of that hash, or, From
	// empty, nothing.
	From string
	// Target is where a link leads, relative to where it is.
	Target string
}

// LinkFrom is what a change's From says of a link that leads to target:
// what a link is written over where one is there already.
func LinkFrom(target string) string { return "link:" + target }

// Kind is what a change is.
type Kind int

const (
	// Replace: the file holds the content, and is executable or not, as
	// the change says.
	Replace Kind = iota + 1
	// Create: a file that is not there is written; where one is, the
	// change is refused.
	Create
	// Delete: the file is removed.
	Delete
	// Link: a link that leads to the change's Target is at the path, in
	// place of what the change's From says was there.
	Link
)

// Apply applies a change to a file of a repository, where the file is
// still what the change was worked out from: a replacement or a
// deletion is of a file the run has read, holding what the change's From
// names, and not what its author wrote since or what the run itself
// wrote since, from which the change was not worked out; a creation is
// of a file that is not there. A file is written beside itself and moved
// into place, so it is the old one or the new one and never part of
// each; a link is followed to the file it leads to, within the
// repository, and stays a link. To the run, the file is then as the
// change left it. A path that leaves the repository, or that the
// repository's ignore file names, is refused.
func (s *Snapshot) Apply(repository string, change Change) error {
	t := s.repositories[repository]
	if t == nil {
		return fmt.Errorf("there is no repository %q", repository)
	}
	key := path.Clean(filepath.ToSlash(change.Path))
	shown := path.Join(repository, key)
	if change.Path == "" || key == "." || path.IsAbs(key) || !filepath.IsLocal(filepath.FromSlash(key)) {
		return fmt.Errorf("%s is not a file of the repository", shown)
	}
	if t.ignores.ignored(key, false) {
		return fmt.Errorf("%s is a file the repository ignores", shown)
	}
	// What is closed is written by no run. A link on the way is not
	// looked at here: a file is replaced or deleted only once the run has
	// read it, which a link into what is closed gives nothing, and none
	// is created through a link (below).
	if pattern.Closed(key) {
		return fmt.Errorf("%s is in the repository's version control or the host's own place, which no run writes", shown)
	}
	// Whatever asks about the file from here on waits, and finds it as
	// the change left it.
	s.mu.Lock()
	defer s.mu.Unlock()
	s.wrote = true
	t.writes++
	// A link removed is removed as a link: where it still leads where the
	// change says.
	if to, isLink := strings.CutPrefix(change.From, "link:"); isLink && change.Kind == Delete {
		return s.unlink(t, repository, key, to)
	}
	switch change.Kind {
	case Replace, Delete:
		known, read := t.held[key]
		if !read {
			return fmt.Errorf("%s is changed before the run has read it", shown)
		}
		if known.held.hash != change.From {
			return fmt.Errorf("%s is no longer what this was worked out from: the run has changed it since", shown)
		}
		file, err := t.led(key)
		if err != nil {
			return fmt.Errorf("%s: %w", shown, err)
		}
		on, err := os.ReadFile(file)
		if err != nil {
			return &Changed{Repository: repository, Path: key}
		}
		if sum := sha256.Sum256(on); hex.EncodeToString(sum[:]) != change.From {
			return &Changed{Repository: repository, Path: key}
		}
		if change.Kind == Delete {
			// A link is not deleted for what it leads to: the file would
			// be gone and the link not, and the run would know neither.
			if file != filepath.Join(t.directory, filepath.FromSlash(key)) {
				return fmt.Errorf("%s is a link, and is not deleted for what it leads to", shown)
			}
			return s.remove(t, repository, key, file)
		}
		was, err := os.Stat(file)
		if err != nil {
			return err
		}
		return s.write(t, repository, key, file, change.Content, permissions(was.Mode().Perm(), change.Executable), true)
	case Create:
		if change.From != "" {
			return fmt.Errorf("%s is created from something: a creation is of a file that is not there", shown)
		}
		if _, listed := t.listed[key]; listed {
			return fmt.Errorf("%s is there already: a creation is of a file that is not", shown)
		}
		root, err := os.OpenRoot(t.directory)
		if err != nil {
			return err
		}
		defer root.Close()
		if _, err := root.Lstat(filepath.FromSlash(key)); err == nil {
			return fmt.Errorf("%s is there already: a creation is of a file that is not", shown)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%s: %w", shown, err)
		}
		if dir := path.Dir(key); dir != "." {
			// Where it is made is where it is named: not through a link,
			// which would have the run know it by a name it is not at.
			// The nearest directory there is on the way is held to that,
			// before anything is made beneath it.
			nearest := dir
			for nearest != "." {
				if _, err := root.Lstat(filepath.FromSlash(nearest)); err == nil {
					break
				}
				nearest = path.Dir(nearest)
			}
			if nearest != "." {
				led, err := filepath.EvalSymlinks(filepath.Join(t.directory, filepath.FromSlash(nearest)))
				if err != nil {
					return fmt.Errorf("%s: %w", shown, err)
				}
				if here, err := filepath.EvalSymlinks(t.directory); err != nil || led != filepath.Join(here, filepath.FromSlash(nearest)) {
					return fmt.Errorf("%s is created through a link", shown)
				}
			}
			if err := root.MkdirAll(filepath.FromSlash(dir), 0o755); err != nil {
				return fmt.Errorf("%s: %w", shown, err)
			}
		}
		return s.write(t, repository, key, filepath.Join(t.directory, filepath.FromSlash(key)), change.Content, permissions(0o644, change.Executable), false)
	case Link:
		return s.link(t, repository, key, change)
	default:
		return fmt.Errorf("%s: the change says not what it is", shown)
	}
}

// unlink removes a link of a repository that leads to target, and no
// other, never what it leads to. Held by the snapshot's lock.
func (s *Snapshot) unlink(t *taken, repository, key, target string) error {
	root, err := t.reachedPlainly(key)
	if err != nil {
		return fmt.Errorf("%s is removed %w", path.Join(repository, key), err)
	}
	defer root.Close()
	if to, err := root.Readlink(filepath.FromSlash(key)); err != nil || to != target {
		return &Changed{Repository: repository, Path: key}
	}
	return s.remove(t, repository, key, filepath.Join(t.directory, filepath.FromSlash(key)))
}

// reachedPlainly opens a repository's directory for a path of it that no
// link on the way leads elsewhere: an error, "through a link", where one
// does.
func (t *taken) reachedPlainly(key string) (*os.Root, error) {
	root, err := os.OpenRoot(t.directory)
	if err != nil {
		return nil, err
	}
	for above := path.Dir(key); above != "."; above = path.Dir(above) {
		if info, err := root.Lstat(filepath.FromSlash(above)); err == nil && info.Mode()&fs.ModeSymlink != 0 {
			root.Close()
			return nil, errors.New("through a link")
		}
	}
	return root, nil
}

// link writes a link at a path of a repository, where what is there is
// what the change was worked out from: nothing, a link that leads where
// it says, or a file it read holding what it says. It is made beside and
// moved into place, never through a link on the way, and leads within the
// repository. Held by the snapshot's lock.
func (s *Snapshot) link(t *taken, repository, key string, change Change) error {
	shown := path.Join(repository, key)
	led := path.Join(path.Dir(key), change.Target)
	if change.Target == "" || path.IsAbs(change.Target) || !filepath.IsLocal(filepath.FromSlash(led)) {
		return fmt.Errorf("%s would lead out of the repository, to %s", shown, change.Target)
	}
	root, err := t.reachedPlainly(key)
	if err != nil {
		return fmt.Errorf("%s is written %w", shown, err)
	}
	defer root.Close()
	info, err := root.Lstat(filepath.FromSlash(key))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if change.From != "" {
			return &Changed{Repository: repository, Path: key}
		}
		if dir := path.Dir(key); dir != "." {
			if err := root.MkdirAll(filepath.FromSlash(dir), 0o755); err != nil {
				return fmt.Errorf("%s: %w", shown, err)
			}
		}
	case err != nil:
		return fmt.Errorf("%s: %w", shown, err)
	case info.Mode()&fs.ModeSymlink != 0:
		to, err := root.Readlink(filepath.FromSlash(key))
		if err != nil || LinkFrom(to) != change.From {
			return &Changed{Repository: repository, Path: key}
		}
	case info.Mode().IsRegular():
		known, read := t.held[key]
		if !read || known.held.hash != change.From {
			return fmt.Errorf("%s is no longer what this was worked out from", shown)
		}
		on, err := root.ReadFile(filepath.FromSlash(key))
		if sum := sha256.Sum256(on); err != nil || hex.EncodeToString(sum[:]) != change.From {
			return &Changed{Repository: repository, Path: key}
		}
	default:
		return fmt.Errorf("%s is neither a file nor a link, and is not written over", shown)
	}
	file := filepath.Join(t.directory, filepath.FromSlash(key))
	// Made beside, by a name of its own no one else has, and moved into
	// place: the path is the old thing or the link, never neither.
	var beside string
	for n := 0; ; n++ {
		beside = filepath.Join(filepath.Dir(file), fmt.Sprintf(".%s.frontseat-link-%d-%d", filepath.Base(file), os.Getpid(), n))
		err := os.Symlink(change.Target, beside)
		if err == nil {
			break
		}
		if !errors.Is(err, fs.ErrExist) || n > 100 {
			return fmt.Errorf("%s: %w", shown, err)
		}
	}
	if err := os.Rename(beside, file); err != nil {
		_ = os.Remove(beside)
		return fmt.Errorf("%s: %w", shown, err)
	}
	// What the run knew of the path is of what was there: it asks again.
	delete(t.held, key)
	delete(t.listed, key)
	delete(t.absent, key)
	s.keeper.forget(file)
	return nil
}

// permissions are a file's, with whether it may be run set as asked.
func permissions(perm fs.FileMode, executable bool) fs.FileMode {
	if executable {
		return perm | 0o111
	}
	return perm &^ 0o111
}

// write writes a file beside itself and moves it into place, and records
// what the run then knows of it. Held by the snapshot's lock.
func (s *Snapshot) write(t *taken, repository, key, file string, content []byte, perm fs.FileMode, existed bool) error {
	pending, err := renameio.NewPendingFile(file, renameio.WithPermissions(perm))
	if err != nil {
		return err
	}
	defer pending.Cleanup()
	if _, err := pending.Write(content); err != nil {
		return err
	}
	wrote, err := pending.Stat()
	if err != nil {
		return err
	}
	if err := pending.CloseAtomicallyReplace(); err != nil {
		return err
	}
	// The file there now is the one that was written, or somebody put
	// another in its place at once: what is known is of the first only.
	now, err := os.Stat(file)
	if err != nil || !os.SameFile(wrote, now) {
		delete(t.held, key)
		s.keeper.forget(filepath.Join(t.directory, filepath.FromSlash(key)))
		return &Changed{Repository: repository, Path: key}
	}
	sum := sha256.Sum256(content)
	written := kept{looked: look(now), held: held{hash: hex.EncodeToString(sum[:]), size: int64(len(content)), executable: now.Mode()&0o100 != 0}}
	// Made where no listing takes it, beneath a directory whose name
	// begins with a dot, it is the run's as a file read by name is: by
	// what it holds and how it looked once written, and never listed.
	if _, listed := t.listed[key]; listed || !existed && !hidden(key) {
		t.listed[key] = written.looked
	}
	if !existed {
		if i, there := slices.BinarySearch(t.names, key); !there && !hidden(key) {
			// Clipped, the names are copied, never written over.
			t.names = slices.Insert(slices.Clip(t.names), i, key)
		}
		delete(t.absent, key)
	}
	t.held[key] = written
	// Just written, it has not settled: nothing of it is kept for the
	// run after, which reads it.
	s.keeper.forget(filepath.Join(t.directory, filepath.FromSlash(key)))
	// Written through a link, the file it leads to is what was written
	// too, and is known as that by its own name.
	if direct := filepath.Join(t.directory, filepath.FromSlash(key)); file != direct {
		if rel, err := filepath.Rel(t.directory, file); err == nil && filepath.IsLocal(rel) {
			target := filepath.ToSlash(rel)
			if _, listed := t.listed[target]; listed {
				t.listed[target] = written.looked
			}
			if _, held := t.held[target]; held {
				t.held[target] = written
			}
			s.keeper.forget(file)
		}
	}
	return nil
}

// remove removes a file and records that, to the run, it is gone. Held
// by the snapshot's lock.
func (s *Snapshot) remove(t *taken, repository, key, file string) error {
	if err := os.Remove(file); err != nil {
		return fmt.Errorf("%s: %w", path.Join(repository, key), err)
	}
	delete(t.held, key)
	delete(t.listed, key)
	if i, there := slices.BinarySearch(t.names, key); there {
		t.names = slices.Concat(t.names[:i], t.names[i+1:])
	}
	t.absent[key] = true
	s.keeper.forget(filepath.Join(t.directory, filepath.FromSlash(key)))
	return nil
}

// linksFollowed is how many links are followed from one file before it
// is said to lead nowhere.
const linksFollowed = 16

// led returns where a file of the repository is, any link it is
// followed: the file a link within the repository leads to. A link that
// leads out of the repository leads nowhere.
func (t *taken) led(key string) (string, error) {
	root, err := os.OpenRoot(t.directory)
	if err != nil {
		return "", err
	}
	defer root.Close()
	for range linksFollowed {
		info, err := root.Lstat(filepath.FromSlash(key))
		if err != nil {
			return "", err
		}
		if info.Mode()&fs.ModeSymlink == 0 {
			return filepath.Join(t.directory, filepath.FromSlash(key)), nil
		}
		to, err := root.Readlink(filepath.FromSlash(key))
		if err != nil {
			return "", err
		}
		next := path.Join(path.Dir(key), filepath.ToSlash(to))
		if filepath.IsAbs(to) || !filepath.IsLocal(filepath.FromSlash(next)) {
			return "", errors.New("it is a link that leaves the repository")
		}
		key = next
	}
	return "", errors.New("it is a link that leads to a link, and so on without end")
}

// within returns the repository a path of the daemon's is in, and the
// path within it. The path is one made from the snapshot's own root, as
// every action's is, or the same place by another name.
func (s *Snapshot) within(at string) (repository, name string, err error) {
	// As it is written: nothing of the disk is asked, for what is asked
	// for every input of every action.
	if repository, name, found := s.beneath(at); found {
		return repository, name, nil
	}
	if abs, err := filepath.Abs(at); err == nil {
		at = abs
	}
	if repository, name, found := s.beneath(at); found {
		return repository, name, nil
	}
	if led, err := filepath.EvalSymlinks(filepath.Dir(at)); err == nil {
		if repository, name, found := s.beneath(filepath.Join(led, filepath.Base(at))); found {
			return repository, name, nil
		}
	}
	return "", "", fmt.Errorf("%s is in no repository of the workspace", at)
}

// beneath returns the repository a path is written beneath, the deepest
// where one repository is within another, and the path within it.
func (s *Snapshot) beneath(at string) (repository, name string, found bool) {
	longest := -1
	for each, t := range s.repositories {
		for _, directory := range [2]string{t.at, t.directory} {
			if len(directory) <= longest || len(at) <= len(directory) || at[len(directory)] != filepath.Separator || !strings.HasPrefix(at, directory) {
				continue
			}
			rest := at[len(directory)+1:]
			if !filepath.IsLocal(rest) {
				continue
			}
			longest, repository, name = len(directory), each, filepath.ToSlash(rest)
		}
	}
	return repository, name, longest >= 0
}

// knew is what the run knew of a file when something began to ask about
// it. What is found is kept only if the run still knows the same: the
// run may have rewritten the file meanwhile, and then what was found is
// of a file that is no longer the run's.
type knew struct {
	// A batch probes only before writes. A link created by Apply can
	// otherwise leave exactly the same empty lookup state as before.
	wrote  bool
	was    looked
	listed bool
	known  kept
	asked  bool
	absent bool
}

// knows returns what the run knows of a file now.
func (s *Snapshot) knows(t *taken, key string) knew {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.knowsLocked(t, key)
}

func (s *Snapshot) knowsLocked(t *taken, key string) knew {
	var k knew
	k.wrote = s.wrote
	k.was, k.listed = t.listed[key]
	k.known, k.asked = t.held[key]
	// Once the run writes, a missing path may now be a directory
	// created on the way to a new file. Preserve the named inputs
	// outside the ordinary listing as before.
	k.absent = t.absent[key] && (!s.wrote || key == IgnoreFile || hidden(key))
	return k
}

// keep records what was found of a file, if the run still knows of it
// what it knew when the asking began, and reports whether it did.
func (s *Snapshot) keep(t *taken, key string, when knew, found *kept) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.knowsLocked(t, key)
	if now != when {
		return false
	}
	if found == nil {
		t.absent[key] = true
	} else {
		t.held[key] = *found
	}
	return true
}

// ask returns what a file of a repository held, and whether the file is
// there for the run. The file is held to what it was: to how it looked
// when the run began, and to what the run knew of it before.
//
// Where read is given, the file is read through it, which returns the
// hash and the size of what it read. Where it is not, the file is read
// only if nothing is known of it as it looks: not by this run, and not
// by the daemon from a run before.
//
// The run may rewrite the file while it is asked about. What was found
// is then of a file that is no longer the run's, and it is asked about
// again.
// Ignores reports whether a run is told nothing of a path of a
// repository whatever is there: what the repository's ignore file names,
// itself or a directory above it, and what is closed. What version
// control keeps there is none of the run's.
func (s *Snapshot) Ignores(repository, name string) bool {
	t := s.repositories[repository]
	if t == nil {
		return true
	}
	key := path.Clean(filepath.ToSlash(name))
	if pattern.Closed(key) || t.ignores.ignored(key, false) {
		return true
	}
	for above := path.Dir(key); above != "." && above != "/"; above = path.Dir(above) {
		if t.ignores.ignored(above, true) {
			return true
		}
	}
	return false
}

func (s *Snapshot) ask(repository, name string, read func(*os.File) (hash string, size int64, err error)) (held, bool, error) {
	return s.askContext(context.Background(), repository, name, read, false)
}

// recheck validates a separate comparison. On untrusted storage the
// run's earlier observation is a baseline, never proof of current bytes.
func (s *Snapshot) recheck(ctx context.Context, repository, name string) (held, bool, error) {
	return s.askContext(ctx, repository, name, nil, true)
}

func (s *Snapshot) askContext(ctx context.Context, repository, name string, read func(*os.File) (hash string, size int64, err error), validate bool) (held, bool, error) {
	if err := ctx.Err(); err != nil {
		return held{}, false, err
	}
	t := s.repositories[repository]
	if t == nil {
		return held{}, false, nil
	}
	key := path.Clean(filepath.ToSlash(name))
	if !filepath.IsLocal(filepath.FromSlash(key)) {
		return held{}, false, fmt.Errorf("reading %q: path escapes the repository", name)
	}
	if t.ignores.ignored(key, false) {
		// Named or not, what the repository ignores is not there to the run.
		return held{}, false, nil
	}
	// Nor is what is closed, by its name; by where a link on its way
	// leads, below, once it is found there.
	if pattern.Closed(key) {
		return held{}, false, nil
	}
	for range asksAtMost {
		when := s.knows(t, key)
		found, there, err := s.once(ctx, t, repository, name, key, when, read, validate)
		if err == nil {
			return found, there, nil
		}
		if errors.Is(err, errAgain) {
			continue
		}
		var changed *Changed
		if errors.As(err, &changed) && !s.contradict(t, key, when) {
			continue
		}
		return found, there, err
	}
	return held{}, false, fmt.Errorf("reading %s of the repository: it was rewritten each time it was read", key)
}

// contradict accepts a mismatch only if it still concerns the same
// observation. Compare and invalidate together so our own invalidation
// cannot trigger another read. Keep the digest as the comparison baseline.
func (s *Snapshot) contradict(t *taken, key string, when knew) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.knowsLocked(t, key) != when {
		return false
	}
	s.contradicted = true
	if when.asked {
		when.known.settled = false
		t.held[key] = when.known
	}
	return true
}

// asksAtMost is how many times a file the run keeps rewriting is asked
// about before the asking gives up.
const asksAtMost = 100

// errAgain is what was found of a file the run has rewritten since the
// asking began.
var errAgain = errors.New("the run rewrote the file while it was asked about")

// beginHash lets one caller open a cold file. Waiters check the file
// again themselves, even if the first reader succeeded.
func (s *Snapshot) beginHash(ctx context.Context, t *taken, key string, when knew) error {
	for {
		s.mu.Lock()
		if s.knowsLocked(t, key) != when {
			s.mu.Unlock()
			return errAgain
		}
		done, active := t.hashing[key]
		if !active {
			if t.hashing == nil {
				t.hashing = make(map[string]chan struct{})
			}
			t.hashing[key] = nil
			s.mu.Unlock()
			return nil
		}
		// Only a second reader needs a channel to wait on.
		if done == nil {
			done = make(chan struct{})
			t.hashing[key] = done
		}
		s.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-done:
		}
	}
}

func (s *Snapshot) endHash(t *taken, key string) {
	s.mu.Lock()
	if done := t.hashing[key]; done != nil {
		close(done)
	}
	delete(t.hashing, key)
	s.mu.Unlock()
}

// once asks about a file, given what the run knew of it when the asking
// began.
func (s *Snapshot) once(ctx context.Context, t *taken, repository, name, key string, when knew, read func(*os.File) (hash string, size int64, err error), validate bool) (held, bool, error) {
	if when.absent {
		// The run asked before and it was not there: to the run it is not.
		return held{}, false, nil
	}
	known, asked := when.known, when.asked
	if validate && asked && t.verify(known.looked) {
		// Leave when intact for the comparison after the read.
		known.settled = false
	}
	at := filepath.Join(t.directory, filepath.FromSlash(key))
	if read == nil && when.listed {
		if !asked && !t.verify(when.was) {
			known, asked = s.keeper.kept(at, when.was)
		}
		// Only a cache hit needs a separate stat. On a miss the opened
		// descriptor is checked against the listing before and after hashing.
		if asked && known.settled {
			info, err := os.Stat(at)
			if err != nil || !info.Mode().IsRegular() || look(info) != when.was {
				return held{}, false, &Changed{Repository: repository, Path: key}
			}
			if !s.keep(t, key, when, &known) {
				return held{}, false, errAgain
			}
			return known.held, true, nil
		}
		if !asked && !when.wrote {
			if err := s.beginHash(ctx, t, key, when); err != nil {
				return held{}, false, err
			}
			defer s.endHash(t, key)
		}
	}

	root, err := os.OpenRoot(t.directory)
	if errors.Is(err, fs.ErrNotExist) {
		return s.gone(t, repository, key, when)
	}
	if err != nil {
		s.unreadable(t, key, when, unlooked)
		return held{}, false, err
	}
	defer root.Close()
	// Opened by the name every check above was made of: the name as
	// asked, with "..", is resolved by the system after a link it leads
	// through, and could reach what is closed.
	file, info, err := opened(root, key)
	if errors.Is(err, fs.ErrNotExist) {
		return s.gone(t, repository, key, when)
	}
	if err != nil {
		// Looked at all the same, as a wait looks at it (named): a file
		// that may not be read, made readable, looks otherwise, and so
		// does one on a way that may not be looked along, made one that
		// may, and one gone since.
		as, there := named(root.Stat(filepath.FromSlash(key)))
		if !there {
			as = unlooked
		}
		s.unreadable(t, key, when, as)
		return held{}, false, fmt.Errorf("reading %s of the repository: %w", key, err)
	}
	defer file.Close()
	now := look(info)
	// Whether the file has settled is asked before any of it is read: a
	// write from here on then shows in how it looks, which is looked at
	// again once it has been read.
	settled := s.keeper.settled(now)
	switch {
	case when.listed:
		if !info.Mode().IsRegular() || now != when.was {
			return held{}, false, &Changed{Repository: repository, Path: key}
		}
	case !info.Mode().IsRegular():
		s.unreadable(t, key, when, noFile(info))
		return held{}, false, fmt.Errorf("reading %s of the repository: it is not a file", key)
	case !hidden(key):
		// It would have been listed had it been there: it came after the
		// run began, and is of the next one.
		return held{}, false, nil
	case t.closed(key):
		// What leads into what is closed is not there to the run. A file
		// the listing took was looked at so on its way already.
		return held{}, false, nil
	case when.asked && when.known.looked != now:
		return held{}, false, &Changed{Repository: repository, Path: key}
	}
	// mine is whether the run itself has gone by what the file held.
	mine := when.asked
	if !asked && !t.verify(now) {
		// What the daemon knew the file held when it looked as it does.
		known, asked = s.keeper.kept(at, now)
	}
	if read == nil && asked && known.settled {
		if !s.keep(t, key, when, &known) {
			return held{}, false, errAgain
		}
		return known.held, true, nil
	}
	// A file read only to hash it, though what it held is known, is read
	// again: it had not settled when it was known.
	if !asked || read == nil {
		s.hashed.Add(1)
	}
	var (
		sum  string
		size int64
	)
	if read == nil {
		sum, size, err = digest(ctx, file)
	} else {
		sum, size, err = read(file)
	}
	if err != nil {
		s.unreadable(t, key, when, now)
		return held{}, false, fmt.Errorf("reading %s of the repository: %w", key, err)
	}
	// What was read is of the file as it looked when it was opened only
	// if it looks the same now that it has been read.
	if after, err := file.Stat(); err != nil || look(after) != now {
		// Recorded as it looked when it was opened, which it does not
		// now: a wait for what the run read answers at once.
		s.unreadable(t, key, when, now)
		return held{}, false, &Changed{Repository: repository, Path: key}
	}
	found := kept{looked: now, settled: settled, held: held{hash: sum, size: size, executable: info.Mode()&0o100 != 0}}
	if mine && when.known.held != found.held {
		s.keeper.forget(at)
		return held{}, false, &Changed{Repository: repository, Path: key}
	}
	if !s.keep(t, key, when, &found) {
		return held{}, false, errAgain
	}
	if t.verify(now) {
		// Keep only a scheduling hint. No cached bytes or digest may
		// satisfy a later read or survive a daemon restart.
		s.keeper.record(at, kept{looked: now})
	} else {
		s.keeper.keep(at, found)
	}
	return found.held, true, nil
}

// opened opens a file to read it, through the root of its repository,
// and says how it looks: the one way a file is opened to be read, by a
// run and by whoever waits for what a run read to change. It is not
// waited on: what is opened may be a pipe by now, which nothing writes
// to. What it opens may be no file; whoever reads it asks.
func opened(root *os.Root, name string) (*os.File, fs.FileInfo, error) {
	return stated(root.OpenFile(filepath.FromSlash(name), os.O_RDONLY|syscall.O_NONBLOCK, 0))
}

// openedAt is opened, of a file beside a tree, by its path.
func openedAt(path string) (*os.File, fs.FileInfo, error) {
	return stated(os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0))
}

// stated says how a file opened looks.
func stated(file *os.File, err error) (*os.File, fs.FileInfo, error) {
	if err != nil {
		return nil, nil, err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, nil, err
	}
	return file, info, nil
}

// unreadable records that the run asked for a file it does not list and
// could not read, with how the file looked then (named): what it was,
// where it was no file, and unlooked where it could not be looked at,
// each unlike a file and unlike none, so that whoever waits for what the
// run read to change is answered once it is otherwise. What the run knows of
// the file otherwise, having listed it or read it, is what it is held
// to.
func (s *Snapshot) unreadable(t *taken, key string, when knew, as looked) {
	if when.listed || when.asked {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t.unread[key] = as
}

// gone is what is said of a file that is not there: that it has changed,
// where it was there for the run; and that it is not there, which is
// what the run is then held to.
func (s *Snapshot) gone(t *taken, repository, key string, when knew) (held, bool, error) {
	switch {
	case when.listed, when.asked:
		return held{}, false, &Changed{Repository: repository, Path: key}
	case !s.keep(t, key, when, nil):
		return held{}, false, errAgain
	}
	return held{}, false, nil
}

// hidden says whether a file is under a directory that is not listed.
func hidden(name string) bool {
	directory := path.Dir(name)
	for _, segment := range strings.Split(directory, "/") {
		if strings.HasPrefix(segment, ".") && segment != "." {
			return true
		}
	}
	return false
}

// digest reads a file to its end, a part at a time, and says the hash
// and the size of what it read: what a file held, to a run. It stops
// where the context ends, between one part of the file and the next.
func digest(ctx context.Context, file *os.File) (string, int64, error) {
	state := digestBuffers.Get().(*digestBuffer)
	defer digestBuffers.Put(state)
	state.sum.Reset()
	state.ctx, state.from = ctx, file
	size, err := io.CopyBuffer(state.sum, state, state.buf[:])
	state.ctx, state.from = nil, nil
	return hex.EncodeToString(state.sum.Sum(state.buf[:0])), size, err
}

const part = 32 << 10

// One reader owns the buffer until both the digest and the hex string
// are complete. Release the file and context before returning it.
type digestBuffer struct {
	sum  hash.Hash
	buf  [part]byte
	ctx  context.Context
	from *os.File
}

var digestBuffers = sync.Pool{New: func() any { return &digestBuffer{sum: sha256.New()} }}

func (b *digestBuffer) Read(p []byte) (int, error) {
	if err := b.ctx.Err(); err != nil {
		return 0, err
	}
	return b.from.Read(p)
}
