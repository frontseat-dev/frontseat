package source

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// Versions is what a run asks of a repository's version control, by the
// repository's directory where the daemon runs: the files it tracks;
// those it is told to ignore that are there and that it does not track,
// each by its path relative to the directory, a directory's with a slash
// after it; and its version control as an action given the whole of the
// repository is given it (Staged). A directory that is no repository is
// said by an error whose Unversioned says so; any other is the system's
// own failure.
type Versions interface {
	Tracked(ctx context.Context, directory string) ([]string, error)
	Ignored(ctx context.Context, directory string) ([]string, error)
	Staged(ctx context.Context, directory string) (written map[string][]byte, directories []string, pack string, packFiles []string, err error)
}

// Staged is a repository's version control as an action given the whole
// of it is given it: files written beneath .git, by their paths there;
// directories there that may hold nothing; and the directory of the one
// pack of what HEAD and the tags reach, and its files, which are never
// written again once made.
type Staged struct {
	Written     map[string][]byte
	Directories []string
	Pack        string
	PackFiles   []string
}

// ErrUnversioned is a repository that holds no .git: what it tracks
// cannot be told, and nothing is taken to be. A repository whose version
// control fails is not one: it fails the run, saying why.
var ErrUnversioned = errors.New("the repository holds no version control that says what it tracks")

// unversioned says whether an error says its directory is no repository.
func unversioned(err error) bool {
	var said interface{ Unversioned() bool }
	return errors.As(err, &said) && said.Unversioned()
}

// versionsKept is what a repository's version control said, kept by the
// keeper by what it was said of: its .git as it was (state), and, of
// what it ignores, what the run listed beside. Asked again of the same,
// version control is not asked again.
type versionsKept struct {
	state   string
	tracked map[string]bool
	ignored map[string][]string
	staged  *Staged
}

// keptAtMost is how many listings' worth of what is ignored a keeper
// keeps of a repository: what was said of others is let go.
const keptAtMost = 4

