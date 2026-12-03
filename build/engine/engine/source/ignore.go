package source

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/go-git/go-git/v5/plumbing/format/gitignore"

	"github.com/frontseat-dev/frontseat/build/engine/pattern"
)

// IgnoreFile is the file a repository says what frontseat must not see
// in, at its root: a pattern on each line, read as git reads .gitignore.
// What it names is not part of the repository to a run: it is not
// listed, it is not read where it is named, and no action is handed it.
// Fixtures that are meant to be malformed, and examples that are not
// the repository's own code, are what it is for. It is the one such
// list: a plugin narrows what it looks for by its ecosystem's rules, in
// its own interests, and adds nothing here.
const IgnoreFile = ".frontseatignore"

// ignoreLimit is the most the ignore file may hold, in bytes: a file of
// patterns, not of data.
const ignoreLimit = 1 << 20

// ignores is what a repository's ignore file names: nothing, where the
// repository has none. Each pattern is kept with whether it names a
// file or directory by name alone, or by a path: git matches the first
// kind against each name on the way down and the second against the
// path, and a directory it excludes is never looked beneath, whatever
// later patterns would let back in.
type ignores struct {
	lines []line
}

// line is one pattern of the ignore file.
type line struct {
	matcher gitignore.Pattern
	// byName is a pattern with no slash but a trailing one, which git
	// matches against a name at any depth, never against a path.
	byName bool
}

// readIgnores reads a repository's ignore file through the repository's
// root, so that one that is a link to a file outside is refused, as
// every path that leaves the repository is, and says what it held and
// how it looked when it was opened, for whoever waits for what a run
// read to change (Snapshot.Looks); nothing where there is none. It is
// opened as every file a run reads is (opened): a pipe is no file, and
// is not waited on.
func readIgnores(root *os.Root) (ignores, *kept, error) {
	file, info, err := opened(root, IgnoreFile)
	if errors.Is(err, fs.ErrNotExist) {
		return ignores{}, nil, nil
	}
	if err != nil {
		return ignores{}, nil, fmt.Errorf("%s: %w", IgnoreFile, err)
	}
	defer file.Close()
	if !info.Mode().IsRegular() {
		return ignores{}, nil, fmt.Errorf("%s is not a file", IgnoreFile)
	}
	content, err := io.ReadAll(io.LimitReader(file, ignoreLimit+1))
	if err != nil {
		return ignores{}, nil, fmt.Errorf("%s: %w", IgnoreFile, err)
	}
	if len(content) > ignoreLimit {
		return ignores{}, nil, fmt.Errorf("%s holds more than %d bytes", IgnoreFile, ignoreLimit)
	}
	sum := sha256.Sum256(content)
	read := &kept{looked: look(info), held: held{hash: hex.EncodeToString(sum[:]), size: int64(len(content)), executable: info.Mode()&0o100 != 0}}
	// A blank line and a comment say nothing, as in git; every other
	// line is a pattern, relative to the repository's root.
	var lines []line
	for _, text := range strings.Split(string(content), "\n") {
		text = strings.TrimSuffix(text, "\r")
		if strings.TrimSpace(text) == "" || strings.HasPrefix(text, "#") {
			continue
		}
		named := strings.TrimPrefix(text, "!")
		lines = append(lines, line{
			matcher: gitignore.ParsePattern(text, nil),
			byName:  !strings.Contains(strings.TrimSuffix(named, "/"), "/"),
		})
	}
	return ignores{lines: lines}, read, nil
}

// ignored reports whether the ignore file names a path of the
// repository, a directory or a file, as git decides it: each directory
// on the way down is held to the patterns, the last to match deciding,
// and one that is excluded takes everything beneath it with it; the
// file or directory itself is decided last. A pattern by name is held
// to the name alone, so that one cannot let a path back in by matching
// a directory above it.
func (i ignores) ignored(name string, isDir bool) bool {
	if len(i.lines) == 0 {
		return false
	}
	path := strings.Split(name, "/")
	for depth := 1; depth <= len(path); depth++ {
		prefix, dir := path[:depth], depth < len(path) || isDir
		decided := gitignore.NoMatch
		for _, l := range i.lines {
			asked := prefix
			if l.byName {
				asked = prefix[depth-1:]
			}
			if result := l.matcher.Match(asked, dir); result != gitignore.NoMatch {
				decided = result
			}
		}
		if decided == gitignore.Exclude {
			return true
		}
	}
	return false
}

// Seen returns, of paths of a repository at a directory, those a run
// would read: not named by the repository's ignore file, and either in
// no directory whose name begins with a dot, which a run's listing
// passes over, or where the run opens one, at a place of those given
// (pattern.Opened), as a run lists what is there: the place opened and
// what is beneath it with no such directory between. A path that ends
// in a slash is a directory, and is seen where a file in it would be:
// one in no directory whose name begins with a dot by its being there,
// one in such a directory only where a file it holds now is one a run
// would read, so that a directory a run opens nothing of, or opens a
// place of that holds nothing, is not.
func Seen(directory string, opened []string, paths []string) ([]string, error) {
	root, err := os.OpenRoot(directory)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	ignore, _, err := readIgnores(root)
	if err != nil {
		return nil, err
	}
	reached := func(name string, isDir bool) bool {
		return slices.ContainsFunc(opened, func(at string) bool { return pattern.Reaches(at, name, isDir) })
	}
	var seen []string
	for _, each := range paths {
		name, isDir := strings.TrimSuffix(each, "/"), strings.HasSuffix(each, "/")
		if name == "" || ignore.ignored(name, isDir) {
			continue
		}
		switch {
		case !isDir && (listed(name, false) || reached(name, false)):
		case isDir && listed(name, true):
		case isDir && reached(name, true) && opensAFile(root, name, ignore, reached):
		default:
			continue
		}
		seen = append(seen, each)
	}
	return seen, nil
}

// opensAFile reports whether a directory of the repository holds a file a
// run would read where it opens what reached says: entered only where
// what is opened is in it, as a run's listing is.
func opensAFile(root *os.Root, name string, ignore ignores, reached func(string, bool) bool) bool {
	found := false
	_ = fs.WalkDir(root.FS(), name, func(at string, entry fs.DirEntry, err error) error {
		switch {
		case err != nil || found:
			return fs.SkipAll
		case ignore.ignored(at, entry.IsDir()):
		case entry.IsDir():
			if at == name || reached(at, true) {
				return nil
			}
		default:
			found = reached(at, false)
			return nil
		}
		if entry.IsDir() {
			return fs.SkipDir
		}
		return nil
	})
	return found
}

// listed reports whether a run's listing takes a path: one in no
// directory whose name begins with a dot, and, where it is a directory,
// not one itself.
func listed(name string, isDir bool) bool {
	if isDir {
		return !pattern.Hidden(name)
	}
	return !pattern.Hidden(path.Dir(name))
}
