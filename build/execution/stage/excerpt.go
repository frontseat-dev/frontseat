package stage

import (
	"context"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"slices"

	"github.com/frontseat-dev/frontseat/build/engine/pattern"
	"github.com/frontseat-dev/frontseat/build/engine/plan"
	"github.com/frontseat-dev/frontseat/build/engine/source"
	"github.com/frontseat-dev/frontseat/build/execution"
)

// Providers sharing a destination have the same repository and root (CheckHanded).
type providerSources struct {
	repository, root string
	groups           []pattern.Group
}

func providerGroup(h plan.Handed) pattern.Group {
	g := pattern.Group{Directory: h.Root, Patterns: h.Patterns}
	if len(h.Excerpted) > 0 {
		g.Takings = []pattern.Taking{{Within: pattern.Selection{h.Patterns}, Excerpted: h.Excerpted}}
	}
	return g
}

// Resolve placeholders before asking the snapshot for file content.
// Files handed whole and workspace files always retain their contents.
func excerpted(ctx context.Context, snapshot *source.Snapshot, excerpts plan.Excerpter, action plan.Action, folder string, inputs []string, whole map[string]bool, record *Record) ([]string, map[string]execution.Written, error) {
	return projectSources(ctx, snapshot, excerpts, action, folder, inputs, whole, record, "")
}

// Inputs and writes are relative to root. Reads use the provider's repository paths.
func projectSources(ctx context.Context, snapshot *source.Snapshot, excerpts plan.Excerpter, action plan.Action, folder string, inputs []string, whole map[string]bool, record *Record, root string) ([]string, map[string]execution.Written, error) {
	if action.IsShared() || !pattern.AnyReduced(action.Sources) {
		return inputs, nil, nil
	}
	var written map[string]execution.Written
	var files []plan.Whole
	var executable []bool
	var places []string
	kept := inputs[:0:0]
	directory := filepath.Join(snapshot.Root, filepath.FromSlash(folder))
	for _, input := range inputs {
		file := path.Clean(input)
		if root != "" {
			file = path.Join(root, input)
		}
		mode := action.SourceContent(file)
		if whole[input] || slices.Contains(action.WorkspaceFiles, file) || mode == pattern.Full || (mode == pattern.Excerpt && excerpts == nil) {
			kept = append(kept, input)
			continue
		}
		if mode == pattern.Placeholder {
			if written == nil {
				written = make(map[string]execution.Written)
			}
			written[input] = execution.Written{Content: []byte{}}
			continue
		}
		entry, runs, err := excerptFile(ctx, snapshot, directory, file)
		if err != nil {
			return nil, nil, err
		}
		if entry.Size > plan.ExcerptedAtMost {
			kept = append(kept, input)
			continue
		}
		files = append(files, entry)
		executable = append(executable, runs)
		places = append(places, input)
	}
	if len(files) == 0 {
		return kept, written, nil
	}
	said, err := cut(ctx, snapshot, excerpts, action.Repository, action.Label.Plugin, files)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", action.Label, err)
	}
	if written == nil {
		written = make(map[string]execution.Written, len(files))
	}
	if record != nil && record.Inputs == nil {
		record.Inputs = make(Inputs, len(files))
	}
	for i := range files {
		written[places[i]] = execution.Written{Content: said[i], Executable: executable[i]}
		if record != nil {
			record.Inputs[files[i].Path] = valueOf(written[places[i]])
		}
	}
	return kept, written, nil
}

func excerptFile(ctx context.Context, snapshot *source.Snapshot, directory, file string) (plan.Whole, bool, error) {
	name := filepath.FromSlash(file)
	hash, size, runs, known := snapshot.Known(directory, name)
	if !known {
		var err error
		if hash, size, runs, err = snapshot.FileInContext(ctx, directory, name); err != nil {
			return plan.Whole{}, false, err
		}
	}
	return plan.Whole{Path: file, Hash: hash, Size: size}, runs, nil
}

func cut(ctx context.Context, snapshot *source.Snapshot, excerpts plan.Excerpter, repository, plugin string, files []plan.Whole) ([][]byte, error) {
	read := func(file string) ([]byte, error) {
		content, found, err := snapshot.Read(ctx, repository, file)
		if err == nil && !found {
			err = fmt.Errorf("%s: %w", file, fs.ErrNotExist)
		}
		return content, err
	}
	said, err := excerpts.Excerpt(ctx, plugin, files, read)
	if err != nil {
		return nil, err
	}
	if len(said) != len(files) {
		return nil, fmt.Errorf("%d files were excerpted for %d asked", len(said), len(files))
	}
	return said, nil
}