// Tracked says whether a repository's version control tracks a file of
// it. ErrUnversioned where the repository holds no .git.
func (s *Snapshot) Tracked(ctx context.Context, repository, name string) (bool, error) {
	kept, err := s.kept(ctx, repository, func(k *versionsKept, directory string) error {
		if k.tracked != nil {
			return nil
		}
		tracked, err := s.keeper.Versions.Tracked(ctx, directory)
		if err != nil {
			return err
		}
		k.tracked = make(map[string]bool, len(tracked))
		for _, file := range tracked {
			k.tracked[path.Clean(file)] = true
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	return kept.tracked[path.Clean(name)], nil
}

// Ignored is what a repository's version control is told to ignore that
// is there and that it does not track, a directory's with a slash after
// it: what no action given the whole repository is given. What the
// repository's own ignore file names (IgnoreFile) is none of the run's
// files already. ErrUnversioned where the repository holds no .git.
func (s *Snapshot) Ignored(ctx context.Context, repository string) ([]string, error) {
	listed := s.listing(ctx, repository)
	var said []string
	_, err := s.kept(ctx, repository, func(k *versionsKept, directory string) error {
		if ignored, there := k.ignored[listed]; there {
			said = ignored
			return nil
		}
		ignored, err := s.keeper.Versions.Ignored(ctx, directory)
		if err != nil {
			return err
		}
		var plain []string
		for _, each := range ignored {
			if each != "" && !strings.HasPrefix(each, "/") && !strings.HasPrefix(each, "../") {
				plain = append(plain, each)
			}
		}
		slices.Sort(plain)
		if k.ignored == nil || len(k.ignored) >= keptAtMost {
			k.ignored = map[string][]string{}
		}
		k.ignored[listed], said = plain, plain
		return nil
	})
	return slices.Clone(said), err
}

// Staged is a repository's version control as an action given the whole
// of it is given it. ErrUnversioned where the repository holds no .git.
func (s *Snapshot) Staged(ctx context.Context, repository string) (Staged, error) {
	kept, err := s.kept(ctx, repository, func(k *versionsKept, directory string) error {
		if k.staged != nil {
			return nil
		}
		written, directories, pack, files, err := s.keeper.Versions.Staged(ctx, directory)
		if err != nil {
			return err
		}
		k.staged = &Staged{Written: written, Directories: directories, Pack: pack, PackFiles: files}
		return nil
	})
	if err != nil {
		return Staged{}, err
	}
	return *kept.staged, nil
}

// kept has ask fill in what is kept of a repository's version control,
// where its .git is as it was when what is kept was said, and returns a
// copy of it. Nothing is kept of a failure: it is asked again.
func (s *Snapshot) kept(ctx context.Context, repository string, ask func(k *versionsKept, directory string) error) (versionsKept, error) {
	if _, known := s.Paths[repository]; !known {
		return versionsKept{}, fmt.Errorf("the workspace holds no repository %q", repository)
	}
	if s.keeper.Versions == nil {
		return versionsKept{}, ErrUnversioned
	}
	directory := s.Directory(repository)
	s.mu.Lock()
	state, read := s.gitStates[repository]
	s.mu.Unlock()
	if !read {
		var err error
		if state, err = gitState(directory); err != nil {
			return versionsKept{}, fmt.Errorf("the version control of repository %q: %w", repository, err)
		}
		s.mu.Lock()
		if s.gitStates == nil {
			s.gitStates = map[string]string{}
		}
		s.gitStates[repository] = state
		s.mu.Unlock()
	}
	if state == "" {
		return versionsKept{}, ErrUnversioned
	}
	k := s.keeper
	k.versionsMu.Lock()
	defer k.versionsMu.Unlock()
	if k.versions == nil {
		k.versions = map[string]*versionsKept{}
	}
	kept := k.versions[directory]
	if kept == nil || kept.state != state {
		kept = &versionsKept{state: state}
	}
	if err := ask(kept, directory); err != nil {
		if unversioned(err) {
			return versionsKept{}, ErrUnversioned
		}
		return versionsKept{}, fmt.Errorf("the version control of repository %q: %w", repository, err)
	}
	k.versions[directory] = kept
	return *kept, nil
}

// listing is what a run listed of a repository, as one digest: each
// file's name, and what each ignore file of git's (.gitignore) holds.
func (s *Snapshot) listing(ctx context.Context, repository string) string {
	sum := sha256.New()
	for _, name := range s.names(repository) {
		sum.Write([]byte(name))
		sum.Write([]byte{0})
		if path.Base(name) == ".gitignore" {
			digest, _, _ := s.Digest(ctx, repository, name)
			sum.Write([]byte(digest))
			sum.Write([]byte{0})
		}
	}
	return hex.EncodeToString(sum.Sum(nil))
}

// gitState is a digest of what git says of a repository by, read where
// it is: of its .git, or of the git directory a worktree's .git names
// and the common directory beside, HEAD, the index, packed-refs,
// shallow, config, info/exclude, every ref, and the list of tables of a
// reftable (reftable/tables.list), which every change of a ref writes
// again, naming a table written for it; "" where the repository
// holds no .git. Its objects are not read: what HEAD and the refs name
// is what they hold.
func gitState(directory string) (string, error) {
	dotgit := filepath.Join(directory, ".git")
	info, err := os.Lstat(dotgit)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	gitdir, common := dotgit, dotgit
	if info.Mode().IsRegular() {
		said, err := os.ReadFile(dotgit)
		if err != nil {
			return "", err
		}
		told, ok := strings.CutPrefix(strings.TrimSpace(string(said)), "gitdir:")
		if !ok {
			return "", fmt.Errorf("%s is a file that names no git directory", dotgit)
		}
		gitdir = filepath.FromSlash(resolved(filepath.ToSlash(directory), strings.TrimSpace(told)))
		common = gitdir
		if said, err := os.ReadFile(filepath.Join(gitdir, "commondir")); err == nil {
			common = filepath.FromSlash(resolved(filepath.ToSlash(gitdir), strings.TrimSpace(string(said))))
		}
	}
	sum := sha256.New()
	add := func(at string) error {
		content, err := os.ReadFile(at)
		if errors.Is(err, fs.ErrNotExist) {
			content = nil
		} else if err != nil {
			return err
		}
		fmt.Fprintf(sum, "%s\x00%d\x00", at, len(content))
		sum.Write(content)
		return nil
	}
	for _, at := range slices.Compact([]string{filepath.Join(gitdir, "HEAD"), filepath.Join(gitdir, "index"), filepath.Join(common, "packed-refs"), filepath.Join(common, "shallow"), filepath.Join(common, "config"), filepath.Join(common, "info", "exclude"), filepath.Join(common, "reftable", "tables.list"), filepath.Join(gitdir, "reftable", "tables.list")}) {
		if err := add(at); err != nil {
			return "", err
		}
	}
	for _, refs := range slices.Compact([]string{filepath.Join(common, "refs"), filepath.Join(gitdir, "refs")}) {
		err := filepath.WalkDir(refs, func(at string, entry fs.DirEntry, err error) error {
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					return nil
				}
				return err
			}
			if entry.Type().IsRegular() {
				return add(at)
			}
			return nil
		})
		if err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}
