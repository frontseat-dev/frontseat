package evaluate

import (
	"context"
	"errors"
	"path"
	"slices"
	"strings"

	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/engine/source"
	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	"github.com/frontseat-dev/frontseat/build/engine/pluginhost"
)

// tracked is a source that says whether its repository's version control
// tracks a file: beneath a directory an action given the whole repository
// excludes, only what it does not track is left out.
type tracked interface {
	Tracked(ctx context.Context, repository, path string) (bool, error)
}

// ignoring is a source that says what its repository's version control is
// told to ignore (.gitignore): no action given the whole repository is
// given it. Each is a path, a directory's with a slash after it.
type ignoring interface {
	Ignored(ctx context.Context, repository string) ([]string, error)
}

// wholeRepository is what an action given the whole of a repository
// (pluginv1.WholeRepository) is given of it: every file the source
// lists, but what version control is told to ignore, the repository's
// .frontseat, every place an action of the repository Analyze declared
// leaves, every generated region, and, beneath each directory it
// excludes, what version control does not track; where what is tracked
// cannot be told, each excluded directory whole.
type wholeRepository struct {
	// files are the files the source lists, sorted.
	files []string
	// tracking says whether what is tracked can be told, and untracked
	// are the files it does not track.
	tracking  bool
	untracked map[string]bool
	// left are the places, relative to the repository, the actions
	// Analyze declared leave, and generated the generated regions: each
	// left out whole.
	left, generated []string
	// ignored are what version control is told to ignore.
	ignored []string
}

// wholeOf reads what a repository holds for the actions given the whole
// of it, as out holds the repository's actions now.
func wholeOf(ctx context.Context, src Source, repository string, out *Evaluation) (*wholeRepository, error) {
	files, err := src.Within(ctx, repository, "", []string{"**"})
	if err != nil {
		return nil, err
	}
	w := &wholeRepository{files: files}
	// Where the repository's version control cannot say what it tracks
	// (source.ErrUnversioned), nothing is taken to be: each excluded
	// directory is left out whole, and nothing more is ignored.
	if versioned, ok := src.(tracked); ok {
		w.tracking, w.untracked = true, map[string]bool{}
		for _, file := range files {
			is, err := versioned.Tracked(ctx, repository, file)
			if errors.Is(err, source.ErrUnversioned) {
				w.tracking, w.untracked = false, nil
				break
			}
			if err != nil {
				return nil, err
			}
			if !is {
				w.untracked[file] = true
			}
		}
	}
	if told, ok := src.(ignoring); ok {
		if w.ignored, err = told.Ignored(ctx, repository); errors.Is(err, source.ErrUnversioned) {
			w.ignored, err = nil, nil
		}
		if err != nil {
			return nil, err
		}
	}
	for _, actions := range [][]plan.Action{out.Actions, out.Evaluations} {
		for _, action := range actions {
			if action.Repository != repository {
				continue
			}
			for _, output := range action.Declared.GetOutputs() {
				if strings.HasPrefix(output.GetPath(), "~/") {
					continue
				}
				w.left = append(w.left, path.Join(action.ProjectRoot, strings.TrimSuffix(output.GetPath(), "/")))
			}
		}
	}
	for _, generated := range out.Generated {
		if generated.Repository == repository {
			w.generated = append(w.generated, path.Clean(generated.Directory))
		}
	}
	return w, nil
}

// group is what an action given the whole repository is given of it, as
// a selection of the repository's files: everything, but what is left
// out, exclude and more each excluded by the rule above.
func (w *wholeRepository) group(exclude ...[]string) pattern.Group {
	patterns := []string{"**", "!.frontseat/**", "!.frontseat"}
	var except []string
	for _, ignored := range w.ignored {
		if directory, is := strings.CutSuffix(ignored, "/"); is {
			patterns = append(patterns, "!"+literal(directory)+"/**")
			continue
		}
		except = append(except, ignored)
	}
	for _, place := range slices.Concat(w.left, w.generated) {
		patterns = append(patterns, "!"+literal(place), "!"+literal(place)+"/**")
	}
	for _, directories := range exclude {
		for _, directory := range directories {
			whole, files := w.excluded(directory)
			if whole {
				patterns = append(patterns, "!"+literal(directory)+"/**")
			}
			except = append(except, files...)
		}
	}
	slices.Sort(except)
	return pattern.Group{Patterns: patterns, Except: slices.Compact(except)}
}

// excluded leaves out what is beneath a directory and not tracked: the
// directory whole where nothing there is tracked, or where what is
// tracked cannot be told, and otherwise each file that is not, as a set
// (pattern.Group.Except), so that what is left out costs a lookup
// however many files it holds.
func (w *wholeRepository) excluded(directory string) (whole bool, files []string) {
	beneath := w.beneath(directory)
	var untracked []string
	for _, file := range beneath {
		if !w.tracking || w.untracked[file] {
			untracked = append(untracked, file)
		}
	}
	if !w.tracking || len(untracked) == len(beneath) {
		return true, nil
	}
	return false, untracked
}

// beneath are the files listed beneath a directory, sorted.
func (w *wholeRepository) beneath(directory string) []string {
	from, _ := slices.BinarySearch(w.files, directory+"/")
	to, _ := slices.BinarySearch(w.files, directory+"0")
	return w.files[from:to]
}

// holdsUntracked says whether a file beneath a directory that is not
// tracked would be given, were the directory not excluded: where it
// holds one, an evaluation given it is run again without it.
func (w *wholeRepository) holdsUntracked(directory string, given pattern.Group) bool {
	for _, file := range w.beneath(directory) {
		if (!w.tracking || w.untracked[file]) && given.Accepts(file) {
			return true
		}
	}
	return false
}

// literal is a path written as a pattern that selects it alone: what a
// pattern reads as more than itself is escaped.
func literal(at string) string {
	if !strings.ContainsAny(at, `*?[]{}\!`) {
		return at
	}
	var b strings.Builder
	for _, c := range at {
		if strings.ContainsRune(`*?[]{}\!`, c) {
			b.WriteByte('\\')
		}
		b.WriteRune(c)
	}
	return b.String()
}

// givenWhole gives each action of a repository that is given the whole of
// it what it is given (wholeRepository.group), reading the repository
// once, where one is.
func givenWhole(ctx context.Context, src Source, repository string, out *Evaluation) error {
	var whole *wholeRepository
	for _, actions := range [][]plan.Action{out.Actions, out.Evaluations} {
		for i := range actions {
			action := &actions[i]
			if action.Repository != repository || action.IsShared() {
				continue
			}
			given := pluginhost.WholeRepositoryOf(action.Declared)
			if given == nil {
				continue
			}
			if whole == nil {
				var err error
				if whole, err = wholeOf(ctx, src, repository, out); err != nil {
					return err
				}
				out.planningState().wholes[repository] = whole
			}
			action.Sources = append(action.Sources, whole.group(given.GetExclude()))
		}
	}
	return nil
}
