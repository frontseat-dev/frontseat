package source

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"sync"
)

// Versions is what a repository's version control says of it, asked of
// its directory where the daemon runs: the files it tracks, and those it
// is told to ignore that are there and that it does not track, each by
// its path relative to the directory, a directory's with a slash after
// it. What it says is of the repository as it is when asked: a run asks
// once, the first time an action given the whole of the repository is
// planned, and holds to it.
type Versions interface {
	Tracked(ctx context.Context, directory string) ([]string, error)
	Ignored(ctx context.Context, directory string) ([]string, error)
}

// ErrUnversioned is a repository whose version control cannot say what
// it tracks: one that is no checkout, or a run told of no version
// control. What is tracked there is not known, and nothing is taken to be.
var ErrUnversioned = errors.New("what the repository's version control tracks cannot be told")

// toldVersions is what a run was told of a repository's version control,
// once.
type toldVersions struct {
	once    sync.Once
	tracked map[string]bool
	ignored []string
	err     error
}

// Tracked says whether a repository's version control tracks a file of
// it: what an action given the whole repository leaves out of a
// directory it excludes is what is not tracked. ErrUnversioned where it
// cannot be told.
func (s *Snapshot) Tracked(ctx context.Context, repository, name string) (bool, error) {
	v, err := s.versioned(ctx, repository)
	if err != nil {
		return false, err
	}
	return v.tracked[path.Clean(name)], nil
}

// Ignored is what a repository's version control is told to ignore that
// is there and that it does not track, a directory's with a slash after
// it: what no action given the whole repository is given. What the
// repository's own ignore file names (IgnoreFile) is none of the run's
// files already. ErrUnversioned where it cannot be told.
func (s *Snapshot) Ignored(ctx context.Context, repository string) ([]string, error) {
	v, err := s.versioned(ctx, repository)
	if err != nil {
		return nil, err
	}
	return slices.Clone(v.ignored), nil
}

// versioned is what a repository's version control said, asked once.
func (s *Snapshot) versioned(ctx context.Context, repository string) (*toldVersions, error) {
	if _, known := s.Paths[repository]; !known {
		return nil, fmt.Errorf("the workspace holds no repository %q", repository)
	}
	s.mu.Lock()
	if s.versions == nil {
		s.versions = map[string]*toldVersions{}
	}
	v := s.versions[repository]
	if v == nil {
		v = &toldVersions{}
		s.versions[repository] = v
	}
	s.mu.Unlock()
	v.once.Do(func() {
		told := s.keeper.Versions
		if told == nil {
			v.err = ErrUnversioned
			return
		}
		directory := s.Directory(repository)
		tracked, err := told.Tracked(ctx, directory)
		if err != nil {
			v.err = fmt.Errorf("%w: %v", ErrUnversioned, err)
			return
		}
		ignored, err := told.Ignored(ctx, directory)
		if err != nil {
			v.err = fmt.Errorf("%w: %v", ErrUnversioned, err)
			return
		}
		v.tracked = make(map[string]bool, len(tracked))
		for _, file := range tracked {
			v.tracked[path.Clean(file)] = true
		}
		for _, each := range ignored {
			if each == "" || strings.HasPrefix(each, "/") || strings.HasPrefix(each, "../") {
				continue
			}
			v.ignored = append(v.ignored, each)
		}
		slices.Sort(v.ignored)
	})
	if v.err != nil {
		return nil, v.err
	}
	return v, nil
}
