package stage

import (
	"context"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"slices"

	"github.com/frontseat-dev/frontseat/build/engine/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/engine/source"
	"github.com/frontseat-dev/frontseat/build/engine/exec"
)

// excerpted takes from an action's inputs, each a path in its root, the
// files of its own repository it is given as their excerpt
// (plan.Action.Excerpts), and returns the rest, with what is written in
// each one's place: what its plugin says the action's tool reads of it
// (plan.Excerpter). A file it is handed whole, by its own repository's
// path (whole), a file of its workspace (WorkspaceFiles) and one larger
// than plan.ExcerptedAtMost are given whole. Nothing is excerpted where no group
// excerpts, nor where nothing says excerpts: every file is then given
// whole, which its tool reads as it reads the excerpt.
func excerpted(ctx context.Context, snapshot *source.Snapshot, excerpts plan.Excerpter, action plan.Action, folder string, inputs []string, whole map[string]bool) ([]string, map[string]exec.Written, error) {
	if excerpts == nil || action.IsShared() || !action.Excerpted() {
		return inputs, nil, nil
	}
	var files []plan.Whole
	var executable []bool
	var places []string
	kept := inputs[:0:0]
	directory := filepath.Join(snapshot.Root, filepath.FromSlash(folder))
	for _, input := range inputs {
		// Each is of its own repository, where it is (own).
		file := path.Clean(input)
		if whole[input] || slices.Contains(action.WorkspaceFiles, file) || !action.Excerpts(file) {
			kept = append(kept, input)
			continue
		}
		name := filepath.FromSlash(file)
		hash, size, runs, known := snapshot.Known(directory, name)
		if !known {
			var err error
			if hash, size, runs, err = snapshot.FileIn(directory, name); err != nil {
				return nil, nil, err
			}
		}
		if size > plan.ExcerptedAtMost {
			kept = append(kept, input)
			continue
		}
		files = append(files, plan.Whole{Path: file, Hash: hash, Size: size})
		executable = append(executable, runs)
		places = append(places, input)
	}
	if len(files) == 0 {
		return inputs, nil, nil
	}
	repository := action.Repository
	read := func(file string) ([]byte, error) {
		content, found, err := snapshot.Read(ctx, repository, file)
		if err == nil && !found {
			err = fmt.Errorf("%s: %w", file, fs.ErrNotExist)
		}
		return content, err
	}
	said, err := excerpts.Excerpt(ctx, action.Label.Plugin, files, read)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", action.Label, err)
	}
	if len(said) != len(files) {
		return nil, nil, fmt.Errorf("%s: %d files were excerpted for %d asked", action.Label, len(said), len(files))
	}
	written := make(map[string]exec.Written, len(files))
	for i := range files {
		written[places[i]] = exec.Written{Content: said[i], Executable: executable[i]}
	}
	return kept, written, nil
}
